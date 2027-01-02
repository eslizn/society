package providerkit

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/provider"
)

func TestCookieSessionMergeAndExpiry(t *testing.T) {
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	cs := NewCookieSession("a=1; b=2", func() time.Time { return now })
	if got := cs.Get("a"); got != "1" {
		t.Fatalf("Get(a) = %q, want 1", got)
	}
	resp := &http.Response{Header: http.Header{"Set-Cookie": {"b=updated; Max-Age=60", "c=new; Max-Age=-1"}}}
	cs.MergeSetCookies(resp)
	if cs.Get("b") != "updated" || cs.Get("c") != "" {
		t.Fatalf("unexpected header after MergeSetCookies: %q", cs.Header())
	}
	now = now.Add(2 * time.Minute)
	if cs.Get("b") != "" {
		t.Fatalf("expected b to expire, got %q", cs.Get("b"))
	}
}

func TestOAuth2ManagerSingleflightRefresh(t *testing.T) {
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	var calls atomic.Int32
	var persisted atomic.Int32
	mgr := NewOAuth2Manager(
		OAuthTokens{AccessToken: "old", RefreshToken: "rt1", ExpiresAt: now.Add(time.Minute)},
		func() time.Time { return now },
		func(ctx context.Context, rt string) (OAuthTokens, error) {
			calls.Add(1)
			time.Sleep(20 * time.Millisecond)
			return OAuthTokens{AccessToken: "new", RefreshToken: "rt2", ExpiresAt: now.Add(time.Hour)}, nil
		},
		func(ctx context.Context, patch map[string]any, clearKeys []string) error {
			persisted.Add(1)
			return nil
		},
	)
	done := make(chan string, 4)
	for range 4 {
		go func() {
			tok, err := mgr.AccessToken(context.Background())
			if err != nil {
				t.Errorf("AccessToken failed: %v", err)
			}
			done <- tok
		}()
	}
	for range 4 {
		if tok := <-done; tok != "new" {
			t.Fatalf("got token %q, want new", tok)
		}
	}
	if calls.Load() != 1 || persisted.Load() != 1 {
		t.Fatalf("calls=%d persisted=%d, want 1/1", calls.Load(), persisted.Load())
	}
}

func TestHTTPXFetchAndErrorMap(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("hello"))
		case "/429":
			w.Header().Set("Retry-After", "7")
			w.WriteHeader(http.StatusTooManyRequests)
		}
	}))
	defer srv.Close()

	data, meta, err := FetchSafeURL(context.Background(), srv.Client(), srv.URL+"/ok", 1024)
	if err != nil || string(data) != "hello" || !strings.Contains(meta.MimeType, "text/plain") {
		t.Fatalf("FetchSafeURL ok unexpected: data=%q meta=%+v err=%v", data, meta, err)
	}
	_, _, err = FetchSafeURL(context.Background(), srv.Client(), srv.URL+"/429", 1024)
	if err == nil || domain.RetryAfterOf(err) != 7*time.Second {
		t.Fatalf("expected 429 Retry-After 7s, got %v", err)
	}

	// Default NewSafeHTTPClient must block loopback URLs.
	if _, _, err := FetchSafeURL(context.Background(), nil, srv.URL+"/ok", 1024); err == nil {
		t.Fatal("expected NewSafeHTTPClient to block loopback server")
	}
}

