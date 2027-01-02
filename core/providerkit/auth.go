package providerkit

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/eslizn/society/core/domain"
)

// CookieSession is a thread-safe cookie header parser, Set-Cookie delta merger,
// and SessionState exporter shared across private web providers.
type CookieSession struct {
	mu      sync.RWMutex
	cookies map[string]cookieEntry
	now     func() time.Time
}

type cookieEntry struct {
	value     string
	expiresAt time.Time
}

// NewCookieSession initializes a CookieSession from an optional raw Cookie header.
func NewCookieSession(rawHeader string, now func() time.Time) *CookieSession {
	if now == nil {
		now = time.Now
	}
	cs := &CookieSession{
		cookies: make(map[string]cookieEntry),
		now:     now,
	}
	cs.MergeHeader(rawHeader)
	return cs
}

// MergeHeader parses a semicolon-delimited Cookie header and merges pairs.
func (c *CookieSession) MergeHeader(rawHeader string) {
	if strings.TrimSpace(rawHeader) == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, part := range strings.Split(rawHeader, ";") {
		k, v, ok := strings.Cut(part, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if k != "" {
			c.cookies[k] = cookieEntry{value: v}
		}
	}
}

// Set assigns a single cookie key/value pair.
func (c *CookieSession) Set(name, value string) {
	name = strings.TrimSpace(name)
	if name == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if value == "" {
		delete(c.cookies, name)
		return
	}
	c.cookies[name] = cookieEntry{value: value}
}

// Get retrieves a non-expired cookie value.
func (c *CookieSession) Get(name string) string {
	now := c.now()
	c.mu.RLock()
	defer c.mu.RUnlock()
	e, ok := c.cookies[name]
	if !ok || (!e.expiresAt.IsZero() && !now.Before(e.expiresAt)) {
		return ""
	}
	return e.value
}

// MergeSetCookies applies Set-Cookie response headers and prunes expired cookies.
func (c *CookieSession) MergeSetCookies(resp *http.Response) {
	if resp == nil {
		return
	}
	now := c.now()
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, sc := range resp.Cookies() {
		if sc.MaxAge < 0 || (!sc.Expires.IsZero() && !now.Before(sc.Expires)) {
			delete(c.cookies, sc.Name)
			continue
		}
		var exp time.Time
		if sc.MaxAge > 0 {
			exp = now.Add(time.Duration(sc.MaxAge) * time.Second)
		} else if !sc.Expires.IsZero() {
			exp = sc.Expires
		}
		c.cookies[sc.Name] = cookieEntry{value: sc.Value, expiresAt: exp}
	}
}

// Header returns the serialized Cookie header omitting expired entries.
func (c *CookieSession) Header() string {
	now := c.now()
	c.mu.RLock()
	defer c.mu.RUnlock()
	var b strings.Builder
	first := true
	for k, e := range c.cookies {
		if !e.expiresAt.IsZero() && !now.Before(e.expiresAt) {
			continue
		}
		if !first {
			b.WriteString("; ")
		}
		first = false
		b.WriteString(k)
		b.WriteByte('=')
		b.WriteString(e.value)
	}
	return b.String()
}

// Clear removes all cookies.
func (c *CookieSession) Clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	clear(c.cookies)
}

// HasAny reports whether at least one of names is present and non-empty.
func (c *CookieSession) HasAny(names ...string) bool {
	for _, n := range names {
		if c.Get(n) != "" {
			return true
		}
	}
	return false
}

// OAuthTokens holds rotatable OAuth2 credentials.
type OAuthTokens struct {
	AccessToken  string
	RefreshToken string
	ExpiresAt    time.Time
	Scope        string
}

// OAuth2Manager manages PKCE S256 sessions and singleflight-guarded pre-expiry
// refresh_token rotation with automatic encrypted PersistSessionConfig callbacks.
type OAuth2Manager struct {
	mu           sync.Mutex
	tokens       OAuthTokens
	refreshFn    func(ctx context.Context, refreshToken string) (OAuthTokens, error)
	persistFn    func(ctx context.Context, patch map[string]any, clearKeys []string) error
	now          func() time.Time
	refreshSkew  time.Duration
	pendingPKCE  map[string]pkceEntry
	refreshInFlt *refreshCall
}

type pkceEntry struct {
	verifier  string
	expiresAt time.Time
}

type refreshCall struct {
	done   chan struct{}
	tokens OAuthTokens
	err    error
}

