package xueqiupersonal

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/provider"
	"github.com/eslizn/society/testing/societytest"
)

func newMockXueqiuServer(t *testing.T, mu *sync.Mutex, seen map[string]bool) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if mu != nil && seen != nil {
			mu.Lock()
			seen[r.URL.Path] = true
			mu.Unlock()
		}
		if r.URL.Path == "/hq" || r.URL.Path == "/" {
			http.SetCookie(w, &http.Cookie{Name: "xq_a_token", Value: "anon-tok"})
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("ok"))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/statuses/original/show.json":
			_, _ = w.Write([]byte(`{"user":{"id":12345,"screen_name":"ValueInvestor","description":"Long term","followers_count":100,"friends_count":20,"verified":true}}`))
		case "/query/v1/search/user.json":
			_, _ = w.Write([]byte(`{"list":[{"id":23456,"screen_name":"QuantUser"}],"maxPage":1}`))
		case "/friendships/groups/members.json":
			_, _ = w.Write([]byte(`{"users":[{"id":23456,"screen_name":"QuantUser","description":"Quant"}]}`))
		case "/statuses/hot/listV2.json":
			_, _ = w.Write([]byte(`{"items":[{"original_status":{"id":1001,"user_id":12345,"title":"Moutai Note","text":"<p>Long term value</p>","created_at":1700000000000,"like_count":12,"reply_count":3}}]}`))
		case "/statuses/stock_timeline.json":
			_, _ = w.Write([]byte(`{"list":[{"id":1002,"user_id":12345,"text":"SH600519 update","symbol":"SH600519","created_at":1700000000000}]}`))
		case "/statuses/show.json":
			_, _ = w.Write([]byte(`{"id":1001,"user_id":12345,"title":"Moutai Note","text":"<p>Full article body</p>","like_count":12,"reply_count":3,"retweet_count":1,"fav_count":5,"view_count":99}`))
		case "/statuses/comments.json":
			_, _ = w.Write([]byte(`{"comments":[{"id":5001,"text":"Great insight","like_count":2,"user":{"id":23456,"screen_name":"QuantUser"}}],"maxPage":1}`))
		case "/statuses/like.json", "/statuses/unlike.json":
			_, _ = w.Write([]byte(`{"success":true}`))
		case "/favorites.json":
			_, _ = w.Write([]byte(`{"list":[{"id":1001,"user_id":12345,"title":"Saved Note","text":"Body"}],"maxPage":1}`))
		case "/photo/upload.json":
			_, _ = w.Write([]byte(`{"url":"https://xqimg.imedao.com/tck.jpg","filename":"tck.jpg"}`))
		default:
			if strings.HasPrefix(r.URL.Path, "/friendships/") {
				_, _ = w.Write([]byte(`{"success":true}`))
				return
			}
			_, _ = w.Write([]byte(`{}`))
		}
	}))
}

func TestXueqiuTCKAuthenticated(t *testing.T) {
	srv := newMockXueqiuServer(t, nil, nil)
	defer srv.Close()

	societytest.RunProviderTCK(t, societytest.TCKOptions{
		Factory: NewFactory(WithHTTPClient(srv.Client())),
		AccountConfig: provider.AccountConfig{
			AccountID: "xq-auth-1",
			Config: map[string]any{
				"cookie":       "xq_a_token=tok1; xq_is_login=1; u=12345",
				"api_base_url": srv.URL,
				"web_base_url": srv.URL,
			},
		},
		ContentSubj:   domain.PublicationSubject("1001", ""),
		SymbolSubject: domain.SymbolSubject("SH600519"),
		UserSubject:   domain.UserSubject("23456"),
	})
}

func TestXueqiuAnonymousFallbackAndLiveUpgrade(t *testing.T) {
	ctx := context.Background()
	var mu sync.Mutex
	seen := map[string]bool{}
	srv := newMockXueqiuServer(t, &mu, seen)
	defer srv.Close()

	var persisted map[string]any
	drv, err := NewFactory(WithHTTPClient(srv.Client())).NewDriver(ctx, provider.AccountConfig{
		AccountID: "xq-anon-1",
		Config: map[string]any{
			"api_base_url":             srv.URL,
			"web_base_url":             srv.URL,
			"allow_anonymous_fallback": true,
		},
	}, provider.HostServices{
		PersistSessionConfig: func(_ context.Context, patch map[string]any, _ []string) error {
			persisted = patch
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := drv.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = drv.Stop(ctx) }()

	if h := drv.Health(ctx); h.Status != domain.AccountStatusOnline || h.SessionTier != domain.SessionTierGuestReadOnly {
		t.Fatalf("expected online+guest_readonly, got %+v", h)
	}
	rep := drv.ResolveCapabilities(ctx)
	if !rep.Has(capability.EntityReadSymbol) || !rep.Has(capability.InsightArticleExtract) {
		t.Fatalf("expected symbol and article extract in anonymous mode, got %v", rep.ActiveCaps.Slice())
	}
	if rep.Has(capability.RelationReadFollow) || rep.Has(capability.PublishText) || rep.Has(capability.RelationActSymbol) {
		t.Fatalf("unexpected write/login-only caps in anonymous mode: %v", rep.ActiveCaps.Slice())
	}

	// First-class SubjectSymbol read + stock timeline.
	symEnt, err := drv.(provider.EntityPort).GetEntity(ctx, provider.GetEntityRequest{Subject: domain.SymbolSubject("SH600519")})
	if err != nil || symEnt.Symbol == nil || symEnt.Symbol.Exchange != "SSE" {
		t.Fatalf("GetEntity(symbol): %+v err=%v", symEnt, err)
	}
	feed, err := drv.(provider.ContentPort).ListContent(ctx, provider.ListContentRequest{Target: domain.SymbolSubject("SH600519")})
	if err != nil || len(feed.Items) != 1 {
		t.Fatalf("ListContent(symbol): %+v err=%v", feed, err)
	}
	art, err := drv.(provider.InsightPort).ExtractArticle(ctx, provider.ExtractArticleRequest{Subject: domain.PublicationSubject("1001", "")})
	if err != nil || !strings.Contains(art.Markdown, "Full article body") {
		t.Fatalf("ExtractArticle: %+v err=%v", art, err)
	}

	// Live hot-upgrade via SubmitAuth.
	if _, err := drv.(provider.AuthPort).SubmitAuth(ctx, domain.AuthSubmission{
		Kind:   domain.AuthStepKindTicket,
		Secret: "xq_a_token=live; xq_id_token=idt; u=12345",
	}); err != nil {
		t.Fatalf("SubmitAuth: %v", err)
	}
	if h := drv.Health(ctx); h.SessionTier != domain.SessionTierAuthenticated {
		t.Fatalf("expected authenticated tier after SubmitAuth, got %+v", h)
	}
	if persisted["cookie"] == "" {
		t.Fatalf("expected cookie persisted, got %#v", persisted)
	}
	if !drv.ResolveCapabilities(ctx).Has(capability.PublishText) {
		t.Fatalf("expected PublishText active after upgrade")
	}

	mu.Lock()
	defer mu.Unlock()
	for _, want := range []string{"/hq", "/statuses/stock_timeline.json", "/statuses/show.json"} {
		if !seen[want] {
			t.Errorf("expected endpoint %s to be hit", want)
		}
	}
}
