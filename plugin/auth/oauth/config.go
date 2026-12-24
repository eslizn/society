package oauth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	socsec "github.com/eslizn/society/core/security"
)

const (
	// ConfigKey is the storage config key holding the OAuth plugin configuration.
	ConfigKey = "auth.oauth"
	// ClearSecretSentinel instructs SaveConfig to erase any stored client/session secret.
	ClearSecretSentinel = "__clear__"
	// DefaultSessionTTLHours is the default lifetime of a signed session cookie (7 days).
	DefaultSessionTTLHours = 168

	minSessionTTLHours    = 1
	maxSessionTTLHours    = 720
	maxDiscoveryBodyBytes = 256 << 10
)

// Config holds the persisted OAuth 2.0 / OIDC plugin settings.
// Raw secrets are cleared by Redacted() before leaving the package.
// Society v2 forbids implicit environment variable expansion; secrets are
// supplied explicitly via config/flags/UI and encrypted at rest via SecretBox.
type Config struct {
	Enabled         bool     `json:"enabled"`
	Provider        string   `json:"provider"`
	DisplayName     string   `json:"display_name,omitempty"`
	IssuerURL       string   `json:"issuer_url,omitempty"`
	AuthURL         string   `json:"auth_url,omitempty"`
	TokenURL        string   `json:"token_url,omitempty"`
	UserInfoURL     string   `json:"userinfo_url,omitempty"`
	RedirectURL     string   `json:"redirect_url,omitempty"`
	ClientID        string   `json:"client_id,omitempty"`
	ClientSecret    string   `json:"client_secret,omitempty"`
	Scopes          []string `json:"scopes,omitempty"`
	AllowedUsers    []string `json:"allowed_users,omitempty"`
	AllowedDomains  []string `json:"allowed_domains,omitempty"`
	SessionSecret   string   `json:"session_secret,omitempty"`
	SessionTTLHours int      `json:"session_ttl_hours,omitempty"`
	SessionVersion  int      `json:"session_version,omitempty"`
	CookieSecure    bool     `json:"cookie_secure,omitempty"`

	// View-only computed fields populated by Redacted().
	MaskedClientSecret string `json:"masked_client_secret,omitempty"`
	ClientSecretSet    bool   `json:"client_secret_set,omitempty"`
	SessionSecretSet   bool   `json:"session_secret_set,omitempty"`
}

// Preset defines default endpoints and scopes for a supported identity or platform provider.
type Preset struct {
	Provider    string   `json:"provider"`
	DisplayName string   `json:"display_name"`
	IssuerURL   string   `json:"issuer_url,omitempty"`
	AuthURL     string   `json:"auth_url,omitempty"`
	TokenURL    string   `json:"token_url,omitempty"`
	UserInfoURL string   `json:"userinfo_url,omitempty"`
	Scopes      []string `json:"scopes,omitempty"`
}

var builtinPresets = []Preset{
	{
		Provider:    "github",
		DisplayName: "GitHub",
		AuthURL:     "https://github.com/login/oauth/authorize",
		TokenURL:    "https://github.com/login/oauth/access_token",
		UserInfoURL: "https://api.github.com/user",
		Scopes:      []string{"read:user", "user:email"},
	},
	{
		Provider:    "google",
		DisplayName: "Google",
		IssuerURL:   "https://accounts.google.com",
		AuthURL:     "https://accounts.google.com/o/oauth2/v2/auth",
		TokenURL:    "https://oauth2.googleapis.com/token",
		UserInfoURL: "https://openidconnect.googleapis.com/v1/userinfo",
		Scopes:      []string{"openid", "email", "profile"},
	},
	{
		Provider:    "gitlab",
		DisplayName: "GitLab",
		IssuerURL:   "https://gitlab.com",
		AuthURL:     "https://gitlab.com/oauth/authorize",
		TokenURL:    "https://gitlab.com/oauth/token",
		UserInfoURL: "https://gitlab.com/oauth/userinfo",
		Scopes:      []string{"read_user", "openid", "email", "profile"},
	},
	{
		Provider:    "oidc",
		DisplayName: "OIDC",
		Scopes:      []string{"openid", "email", "profile"},
	},
	{
		Provider:    "x",
		DisplayName: "X (Twitter)",
		AuthURL:     "https://x.com/i/oauth2/authorize",
		TokenURL:    "https://api.x.com/2/oauth2/token",
		UserInfoURL: "https://api.x.com/2/users/me",
		Scopes:      []string{"tweet.read", "users.read", "offline.access"},
	},
}

func clonePreset(p Preset) Preset {
	p.Scopes = slices.Clone(p.Scopes)
	return p
}

