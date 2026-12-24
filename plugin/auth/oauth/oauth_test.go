package oauth

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	argossec "github.com/argos-io/argos/core/security"
	"github.com/eslizn/society/core/i18n"
	"github.com/eslizn/society/core/scope"
	"github.com/eslizn/society/core/seam/ui"
	socsec "github.com/eslizn/society/core/security"
)

type memConfigStore struct {
	mu      sync.Mutex
	configs map[string]string
}

func newMemConfigStore() *memConfigStore {
	return &memConfigStore{configs: make(map[string]string)}
}

func (s *memConfigStore) GetConfig(_ context.Context, key string) (string, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.configs[key]
	return v, ok, nil
}

func (s *memConfigStore) SetConfig(_ context.Context, key, valueJSON string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.configs[key] = valueJSON
	return nil
}

func (s *memConfigStore) rawConfig(key string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.configs[key]
}

type mockHost struct {
	mu          sync.Mutex
	nextID      uint64
	middlewares []mwRec
	routes      []routeRec
	reg         *ui.Registry
	cat         *i18n.Catalog
	trustProxy  bool
}

type mwRec struct {
	id uint64
	mw func(http.Handler) http.Handler
}

type routeRec struct {
	id     uint64
	prefix string
	h      http.Handler
}

func newMockHost() *mockHost {
	return &mockHost{
		reg: ui.NewRegistry(),
		cat: i18n.NewCatalog("en-US"),
	}
}

func (h *mockHost) RegisterMiddleware(_ *scope.Scope, mw func(http.Handler) http.Handler) scope.DisposeFunc {
	h.mu.Lock()
	h.nextID++
	id := h.nextID
	h.middlewares = append(h.middlewares, mwRec{id: id, mw: mw})
	h.mu.Unlock()
	return func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		for i, rec := range h.middlewares {
			if rec.id == id {
				h.middlewares = append(h.middlewares[:i], h.middlewares[i+1:]...)
				return
			}
		}
	}
}

func (h *mockHost) RegisterHTTPRoute(_ *scope.Scope, prefix string, handler http.Handler) scope.DisposeFunc {
	h.mu.Lock()
	h.nextID++
	id := h.nextID
	h.routes = append(h.routes, routeRec{id: id, prefix: prefix, h: handler})
	h.mu.Unlock()
	return func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		for i, rec := range h.routes {
			if rec.id == id {
				h.routes = append(h.routes[:i], h.routes[i+1:]...)
				return
			}
		}
	}
}

func (h *mockHost) Registry() *ui.Registry               { return h.reg }
func (h *mockHost) Catalog() *i18n.Catalog               { return h.cat }
func (h *mockHost) NegotiateLocale(*http.Request) string { return "en-US" }
func (h *mockHost) TrustProxy() bool                     { return h.trustProxy }
func (h *mockHost) RenderStandalonePage(_, title string, node ui.Node) string {
	return "<!doctype html><html><title>" + title + "</title><body>" + node.HTML + "</body></html>"
}

func (h *mockHost) counts() (mws, routes, slots int) {
	h.mu.Lock()
	mws = len(h.middlewares)
	routes = len(h.routes)
	h.mu.Unlock()
	slots = len(h.reg.SlotEntries(slotHeaderUser))
	return mws, routes, slots
}

func (h *mockHost) handler(base http.Handler) http.Handler {
	h.mu.Lock()
	mws := append([]mwRec(nil), h.middlewares...)
	routes := append([]routeRec(nil), h.routes...)
	h.mu.Unlock()

	mux := http.NewServeMux()
	for _, rt := range routes {
		mux.Handle(rt.prefix, rt.h)
	}
	mux.Handle("/", base)

	var handler http.Handler = mux
	for i := len(mws) - 1; i >= 0; i-- {
		handler = mws[i].mw(handler)
	}
	return handler
}

type fakeIdP struct {
	mu                sync.Mutex
	server            *httptest.Server
	expectedChallenge string
	userInfo          map[string]any
	emails            []map[string]any
	formToken         bool
	lastVerifier      string
	lastRedirectURI   string
	lastAuthHeader    string
	lastGrantType     string
}

func newFakeIdP(userInfo map[string]any) *fakeIdP {
	idp := &fakeIdP{userInfo: userInfo}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{
			"authorization_endpoint": idp.server.URL + "/authorize",
			"token_endpoint":         idp.server.URL + "/token",
			"userinfo_endpoint":      idp.server.URL + "/user",
		})
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		verifier := r.FormValue("code_verifier")
		sum := sha256.Sum256([]byte(verifier))
		gotChallenge := base64.RawURLEncoding.EncodeToString(sum[:])

		idp.mu.Lock()
		idp.lastVerifier = verifier
		idp.lastRedirectURI = r.FormValue("redirect_uri")
		idp.lastAuthHeader = r.Header.Get("Authorization")
		idp.lastGrantType = r.FormValue("grant_type")
		wantChallenge := idp.expectedChallenge
		formToken := idp.formToken
		idp.mu.Unlock()

		if r.FormValue("grant_type") == "refresh_token" {
			if r.FormValue("refresh_token") != "rt-valid" {
				http.Error(w, "bad refresh_token", http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token":  "tok-refreshed-456",
				"token_type":    "Bearer",
				"refresh_token": "rt-next-789",
				"expires_in":    7200,
			})
			return
		}

		if wantChallenge != "" && gotChallenge != wantChallenge {
			http.Error(w, "pkce mismatch", http.StatusBadRequest)
			return
		}
		if r.FormValue("code") != "good-code" {
			http.Error(w, "bad code", http.StatusBadRequest)
			return
		}
		if formToken {
			w.Header().Set("Content-Type", "application/x-www-form-urlencoded")
			_, _ = w.Write([]byte("access_token=tok-form-123&token_type=bearer&expires_in=3600"))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token":  "tok-123",
			"token_type":    "Bearer",
			"refresh_token": "rt-valid",
			"expires_in":    3600,
			"scope":         "tweet.read users.read",
			"openid":        "wx-openid-999",
		})
	})
	mux.HandleFunc("/user", func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		if auth != "Bearer tok-123" && auth != "Bearer tok-form-123" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		idp.mu.Lock()
		info := idp.userInfo
		idp.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(info)
	})
	mux.HandleFunc("/user/emails", func(w http.ResponseWriter, _ *http.Request) {
		idp.mu.Lock()
		emails := idp.emails
		idp.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(emails)
	})
	idp.server = httptest.NewServer(mux)
	return idp
}

