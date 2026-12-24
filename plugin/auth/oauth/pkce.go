// Package oauth provides pure-stdlib OAuth 2.0 / OIDC + PKCE (S256) support for
// Society v2:
//   - Reusable PKCE (RFC 7636), state nonce, authorization URL, token exchange,
//     and Scope-reversible callback helpers for platform providers (such as
//     provider/x and provider/wechat_oa).
//   - Optional, Scope-reversible Web UI authentication middleware with HMAC-SHA256
//     signed HttpOnly session cookies, CSRF state cookies, and SecretBox-encrypted
//     configuration persistence (zero environment variable reads).
package oauth

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"maps"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/eslizn/society/core/scope"
)

const (
	// PKCEChallengeMethodS256 is the RFC 7636 SHA-256 PKCE challenge method.
	PKCEChallengeMethodS256 = "S256"

	// DefaultStateTTL is the default lifetime for an in-flight OAuth CSRF state nonce.
	DefaultStateTTL = 10 * time.Minute

	// DefaultMaxPendingStates caps in-memory pending OAuth authorization flows.
	DefaultMaxPendingStates = 1024

	// DefaultCallbackMuxPrefix is the default URL prefix for provider OAuth callbacks.
	DefaultCallbackMuxPrefix = "/oauth/callback/"

	maxProviderBodyBytes = 256 << 10
)

// PKCEPair holds a RFC 7636 PKCE code verifier and its S256 code challenge.
type PKCEPair struct {
	Verifier        string `json:"code_verifier"`
	Challenge       string `json:"code_challenge"`
	ChallengeMethod string `json:"code_challenge_method"`
}

// GeneratePKCE generates a cryptographically random 32-byte base64url (43-char)
// RFC 7636 code verifier along with its S256 code challenge.
func GeneratePKCE() (PKCEPair, error) {
	verifier, err := randomBase64URL(32)
	if err != nil {
		return PKCEPair{}, fmt.Errorf("oauth: generate pkce verifier: %w", err)
	}
	return PKCEPair{
		Verifier:        verifier,
		Challenge:       ComputePKCEChallenge(verifier),
		ChallengeMethod: PKCEChallengeMethodS256,
	}, nil
}

// ComputePKCEChallenge computes the RFC 7636 S256 challenge for verifier:
// BASE64URL-ENCODE(SHA256(ASCII(verifier))) without padding.
func ComputePKCEChallenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// VerifyPKCE reports whether verifier matches challenge using the specified
// RFC 7636 challenge method (only S256 is accepted).
func VerifyPKCE(verifier, challenge, method string) bool {
	if verifier == "" || challenge == "" {
		return false
	}
	if !strings.EqualFold(strings.TrimSpace(method), PKCEChallengeMethodS256) {
		return false
	}
	expected := ComputePKCEChallenge(verifier)
	return subtle.ConstantTimeCompare([]byte(expected), []byte(challenge)) == 1
}

// GenerateState generates a cryptographically random URL-safe CSRF state nonce.
func GenerateState() (string, error) {
	state, err := randomBase64URL(32)
	if err != nil {
		return "", fmt.Errorf("oauth: generate state: %w", err)
	}
	return state, nil
}

// AuthorizeParams configures an OAuth 2.0 / OIDC authorization redirect URL.
type AuthorizeParams struct {
	AuthURL         string
	ClientID        string
	RedirectURI     string
	Scopes          []string
	ScopeSeparator  string            // defaults to " "
	State           string
	CodeChallenge   string
	ChallengeMethod string            // defaults to "S256" when CodeChallenge != ""
	ResponseType    string            // defaults to "code"
	ExtraParams     map[string]string // optional provider-specific query params
}

