package oauth

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	argossec "github.com/argos-io/argos/core/security"
	"github.com/eslizn/society/core/seam/ui"
)

const (
	// SessionCookieName is the HttpOnly signed session cookie issued after OAuth login.
	SessionCookieName = "society_session"
	// StateCookieName is the HttpOnly HMAC-signed CSRF state cookie bound to an in-flight OAuth flow.
	StateCookieName = "society_oauth_state"
)

var knownErrorFallbacks = map[string]string{
	"access_denied":     "Sign-in was canceled or denied by the identity provider.",
	"state_invalid":     "The sign-in session expired or failed CSRF verification. Please try again.",
	"exchange_failed":   "Failed to exchange the authorization code for an access token.",
	"userinfo_failed":   "Failed to read your profile from the identity provider.",
	"unauthorized_user": "Your account is not authorized by the configured allowlist.",
	"misconfigured":     "OAuth is enabled but missing required configuration.",
}

type sessionClaims struct {
	Sub      string `json:"sub"`
	Name     string `json:"name,omitempty"`
	Email    string `json:"email,omitempty"`
	Login    string `json:"login,omitempty"`
	Avatar   string `json:"avatar,omitempty"`
	Provider string `json:"provider,omitempty"`
	Ver      int    `json:"ver"`
	Iat      int64  `json:"iat"`
	Exp      int64  `json:"exp"`
}

func effectiveSessionVersion(cfg Config) int {
	if cfg.SessionVersion < 1 {
		return 1
	}
	return cfg.SessionVersion
}

func firstCommaVal(raw string) string {
	if raw == "" {
		return ""
	}
	return strings.TrimSpace(strings.Split(raw, ",")[0])
}

func isSecureRequest(r *http.Request, cfg Config, trustProxy bool) bool {
	if cfg.CookieSecure {
		return true
	}
	if r != nil {
		if r.TLS != nil {
			return true
		}
		if trustProxy && strings.EqualFold(firstCommaVal(r.Header.Get("X-Forwarded-Proto")), "https") {
			return true
		}
	}
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(cfg.RedirectURL)), "https://")
}

func sanitizeNextPath(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || !strings.HasPrefix(s, "/") || strings.HasPrefix(s, "//") {
		return "/"
	}
	if strings.ContainsAny(s, "\r\n\\") {
		return "/"
	}
	pathOnly := s
	if idx := strings.IndexAny(pathOnly, "?#"); idx >= 0 {
		pathOnly = pathOnly[:idx]
	}
	if pathOnly == "/auth" || strings.HasPrefix(pathOnly, "/auth/") {
		return "/"
	}
	return s
}

func (m *Manager) isExemptPath(path string) bool {
	switch path {
	case "/healthz", "/favicon.ico", "/ui/lang", "/auth":
		return true
	}
	if strings.HasPrefix(path, "/assets/") || strings.HasPrefix(path, "/auth/") {
		return true
	}
	for _, pfx := range m.exemptPrefixes {
		if strings.HasPrefix(path, pfx) {
			return true
		}
	}
	return false
}

func isSSERequest(r *http.Request) bool {
	if r == nil {
		return false
	}
	if strings.Contains(strings.ToLower(r.Header.Get("Accept")), "text/event-stream") {
		return true
	}
	return strings.HasPrefix(r.URL.Path, "/ui/stream/")
}

func matchesAllowedHost(targetHost string, r *http.Request, trustProxy bool) bool {
	if strings.EqualFold(targetHost, r.Host) {
		return true
	}
	if trustProxy {
		if first := firstCommaVal(r.Header.Get("X-Forwarded-Host")); first != "" && strings.EqualFold(targetHost, first) {
			return true
		}
	}
	return false
}

func isSameOriginRequest(r *http.Request, trustProxy bool) bool {
	if !trustProxy {
		if sfs := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site"))); sfs != "" {
			if sfs != "same-origin" && sfs != "none" {
				return false
			}
		}
		if orig := strings.TrimSpace(r.Header.Get("Origin")); orig != "" {
			u, err := url.Parse(orig)
			if err != nil || !strings.EqualFold(u.Host, r.Host) {
				return false
			}
		}
		return true
	}
	if orig := strings.TrimSpace(r.Header.Get("Origin")); orig != "" {
		u, err := url.Parse(orig)
		return err == nil && matchesAllowedHost(u.Host, r, true)
	}
	if sfs := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site"))); sfs != "" {
		if sfs != "same-origin" && sfs != "same-site" && sfs != "none" {
			return false
		}
	}
	return true
}

