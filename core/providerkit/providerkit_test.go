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

func TestAuthWatcherHubFanOut(t *testing.T) {
	hub := NewAuthWatcherHub()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch1, err := hub.Watch(ctx, "acc1", "s1")
	if err != nil {
		t.Fatalf("Watch1: %v", err)
	}
	<-ch1
	hub.Publish(domain.AuthChallenge{SessionID: "s1", AccountID: "acc1", Kind: domain.AuthStepKindCompleted})
	ev, ok := <-ch1
	if !ok || ev.Kind != domain.AuthStepKindCompleted {
		t.Fatalf("expected completed event, got ok=%v ev=%+v", ok, ev)
	}
	if _, ok := <-ch1; ok {
		t.Fatal("expected channel closed after terminal event")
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