// AuthorizeURL builds a validated OAuth 2.0 / OIDC authorization redirect URL.
// Existing query parameters on AuthURL are preserved unless overwritten.
func AuthorizeURL(params AuthorizeParams) (string, error) {
	rawURL := strings.TrimSpace(params.AuthURL)
	if !isValidHTTPURL(rawURL) {
		return "", errors.New("oauth: auth_url must be a valid http or https URL")
	}
	clientID := strings.TrimSpace(params.ClientID)
	if clientID == "" {
		return "", errors.New("oauth: client_id is required")
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return "", fmt.Errorf("oauth: parse auth_url: %w", err)
	}

	q := u.Query()
	responseType := strings.TrimSpace(params.ResponseType)
	if responseType == "" {
		responseType = "code"
	}
	q.Set("response_type", responseType)
	q.Set("client_id", clientID)
	if redirectURI := strings.TrimSpace(params.RedirectURI); redirectURI != "" {
		q.Set("redirect_uri", redirectURI)
	}
	if scopes := dedupeStrings(params.Scopes, false); len(scopes) > 0 {
		sep := params.ScopeSeparator
		if sep == "" {
			sep = " "
		}
		q.Set("scope", strings.Join(scopes, sep))
	}
	if state := strings.TrimSpace(params.State); state != "" {
		q.Set("state", state)
	}
	if challenge := strings.TrimSpace(params.CodeChallenge); challenge != "" {
		method := strings.TrimSpace(params.ChallengeMethod)
		if method == "" {
			method = PKCEChallengeMethodS256
		}
		q.Set("code_challenge", challenge)
		q.Set("code_challenge_method", method)
	}
	for k, v := range params.ExtraParams {
		k = strings.TrimSpace(k)
		if k != "" {
			q.Set(k, v)
		}
	}
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// ExchangeParams configures an OAuth 2.0 token endpoint request (authorization_code
// or refresh_token grant).
type ExchangeParams struct {
	TokenURL     string
	ClientID     string
	ClientSecret string
	Code         string
	RedirectURI  string
	CodeVerifier string
	GrantType    string            // defaults to "authorization_code"
	RefreshToken string            // required when GrantType == "refresh_token"
	UseBasicAuth bool              // send client_id:client_secret via HTTP Basic Auth instead of form body
	ExtraParams  map[string]string // optional provider-specific form fields
	Headers      map[string]string // optional extra HTTP headers
}

// TokenResponse represents the normalized response returned by an OAuth 2.0
// token endpoint. Provider-specific fields (e.g. openid, unionid) remain accessible in Raw.
type TokenResponse struct {
	AccessToken  string         `json:"access_token"`
	TokenType    string         `json:"token_type,omitempty"`
	RefreshToken string         `json:"refresh_token,omitempty"`
	ExpiresIn    int64          `json:"expires_in,omitempty"`
	Scope        string         `json:"scope,omitempty"`
	IDToken      string         `json:"id_token,omitempty"`
	Raw          map[string]any `json:"-"`
}

// ExchangeCode exchanges an authorization code (or refresh token) for an access
// token using pure Go stdlib net/http. Both JSON and application/x-www-form-urlencoded
// token responses are supported.
func ExchangeCode(ctx context.Context, cli *http.Client, params ExchangeParams) (*TokenResponse, error) {
	tokenURL := strings.TrimSpace(params.TokenURL)
	if !isValidHTTPURL(tokenURL) {
		return nil, errors.New("oauth: token_url must be a valid http or https URL")
	}
	grantType := strings.TrimSpace(params.GrantType)
	if grantType == "" {
		grantType = "authorization_code"
	}

	form := url.Values{}
	form.Set("grant_type", grantType)

	switch grantType {
	case "authorization_code":
		code := strings.TrimSpace(params.Code)
		if code == "" {
			return nil, errors.New("oauth: code is required for authorization_code grant")
		}
		form.Set("code", code)
		if redirectURI := strings.TrimSpace(params.RedirectURI); redirectURI != "" {
			form.Set("redirect_uri", redirectURI)
		}
		if verifier := strings.TrimSpace(params.CodeVerifier); verifier != "" {
			form.Set("code_verifier", verifier)
		}
	case "refresh_token":
		rt := strings.TrimSpace(params.RefreshToken)
		if rt == "" {
			return nil, errors.New("oauth: refresh_token is required for refresh_token grant")
		}
		form.Set("refresh_token", rt)
	default:
		if code := strings.TrimSpace(params.Code); code != "" {
			form.Set("code", code)
		}
		if redirectURI := strings.TrimSpace(params.RedirectURI); redirectURI != "" {
			form.Set("redirect_uri", redirectURI)
		}
		if verifier := strings.TrimSpace(params.CodeVerifier); verifier != "" {
			form.Set("code_verifier", verifier)
		}
		if rt := strings.TrimSpace(params.RefreshToken); rt != "" {
			form.Set("refresh_token", rt)
		}
	}

	clientID := strings.TrimSpace(params.ClientID)
	clientSecret := strings.TrimSpace(params.ClientSecret)
	useBasic := params.UseBasicAuth && clientID != "" && clientSecret != ""
	if !useBasic {
		if clientID != "" {
			form.Set("client_id", clientID)
		}
		if clientSecret != "" {
			form.Set("client_secret", clientSecret)
		}
	}

	for k, v := range params.ExtraParams {
		k = strings.TrimSpace(k)
		if k != "" {
			form.Set(k, v)
		}
	}

	if cli == nil {
		cli = &http.Client{Timeout: 15 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, fmt.Errorf("oauth: build token request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	if useBasic {
		req.SetBasicAuth(clientID, clientSecret)
	}
	for k, v := range params.Headers {
		k = strings.TrimSpace(k)
		if k != "" {
			req.Header.Set(k, v)
		}
	}

	resp, err := cli.Do(req)
	if err != nil {
		return nil, fmt.Errorf("oauth: token request failed: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxProviderBodyBytes+1))
	if err != nil {
		return nil, fmt.Errorf("oauth: read token response: %w", err)
	}
	if len(body) > maxProviderBodyBytes {
		return nil, fmt.Errorf("oauth: token response exceeds %d bytes", maxProviderBodyBytes)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("oauth: token endpoint status %d", resp.StatusCode)
	}

	return parseTokenResponse(resp.Header.Get("Content-Type"), body)
}

// RefreshToken refreshes an OAuth 2.0 access token using a refresh token.
func RefreshToken(ctx context.Context, cli *http.Client, params ExchangeParams) (*TokenResponse, error) {
	if strings.TrimSpace(params.GrantType) == "" {
		params.GrantType = "refresh_token"
	}
	return ExchangeCode(ctx, cli, params)
}

func parseTokenResponse(contentType string, body []byte) (*TokenResponse, error) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return nil, errors.New("oauth: empty token response")
	}

	ct := strings.ToLower(contentType)
	if strings.Contains(ct, "json") || bytes.HasPrefix(trimmed, []byte("{")) {
		dec := json.NewDecoder(bytes.NewReader(trimmed))
		dec.UseNumber()
		var raw map[string]any
		if err := dec.Decode(&raw); err != nil {
			return nil, fmt.Errorf("oauth: decode json token response: %w", err)
		}
		if errCode := extractRawString(raw, "error"); errCode != "" {
			if desc := extractRawString(raw, "error_description"); desc != "" {
				return nil, fmt.Errorf("oauth: token error %s: %s", errCode, desc)
			}
			return nil, fmt.Errorf("oauth: token error %s", errCode)
		}
		tok := &TokenResponse{
			AccessToken:  extractRawString(raw, "access_token"),
			TokenType:    extractRawString(raw, "token_type"),
			RefreshToken: extractRawString(raw, "refresh_token"),
			ExpiresIn:    extractRawInt64(raw, "expires_in"),
			Scope:        extractRawString(raw, "scope"),
			IDToken:      extractRawString(raw, "id_token"),
			Raw:          raw,
		}
		if tok.AccessToken == "" {
			return nil, errors.New("oauth: token response missing access_token")
		}
		return tok, nil
	}

	vals, err := url.ParseQuery(string(trimmed))
	if err != nil {
		return nil, fmt.Errorf("oauth: parse form token response: %w", err)
	}
	if errCode := strings.TrimSpace(vals.Get("error")); errCode != "" {
		if desc := strings.TrimSpace(vals.Get("error_description")); desc != "" {
			return nil, fmt.Errorf("oauth: token error %s: %s", errCode, desc)
		}
		return nil, fmt.Errorf("oauth: token error %s", errCode)
	}
	raw := make(map[string]any, len(vals))
	for k, v := range vals {
		if len(v) > 0 {
			raw[k] = v[0]
		}
	}
	var expiresIn int64
	if rawExp := strings.TrimSpace(vals.Get("expires_in")); rawExp != "" {
		if n, parseErr := strconv.ParseInt(rawExp, 10, 64); parseErr == nil {
			expiresIn = n
		}
	}
	tok := &TokenResponse{
		AccessToken:  strings.TrimSpace(vals.Get("access_token")),
		TokenType:    strings.TrimSpace(vals.Get("token_type")),
		RefreshToken: strings.TrimSpace(vals.Get("refresh_token")),
		ExpiresIn:    expiresIn,
		Scope:        strings.TrimSpace(vals.Get("scope")),
		IDToken:      strings.TrimSpace(vals.Get("id_token")),
		Raw:          raw,
	}
	if tok.AccessToken == "" {
		return nil, errors.New("oauth: token response missing access_token")
	}
	return tok, nil
}

func extractRawString(m map[string]any, key string) string {
	v, ok := m[key]
	if !ok || v == nil {
		return ""
	}
	switch x := v.(type) {
	case string:
		return strings.TrimSpace(x)
	case json.Number:
		return strings.TrimSpace(x.String())
	default:
		return ""
	}
}

func extractRawInt64(m map[string]any, key string) int64 {
	v, ok := m[key]
	if !ok || v == nil {
		return 0
	}
	switch x := v.(type) {
	case json.Number:
		if n, err := x.Int64(); err == nil {
			return n
		}
		if f, err := x.Float64(); err == nil {
			return int64(f)
		}
	case float64:
		return int64(x)
	case int64:
		return x
	case string:
		if n, err := strconv.ParseInt(strings.TrimSpace(x), 10, 64); err == nil {
			return n
		}
	}
	return 0
}

// StateEntry stores the server-side metadata bound to a single-use OAuth CSRF state nonce.
type StateEntry struct {
	State        string
	CodeVerifier string
	RedirectURI  string
	Next         string
	Provider     string
	AccountID    string
	Metadata     map[string]string
	ExpiresAt    time.Time
}

// StateTracker manages bounded, TTL-expiring, single-use OAuth CSRF state nonces
// and PKCE verifiers. It is safe for concurrent use by both the Web UI OAuth
// manager and platform providers.
type StateTracker struct {
	ttl        time.Duration
	maxEntries int
	now        func() time.Time

	mu      sync.Mutex
	entries map[string]StateEntry
}

// NewStateTracker creates a StateTracker with the given TTL, capacity bound,
// and optional clock function (defaults to time.Now).
func NewStateTracker(ttl time.Duration, maxEntries int, now func() time.Time) *StateTracker {
	if ttl <= 0 {
		ttl = DefaultStateTTL
	}
	if maxEntries <= 0 {
		maxEntries = DefaultMaxPendingStates
	}
	if now == nil {
		now = time.Now
	}
	return &StateTracker{
		ttl:        ttl,
		maxEntries: maxEntries,
		now:        now,
		entries:    make(map[string]StateEntry),
	}
}

// Save stores entry under entry.State, pruning expired entries and evicting the
// oldest entry when capacity is reached. If entry.ExpiresAt is zero, it defaults
// to now + ttl.
func (t *StateTracker) Save(entry StateEntry) {
	if t == nil || entry.State == "" {
		return
	}
	now := t.now()
	if entry.ExpiresAt.IsZero() {
		entry.ExpiresAt = now.Add(t.ttl)
	}
	if entry.Metadata != nil {
		entry.Metadata = maps.Clone(entry.Metadata)
	}

	t.mu.Lock()
	defer t.mu.Unlock()
	for k, v := range t.entries {
		if !now.Before(v.ExpiresAt) {
			delete(t.entries, k)
		}
	}
	for len(t.entries) >= t.maxEntries {
		var oldestKey string
		var oldestTime time.Time
		for k, v := range t.entries {
			if oldestKey == "" || v.ExpiresAt.Before(oldestTime) {
				oldestKey = k
				oldestTime = v.ExpiresAt
			}
		}
		if oldestKey == "" {
			break
		}
		delete(t.entries, oldestKey)
	}
	t.entries[entry.State] = entry
}

// Consume removes and returns the entry for state if it exists and has not expired.
// Single-use removal prevents replay attacks.
func (t *StateTracker) Consume(state string) (StateEntry, bool) {
	if t == nil || state == "" {
		return StateEntry{}, false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	entry, ok := t.entries[state]
	if !ok {
		return StateEntry{}, false
	}
	delete(t.entries, state)
	if !t.now().Before(entry.ExpiresAt) {
		return StateEntry{}, false
	}
	if entry.Metadata != nil {
		entry.Metadata = maps.Clone(entry.Metadata)
	}
	return entry, true
}

// Clear removes all pending states.
func (t *StateTracker) Clear() {
	if t == nil {
		return
	}
	t.mu.Lock()
	clear(t.entries)
	t.mu.Unlock()
}

// Len returns the number of currently stored entries (including not-yet-pruned ones).
func (t *StateTracker) Len() int {
	if t == nil {
		return 0
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.entries)
}

// CallbackResult carries validated OAuth 2.0 callback data delivered to a
// platform provider registered with CallbackMux.
type CallbackResult struct {
	Code         string
	State        string
	CodeVerifier string
	RedirectURI  string
	Provider     string
	AccountID    string
	Metadata     map[string]string
	Error        string
	ErrorDesc    string
	Query        url.Values
}

// CallbackHandler processes a validated OAuth callback for a platform provider.
// Returning a non-empty redirectURL sends an HTTP 302 redirect (sanitized to a
// safe local path); returning an empty string renders a confirmation page.
type CallbackHandler func(ctx context.Context, res CallbackResult) (redirectURL string, err error)

// CallbackMux provides Scope-reversible OAuth 2.0 callback routing for platform
// providers (e.g. /oauth/callback/x.api_v2 or /oauth/callback/wechat.oa).
type CallbackMux struct {
	prefix  string
	tracker *StateTracker

	mu       sync.RWMutex
	nextID   uint64
	handlers map[string]callbackRegistration
}

type callbackRegistration struct {
	id      uint64
	handler CallbackHandler
}

// NewCallbackMux creates a CallbackMux bound to tracker under pathPrefix
// (defaults to DefaultCallbackMuxPrefix "/oauth/callback/").
func NewCallbackMux(tracker *StateTracker, pathPrefix string) *CallbackMux {
	if tracker == nil {
		tracker = NewStateTracker(DefaultStateTTL, DefaultMaxPendingStates, nil)
	}
	p := strings.TrimSpace(pathPrefix)
	if p == "" {
		p = DefaultCallbackMuxPrefix
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	if !strings.HasSuffix(p, "/") {
		p += "/"
	}
	return &CallbackMux{
		prefix:   p,
		tracker:  tracker,
		handlers: make(map[string]callbackRegistration),
	}
}

// Prefix returns the normalized URL prefix handled by this CallbackMux.
func (m *CallbackMux) Prefix() string {
	return m.prefix
}

// Tracker returns the underlying CSRF/PKCE StateTracker.
func (m *CallbackMux) Tracker() *StateTracker {
	return m.tracker
}

// Register binds handler to <prefix><key> and ties its removal to sc.
// Closing sc (or invoking the returned DisposeFunc) removes the route so
// subsequent requests receive HTTP 404.
func (m *CallbackMux) Register(sc *scope.Scope, key string, handler CallbackHandler) scope.DisposeFunc {
	cleanKey := strings.Trim(strings.TrimSpace(key), "/")
	if cleanKey == "" || strings.Contains(cleanKey, "/") || handler == nil {
		return func() {}
	}
	m.mu.Lock()
	m.nextID++
	id := m.nextID
	m.handlers[cleanKey] = callbackRegistration{id: id, handler: handler}
	m.mu.Unlock()

	dispose := func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		if cur, ok := m.handlers[cleanKey]; ok && cur.id == id {
			delete(m.handlers, cleanKey)
		}
	}
	if sc != nil {
		return sc.Effect(dispose)
	}
	return dispose
}

// ServeHTTP dispatches GET <prefix><key> callbacks after verifying the single-use
// CSRF state nonce via StateTracker.
func (m *CallbackMux) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !strings.HasPrefix(r.URL.Path, m.prefix) {
		http.NotFound(w, r)
		return
	}
	key := strings.TrimPrefix(r.URL.Path, m.prefix)
	if key == "" || strings.Contains(key, "/") {
		http.NotFound(w, r)
		return
	}

	m.mu.RLock()
	reg, ok := m.handlers[key]
	m.mu.RUnlock()
	if !ok || reg.handler == nil {
		http.NotFound(w, r)
		return
	}

	q := r.URL.Query()
	state := strings.TrimSpace(q.Get("state"))
	entry, valid := m.tracker.Consume(state)
	if !valid {
		w.Header().Set("Cache-Control", "no-store")
		http.Error(w, "invalid or expired oauth state", http.StatusBadRequest)
		return
	}

	res := CallbackResult{
		Code:         strings.TrimSpace(q.Get("code")),
		State:        state,
		CodeVerifier: entry.CodeVerifier,
		RedirectURI:  entry.RedirectURI,
		Provider:     entry.Provider,
		AccountID:    entry.AccountID,
		Metadata:     entry.Metadata,
		Error:        strings.TrimSpace(q.Get("error")),
		ErrorDesc:    strings.TrimSpace(q.Get("error_description")),
		Query:        q,
	}

	redirectURL, err := reg.handler(r.Context(), res)
	w.Header().Set("Cache-Control", "no-store")
	if err != nil {
		http.Error(w, "oauth callback failed", http.StatusBadGateway)
		return
	}
	if redirectURL != "" {
		http.Redirect(w, r, sanitizeNextPath(redirectURL), http.StatusFound)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = io.WriteString(w, "<!doctype html><html><head><meta charset=\"utf-8\"><title>Authorization Complete</title></head><body><p>"+html.EscapeString("Authorization completed. You may close this window.")+"</p></body></html>")
}

func randomBase64URL(n int) (string, error) {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}