// NewOAuth2Manager constructs an OAuth2Manager.
func NewOAuth2Manager(
	initial OAuthTokens,
	now func() time.Time,
	refreshFn func(ctx context.Context, refreshToken string) (OAuthTokens, error),
	persistFn func(ctx context.Context, patch map[string]any, clearKeys []string) error,
) *OAuth2Manager {
	if now == nil {
		now = time.Now
	}
	return &OAuth2Manager{
		tokens:      initial,
		refreshFn:   refreshFn,
		persistFn:   persistFn,
		now:         now,
		refreshSkew: 2 * time.Minute,
		pendingPKCE: make(map[string]pkceEntry),
	}
}

const maxPendingPKCE = 64

// BeginPKCE creates a state + PKCE S256 challenge/verifier pair stored for ttl.
func (m *OAuth2Manager) BeginPKCE(ttl time.Duration) (state, challenge, verifier string, err error) {
	if ttl <= 0 {
		ttl = 10 * time.Minute
	}
	sBuf := make([]byte, 16)
	vBuf := make([]byte, 32)
	if _, err := rand.Read(sBuf); err != nil {
		return "", "", "", domain.WrapError(domain.ErrUpstreamTemporary, "entropy failure")
	}
	if _, err := rand.Read(vBuf); err != nil {
		return "", "", "", domain.WrapError(domain.ErrUpstreamTemporary, "entropy failure")
	}
	state = base64.RawURLEncoding.EncodeToString(sBuf)
	verifier = base64.RawURLEncoding.EncodeToString(vBuf)
	sum := sha256.Sum256([]byte(verifier))
	challenge = base64.RawURLEncoding.EncodeToString(sum[:])

	now := m.now()
	m.mu.Lock()
	for k, e := range m.pendingPKCE {
		if !e.expiresAt.IsZero() && !now.Before(e.expiresAt) {
			delete(m.pendingPKCE, k)
		}
	}
	for len(m.pendingPKCE) >= maxPendingPKCE {
		var oldestKey string
		var oldestTime time.Time
		first := true
		for k, e := range m.pendingPKCE {
			if first || e.expiresAt.Before(oldestTime) {
				oldestKey = k
				oldestTime = e.expiresAt
				first = false
			}
		}
		if first {
			break
		}
		delete(m.pendingPKCE, oldestKey)
	}
	m.pendingPKCE[state] = pkceEntry{verifier: verifier, expiresAt: now.Add(ttl)}
	m.mu.Unlock()
	return state, challenge, verifier, nil
}

// CancelPKCE removes a pending PKCE entry (or all entries when state is empty).
func (m *OAuth2Manager) CancelPKCE(state string) {
	m.mu.Lock()
	if state == "" {
		clear(m.pendingPKCE)
	} else {
		delete(m.pendingPKCE, state)
	}
	m.mu.Unlock()
}

// ConsumePKCE validates and consumes a previously issued OAuth state token.
func (m *OAuth2Manager) ConsumePKCE(state string) (string, error) {
	now := m.now()
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.pendingPKCE[state]
	delete(m.pendingPKCE, state)
	if !ok || (!e.expiresAt.IsZero() && !now.Before(e.expiresAt)) {
		return "", domain.WrapError(domain.ErrInvalidArgument, "invalid or expired OAuth state")
	}
	return e.verifier, nil
}

// SetTokens stores tokens and optionally invokes persistFn.
func (m *OAuth2Manager) SetTokens(ctx context.Context, tok OAuthTokens, patch map[string]any) error {
	return m.SetTokensAndClear(ctx, tok, patch, nil)
}

// SetTokensAndClear stores tokens and optionally invokes persistFn with both
// patch updates and clearKeys for omitted credentials.
func (m *OAuth2Manager) SetTokensAndClear(ctx context.Context, tok OAuthTokens, patch map[string]any, clearKeys []string) error {
	m.mu.Lock()
	m.tokens = tok
	persist := m.persistFn
	m.mu.Unlock()
	if persist != nil && (len(patch) > 0 || len(clearKeys) > 0) {
		return persist(ctx, maps.Clone(patch), slices.Clone(clearKeys))
	}
	return nil
}

// Tokens returns a snapshot of current OAuthTokens.
func (m *OAuth2Manager) Tokens() OAuthTokens {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.tokens
}

// Clear clears current tokens and pending PKCE entries, and notifies persistFn with clearKeys.
func (m *OAuth2Manager) Clear(ctx context.Context, clearKeys []string) error {
	m.mu.Lock()
	m.tokens = OAuthTokens{}
	clear(m.pendingPKCE)
	persist := m.persistFn
	m.mu.Unlock()
	if persist != nil && len(clearKeys) > 0 {
		return persist(ctx, nil, clearKeys)
	}
	return nil
}