func (idp *fakeIdP) Close() { idp.server.Close() }

func findCookie(cookies []*http.Cookie, name string) *http.Cookie {
	for _, c := range cookies {
		if c.Name == name {
			return c
		}
	}
	return nil
}

// --- Reusable PKCE, AuthorizeURL, ExchangeCode, StateTracker, CallbackMux Tests ---

func TestPKCEHelpersAndGenerateState(t *testing.T) {
	p1, err := GeneratePKCE()
	if err != nil {
		t.Fatalf("GeneratePKCE: %v", err)
	}
	if len(p1.Verifier) != 43 {
		t.Fatalf("expected 43-char RFC 7636 verifier, got %d (%q)", len(p1.Verifier), p1.Verifier)
	}
	if p1.ChallengeMethod != PKCEChallengeMethodS256 {
		t.Fatalf("expected S256, got %q", p1.ChallengeMethod)
	}
	if !VerifyPKCE(p1.Verifier, p1.Challenge, PKCEChallengeMethodS256) {
		t.Fatal("VerifyPKCE failed for valid pair")
	}
	if VerifyPKCE(p1.Verifier+"x", p1.Challenge, PKCEChallengeMethodS256) {
		t.Fatal("VerifyPKCE accepted wrong verifier")
	}
	if VerifyPKCE(p1.Verifier, p1.Challenge, "plain") {
		t.Fatal("VerifyPKCE must reject non-S256 method")
	}

	p2, err := GeneratePKCE()
	if err != nil {
		t.Fatalf("GeneratePKCE(2): %v", err)
	}
	if p1.Verifier == p2.Verifier {
		t.Fatal("expected distinct PKCE verifiers")
	}

	s1, err := GenerateState()
	if err != nil {
		t.Fatalf("GenerateState(1): %v", err)
	}
	s2, err := GenerateState()
	if err != nil {
		t.Fatalf("GenerateState(2): %v", err)
	}
	if len(s1) < 32 || s1 == s2 {
		t.Fatalf("expected unique random states, got %q and %q", s1, s2)
	}
}

func TestAuthorizeURL(t *testing.T) {
	pkce, err := GeneratePKCE()
	if err != nil {
		t.Fatalf("GeneratePKCE: %v", err)
	}

	raw, err := AuthorizeURL(AuthorizeParams{
		AuthURL:       "https://x.com/i/oauth2/authorize?existing=1",
		ClientID:      "x-client-id",
		RedirectURI:   "https://app.example/oauth/callback/x.api_v2",
		Scopes:        []string{"tweet.read", "users.read", "tweet.read"},
		State:         "state-abc",
		CodeChallenge: pkce.Challenge,
		ExtraParams:   map[string]string{"prompt": "consent"},
	})
	if err != nil {
		t.Fatalf("AuthorizeURL: %v", err)
	}
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("url.Parse: %v", err)
	}
	q := u.Query()
	if q.Get("existing") != "1" ||
		q.Get("response_type") != "code" ||
		q.Get("client_id") != "x-client-id" ||
		q.Get("redirect_uri") != "https://app.example/oauth/callback/x.api_v2" ||
		q.Get("scope") != "tweet.read users.read" ||
		q.Get("state") != "state-abc" ||
		q.Get("code_challenge") != pkce.Challenge ||
		q.Get("code_challenge_method") != "S256" ||
		q.Get("prompt") != "consent" {
		t.Fatalf("unexpected query params: %v", q)
	}

	// Custom separator (e.g. comma-separated scopes)
	rawComma, err := AuthorizeURL(AuthorizeParams{
		AuthURL:        "https://open.weixin.qq.com/connect/oauth2/authorize",
		ClientID:       "wx-app",
		Scopes:         []string{"snsapi_base", "snsapi_userinfo"},
		ScopeSeparator: ",",
	})
	if err != nil {
		t.Fatalf("AuthorizeURL comma: %v", err)
	}
	u2, _ := url.Parse(rawComma)
	if u2.Query().Get("scope") != "snsapi_base,snsapi_userinfo" {
		t.Fatalf("expected comma-separated scopes, got %q", u2.Query().Get("scope"))
	}

	// Validation errors
	if _, err := AuthorizeURL(AuthorizeParams{AuthURL: "ftp://bad.example", ClientID: "c"}); err == nil {
		t.Fatal("expected error for invalid auth_url scheme")
	}
	if _, err := AuthorizeURL(AuthorizeParams{AuthURL: "https://ok.example/auth", ClientID: ""}); err == nil {
		t.Fatal("expected error for missing client_id")
	}
}