func TestAuthSessionManagerFanOutRefreshAndCancel(t *testing.T) {
	mgr := NewAuthSessionManager("acc1", nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Unstarted watch/get must fail with ErrNotFound.
	if _, err := mgr.Watch(ctx, "missing"); err == nil {
		t.Fatal("expected ErrNotFound for Watch before Start")
	}

	var polls atomic.Int32
	initCh := mgr.StartPolled(domain.AuthChallenge{
		SessionID:   "s1",
		Method:      domain.AuthMethodQR,
		Kind:        domain.AuthStepKindQRCode,
		QRCodeURL:   "https://www.xiaohongshu.com/mobile/login?qrId=1&xhs_code=abc",
		ChallengeID: "qr1",
	}, AuthPollConfig{
		Interval:     20 * time.Millisecond,
		MaxRefreshes: 1,
		PollFunc: func(_ context.Context, cur domain.AuthChallenge) (AuthPollOutcome, error) {
			n := polls.Add(1)
			if n == 1 {
				return AuthPollOutcome{Expired: true}, nil
			}
			return AuthPollOutcome{Challenge: domain.AuthChallenge{Kind: domain.AuthStepKindCompleted}}, nil
		},
		RefreshFunc: func(_ context.Context, cur domain.AuthChallenge) (domain.AuthChallenge, error) {
			return domain.AuthChallenge{
				Kind:        domain.AuthStepKindQRCode,
				QRCodeURL:   "https://www.xiaohongshu.com/mobile/login?qrId=2&xhs_code=def",
				ChallengeID: "qr2",
			}, nil
		},
	})
	if len(initCh.QRCodePNG) < 8 || string(initCh.QRCodePNG[:8]) != "\x89PNG\r\n\x1a\n" {
		t.Fatalf("expected auto-hydrated PNG bytes, got len=%d", len(initCh.QRCodePNG))
	}

	ch, err := mgr.Watch(ctx, "s1")
	if err != nil {
		t.Fatalf("Watch(s1): %v", err)
	}
	var gotRefresh, gotDone bool
	for ev := range ch {
		if ev.SessionID != "s1" {
			t.Fatalf("SessionID drifted across refresh: %q", ev.SessionID)
		}
		if ev.RefreshCount == 1 && ev.ChallengeID == "qr2" {
			gotRefresh = true
		}
		if ev.Kind == domain.AuthStepKindCompleted {
			gotDone = true
		}
	}
	if !gotRefresh || !gotDone {
		t.Fatalf("expected refresh and completion events, gotRefresh=%v gotDone=%v", gotRefresh, gotDone)
	}

	// Cancel test.
	mgr.StartPolled(domain.AuthChallenge{
		SessionID: "s2",
		Method:    domain.AuthMethodQR,
		Kind:      domain.AuthStepKindQRCode,
	}, AuthPollConfig{
		Interval: time.Second,
		PollFunc: func(_ context.Context, cur domain.AuthChallenge) (AuthPollOutcome, error) {
			return AuthPollOutcome{Challenge: cur}, nil
		},
	})
	cch, err := mgr.Watch(ctx, "s2")
	if err != nil {
		t.Fatalf("Watch(s2): %v", err)
	}
	<-cch
	if err := mgr.Cancel("s2"); err != nil {
		t.Fatalf("Cancel(s2): %v", err)
	}
	ev, ok := <-cch
	if !ok || ev.Kind != domain.AuthStepKindCanceled {
		t.Fatalf("expected canceled event, got ok=%v ev=%+v", ok, ev)
	}
}

func TestParseOAuthCallbackInput(t *testing.T) {
	code, state, err := ParseOAuthCallbackInput("https://example.com/cb?code=abc123&state=st1", "", "st1")
	if err != nil || code != "abc123" || state != "st1" {
		t.Fatalf("unexpected result: code=%q state=%q err=%v", code, state, err)
	}
	if _, _, err := ParseOAuthCallbackInput("https://example.com/cb?code=abc&state=bad", "", "expected"); err == nil {
		t.Fatal("expected state mismatch error")
	}
	if _, _, err := ParseOAuthCallbackInput("https://example.com/cb?error=access_denied&error_description=nope", "", ""); err == nil {
		t.Fatal("expected error for OAuth error parameter")
	}
}

func TestDriverBaseLifecycleAndUnimplemented(t *testing.T) {
	b := NewDriverBase(provider.AccountConfig{AccountID: "a1"}, provider.HostServices{}, provider.ProviderDescriptor{Type: "test.drv", Platform: "test"}, 4)
	if err := b.RequireStarted(); err == nil {
		t.Fatal("expected error when stopped")
	}
	if _, ok := b.MarkStarted(domain.AccountStatusOnline, domain.SessionTierGuestReadOnly, "guest"); !ok {
		t.Fatal("expected MarkStarted ok")
	}
	if err := b.RequireReadable(); err != nil {
		t.Fatalf("expected readable in guest_readonly: %v", err)
	}
	if err := b.RequireAuthenticated(); err == nil {
		t.Fatal("expected auth error in guest_readonly")
	}
	var stub UnimplementedEntityPort
	if _, err := stub.GetEntity(context.Background(), provider.GetEntityRequest{}); err == nil {
		t.Fatal("expected ErrUnsupportedCapability from unimplemented port")
	}
}

func TestFetchSafeURLWithHeadersAndRedirect(t *testing.T) {
	var gotUA, gotReferer, gotCookie, gotAuth, gotProxyAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/start" {
			http.Redirect(w, r, "/final", http.StatusFound)
			return
		}
		gotUA = r.Header.Get("User-Agent")
		gotReferer = r.Header.Get("Referer")
		gotCookie = r.Header.Get("Cookie")
		gotAuth = r.Header.Get("Authorization")
		gotProxyAuth = r.Header.Get("Proxy-Authorization")
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write([]byte("png"))
	}))
	defer srv.Close()

	hdr := http.Header{
		"User-Agent":          {"society-test-ua"},
		"Referer":             {"https://example.org/"},
		"Cookie":              {"secret=1"},
		"Authorization":       {"Bearer secret"},
		"Proxy-Authorization": {"Basic secret"},
	}
	data, meta, finalURL, err := FetchSafeURLWithHeaders(context.Background(), srv.Client(), srv.URL+"/start", 1024, hdr)
	if err != nil {
		t.Fatalf("FetchSafeURLWithHeaders: %v", err)
	}
	if string(data) != "png" || meta.MimeType != "image/png" || finalURL != srv.URL+"/final" {
		t.Fatalf("unexpected response: data=%q meta=%+v finalURL=%q", data, meta, finalURL)
	}
	if gotUA != "society-test-ua" || gotReferer != "https://example.org/" {
		t.Fatalf("safe headers not forwarded: ua=%q referer=%q", gotUA, gotReferer)
	}
	if gotCookie != "" || gotAuth != "" || gotProxyAuth != "" {
		t.Fatalf("credential headers leaked: cookie=%q auth=%q proxy=%q", gotCookie, gotAuth, gotProxyAuth)
	}
}