// AccessToken returns a valid access token, transparently refreshing once across
// concurrent callers (stdlib singleflight) when within refreshSkew of expiry.
func (m *OAuth2Manager) AccessToken(ctx context.Context) (string, error) {
	m.mu.Lock()
	tok := m.tokens
	now := m.now()
	if tok.AccessToken != "" && (tok.ExpiresAt.IsZero() || now.Add(m.refreshSkew).Before(tok.ExpiresAt)) {
		m.mu.Unlock()
		return tok.AccessToken, nil
	}
	if tok.RefreshToken == "" || m.refreshFn == nil {
		m.mu.Unlock()
		if tok.AccessToken != "" && (tok.ExpiresAt.IsZero() || now.Before(tok.ExpiresAt)) {
			return tok.AccessToken, nil
		}
		return "", domain.WrapError(domain.ErrAuthRequired, "OAuth2 access token missing or expired")
	}
	if call := m.refreshInFlt; call != nil {
		m.mu.Unlock()
		select {
		case <-call.done:
			if call.err != nil {
				return "", call.err
			}
			return call.tokens.AccessToken, nil
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	call := &refreshCall{done: make(chan struct{})}
	m.refreshInFlt = call
	refreshTok := tok.RefreshToken
	refreshFn := m.refreshFn
	persistFn := m.persistFn
	m.mu.Unlock()
	refreshCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	go func() {
		defer cancel()
		newTok, err := refreshFn(refreshCtx, refreshTok)
		m.mu.Lock()
		if err == nil {
			if newTok.RefreshToken == "" {
				newTok.RefreshToken = refreshTok
			}
			m.tokens = newTok
		}
		m.mu.Unlock()
		if err == nil && persistFn != nil {
			patch := map[string]any{
				"access_token":  newTok.AccessToken,
				"refresh_token": newTok.RefreshToken,
			}
			_ = persistFn(refreshCtx, patch, nil)
		}
		m.mu.Lock()
		call.tokens = newTok
		call.err = err
		m.refreshInFlt = nil
		close(call.done)
		m.mu.Unlock()
	}()

	select {
	case <-call.done:
		if call.err != nil {
			return "", call.err
		}
		return call.tokens.AccessToken, nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// ParseOAuthCallbackInput extracts an OAuth 2.0 authorization code and state from
// either a raw authorization code or a full redirect callback URL (e.g.
// https://example.com/cb?code=...&state=...). It returns ErrPermissionDenied on
// upstream OAuth errors or state mismatches.
func ParseOAuthCallbackInput(codeOrURL, explicitState, fallbackSessionID string) (code, state string, err error) {
	raw := strings.TrimSpace(codeOrURL)
	state = strings.TrimSpace(explicitState)
	fallback := strings.TrimSpace(fallbackSessionID)
	urlState := ""

	if strings.Contains(raw, "://") || strings.HasPrefix(raw, "?") || strings.Contains(raw, "code=") || strings.Contains(raw, "error=") {
		parseTarget := raw
		if strings.HasPrefix(parseTarget, "?") {
			parseTarget = "https://oauth.local/cb" + parseTarget
		} else if !strings.Contains(parseTarget, "://") {
			parseTarget = "https://oauth.local/cb?" + parseTarget
		}
		u, parseErr := url.Parse(parseTarget)
		if parseErr != nil {
			return "", "", domain.WrapError(domain.ErrInvalidArgument, "invalid OAuth callback URL")
		}
		q := u.Query()
		if oauthErr := strings.TrimSpace(q.Get("error")); oauthErr != "" {
			desc := strings.TrimSpace(q.Get("error_description"))
			if desc != "" {
				return "", "", domain.WrapError(domain.ErrPermissionDenied, "OAuth authorization failed: "+oauthErr+": "+desc)
			}
			return "", "", domain.WrapError(domain.ErrPermissionDenied, "OAuth authorization failed: "+oauthErr)
		}
		if c := strings.TrimSpace(q.Get("code")); c != "" {
			raw = c
		}
		urlState = strings.TrimSpace(q.Get("state"))
	}

	if urlState != "" && state != "" && urlState != state {
		return "", "", domain.WrapError(domain.ErrPermissionDenied, "OAuth 2.0 state mismatch")
	}
	if state == "" {
		state = urlState
	}
	if fallback != "" && state != "" && fallback != state {
		return "", "", domain.WrapError(domain.ErrPermissionDenied, "OAuth 2.0 state mismatch")
	}
	if state == "" {
		state = fallback
	}
	if raw == "" {
		return "", "", domain.WrapError(domain.ErrInvalidArgument, "OAuth authorization code is required")
	}
	return raw, state, nil
}