func (m *Manager) callbackURL(r *http.Request, cfg Config) string {
	if redir := strings.TrimSpace(cfg.RedirectURL); redir != "" {
		return redir
	}
	trustProxy := m.trustProxy()
	scheme := "http"
	if isSecureRequest(r, cfg, trustProxy) {
		scheme = "https"
	}
	host := r.Host
	if trustProxy {
		if xfh := firstCommaVal(r.Header.Get("X-Forwarded-Host")); xfh != "" {
			host = xfh
		}
	}
	return scheme + "://" + host + callbackPath
}

func computeHMAC(secret, data string) []byte {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(data))
	return mac.Sum(nil)
}

func signStateCookie(secret, state string) string {
	return hex.EncodeToString(computeHMAC(secret, state))
}

func verifyStateCookie(secret, state, cookieVal string) bool {
	if secret == "" || state == "" || cookieVal == "" {
		return false
	}
	got, err := hex.DecodeString(cookieVal)
	if err != nil {
		return false
	}
	expected := computeHMAC(secret, state)
	return hmac.Equal(got, expected)
}

func signSessionToken(secret string, claims sessionClaims) (string, error) {
	if secret == "" {
		return "", fmt.Errorf("oauth: empty session secret")
	}
	payload, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	payloadB64 := base64.RawURLEncoding.EncodeToString(payload)
	sigB64 := base64.RawURLEncoding.EncodeToString(computeHMAC(secret, payloadB64))
	return payloadB64 + "." + sigB64, nil
}

func (m *Manager) verifySessionCookie(r *http.Request, cfg Config) (sessionClaims, bool) {
	secret := cfg.ResolveSessionSecret()
	if secret == "" || r == nil {
		return sessionClaims{}, false
	}
	c, err := r.Cookie(SessionCookieName)
	if err != nil || c.Value == "" {
		return sessionClaims{}, false
	}
	parts := strings.Split(c.Value, ".")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return sessionClaims{}, false
	}
	gotSig, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return sessionClaims{}, false
	}
	expectedSig := computeHMAC(secret, parts[0])
	if !hmac.Equal(gotSig, expectedSig) {
		return sessionClaims{}, false
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return sessionClaims{}, false
	}
	var claims sessionClaims
	if err := json.Unmarshal(payload, &claims); err != nil {
		return sessionClaims{}, false
	}
	if claims.Sub == "" {
		return sessionClaims{}, false
	}
	if claims.Ver != effectiveSessionVersion(cfg) {
		return sessionClaims{}, false
	}
	nowUnix := m.now().Unix()
	if claims.Exp <= nowUnix || claims.Iat > nowUnix+60 {
		return sessionClaims{}, false
	}
	if !isUserAllowed(cfg, claims.Login, claims.Email, claims.Sub) {
		return sessionClaims{}, false
	}
	return claims, true
}

func isUserAllowed(cfg Config, login, email, sub string) bool {
	if len(cfg.AllowedUsers) == 0 && len(cfg.AllowedDomains) == 0 {
		return true
	}
	candidates := []string{
		strings.ToLower(strings.TrimSpace(login)),
		strings.ToLower(strings.TrimSpace(email)),
		strings.ToLower(strings.TrimSpace(sub)),
	}
	for _, allowed := range cfg.AllowedUsers {
		a := strings.ToLower(strings.TrimSpace(allowed))
		if a == "" {
			continue
		}
		for _, cand := range candidates {
			if cand != "" && cand == a {
				return true
			}
		}
	}
	normEmail := strings.ToLower(strings.TrimSpace(email))
	if idx := strings.LastIndexByte(normEmail, '@'); idx >= 0 && idx+1 < len(normEmail) {
		domain := normEmail[idx+1:]
		for _, allowed := range cfg.AllowedDomains {
			d := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(allowed)), "@")
			if d != "" && domain == d {
				return true
			}
		}
	}
	return false
}