func TestOAuth2ManagerPKCEAndClear(t *testing.T) {
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	var gotPatch map[string]any
	var gotClear []string
	mgr := NewOAuth2Manager(OAuthTokens{}, func() time.Time { return now }, nil, func(_ context.Context, patch map[string]any, clearKeys []string) error {
		gotPatch = patch
		gotClear = clearKeys
		return nil
	})
	st1, _, _, err := mgr.BeginPKCE(time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	st2, _, _, err := mgr.BeginPKCE(10 * time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	mgr.CancelPKCE(st2)
	if _, err := mgr.ConsumePKCE(st2); err == nil {
		t.Fatal("expected canceled PKCE state to fail")
	}
	now = now.Add(2 * time.Minute)
	var latest string
	for range maxPendingPKCE + 5 {
		latest, _, _, err = mgr.BeginPKCE(10 * time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		now = now.Add(time.Second)
	}
	mgr.mu.Lock()
	pkceLen := len(mgr.pendingPKCE)
	mgr.mu.Unlock()
	if pkceLen > maxPendingPKCE {
		t.Fatalf("pendingPKCE exceeded cap: %d > %d", pkceLen, maxPendingPKCE)
	}
	if _, err := mgr.ConsumePKCE(st1); err == nil {
		t.Fatal("expected expired PKCE state to be pruned")
	}
	if _, err := mgr.ConsumePKCE(latest); err != nil {
		t.Fatalf("expected latest PKCE state to remain valid: %v", err)
	}
	if err := mgr.SetTokensAndClear(context.Background(), OAuthTokens{AccessToken: "a2"}, map[string]any{"access_token": "a2"}, []string{"refresh_token"}); err != nil {
		t.Fatal(err)
	}
	if gotPatch["access_token"] != "a2" || len(gotClear) != 1 || gotClear[0] != "refresh_token" {
		t.Fatalf("unexpected persist callback: patch=%+v clear=%+v", gotPatch, gotClear)
	}
	mgr.CancelPKCE("")
	if err := mgr.Clear(context.Background(), []string{"access_token"}); err != nil {
		t.Fatal(err)
	}
}