// ProviderPreset returns the built-in preset for provider, or a zero Preset if unknown.
func ProviderPreset(provider string) Preset {
	key := strings.ToLower(strings.TrimSpace(provider))
	for _, p := range builtinPresets {
		if p.Provider == key {
			return clonePreset(p)
		}
	}
	return Preset{}
}

// AllPresets returns cloned copies of all built-in provider presets.
func AllPresets() []Preset {
	out := make([]Preset, len(builtinPresets))
	for i, p := range builtinPresets {
		out[i] = clonePreset(p)
	}
	return out
}

func (c Config) clone() Config {
	out := c
	out.Scopes = slices.Clone(c.Scopes)
	out.AllowedUsers = slices.Clone(c.AllowedUsers)
	out.AllowedDomains = slices.Clone(c.AllowedDomains)
	return out
}

func (c Config) forPersistence() Config {
	out := c.clone()
	out.MaskedClientSecret = ""
	out.ClientSecretSet = false
	out.SessionSecretSet = false
	return out
}

func resolveLiteralSecret(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || s == ClearSecretSentinel || s == socsec.MaskSecret {
		return ""
	}
	return s
}

// ResolveClientSecret returns the trimmed literal client secret without reading
// any environment variables. Callers must never log or render the return value.
func (c Config) ResolveClientSecret() string {
	return resolveLiteralSecret(c.ClientSecret)
}

// ResolveSessionSecret returns the trimmed literal session secret without reading
// any environment variables. Callers must never log or render the return value.
func (c Config) ResolveSessionSecret() string {
	return resolveLiteralSecret(c.SessionSecret)
}

// Redacted returns a copy safe for APIs, HTML rendering, and logs.
// Configured secrets are masked uniformly as "***" (security.MaskSecret).
func (c Config) Redacted() Config {
	out := c.clone()
	cs := out.ResolveClientSecret()
	ss := out.ResolveSessionSecret()
	out.ClientSecretSet = cs != ""
	out.SessionSecretSet = ss != ""
	out.MaskedClientSecret = socsec.MaskValue(cs)
	out.ClientSecret = ""
	out.SessionSecret = ""
	return out
}

// EffectiveDisplayName returns DisplayName or falls back to the preset name / "OAuth".
func (c Config) EffectiveDisplayName() string {
	if s := strings.TrimSpace(c.DisplayName); s != "" {
		return s
	}
	if p := ProviderPreset(c.Provider); p.DisplayName != "" {
		return p.DisplayName
	}
	return "OAuth"
}

// Normalize trims strings, lowercases/dedupes allowlists, applies preset defaults
// for blank fields, clamps SessionTTLHours (1..720, default 168), and ensures SessionVersion >= 1.
func (c Config) Normalize() Config {
	out := c.clone()
	out.Provider = strings.ToLower(strings.TrimSpace(out.Provider))
	if out.Provider == "" {
		out.Provider = "oidc"
	}
	out.DisplayName = strings.TrimSpace(out.DisplayName)
	out.IssuerURL = strings.TrimRight(strings.TrimSpace(out.IssuerURL), "/")
	out.AuthURL = strings.TrimSpace(out.AuthURL)
	out.TokenURL = strings.TrimSpace(out.TokenURL)
	out.UserInfoURL = strings.TrimSpace(out.UserInfoURL)
	out.RedirectURL = strings.TrimSpace(out.RedirectURL)
	out.ClientID = strings.TrimSpace(out.ClientID)
	out.ClientSecret = strings.TrimSpace(out.ClientSecret)
	out.SessionSecret = strings.TrimSpace(out.SessionSecret)

	if p := ProviderPreset(out.Provider); p.Provider != "" {
		// Preserve custom IssuerURL endpoints (e.g., self-hosted GitLab) for OIDC discovery.
		sameIssuer := out.IssuerURL == "" || (p.IssuerURL != "" && strings.EqualFold(out.IssuerURL, strings.TrimRight(p.IssuerURL, "/")))
		if sameIssuer {
			if out.IssuerURL == "" {
				out.IssuerURL = p.IssuerURL
			}
			if out.AuthURL == "" {
				out.AuthURL = p.AuthURL
			}
			if out.TokenURL == "" {
				out.TokenURL = p.TokenURL
			}
			if out.UserInfoURL == "" {
				out.UserInfoURL = p.UserInfoURL
			}
		}
		if len(out.Scopes) == 0 {
			out.Scopes = slices.Clone(p.Scopes)
		}
	}

	out.Scopes = dedupeStrings(out.Scopes, false)
	out.AllowedUsers = dedupeStrings(out.AllowedUsers, true)
	out.AllowedDomains = normalizeDomains(out.AllowedDomains)

	switch {
	case out.SessionTTLHours <= 0:
		out.SessionTTLHours = DefaultSessionTTLHours
	case out.SessionTTLHours < minSessionTTLHours:
		out.SessionTTLHours = minSessionTTLHours
	case out.SessionTTLHours > maxSessionTTLHours:
		out.SessionTTLHours = maxSessionTTLHours
	}
	if out.SessionVersion < 1 {
		out.SessionVersion = 1
	}
	return out
}