func identityFromClaims(claims sessionClaims, cfg Config) *argossec.Identity {
	return &argossec.Identity{
		Subject: claims.Sub,
		Type:    argossec.PrincipalHuman,
		Scopes:  slices.Clone(cfg.Scopes),
		Claims: map[string]any{
			"name":     claims.Name,
			"email":    claims.Email,
			"login":    claims.Login,
			"avatar":   claims.Avatar,
			"provider": claims.Provider,
		},
	}
}

func (m *Manager) authMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cfg, active := m.isActive()
		if !active || m.isExemptPath(r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}
		if claims, ok := m.verifySessionCookie(r, cfg); ok {
			ctx := argossec.WithIdentity(r.Context(), identityFromClaims(claims, cfg))
			next.ServeHTTP(w, r.WithContext(ctx))
			return
		}
		target := sanitizeNextPath(r.URL.RequestURI())
		loginURL := "/auth/login?next=" + url.QueryEscape(target)
		if strings.EqualFold(strings.TrimSpace(r.Header.Get("HX-Request")), "true") {
			w.Header().Set("HX-Redirect", loginURL)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if r.Method == http.MethodGet && !isSSERequest(r) {
			http.Redirect(w, r, loginURL, http.StatusFound)
			return
		}
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	})
}

func (m *Manager) authHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/auth", "/auth/":
			target := "/auth/login"
			if next := r.URL.Query().Get("next"); next != "" {
				target += "?next=" + url.QueryEscape(sanitizeNextPath(next))
			}
			http.Redirect(w, r, target, http.StatusFound)
		case "/auth/login":
			m.handleLogin(w, r)
		case "/auth/start":
			m.handleStart(w, r)
		case "/auth/callback":
			m.handleCallback(w, r)
		case "/auth/logout":
			m.handleLogout(w, r)
		default:
			http.NotFound(w, r)
		}
	})
}

func (m *Manager) tr(locale, key, fallback string, args map[string]any) string {
	if h := m.currentHost(); h != nil {
		if cat := h.Catalog(); cat != nil {
			return cat.TFallback(locale, key, fallback, args)
		}
	}
	return fallback
}

func (m *Manager) handleLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	cfg := m.currentConfig()
	next := sanitizeNextPath(r.URL.Query().Get("next"))
	if _, ok := m.verifySessionCookie(r, cfg); ok {
		http.Redirect(w, r, next, http.StatusFound)
		return
	}

	host := m.currentHost()
	locale := "en-US"
	if host != nil {
		locale = host.NegotiateLocale(r)
	}
	provider := cfg.EffectiveDisplayName()
	title := m.tr(locale, "ui.oauth.login_title", "Sign in", nil)
	subtitle := m.tr(locale, "ui.oauth.login_subtitle", "Continue with your identity provider to access Society.", map[string]any{"provider": provider})
	btnLabel := m.tr(locale, "ui.oauth.login_btn", "Continue with "+provider, map[string]any{"provider": provider})
	pkceNote := m.tr(locale, "ui.oauth.login_pkce_note", "Protected by OAuth 2.0 + PKCE (S256) and signed HttpOnly session cookies.", nil)

	var errHTML string
	errCode := strings.TrimSpace(r.URL.Query().Get("error"))
	if fallback, known := knownErrorFallbacks[errCode]; known {
		msg := m.tr(locale, "ui.oauth.err."+errCode, fallback, nil)
		errHTML = `<div class="mb-5 rounded-xl border border-red-200 bg-red-50 px-4 py-3 text-sm text-red-700 dark:border-red-500/30 dark:bg-red-500/10 dark:text-red-400">` + html.EscapeString(msg) + `</div>`
	}

	startURL := "/auth/start?next=" + url.QueryEscape(next)
	cardHTML := `<div class="flex h-screen items-center justify-center bg-gray-50 p-4 dark:bg-gray-950">` +
		`<div class="w-full max-w-md rounded-2xl border border-gray-200 bg-white p-6 shadow-theme-sm sm:p-8 dark:border-gray-800 dark:bg-gray-900">` +
		`<div class="mb-6 flex flex-col items-center text-center">` +
		`<div class="mb-4 flex size-12 items-center justify-center rounded-xl bg-brand-50 text-brand-600 dark:bg-brand-500/15 dark:text-brand-400">` +
		`<svg class="size-6" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><rect x="3" y="11" width="18" height="11" rx="2"/><path d="M7 11V7a5 5 0 0 1 10 0v4"/></svg>` +
		`</div>` +
		`<h1 class="text-xl font-bold tracking-tight text-gray-900 dark:text-white">` + html.EscapeString(title) + `</h1>` +
		`<p class="mt-2 text-sm text-gray-500 dark:text-gray-400">` + html.EscapeString(subtitle) + `</p>` +
		`</div>` +
		errHTML +
		`<a href="` + html.EscapeString(startURL) + `" class="inline-flex w-full items-center justify-center gap-2 rounded-lg bg-brand-500 px-4 py-2.5 text-sm font-medium text-white shadow-theme-xs transition hover:bg-brand-600">` +
		html.EscapeString(btnLabel) +
		`</a>` +
		`<p class="mt-5 text-center text-xs leading-relaxed text-gray-400 dark:text-gray-400">` + html.EscapeString(pkceNote) + `</p>` +
		`</div></div>`

	page := cardHTML
	if host != nil {
		page = host.RenderStandalonePage(locale, title, ui.HTMLFragment(cardHTML))
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = io.WriteString(w, page)
}

