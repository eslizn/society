package oauth

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/eslizn/society/core/i18n"
	"github.com/eslizn/society/core/scope"
	"github.com/eslizn/society/core/seam/ui"
	socsec "github.com/eslizn/society/core/security"
)

const (
	callbackPath   = "/auth/callback"
	slotHeaderUser = ui.SlotHeaderUser

	secretBoxPurpose       = "oauth"
	secretBoxEntityClient  = "client_secret"
	secretBoxEntitySession = "session_secret"
)

// ManagerKey binds the optional OAuth Manager inside a Scope tree.
var ManagerKey = scope.NewServiceKey[*Manager]("auth.oauth")

// ConfigStore decouples OAuth configuration persistence from concrete storage backends.
type ConfigStore interface {
	GetConfig(ctx context.Context, key string) (valueJSON string, found bool, err error)
	SetConfig(ctx context.Context, key, valueJSON string) error
}

// WebHost decouples the OAuth plugin from plugin/ui/web to keep imports acyclic.
type WebHost interface {
	RegisterMiddleware(sc *scope.Scope, mw func(http.Handler) http.Handler) scope.DisposeFunc
	RegisterHTTPRoute(sc *scope.Scope, prefix string, h http.Handler) scope.DisposeFunc
	Registry() *ui.Registry
	Catalog() *i18n.Catalog
	NegotiateLocale(r *http.Request) string
	RenderStandalonePage(locale, title string, node ui.Node) string
	TrustProxy() bool
}

// Options configures an OAuth Manager instance.
type Options struct {
	RootScope      *scope.Scope
	Store          ConfigStore
	SecretBox      *socsec.SecretBox
	Host           WebHost
	HTTPClient     *http.Client
	DisableAuth    bool
	ExemptPrefixes []string
	StateTTL       time.Duration
	Now            func() time.Time
}

// Status reports live OAuth configuration and mount state without exposing secrets.
type Status struct {
	Enabled         bool   `json:"enabled"`
	Mounted         bool   `json:"mounted"`
	RecoveryBypass  bool   `json:"recovery_bypass"`
	Provider        string `json:"provider"`
	DisplayName     string `json:"display_name"`
	ClientID        string `json:"client_id,omitempty"`
	ClientSecretSet bool   `json:"client_secret_set"`
	AllowedUsers    int    `json:"allowed_users"`
	AllowedDomains  int    `json:"allowed_domains"`
	SessionTTLHours int    `json:"session_ttl_hours"`
	SessionVersion  int    `json:"session_version"`
	CookieSecure    bool   `json:"cookie_secure"`
	CallbackPath    string `json:"callback_path"`
}

// Manager coordinates OAuth configuration persistence and reversible Scope-bound mounting.
// By default (when unconfigured or disabled), the Manager stays completely unmounted
// and operates in open mode.
type Manager struct {
	root           *scope.Scope
	store          ConfigStore
	secretBox      *socsec.SecretBox
	httpClient     *http.Client
	now            func() time.Time
	stateTTL       time.Duration
	exemptPrefixes []string
	states         *StateTracker

	mountMu sync.Mutex // guards mount transitions; always ordered outside mu

	mu             sync.RWMutex
	host           WebHost
	recoveryBypass bool
	cfg            Config
	mountScope     *scope.Scope
	mountedHost    WebHost
}