func dedupeStrings(items []string, lower bool) []string {
	if len(items) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(items))
	out := make([]string, 0, len(items))
	for _, raw := range items {
		s := strings.TrimSpace(raw)
		if lower {
			s = strings.ToLower(s)
		}
		if s == "" {
			continue
		}
		if _, exists := seen[s]; exists {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func normalizeDomains(items []string) []string {
	if len(items) == 0 {
		return nil
	}
	cleaned := make([]string, 0, len(items))
	for _, raw := range items {
		s := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(raw)), "@")
		if s != "" {
			cleaned = append(cleaned, s)
		}
	}
	return dedupeStrings(cleaned, true)
}

func isValidHTTPURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

func validateEnabledConfig(cfg Config) error {
	if cfg.ClientID == "" {
		return errors.New("oauth: client_id is required when enabled")
	}
	if !isValidHTTPURL(cfg.AuthURL) {
		return errors.New("oauth: auth_url must be a valid http or https URL")
	}
	if !isValidHTTPURL(cfg.TokenURL) {
		return errors.New("oauth: token_url must be a valid http or https URL")
	}
	if !isValidHTTPURL(cfg.UserInfoURL) {
		return errors.New("oauth: userinfo_url must be a valid http or https URL")
	}
	if cfg.RedirectURL != "" && !isValidHTTPURL(cfg.RedirectURL) {
		return errors.New("oauth: redirect_url must be a valid http or https URL")
	}
	if cfg.ResolveSessionSecret() == "" {
		return errors.New("oauth: session_secret is required when enabled")
	}
	switch cfg.Provider {
	case "github", "google", "gitlab":
		if cfg.ResolveClientSecret() == "" {
			return fmt.Errorf("oauth: client_secret is required for provider %q", cfg.Provider)
		}
	}
	return nil
}

// DiscoverOIDC fetches <issuerURL>/.well-known/openid-configuration (up to 256 KiB)
// and returns the discovered authorization, token, and userinfo endpoint URLs.
func DiscoverOIDC(ctx context.Context, cli *http.Client, issuerURL string) (authURL, tokenURL, userInfoURL string, err error) {
	base := strings.TrimRight(strings.TrimSpace(issuerURL), "/")
	if !isValidHTTPURL(base) {
		return "", "", "", errors.New("oauth discovery: issuer_url must be a valid http or https URL")
	}
	if cli == nil {
		cli = &http.Client{Timeout: 10 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/.well-known/openid-configuration", nil)
	if err != nil {
		return "", "", "", fmt.Errorf("oauth discovery: build request: %w", err)
	}
	req.Header.Set("Accept", "application/json")

	resp, err := cli.Do(req)
	if err != nil {
		return "", "", "", fmt.Errorf("oauth discovery: fetch metadata: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", "", "", fmt.Errorf("oauth discovery: unexpected status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxDiscoveryBodyBytes+1))
	if err != nil {
		return "", "", "", fmt.Errorf("oauth discovery: read metadata: %w", err)
	}
	if len(body) > maxDiscoveryBodyBytes {
		return "", "", "", fmt.Errorf("oauth discovery: metadata exceeds %d bytes", maxDiscoveryBodyBytes)
	}

	var doc struct {
		AuthorizationEndpoint string `json:"authorization_endpoint"`
		TokenEndpoint         string `json:"token_endpoint"`
		UserInfoEndpoint      string `json:"userinfo_endpoint"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		return "", "", "", fmt.Errorf("oauth discovery: decode metadata: %w", err)
	}
	authURL = strings.TrimSpace(doc.AuthorizationEndpoint)
	tokenURL = strings.TrimSpace(doc.TokenEndpoint)
	userInfoURL = strings.TrimSpace(doc.UserInfoEndpoint)
	if authURL != "" && !isValidHTTPURL(authURL) {
		return "", "", "", errors.New("oauth discovery: invalid authorization_endpoint")
	}
	if tokenURL != "" && !isValidHTTPURL(tokenURL) {
		return "", "", "", errors.New("oauth discovery: invalid token_endpoint")
	}
	if userInfoURL != "" && !isValidHTTPURL(userInfoURL) {
		return "", "", "", errors.New("oauth discovery: invalid userinfo_endpoint")
	}
	return authURL, tokenURL, userInfoURL, nil
}