func (m *Manager) handleStart(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	cfg := m.currentConfig()
	secret := cfg.ResolveSessionSecret()
	if !cfg.Enabled || secret == "" || cfg.ClientID == "" || !isValidHTTPURL(cfg.AuthURL) {
		http.Redirect(w, r, "/auth/login?error=misconfigured", http.StatusFound)
		return
	}

	state, err := GenerateState()
	if err != nil {
		http.Redirect(w, r, "/auth/login?error=misconfigured", http.StatusFound)
		return
	}
	pkce, err := GeneratePKCE()
	if err != nil {
		http.Redirect(w, r, "/auth/login?error=misconfigured", http.StatusFound)
		return
	}

	next := sanitizeNextPath(r.URL.Query().Get("next"))
	redirectURI := m.callbackURL(r, cfg)

	targetURL, err := AuthorizeURL(AuthorizeParams{
		AuthURL:         cfg.AuthURL,
		ClientID:        cfg.ClientID,
		RedirectURI:     redirectURI,
		Scopes:          cfg.Scopes,
		State:           state,
		CodeChallenge:   pkce.Challenge,
		ChallengeMethod: pkce.ChallengeMethod,
	})
	if err != nil {
		http.Redirect(w, r, "/auth/login?error=misconfigured", http.StatusFound)
		return
	}

	m.states.Save(StateEntry{
		State:        state,
		CodeVerifier: pkce.Verifier,
		Next:         next,
		RedirectURI:  redirectURI,
		Provider:     cfg.Provider,
		ExpiresAt:    m.now().Add(m.stateTTL),
	})

	http.SetCookie(w, &http.Cookie{
		Name:     StateCookieName,
		Value:    signStateCookie(secret, state),
		Path:     "/auth",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   isSecureRequest(r, cfg, m.trustProxy()),
		MaxAge:   int(m.stateTTL.Seconds()),
	})

	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, targetURL, http.StatusFound)
}

func (m *Manager) clearCookie(w http.ResponseWriter, r *http.Request, cfg Config, name, path string) {
	http.SetCookie(w, &http.Cookie{
		Name:     name,
		Value:    "",
		Path:     path,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   isSecureRequest(r, cfg, m.trustProxy()),
		MaxAge:   -1,
	})
}