// NewManager creates a disabled, unmounted OAuth Manager.
func NewManager(opts Options) *Manager {
	cli := opts.HTTPClient
	if cli == nil {
		cli = &http.Client{Timeout: 15 * time.Second}
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	ttl := opts.StateTTL
	if ttl <= 0 {
		ttl = DefaultStateTTL
	}
	var exempt []string
	for _, p := range opts.ExemptPrefixes {
		if s := strings.TrimSpace(p); s != "" {
			exempt = append(exempt, s)
		}
	}
	return &Manager{
		root:           opts.RootScope,
		store:          opts.Store,
		secretBox:      opts.SecretBox,
		httpClient:     cli,
		now:            nowFn,
		stateTTL:       ttl,
		exemptPrefixes: slices.Clone(exempt),
		states:         NewStateTracker(ttl, DefaultMaxPendingStates, nowFn),
		host:           opts.Host,
		recoveryBypass: opts.DisableAuth,
		cfg: Config{
			SessionTTLHours: DefaultSessionTTLHours,
			SessionVersion:  1,
		},
	}
}

// AttachHost binds the WebHost and mounts immediately if already enabled and not bypassed.
func (m *Manager) AttachHost(h WebHost) {
	m.mu.Lock()
	m.host = h
	m.mu.Unlock()
	m.reconcileMount()
}

// SetRecoveryBypass toggles emergency auth bypass, unmounting immediately when enabled.
func (m *Manager) SetRecoveryBypass(v bool) {
	m.mu.Lock()
	m.recoveryBypass = v
	m.mu.Unlock()
	m.reconcileMount()
}

// SyncFromStore reloads ConfigKey ("auth.oauth") from storage, decrypts secrets
// via SecretBox if configured, and reconciles mount state.
// If missing or disabled, the manager stays completely unmounted (open mode).
func (m *Manager) SyncFromStore(ctx context.Context) error {
	if m.store == nil {
		m.reconcileMount()
		return nil
	}
	raw, found, err := m.store.GetConfig(ctx, ConfigKey)
	if err != nil {
		return fmt.Errorf("oauth: get config: %w", err)
	}
	raw = strings.TrimSpace(raw)
	if !found || raw == "" {
		m.mu.Lock()
		m.cfg = Config{
			SessionTTLHours: DefaultSessionTTLHours,
			SessionVersion:  1,
		}
		m.mu.Unlock()
		m.reconcileMount()
		return nil
	}

	var loaded Config
	if err := json.Unmarshal([]byte(raw), &loaded); err != nil {
		return fmt.Errorf("oauth: decode %s: %w", ConfigKey, err)
	}
	decrypted, err := m.decryptConfigSecrets(loaded)
	if err != nil {
		return err
	}
	cfg := decrypted.Normalize().forPersistence()

	if !cfg.Enabled {
		m.mu.Lock()
		m.cfg = cfg
		m.mu.Unlock()
		m.reconcileMount()
		return nil
	}

	m.mu.RLock()
	bypassed := m.recoveryBypass
	m.mu.RUnlock()
	if bypassed {
		m.mu.Lock()
		m.cfg = cfg
		m.mu.Unlock()
		m.reconcileMount()
		return nil
	}

	if cfg.SessionSecret == "" {
		secret, err := randomHex(32)
		if err != nil {
			return fmt.Errorf("oauth: generate session secret: %w", err)
		}
		cfg.SessionSecret = secret
		if err := m.persistConfig(ctx, cfg); err != nil {
			return fmt.Errorf("oauth: persist generated session secret: %w", err)
		}
	}

	if cfg.IssuerURL != "" && (cfg.AuthURL == "" || cfg.TokenURL == "" || cfg.UserInfoURL == "") {
		authURL, tokenURL, userInfoURL, err := DiscoverOIDC(ctx, m.httpClient, cfg.IssuerURL)
		if err != nil {
			return err
		}
		if cfg.AuthURL == "" {
			cfg.AuthURL = authURL
		}
		if cfg.TokenURL == "" {
			cfg.TokenURL = tokenURL
		}
		if cfg.UserInfoURL == "" {
			cfg.UserInfoURL = userInfoURL
		}
	}

	if err := validateEnabledConfig(cfg); err != nil {
		return err
	}

	m.mu.Lock()
	m.cfg = cfg
	m.mu.Unlock()
	m.reconcileMount()
	return nil
}

// Config returns a redacted copy of the current OAuth configuration.
func (m *Manager) Config() Config {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.cfg.Redacted()
}

// Status returns the live OAuth plugin status without exposing secret values.
func (m *Manager) Status() Status {
	m.mu.RLock()
	defer m.mu.RUnlock()
	red := m.cfg.Redacted()
	mounted := m.mountScope != nil && !m.mountScope.Closed()
	return Status{
		Enabled:         m.cfg.Enabled,
		Mounted:         mounted,
		RecoveryBypass:  m.recoveryBypass,
		Provider:        m.cfg.Provider,
		DisplayName:     m.cfg.EffectiveDisplayName(),
		ClientID:        m.cfg.ClientID,
		ClientSecretSet: red.ClientSecretSet,
		AllowedUsers:    len(m.cfg.AllowedUsers),
		AllowedDomains:  len(m.cfg.AllowedDomains),
		SessionTTLHours: m.cfg.SessionTTLHours,
		SessionVersion:  m.cfg.SessionVersion,
		CookieSecure:    m.cfg.CookieSecure,
		CallbackPath:    callbackPath,
	}
}

// SaveConfig validates, encrypts (via SecretBox when configured), persists, and
// live-reconciles the OAuth configuration.
// Blank or "***" (security.MaskSecret) ClientSecret / SessionSecret preserve
// existing values unless set to ClearSecretSentinel.
func (m *Manager) SaveConfig(ctx context.Context, next Config) (Config, error) {
	m.mu.RLock()
	cur := m.cfg.clone()
	m.mu.RUnlock()

	rawCS := strings.TrimSpace(next.ClientSecret)
	switch {
	case rawCS == ClearSecretSentinel:
		next.ClientSecret = ""
	case socsec.IsMaskedOrEmpty(rawCS):
		next.ClientSecret = cur.ClientSecret
	default:
		next.ClientSecret = rawCS
	}

	rawSS := strings.TrimSpace(next.SessionSecret)
	switch {
	case rawSS == ClearSecretSentinel:
		next.SessionSecret = ""
	case socsec.IsMaskedOrEmpty(rawSS):
		next.SessionSecret = cur.SessionSecret
	default:
		next.SessionSecret = rawSS
	}
	if next.SessionSecret == "" {
		secret, err := randomHex(32)
		if err != nil {
			return Config{}, fmt.Errorf("oauth: generate session secret: %w", err)
		}
		next.SessionSecret = secret
	}

	if next.SessionVersion <= 0 {
		if cur.SessionVersion > 0 {
			next.SessionVersion = cur.SessionVersion
		} else {
			next.SessionVersion = 1
		}
	}

	cfg := next.Normalize().forPersistence()

	if cfg.Enabled {
		if cfg.IssuerURL != "" && (cfg.AuthURL == "" || cfg.TokenURL == "" || cfg.UserInfoURL == "") {
			authURL, tokenURL, userInfoURL, err := DiscoverOIDC(ctx, m.httpClient, cfg.IssuerURL)
			if err != nil {
				return Config{}, err
			}
			if cfg.AuthURL == "" {
				cfg.AuthURL = authURL
			}
			if cfg.TokenURL == "" {
				cfg.TokenURL = tokenURL
			}
			if cfg.UserInfoURL == "" {
				cfg.UserInfoURL = userInfoURL
			}
		}
		if err := validateEnabledConfig(cfg); err != nil {
			return Config{}, err
		}
	}

	if err := m.persistConfig(ctx, cfg); err != nil {
		return Config{}, err
	}

	m.mu.Lock()
	m.cfg = cfg
	if cfg.Enabled {
		m.recoveryBypass = false
	}
	m.mu.Unlock()

	m.reconcileMount()
	return cfg.Redacted(), nil
}

// SetEnabled toggles Enabled via SaveConfig while preserving stored secrets.
func (m *Manager) SetEnabled(ctx context.Context, enabled bool) (Config, error) {
	cur := m.currentConfig()
	cur.Enabled = enabled
	return m.SaveConfig(ctx, cur)
}

// RevokeAllSessions increments SessionVersion and persists it, invalidating all issued cookies.
func (m *Manager) RevokeAllSessions(ctx context.Context) (Config, error) {
	cur := m.currentConfig()
	if cur.SessionVersion < 1 {
		cur.SessionVersion = 1
	}
	cur.SessionVersion++
	return m.SaveConfig(ctx, cur)
}

// Middleware returns the HTTP authentication middleware. When OAuth is disabled
// or in recovery bypass mode, requests pass through unmodified (open mode).
func (m *Manager) Middleware() func(http.Handler) http.Handler {
	return m.authMiddleware
}

// Handler returns the HTTP handler serving /auth/login, /auth/start,
// /auth/callback, and /auth/logout.
func (m *Manager) Handler() http.Handler {
	return m.authHandler()
}

// Close unmounts any active auth middleware, routes, and UI slots.
func (m *Manager) Close() {
	m.mountMu.Lock()
	defer m.mountMu.Unlock()

	m.mu.Lock()
	prev := m.mountScope
	m.mountScope = nil
	m.mountedHost = nil
	m.mu.Unlock()

	if prev != nil {
		prev.Close()
	}
	m.states.Clear()
}

func (m *Manager) persistConfig(ctx context.Context, cfg Config) error {
	if m.store == nil {
		return nil
	}
	toStore, err := m.encryptConfigSecrets(cfg.forPersistence())
	if err != nil {
		return err
	}
	encoded, err := json.Marshal(toStore)
	if err != nil {
		return fmt.Errorf("oauth: encode config: %w", err)
	}
	if err := m.store.SetConfig(ctx, ConfigKey, string(encoded)); err != nil {
		return fmt.Errorf("oauth: persist config: %w", err)
	}
	return nil
}

func (m *Manager) encryptConfigSecrets(cfg Config) (Config, error) {
	if m.secretBox == nil {
		return cfg, nil
	}
	out := cfg.clone()
	if out.ClientSecret != "" {
		enc, err := m.secretBox.EncryptWithContext(secretBoxPurpose, secretBoxEntityClient, out.ClientSecret)
		if err != nil {
			return Config{}, fmt.Errorf("oauth: encrypt client_secret: %w", err)
		}
		out.ClientSecret = enc
	}
	if out.SessionSecret != "" {
		enc, err := m.secretBox.EncryptWithContext(secretBoxPurpose, secretBoxEntitySession, out.SessionSecret)
		if err != nil {
			return Config{}, fmt.Errorf("oauth: encrypt session_secret: %w", err)
		}
		out.SessionSecret = enc
	}
	return out, nil
}

func (m *Manager) decryptConfigSecrets(cfg Config) (Config, error) {
	if m.secretBox == nil {
		return cfg, nil
	}
	out := cfg.clone()
	if out.ClientSecret != "" && (socsec.IsEncrypted(out.ClientSecret) || strings.HasPrefix(out.ClientSecret, "plain:v1:")) {
		dec, err := m.secretBox.DecryptWithContext(secretBoxPurpose, secretBoxEntityClient, out.ClientSecret)
		if err != nil {
			return Config{}, fmt.Errorf("oauth: decrypt client_secret: %w", err)
		}
		out.ClientSecret = dec
	}
	if out.SessionSecret != "" && (socsec.IsEncrypted(out.SessionSecret) || strings.HasPrefix(out.SessionSecret, "plain:v1:")) {
		dec, err := m.secretBox.DecryptWithContext(secretBoxPurpose, secretBoxEntitySession, out.SessionSecret)
		if err != nil {
			return Config{}, fmt.Errorf("oauth: decrypt session_secret: %w", err)
		}
		out.SessionSecret = dec
	}
	return out, nil
}

func (m *Manager) currentConfig() Config {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.cfg.clone()
}

func (m *Manager) isActive() (Config, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.cfg.clone(), m.cfg.Enabled && !m.recoveryBypass
}

func (m *Manager) currentHost() WebHost {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.host
}

func (m *Manager) trustProxy() bool {
	if h := m.currentHost(); h != nil {
		return h.TrustProxy()
	}
	return false
}

func (m *Manager) reconcileMount() {
	m.mountMu.Lock()
	defer m.mountMu.Unlock()

	m.mu.Lock()
	shouldMount := m.cfg.Enabled && !m.recoveryBypass && m.host != nil
	host := m.host
	root := m.root
	prev := m.mountScope
	prevHost := m.mountedHost
	if !shouldMount {
		m.mountScope = nil
		m.mountedHost = nil
		m.mu.Unlock()
		if prev != nil {
			prev.Close()
		}
		m.states.Clear()
		return
	}
	// If already actively mounted on the same host, live reads of m.cfg apply immediately.
	if prev != nil && !prev.Closed() && prevHost == host {
		m.mu.Unlock()
		return
	}
	m.mountScope = nil
	m.mountedHost = nil
	m.mu.Unlock()

	if prev != nil {
		prev.Close()
	}

	var sc *scope.Scope
	if root != nil {
		sc = root.Child("auth:oauth")
	} else {
		sc = scope.NewRoot("auth:oauth")
	}
	sc.Effect(host.RegisterMiddleware(sc, m.authMiddleware))
	sc.Effect(host.RegisterHTTPRoute(sc, "/auth/", m.authHandler()))
	if reg := host.Registry(); reg != nil {
		sc.Effect(reg.RegisterSlot(slotHeaderUser, ui.SlotEntry{
			ID:       "oauth-user",
			Order:    90,
			PluginID: "auth.oauth",
			Render:   m.renderHeaderUserSlot,
		}))
	}

	m.mu.Lock()
	stillValid := m.cfg.Enabled && !m.recoveryBypass && m.host == host
	if stillValid && !sc.Closed() {
		m.mountScope = sc
		m.mountedHost = host
		m.mu.Unlock()
		return
	}
	m.mu.Unlock()
	sc.Close()
}

func randomHex(n int) (string, error) {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}