func TestExchangeCodeBasicAuthFormAndRefresh(t *testing.T) {
	idp := newFakeIdP(map[string]any{"sub": "u1"})
	defer idp.Close()

	pkce, err := GeneratePKCE()
	if err != nil {
		t.Fatalf("GeneratePKCE: %v", err)
	}
	idp.mu.Lock()
	idp.expectedChallenge = pkce.Challenge
	idp.mu.Unlock()

	// 1. JSON response + HTTP Basic Auth (as used by X API v2 confidential clients)
	tok, err := ExchangeCode(context.Background(), idp.server.Client(), ExchangeParams{
		TokenURL:     idp.server.URL + "/token",
		ClientID:     "x-cid",
		ClientSecret: "x-secret",
		Code:         "good-code",
		RedirectURI:  "https://app.example/oauth/callback/x.api_v2",
		CodeVerifier: pkce.Verifier,
		UseBasicAuth: true,
		ExtraParams:  map[string]string{"appid": "wx-extra"},
	})
	if err != nil {
		t.Fatalf("ExchangeCode JSON: %v", err)
	}
	if tok.AccessToken != "tok-123" || tok.RefreshToken != "rt-valid" || tok.ExpiresIn != 3600 || tok.Scope != "tweet.read users.read" {
		t.Fatalf("unexpected token response: %+v", tok)
	}
	if tok.Raw["openid"] != "wx-openid-999" {
		t.Fatalf("expected provider-specific raw field openid, got %+v", tok.Raw)
	}
	idp.mu.Lock()
	wantBasic := "Basic " + base64.StdEncoding.EncodeToString([]byte("x-cid:x-secret"))
	if idp.lastAuthHeader != wantBasic {
		idp.mu.Unlock()
		t.Fatalf("expected Basic auth %q, got %q", wantBasic, idp.lastAuthHeader)
	}
	idp.mu.Unlock()

	// 2. RefreshToken grant
	refreshed, err := RefreshToken(context.Background(), idp.server.Client(), ExchangeParams{
		TokenURL:     idp.server.URL + "/token",
		ClientID:     "x-cid",
		ClientSecret: "x-secret",
		RefreshToken: "rt-valid",
		UseBasicAuth: true,
	})
	if err != nil {
		t.Fatalf("RefreshToken: %v", err)
	}
	if refreshed.AccessToken != "tok-refreshed-456" || refreshed.RefreshToken != "rt-next-789" || refreshed.ExpiresIn != 7200 {
		t.Fatalf("unexpected refreshed token: %+v", refreshed)
	}

	// 3. Form-encoded token response (GitHub-style)
	idp.mu.Lock()
	idp.formToken = true
	idp.mu.Unlock()
	formTok, err := ExchangeCode(context.Background(), idp.server.Client(), ExchangeParams{
		TokenURL:     idp.server.URL + "/token",
		ClientID:     "gh-cid",
		ClientSecret: "gh-secret",
		Code:         "good-code",
		CodeVerifier: pkce.Verifier,
	})
	if err != nil {
		t.Fatalf("ExchangeCode form: %v", err)
	}
	if formTok.AccessToken != "tok-form-123" || formTok.ExpiresIn != 3600 {
		t.Fatalf("unexpected form token: %+v", formTok)
	}

	// 4. OAuth error payload returned on HTTP 200
	errSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"error":"bad_verification_code","error_description":"code expired"}`))
	}))
	defer errSrv.Close()
	if _, err := ExchangeCode(context.Background(), errSrv.Client(), ExchangeParams{
		TokenURL: errSrv.URL,
		Code:     "expired-code",
	}); err == nil || !strings.Contains(err.Error(), "bad_verification_code") {
		t.Fatalf("expected oauth token error, got %v", err)
	}
}

func TestStateTrackerTTLReplayAndCapacity(t *testing.T) {
	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	tracker := NewStateTracker(5*time.Minute, 2, func() time.Time { return now })

	tracker.Save(StateEntry{State: "s1", CodeVerifier: "v1", Metadata: map[string]string{"k": "1"}})
	now = now.Add(time.Minute)
	tracker.Save(StateEntry{State: "s2", CodeVerifier: "v2"})
	now = now.Add(time.Minute)
	// Capacity=2 -> saving s3 evicts oldest (s1).
	tracker.Save(StateEntry{State: "s3", CodeVerifier: "v3"})

	if _, ok := tracker.Consume("s1"); ok {
		t.Fatal("expected s1 evicted by capacity cap")
	}

	// Consume s2 succeeds once, replay fails.
	got, ok := tracker.Consume("s2")
	if !ok || got.CodeVerifier != "v2" {
		t.Fatalf("expected s2 consumed, got %+v ok=%v", got, ok)
	}
	if _, ok := tracker.Consume("s2"); ok {
		t.Fatal("expected s2 replay rejected")
	}

	// Advance past s3 TTL -> expired.
	now = now.Add(6 * time.Minute)
	if _, ok := tracker.Consume("s3"); ok {
		t.Fatal("expected expired s3 rejected")
	}
}

func TestCallbackMuxScopeReversible(t *testing.T) {
	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	tracker := NewStateTracker(5*time.Minute, 16, func() time.Time { return now })
	mux := NewCallbackMux(tracker, "/oauth/callback/")

	root := scope.NewRoot("providers")
	xScope := root.Child("provider:x")

	var gotRes CallbackResult
	mux.Register(xScope, "x.api_v2", func(_ context.Context, res CallbackResult) (string, error) {
		gotRes = res
		if res.Error != "" {
			return "", errors.New("denied")
		}
		return "/accounts?connected=x", nil
	})

	// Missing/invalid state -> 400
	badRec := httptest.NewRecorder()
	mux.ServeHTTP(badRec, httptest.NewRequest(http.MethodGet, "http://society.local/oauth/callback/x.api_v2?code=abc&state=unknown", nil))
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid state, got %d", badRec.Code)
	}

	// Valid state -> handler invoked with PKCE verifier and redirected
	tracker.Save(StateEntry{
		State:        "st-x-1",
		CodeVerifier: "verifier-x-1",
		RedirectURI:  "http://society.local/oauth/callback/x.api_v2",
		Provider:     "x.api_v2",
		AccountID:    "acc-1",
	})
	okRec := httptest.NewRecorder()
	mux.ServeHTTP(okRec, httptest.NewRequest(http.MethodGet, "http://society.local/oauth/callback/x.api_v2?code=code-x&state=st-x-1", nil))
	if okRec.Code != http.StatusFound || okRec.Header().Get("Location") != "/accounts?connected=x" {
		t.Fatalf("unexpected callback result: code=%d loc=%q", okRec.Code, okRec.Header().Get("Location"))
	}
	if gotRes.Code != "code-x" || gotRes.CodeVerifier != "verifier-x-1" || gotRes.AccountID != "acc-1" {
		t.Fatalf("unexpected CallbackResult: %+v", gotRes)
	}

	// Replay fails with 400
	replayRec := httptest.NewRecorder()
	mux.ServeHTTP(replayRec, httptest.NewRequest(http.MethodGet, "http://society.local/oauth/callback/x.api_v2?code=code-x&state=st-x-1", nil))
	if replayRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on state replay, got %d", replayRec.Code)
	}

	// Close Scope -> route cleanly unmounted (404)
	xScope.Close()
	afterRec := httptest.NewRecorder()
	mux.ServeHTTP(afterRec, httptest.NewRequest(http.MethodGet, "http://society.local/oauth/callback/x.api_v2?code=code-x&state=st-x-1", nil))
	if afterRec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 after Scope close, got %d", afterRec.Code)
	}
}

// --- Web UI OAuth Middleware & Manager Tests ---

func TestDefaultDisabledUnmountedAndOpenMode(t *testing.T) {
	store := newMemConfigStore()
	host := newMockHost()
	mgr := NewManager(Options{RootScope: nil, Store: store, Host: host})
	defer mgr.Close()

	if err := mgr.SyncFromStore(context.Background()); err != nil {
		t.Fatalf("SyncFromStore: %v", err)
	}
	mws, routes, slots := host.counts()
	if mws != 0 || routes != 0 || slots != 0 {
		t.Fatalf("expected unmounted (0,0,0), got (%d,%d,%d)", mws, routes, slots)
	}
	st := mgr.Status()
	if st.Enabled || st.Mounted || st.CallbackPath != "/auth/callback" {
		t.Fatalf("unexpected status: %+v", st)
	}

	// Even when wrapped directly with Middleware(), disabled mode passes through (open mode).
	wrapped := mgr.Middleware()(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	rec := httptest.NewRecorder()
	wrapped.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://society.local/dashboard", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected open-mode passthrough 200, got %d", rec.Code)
	}
}

func TestFullPKCEFlowAndHeaderSlotAndLogout(t *testing.T) {
	idp := newFakeIdP(map[string]any{
		"sub":    "42",
		"login":  "alice",
		"name":   "Alice Dev",
		"email":  "alice@acme.io",
		"avatar": "https://example.com/a.png",
	})
	defer idp.Close()

	store := newMemConfigStore()
	host := newMockHost()
	root := scope.NewRoot("test")
	defer root.Close()

	mgr := NewManager(Options{
		RootScope:  root,
		Store:      store,
		Host:       host,
		HTTPClient: idp.server.Client(),
	})
	defer mgr.Close()

	_, err := mgr.SaveConfig(context.Background(), Config{
		Enabled:      true,
		Provider:     "oidc",
		DisplayName:  "Acme SSO",
		AuthURL:      idp.server.URL + "/authorize",
		TokenURL:     idp.server.URL + "/token",
		UserInfoURL:  idp.server.URL + "/user",
		ClientID:     "client-1",
		AllowedUsers: []string{"Alice"},
	})
	if err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}

	var seenID *argossec.Identity
	protected := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, ok := argossec.IdentityFromContext(r.Context())
		if ok {
			seenID = id
		}
		entries := host.reg.SlotEntries(slotHeaderUser)
		if len(entries) != 1 {
			t.Errorf("expected 1 header slot entry, got %d", len(entries))
		}
		node, err := entries[0].Render(&ui.Request{Ctx: r.Context(), Locale: "en-US"})
		if err != nil {
			t.Errorf("slot render error: %v", err)
		}
		_, _ = w.Write([]byte(node.HTML))
	})
	srvHandler := host.handler(protected)

	// 1. Unauthenticated GET redirects to /auth/login?next=...
	unauthReq := httptest.NewRequest(http.MethodGet, "http://society.local/dashboard?tab=1", nil)
	unauthRec := httptest.NewRecorder()
	srvHandler.ServeHTTP(unauthRec, unauthReq)
	if unauthRec.Code != http.StatusFound {
		t.Fatalf("expected 302, got %d", unauthRec.Code)
	}
	loginLoc := unauthRec.Header().Get("Location")
	if !strings.HasPrefix(loginLoc, "/auth/login?next=") {
		t.Fatalf("unexpected redirect location: %q", loginLoc)
	}

	// Unauthenticated HTMX gets HX-Redirect + 401.
	htmxReq := httptest.NewRequest(http.MethodGet, "http://society.local/dashboard", nil)
	htmxReq.Header.Set("HX-Request", "true")
	htmxRec := httptest.NewRecorder()
	srvHandler.ServeHTTP(htmxRec, htmxReq)
	if htmxRec.Code != http.StatusUnauthorized || !strings.HasPrefix(htmxRec.Header().Get("HX-Redirect"), "/auth/login?next=") {
		t.Fatalf("unexpected HTMX unauth response: code=%d hx=%q", htmxRec.Code, htmxRec.Header().Get("HX-Redirect"))
	}

	// Unauthenticated SSE gets 401 (no redirect).
	sseReq := httptest.NewRequest(http.MethodGet, "http://society.local/ui/stream/events", nil)
	sseReq.Header.Set("Accept", "text/event-stream")
	sseRec := httptest.NewRecorder()
	srvHandler.ServeHTTP(sseRec, sseReq)
	if sseRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for SSE, got %d", sseRec.Code)
	}

	// Exempt /healthz passes through.
	hzReq := httptest.NewRequest(http.MethodGet, "http://society.local/healthz", nil)
	hzRec := httptest.NewRecorder()
	srvHandler.ServeHTTP(hzRec, hzReq)
	if hzRec.Code != http.StatusOK {
		t.Fatalf("expected /healthz 200, got %d", hzRec.Code)
	}

	// 2. /auth/login renders standalone card.
	loginReq := httptest.NewRequest(http.MethodGet, "http://society.local"+loginLoc, nil)
	loginRec := httptest.NewRecorder()
	srvHandler.ServeHTTP(loginRec, loginReq)
	if loginRec.Code != http.StatusOK || !strings.Contains(loginRec.Body.String(), "/auth/start?next=") {
		t.Fatalf("unexpected login page: code=%d body=%s", loginRec.Code, loginRec.Body.String())
	}

	// 3. /auth/start generates PKCE S256 challenge and state cookie.
	startReq := httptest.NewRequest(http.MethodGet, "http://society.local/auth/start?next=%2Fdashboard%3Ftab%3D1", nil)
	startRec := httptest.NewRecorder()
	srvHandler.ServeHTTP(startRec, startReq)
	if startRec.Code != http.StatusFound {
		t.Fatalf("expected 302 from /auth/start, got %d", startRec.Code)
	}
	authLoc, err := url.Parse(startRec.Header().Get("Location"))
	if err != nil {
		t.Fatalf("parse authorize URL: %v", err)
	}
	q := authLoc.Query()
	if q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" || q.Get("state") == "" {
		t.Fatalf("missing PKCE/state params: %v", q)
	}
	stateCookie := findCookie(startRec.Result().Cookies(), StateCookieName)
	if stateCookie == nil || !stateCookie.HttpOnly || stateCookie.SameSite != http.SameSiteLaxMode {
		t.Fatalf("invalid state cookie: %+v", stateCookie)
	}
	idp.mu.Lock()
	idp.expectedChallenge = q.Get("code_challenge")
	idp.mu.Unlock()

	// 4. /auth/callback validates state + PKCE, issues society_session, redirects to next.
	cbReq := httptest.NewRequest(http.MethodGet, "http://society.local/auth/callback?code=good-code&state="+url.QueryEscape(q.Get("state")), nil)
	cbReq.AddCookie(stateCookie)
	cbRec := httptest.NewRecorder()
	srvHandler.ServeHTTP(cbRec, cbReq)
	if cbRec.Code != http.StatusFound || cbRec.Header().Get("Location") != "/dashboard?tab=1" {
		t.Fatalf("unexpected callback redirect: code=%d loc=%q", cbRec.Code, cbRec.Header().Get("Location"))
	}
	sessCookie := findCookie(cbRec.Result().Cookies(), SessionCookieName)
	if sessCookie == nil || sessCookie.Value == "" || !sessCookie.HttpOnly || sessCookie.SameSite != http.SameSiteLaxMode {
		t.Fatalf("invalid session cookie: %+v", sessCookie)
	}

	// 5. Authenticated request injects argos security.Identity with PrincipalHuman and renders header.user slot.
	authReq := httptest.NewRequest(http.MethodGet, "http://society.local/dashboard", nil)
	authReq.AddCookie(sessCookie)
	authRec := httptest.NewRecorder()
	srvHandler.ServeHTTP(authRec, authReq)
	if authRec.Code != http.StatusOK {
		t.Fatalf("expected 200 authenticated, got %d", authRec.Code)
	}
	if seenID == nil || seenID.Type != argossec.PrincipalHuman || seenID.Subject != "42" {
		t.Fatalf("unexpected identity: %+v", seenID)
	}
	if !strings.Contains(authRec.Body.String(), "Alice Dev") || !strings.Contains(authRec.Body.String(), `action="/auth/logout"`) {
		t.Fatalf("unexpected header.user slot HTML: %s", authRec.Body.String())
	}

	// 6. Cross-origin logout rejected.
	badLogout := httptest.NewRequest(http.MethodPost, "http://society.local/auth/logout", nil)
	badLogout.Header.Set("Origin", "https://evil.example")
	badLogoutRec := httptest.NewRecorder()
	srvHandler.ServeHTTP(badLogoutRec, badLogout)
	if badLogoutRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 cross-origin logout, got %d", badLogoutRec.Code)
	}

	// 7. Same-origin POST /auth/logout clears session cookie.
	logoutReq := httptest.NewRequest(http.MethodPost, "http://society.local/auth/logout", nil)
	logoutReq.Header.Set("Origin", "http://society.local")
	logoutReq.AddCookie(sessCookie)
	logoutRec := httptest.NewRecorder()
	srvHandler.ServeHTTP(logoutRec, logoutReq)
	if logoutRec.Code != http.StatusSeeOther || logoutRec.Header().Get("Location") != "/auth/login" {
		t.Fatalf("unexpected logout response: code=%d loc=%q", logoutRec.Code, logoutRec.Header().Get("Location"))
	}
	cleared := findCookie(logoutRec.Result().Cookies(), SessionCookieName)
	if cleared == nil || cleared.MaxAge != -1 {
		t.Fatalf("expected cleared session cookie, got %+v", cleared)
	}
}

func TestSecureCookieViaConfigTLSAndTrustProxy(t *testing.T) {
	idp := newFakeIdP(map[string]any{"sub": "u1"})
	defer idp.Close()

	host := newMockHost()
	mgr := NewManager(Options{RootScope: scope.NewRoot("sec-cookie"), Host: host, HTTPClient: idp.server.Client()})
	defer mgr.Close()

	if _, err := mgr.SaveConfig(context.Background(), Config{
		Enabled:      true,
		Provider:     "oidc",
		AuthURL:      idp.server.URL + "/authorize",
		TokenURL:     idp.server.URL + "/token",
		UserInfoURL:  idp.server.URL + "/user",
		ClientID:     "cid",
		CookieSecure: false,
	}); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	h := host.handler(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }))

	// Plain HTTP without TrustProxy: X-Forwarded-Proto spoof must NOT flip Secure.
	reqHTTP := httptest.NewRequest(http.MethodGet, "http://society.local/auth/start", nil)
	reqHTTP.Header.Set("X-Forwarded-Proto", "https")
	recHTTP := httptest.NewRecorder()
	h.ServeHTTP(recHTTP, reqHTTP)
	if c := findCookie(recHTTP.Result().Cookies(), StateCookieName); c == nil || c.Secure {
		t.Fatalf("expected non-Secure cookie on untrusted HTTP, got %+v", c)
	}

	// With TLS -> Secure=true.
	reqTLS := httptest.NewRequest(http.MethodGet, "https://society.local/auth/start", nil)
	reqTLS.TLS = &tls.ConnectionState{}
	recTLS := httptest.NewRecorder()
	h.ServeHTTP(recTLS, reqTLS)
	if c := findCookie(recTLS.Result().Cookies(), StateCookieName); c == nil || !c.Secure {
		t.Fatalf("expected Secure cookie on TLS, got %+v", c)
	}

	// With TrustProxy=true and X-Forwarded-Proto: https -> Secure=true.
	host.trustProxy = true
	recProxy := httptest.NewRecorder()
	h.ServeHTTP(recProxy, reqHTTP)
	if c := findCookie(recProxy.Result().Cookies(), StateCookieName); c == nil || !c.Secure {
		t.Fatalf("expected Secure cookie with trusted proxy HTTPS header, got %+v", c)
	}
	host.trustProxy = false

	// With CookieSecure=true in config -> Secure=true even over plain HTTP.
	if _, err := mgr.SaveConfig(context.Background(), Config{
		Enabled:      true,
		Provider:     "oidc",
		AuthURL:      idp.server.URL + "/authorize",
		TokenURL:     idp.server.URL + "/token",
		UserInfoURL:  idp.server.URL + "/user",
		ClientID:     "cid",
		CookieSecure: true,
	}); err != nil {
		t.Fatalf("SaveConfig CookieSecure: %v", err)
	}
	recCfg := httptest.NewRecorder()
	h.ServeHTTP(recCfg, httptest.NewRequest(http.MethodGet, "http://society.local/auth/start", nil))
	if c := findCookie(recCfg.Result().Cookies(), StateCookieName); c == nil || !c.Secure {
		t.Fatalf("expected Secure cookie when CookieSecure=true, got %+v", c)
	}
}

func TestStateCSRFExpiryAndReplayRejection(t *testing.T) {
	idp := newFakeIdP(map[string]any{"sub": "1", "email": "u@acme.io"})
	defer idp.Close()

	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	host := newMockHost()
	mgr := NewManager(Options{
		RootScope:  scope.NewRoot("csrf"),
		Host:       host,
		HTTPClient: idp.server.Client(),
		StateTTL:   5 * time.Minute,
		Now:        func() time.Time { return now },
	})
	defer mgr.Close()

	if _, err := mgr.SaveConfig(context.Background(), Config{
		Enabled:     true,
		Provider:    "oidc",
		AuthURL:     idp.server.URL + "/authorize",
		TokenURL:    idp.server.URL + "/token",
		UserInfoURL: idp.server.URL + "/user",
		ClientID:    "cid",
	}); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	h := host.handler(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }))

	startRec := httptest.NewRecorder()
	h.ServeHTTP(startRec, httptest.NewRequest(http.MethodGet, "http://society.local/auth/start", nil))
	loc, _ := url.Parse(startRec.Header().Get("Location"))
	state := loc.Query().Get("state")
	cookie := findCookie(startRec.Result().Cookies(), StateCookieName)

	// Missing cookie -> state_invalid.
	noCookieRec := httptest.NewRecorder()
	h.ServeHTTP(noCookieRec, httptest.NewRequest(http.MethodGet, "http://society.local/auth/callback?code=good-code&state="+state, nil))
	if noCookieRec.Header().Get("Location") != "/auth/login?error=state_invalid" {
		t.Fatalf("expected state_invalid for missing cookie, got %q", noCookieRec.Header().Get("Location"))
	}

	// Wrong cookie -> state_invalid.
	wrongReq := httptest.NewRequest(http.MethodGet, "http://society.local/auth/callback?code=good-code&state="+state, nil)
	wrongReq.AddCookie(&http.Cookie{Name: StateCookieName, Value: "deadbeef"})
	wrongRec := httptest.NewRecorder()
	h.ServeHTTP(wrongRec, wrongReq)
	if wrongRec.Header().Get("Location") != "/auth/login?error=state_invalid" {
		t.Fatalf("expected state_invalid for wrong cookie, got %q", wrongRec.Header().Get("Location"))
	}

	// First valid callback succeeds.
	okReq := httptest.NewRequest(http.MethodGet, "http://society.local/auth/callback?code=good-code&state="+state, nil)
	okReq.AddCookie(cookie)
	okRec := httptest.NewRecorder()
	h.ServeHTTP(okRec, okReq)
	if okRec.Code != http.StatusFound || okRec.Header().Get("Location") != "/" {
		t.Fatalf("expected first callback success, got %d %q", okRec.Code, okRec.Header().Get("Location"))
	}

	// Replay with same state + cookie fails -> state_invalid.
	replayReq := httptest.NewRequest(http.MethodGet, "http://society.local/auth/callback?code=good-code&state="+state, nil)
	replayReq.AddCookie(cookie)
	replayRec := httptest.NewRecorder()
	h.ServeHTTP(replayRec, replayReq)
	if replayRec.Header().Get("Location") != "/auth/login?error=state_invalid" {
		t.Fatalf("expected state_invalid on replay, got %q", replayRec.Header().Get("Location"))
	}

	// Expired state via deterministic clock fails -> state_invalid.
	expStart := httptest.NewRecorder()
	h.ServeHTTP(expStart, httptest.NewRequest(http.MethodGet, "http://society.local/auth/start", nil))
	expLoc, _ := url.Parse(expStart.Header().Get("Location"))
	expState := expLoc.Query().Get("state")
	expCookie := findCookie(expStart.Result().Cookies(), StateCookieName)

	now = now.Add(6 * time.Minute)
	expReq := httptest.NewRequest(http.MethodGet, "http://society.local/auth/callback?code=good-code&state="+expState, nil)
	expReq.AddCookie(expCookie)
	expRec := httptest.NewRecorder()
	h.ServeHTTP(expRec, expReq)
	if expRec.Header().Get("Location") != "/auth/login?error=state_invalid" {
		t.Fatalf("expected state_invalid for expired state, got %q", expRec.Header().Get("Location"))
	}
}

func TestAllowlistAndGitHubEmailsFallback(t *testing.T) {
	idp := newFakeIdP(map[string]any{
		"id":    json.Number("99"),
		"login": "octocat",
		"name":  "Octo Cat",
	})
	idp.formToken = true
	idp.emails = []map[string]any{
		{"email": "other@example.org", "primary": false, "verified": true},
		{"email": "octo@corp.example", "primary": true, "verified": true},
	}
	defer idp.Close()

	host := newMockHost()
	mgr := NewManager(Options{RootScope: scope.NewRoot("allow"), Host: host, HTTPClient: idp.server.Client()})
	defer mgr.Close()

	if _, err := mgr.SaveConfig(context.Background(), Config{
		Enabled:        true,
		Provider:       "github",
		AuthURL:        idp.server.URL + "/authorize",
		TokenURL:       idp.server.URL + "/token",
		UserInfoURL:    idp.server.URL + "/user",
		ClientID:       "gh-id",
		ClientSecret:   "gh-secret",
		AllowedDomains: []string{"@CORP.EXAMPLE"},
	}); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}

	h := host.handler(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }))

	complete := func() *httptest.ResponseRecorder {
		startRec := httptest.NewRecorder()
		h.ServeHTTP(startRec, httptest.NewRequest(http.MethodGet, "http://society.local/auth/start", nil))
		loc, _ := url.Parse(startRec.Header().Get("Location"))
		cbReq := httptest.NewRequest(http.MethodGet, "http://society.local/auth/callback?code=good-code&state="+loc.Query().Get("state"), nil)
		cbReq.AddCookie(findCookie(startRec.Result().Cookies(), StateCookieName))
		cbRec := httptest.NewRecorder()
		h.ServeHTTP(cbRec, cbReq)
		return cbRec
	}

	// Allowed via primary verified email fetched from /user/emails.
	rec := complete()
	if rec.Header().Get("Location") != "/" {
		t.Fatalf("expected allow via GitHub email domain, got %q", rec.Header().Get("Location"))
	}

	// Change allowlist to disallow -> rejected with unauthorized_user.
	if _, err := mgr.SaveConfig(context.Background(), Config{
		Enabled:        true,
		Provider:       "github",
		AuthURL:        idp.server.URL + "/authorize",
		TokenURL:       idp.server.URL + "/token",
		UserInfoURL:    idp.server.URL + "/user",
		ClientID:       "gh-id",
		AllowedDomains: []string{"other.example"},
	}); err != nil {
		t.Fatalf("SaveConfig update: %v", err)
	}
	rec = complete()
	if rec.Header().Get("Location") != "/auth/login?error=unauthorized_user" {
		t.Fatalf("expected unauthorized_user, got %q", rec.Header().Get("Location"))
	}
}

func TestOIDCDiscoveryAutoFill(t *testing.T) {
	idp := newFakeIdP(map[string]any{"sub": "u1"})
	defer idp.Close()

	mgr := NewManager(Options{RootScope: scope.NewRoot("disc"), Store: newMemConfigStore(), Host: newMockHost(), HTTPClient: idp.server.Client()})
	defer mgr.Close()

	cfg, err := mgr.SaveConfig(context.Background(), Config{
		Enabled:   true,
		Provider:  "oidc",
		IssuerURL: idp.server.URL,
		ClientID:  "oidc-client",
	})
	if err != nil {
		t.Fatalf("SaveConfig with discovery: %v", err)
	}
	if cfg.AuthURL != idp.server.URL+"/authorize" || cfg.TokenURL != idp.server.URL+"/token" || cfg.UserInfoURL != idp.server.URL+"/user" {
		t.Fatalf("discovery endpoints not populated: %+v", cfg)
	}
}

func TestSecretsSecretBoxMaskingPreservationAndRevokeAll(t *testing.T) {
	idp := newFakeIdP(map[string]any{"sub": "alice", "email": "alice@acme.io"})
	defer idp.Close()

	box, err := socsec.NewSecretBox([]byte("society-v2-test-master-secret-key"))
	if err != nil {
		t.Fatalf("NewSecretBox: %v", err)
	}

	store := newMemConfigStore()
	host := newMockHost()
	mgr := NewManager(Options{
		RootScope:  scope.NewRoot("sec"),
		Store:      store,
		SecretBox:  box,
		Host:       host,
		HTTPClient: idp.server.Client(),
	})
	defer mgr.Close()

	// GitHub without secret must fail.
	if _, err := mgr.SaveConfig(context.Background(), Config{
		Enabled:     true,
		Provider:    "github",
		AuthURL:     idp.server.URL + "/authorize",
		TokenURL:    idp.server.URL + "/token",
		UserInfoURL: idp.server.URL + "/user",
		ClientID:    "gh-1",
	}); err == nil {
		t.Fatal("expected error when github client_secret is missing")
	}

	// Save literal secret; SecretBox must encrypt it at rest and Redacted() must return "***".
	const rawSecret = "super-secret-value-1234"
	red, err := mgr.SaveConfig(context.Background(), Config{
		Enabled:      true,
		Provider:     "github",
		AuthURL:      idp.server.URL + "/authorize",
		TokenURL:     idp.server.URL + "/token",
		UserInfoURL:  idp.server.URL + "/user",
		ClientID:     "gh-1",
		ClientSecret: rawSecret,
	})
	if err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	if red.ClientSecret != "" || red.SessionSecret != "" || !red.ClientSecretSet || !red.SessionSecretSet {
		t.Fatalf("unexpected redacted config: %+v", red)
	}
	if red.MaskedClientSecret != socsec.MaskSecret {
		t.Fatalf("expected masked secret %q, got %q", socsec.MaskSecret, red.MaskedClientSecret)
	}
	persisted := store.rawConfig(ConfigKey)
	if strings.Contains(persisted, rawSecret) {
		t.Fatal("plaintext client_secret leaked into persisted config store")
	}
	if !strings.Contains(persisted, "enc:v1:") {
		t.Fatalf("expected SecretBox enc:v1 ciphertext in store, got %s", persisted)
	}

	// Blank AND "***" submissions preserve existing secret.
	for _, submitted := range []string{"", socsec.MaskSecret} {
		red2, err := mgr.SaveConfig(context.Background(), Config{
			Enabled:      true,
			Provider:     "github",
			DisplayName:  "Renamed",
			AuthURL:      idp.server.URL + "/authorize",
			TokenURL:     idp.server.URL + "/token",
			UserInfoURL:  idp.server.URL + "/user",
			ClientID:     "gh-1",
			ClientSecret: submitted,
		})
		if err != nil || !red2.ClientSecretSet {
			t.Fatalf("submitted=%q should preserve existing: cfg=%+v err=%v", submitted, red2, err)
		}
	}

	// Reload into a fresh Manager using the same SecretBox -> decrypts and mounts cleanly.
	host2 := newMockHost()
	mgr2 := NewManager(Options{
		RootScope:  scope.NewRoot("sec-reload"),
		Store:      store,
		SecretBox:  box,
		Host:       host2,
		HTTPClient: idp.server.Client(),
	})
	defer mgr2.Close()
	if err := mgr2.SyncFromStore(context.Background()); err != nil {
		t.Fatalf("SyncFromStore reload: %v", err)
	}
	if !mgr2.Status().Mounted || !mgr2.Config().ClientSecretSet {
		t.Fatalf("expected reloaded manager mounted with secret, status=%+v", mgr2.Status())
	}

	// Login to obtain a valid session cookie, then RevokeAllSessions invalidates it immediately.
	h := host.handler(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }))
	startRec := httptest.NewRecorder()
	h.ServeHTTP(startRec, httptest.NewRequest(http.MethodGet, "http://society.local/auth/start", nil))
	loc, _ := url.Parse(startRec.Header().Get("Location"))
	cbReq := httptest.NewRequest(http.MethodGet, "http://society.local/auth/callback?code=good-code&state="+loc.Query().Get("state"), nil)
	cbReq.AddCookie(findCookie(startRec.Result().Cookies(), StateCookieName))
	cbRec := httptest.NewRecorder()
	h.ServeHTTP(cbRec, cbReq)
	sessCookie := findCookie(cbRec.Result().Cookies(), SessionCookieName)

	authReq := httptest.NewRequest(http.MethodGet, "http://society.local/ok", nil)
	authReq.AddCookie(sessCookie)
	authRec := httptest.NewRecorder()
	h.ServeHTTP(authRec, authReq)
	if authRec.Code != http.StatusOK {
		t.Fatalf("expected 200 before revoke, got %d", authRec.Code)
	}

	revoked, err := mgr.RevokeAllSessions(context.Background())
	if err != nil || revoked.SessionVersion != 2 {
		t.Fatalf("RevokeAllSessions: cfg=%+v err=%v", revoked, err)
	}
	afterRec := httptest.NewRecorder()
	h.ServeHTTP(afterRec, authReq)
	if afterRec.Code != http.StatusFound {
		t.Fatalf("expected 302 after revoke, got %d", afterRec.Code)
	}

	// Clear secret with sentinel when disabling.
	cleared, err := mgr.SaveConfig(context.Background(), Config{
		Enabled:      false,
		Provider:     "github",
		ClientSecret: ClearSecretSentinel,
	})
	if err != nil || cleared.ClientSecretSet {
		t.Fatalf("expected cleared secret with sentinel, got cfg=%+v err=%v", cleared, err)
	}
	if strings.Contains(store.rawConfig(ConfigKey), ClearSecretSentinel) {
		t.Fatal("sentinel must not be persisted verbatim")
	}
}

func TestDisableAndRecoveryBypassUnwindScope(t *testing.T) {
	idp := newFakeIdP(map[string]any{"sub": "1"})
	defer idp.Close()

	store := newMemConfigStore()
	host := newMockHost()
	mgr := NewManager(Options{RootScope: scope.NewRoot("unwind"), Store: store, Host: host, HTTPClient: idp.server.Client()})
	defer mgr.Close()

	if _, err := mgr.SaveConfig(context.Background(), Config{
		Enabled:     true,
		Provider:    "oidc",
		AuthURL:     idp.server.URL + "/authorize",
		TokenURL:    idp.server.URL + "/token",
		UserInfoURL: idp.server.URL + "/user",
		ClientID:    "cid",
	}); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	if mws, routes, slots := host.counts(); mws != 1 || routes != 1 || slots != 1 {
		t.Fatalf("expected mounted (1,1,1), got (%d,%d,%d)", mws, routes, slots)
	}

	// Recovery bypass unmounts immediately.
	mgr.SetRecoveryBypass(true)
	if mws, routes, slots := host.counts(); mws != 0 || routes != 0 || slots != 0 {
		t.Fatalf("expected unmounted on bypass (0,0,0), got (%d,%d,%d)", mws, routes, slots)
	}
	if !mgr.Status().RecoveryBypass || mgr.Status().Mounted {
		t.Fatalf("unexpected status on bypass: %+v", mgr.Status())
	}

	// Explicit SetEnabled(true) clears recovery bypass and remounts.
	if _, err := mgr.SetEnabled(context.Background(), true); err != nil {
		t.Fatalf("SetEnabled(true): %v", err)
	}
	if mws, routes, slots := host.counts(); mws != 1 || routes != 1 || slots != 1 {
		t.Fatalf("expected remounted (1,1,1), got (%d,%d,%d)", mws, routes, slots)
	}
	if mgr.Status().RecoveryBypass {
		t.Fatal("expected recovery bypass cleared on explicit enable")
	}

	// SetEnabled(false) cleanly unwinds everything.
	if _, err := mgr.SetEnabled(context.Background(), false); err != nil {
		t.Fatalf("SetEnabled(false): %v", err)
	}
	if mws, routes, slots := host.counts(); mws != 0 || routes != 0 || slots != 0 {
		t.Fatalf("expected unmounted on disable (0,0,0), got (%d,%d,%d)", mws, routes, slots)
	}
}

func TestSanitizeNextAndUnknownLoginErrorNotReflected(t *testing.T) {
	cases := map[string]string{
		"":              "/",
		"//evil.com":    "/",
		"https://evil":  "/",
		"/\\evil.com":   "/",
		"/auth":         "/",
		"/auth/login":   "/",
		"/auth/logout":  "/",
		"/auth?x=1":     "/",
		"/foo\r\nbar":   "/",
		"/accounts?a=1": "/accounts?a=1",
	}
	for in, want := range cases {
		if got := sanitizeNextPath(in); got != want {
			t.Errorf("sanitizeNextPath(%q) = %q, want %q", in, got, want)
		}
	}

	host := newMockHost()
	mgr := NewManager(Options{RootScope: scope.NewRoot("xss"), Host: host})
	defer mgr.Close()

	req := httptest.NewRequest(http.MethodGet, "http://society.local/auth/login?error=%3Cscript%3Ealert(1)%3C%2Fscript%3E", nil)
	rec := httptest.NewRecorder()
	mgr.Handler().ServeHTTP(rec, req)
	body := rec.Body.String()
	if strings.Contains(body, "<script>") || strings.Contains(body, "alert(1)") {
		t.Fatalf("unknown error param must not be reflected: %s", body)
	}
}