func (m *Manager) handleCallback(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	cfg := m.currentConfig()
	secret := cfg.ResolveSessionSecret()
	m.clearCookie(w, r, cfg, StateCookieName, "/auth")
	if !cfg.Enabled || secret == "" {
		http.Redirect(w, r, "/auth/login?error=misconfigured", http.StatusFound)
		return
	}
	if r.URL.Query().Get("error") != "" {
		http.Redirect(w, r, "/auth/login?error=access_denied", http.StatusFound)
		return
	}

	state := r.URL.Query().Get("state")
	code := r.URL.Query().Get("code")
	sc, err := r.Cookie(StateCookieName)
	if err != nil || !verifyStateCookie(secret, state, sc.Value) {
		http.Redirect(w, r, "/auth/login?error=state_invalid", http.StatusFound)
		return
	}
	ps, ok := m.states.Consume(state)
	if !ok {
		http.Redirect(w, r, "/auth/login?error=state_invalid", http.StatusFound)
		return
	}
	if code == "" {
		http.Redirect(w, r, "/auth/login?error=exchange_failed", http.StatusFound)
		return
	}

	tok, err := ExchangeCode(r.Context(), m.httpClient, ExchangeParams{
		TokenURL:     cfg.TokenURL,
		ClientID:     cfg.ClientID,
		ClientSecret: cfg.ResolveClientSecret(),
		Code:         code,
		RedirectURI:  ps.RedirectURI,
		CodeVerifier: ps.CodeVerifier,
	})
	if err != nil || tok == nil || tok.AccessToken == "" {
		http.Redirect(w, r, "/auth/login?error=exchange_failed", http.StatusFound)
		return
	}

	profile, err := m.fetchUserProfile(r.Context(), cfg, tok.AccessToken)
	if err != nil || profile.Sub == "" {
		http.Redirect(w, r, "/auth/login?error=userinfo_failed", http.StatusFound)
		return
	}
	if !isUserAllowed(cfg, profile.Login, profile.Email, profile.Sub) {
		http.Redirect(w, r, "/auth/login?error=unauthorized_user", http.StatusFound)
		return
	}

	now := m.now()
	ttlHours := cfg.SessionTTLHours
	if ttlHours <= 0 {
		ttlHours = DefaultSessionTTLHours
	}
	ttl := time.Duration(ttlHours) * time.Hour
	claims := sessionClaims{
		Sub:      profile.Sub,
		Name:     profile.Name,
		Email:    profile.Email,
		Login:    profile.Login,
		Avatar:   profile.Avatar,
		Provider: cfg.Provider,
		Ver:      effectiveSessionVersion(cfg),
		Iat:      now.Unix(),
		Exp:      now.Add(ttl).Unix(),
	}
	token, err := signSessionToken(secret, claims)
	if err != nil {
		http.Redirect(w, r, "/auth/login?error=misconfigured", http.StatusFound)
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookieName,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   isSecureRequest(r, cfg, m.trustProxy()),
		MaxAge:   int(ttl.Seconds()),
	})
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, sanitizeNextPath(ps.Next), http.StatusFound)
}

func (m *Manager) handleLogout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !isSameOriginRequest(r, m.trustProxy()) {
		http.Error(w, "cross-origin logout forbidden", http.StatusForbidden)
		return
	}
	cfg := m.currentConfig()
	m.clearCookie(w, r, cfg, SessionCookieName, "/")
	if strings.EqualFold(strings.TrimSpace(r.Header.Get("HX-Request")), "true") {
		w.Header().Set("HX-Redirect", "/auth/login")
		w.WriteHeader(http.StatusNoContent)
		return
	}
	http.Redirect(w, r, "/auth/login", http.StatusSeeOther)
}

type userProfile struct {
	Sub    string
	Login  string
	Name   string
	Email  string
	Avatar string
}

func (m *Manager) fetchUserProfile(ctx context.Context, cfg Config, accessToken string) (userProfile, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, cfg.UserInfoURL, nil)
	if err != nil {
		return userProfile{}, err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "society-oauth")

	resp, err := m.httpClient.Do(req)
	if err != nil {
		return userProfile{}, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxProviderBodyBytes+1))
	if err != nil || len(body) > maxProviderBodyBytes {
		return userProfile{}, fmt.Errorf("oauth: invalid userinfo response")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return userProfile{}, fmt.Errorf("oauth: userinfo status %d", resp.StatusCode)
	}

	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var data map[string]any
	if err := dec.Decode(&data); err != nil {
		return userProfile{}, err
	}
	// Support X API v2 envelope: {"data": {"id": ..., "username": ..., "name": ...}}.
	if nested, ok := data["data"].(map[string]any); ok && len(nested) > 0 {
		data = nested
	}

	stringField := func(keys ...string) string {
		for _, k := range keys {
			switch v := data[k].(type) {
			case string:
				if s := strings.TrimSpace(v); s != "" {
					return s
				}
			case json.Number:
				if s := strings.TrimSpace(v.String()); s != "" {
					return s
				}
			}
		}
		return ""
	}

	p := userProfile{
		Login:  stringField("login", "username", "preferred_username"),
		Name:   stringField("name"),
		Email:  stringField("email"),
		Avatar: stringField("avatar_url", "picture", "profile_image_url"),
	}
	p.Sub = stringField("sub", "id", "login", "username", "email")
	if p.Name == "" {
		switch {
		case p.Login != "":
			p.Name = p.Login
		case p.Email != "":
			p.Name = p.Email
		default:
			p.Name = p.Sub
		}
	}

	if cfg.Provider == "github" && p.Email == "" {
		if email := m.fetchGitHubEmail(ctx, cfg.UserInfoURL, accessToken); email != "" {
			p.Email = email
		}
	}
	return p, nil
}

func (m *Manager) fetchGitHubEmail(ctx context.Context, userInfoURL, accessToken string) string {
	emailsURL := strings.TrimRight(strings.TrimSpace(userInfoURL), "/") + "/emails"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, emailsURL, nil)
	if err != nil {
		return ""
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "society-oauth")

	resp, err := m.httpClient.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return ""
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxProviderBodyBytes))
	if err != nil {
		return ""
	}
	var emails []struct {
		Email    string `json:"email"`
		Primary  bool   `json:"primary"`
		Verified bool   `json:"verified"`
	}
	if err := json.Unmarshal(body, &emails); err != nil {
		return ""
	}
	var fallback string
	for _, e := range emails {
		addr := strings.TrimSpace(e.Email)
		if addr == "" || !e.Verified {
			continue
		}
		if e.Primary {
			return addr
		}
		if fallback == "" {
			fallback = addr
		}
	}
	return fallback
}

func (m *Manager) renderHeaderUserSlot(req *ui.Request) (ui.Node, error) {
	if req == nil {
		return ui.Node{}, nil
	}
	id, ok := argossec.IdentityFromContext(req.Context())
	if !ok || id == nil {
		return ui.Node{}, nil
	}
	display := id.Subject
	if id.Claims != nil {
		if v, ok := id.Claims["name"].(string); ok && strings.TrimSpace(v) != "" {
			display = strings.TrimSpace(v)
		} else if v, ok := id.Claims["login"].(string); ok && strings.TrimSpace(v) != "" {
			display = strings.TrimSpace(v)
		} else if v, ok := id.Claims["email"].(string); ok && strings.TrimSpace(v) != "" {
			display = strings.TrimSpace(v)
		}
	}
	initial := "U"
	for _, r := range display {
		initial = strings.ToUpper(string(r))
		break
	}
	logoutLabel := m.tr(req.Locale, "ui.oauth.logout_btn", "Sign out", nil)
	signedInAs := m.tr(req.Locale, "ui.oauth.signed_in_as", "Signed in as", nil)

	frag := `<div class="inline-flex items-center gap-2 rounded-[10px] border border-gray-200 bg-gray-50 px-2.5 py-1.5 text-xs font-medium text-gray-700 dark:border-gray-700 dark:bg-gray-800 dark:text-gray-200" title="` + html.EscapeString(signedInAs+" "+display) + `">` +
		`<span class="flex size-6 items-center justify-center rounded-full bg-brand-50 text-[11px] font-semibold text-brand-600 dark:bg-brand-500/15 dark:text-brand-400">` + html.EscapeString(initial) + `</span>` +
		`<span class="max-w-xs truncate">` + html.EscapeString(display) + `</span>` +
		`<form method="post" action="/auth/logout" class="inline-flex items-center">` +
		`<button type="submit" class="rounded-lg px-2 py-1 text-xs font-medium text-gray-500 transition hover:bg-gray-100 hover:text-gray-900 dark:text-gray-400 dark:hover:bg-gray-700/50 dark:hover:text-white">` + html.EscapeString(logoutLabel) + `</button>` +
		`</form>` +
		`</div>`
	return ui.HTMLFragment(frag), nil
}
