package xueqiupersonal

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/provider"
	"github.com/eslizn/society/testing/societytest"
)

func TestDescriptorMetadata(t *testing.T) {
	desc := NewFactory().Descriptor()
	if desc.Type != ProviderType || desc.Platform != Platform {
		t.Fatalf("unexpected descriptor identity: %+v", desc)
	}
	if desc.AccessChannel != provider.AccessChannelPrivate || desc.AccountKind != provider.AccountKindPersonal {
		t.Fatalf("unexpected channel/kind: %s / %s", desc.AccessChannel, desc.AccountKind)
	}
	if desc.StaticCaps.Len() != 27 {
		t.Fatalf("StaticCaps len = %d, want 27 (%v)", desc.StaticCaps.Len(), desc.StaticCaps.Strings())
	}
	if !desc.StaticCaps.Has(capability.RuntimePrivateWeb) {
		t.Fatalf("expected runtime.private_web")
	}
	if anon := anonymousActiveCaps(); anon.Len() != 12 {
		t.Fatalf("anonymousActiveCaps len = %d, want 12 (%v)", anon.Len(), anon.Strings())
	}
	secrets := provider.SecretFieldNames(desc.ConfigSchema)
	if !secrets["cookie"] {
		t.Fatalf("expected cookie to be marked secret in ConfigSchema")
	}
}

func TestXueqiuLoggedInTCK(t *testing.T) {
	now := time.Date(2026, 12, 28, 4, 0, 0, 0, time.UTC)
	societytest.RunProviderTCK(t, societytest.TCKOptions{
		Factory: NewFactory(),
		AccountConfig: provider.AccountConfig{
			AccountID:    "xq-acc-1",
			ProviderType: ProviderType,
			Platform:     Platform,
			WriteEnabled: true,
			Config: map[string]any{
				"use_in_memory_transport": true,
				"cookie":                  "xq_a_token=a; xq_id_token=id; xq_is_login=1; u=100001",
			},
		},
		AuthMethod: "code",
		AuthCode:   "xq_a_token=a2; xq_id_token=id2; xq_is_login=1; u=100001",
		ContentID:  "2900000001",
		ContactID:  "1955602780",
		Now:        func() time.Time { return now },
	})
}

func TestXueqiuAnonymousFallbackAndHotUpgrade(t *testing.T) {
	ctx := context.Background()
	mem := NewMemoryTransport(time.Now)
	_ = mem.ClearCookie(ctx)

	f := NewFactory(WithTransport(mem))
	drv, err := f.NewDriver(ctx, provider.AccountConfig{
		AccountID:    "xq-anon",
		ProviderType: ProviderType,
		Platform:     Platform,
		Config: map[string]any{
			"allow_anonymous_fallback": true,
			"watch_users":              []string{"1955602780"},
			"watch_symbols":            []string{"SH600519"},
		},
	}, provider.HostServices{})
	if err != nil {
		t.Fatalf("NewDriver: %v", err)
	}
	if err := drv.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer drv.Stop(ctx)

	if h := drv.Health(ctx); h.Status != domain.AccountStatusOnline {
		t.Fatalf("anonymous Health = %+v, want online", h)
	}
	rep := drv.ResolveCapabilities(ctx)
	if rep.ActiveCaps.Len() != 12 {
		t.Fatalf("anonymous ActiveCaps = %d (%v), want 12", rep.ActiveCaps.Len(), rep.ActiveCaps.Strings())
	}
	if len(rep.DisabledReasons) != 15 {
		t.Fatalf("anonymous DisabledReasons = %d, want 15", len(rep.DisabledReasons))
	}

	// Read, content metrics, and local watch work in anonymous mode.
	feedPort, _ := provider.As[provider.FeedPort](drv)
	if res, err := feedPort.ListFeed(ctx, provider.ListFeedRequest{AuthorID: "1955602780"}); err != nil || len(res.Items) == 0 {
		t.Fatalf("anonymous ListFeed = %+v, err=%v", res, err)
	}
	if subs, err := feedPort.ListSubscriptions(ctx, provider.ListSubscriptionsRequest{}); err != nil || len(subs.Subscriptions) != 2 {
		t.Fatalf("anonymous ListSubscriptions = %+v, err=%v", subs, err)
	}
	if hr, err := feedPort.HandleSubscription(ctx, provider.HandleSubscriptionRequest{
		TargetRef: "user:100099",
		Action:    domain.SubscriptionActionFollow,
	}); err != nil || !hr.Handled {
		t.Fatalf("anonymous local HandleSubscription err=%v", err)
	}
	anPort, _ := provider.As[provider.AnalyticsPort](drv)
	if snap, err := anPort.GetContentMetrics(ctx, provider.GetContentMetricsRequest{ContentID: "2900000001"}); err != nil || snap.SubjectID != "2900000001" {
		t.Fatalf("anonymous GetContentMetrics = %+v, err=%v", snap, err)
	}

	// Authenticated operations fail with ErrAuthRequired in anonymous mode.
	pubPort, _ := provider.As[provider.PublishingPort](drv)
	if _, err := pubPort.PublishContent(ctx, provider.PublishContentRequest{Kind: domain.ContentKindPost, Body: "hi"}); !errors.Is(err, domain.ErrAuthRequired) {
		t.Fatalf("anonymous PublishContent err = %v, want ErrAuthRequired", err)
	}
	if _, err := anPort.GetAccountMetrics(ctx, provider.GetAccountMetricsRequest{}); !errors.Is(err, domain.ErrAuthRequired) {
		t.Fatalf("anonymous GetAccountMetrics err = %v, want ErrAuthRequired", err)
	}
	if _, err := feedPort.PinFeedItem(ctx, provider.PinFeedItemRequest{ItemID: "2900000001", Pinned: true}); !errors.Is(err, domain.ErrAuthRequired) {
		t.Fatalf("anonymous PinFeedItem err = %v, want ErrAuthRequired", err)
	}
	profPort, _ := provider.As[provider.ProfilePort](drv)
	bio := "hi"
	if _, err := profPort.UpdateOwnProfile(ctx, provider.UpdateOwnProfileRequest{Bio: &bio}); !errors.Is(err, domain.ErrAuthRequired) {
		t.Fatalf("anonymous UpdateOwnProfile err = %v, want ErrAuthRequired", err)
	}

	// Hot upgrade via SubmitAuth enables all 27 caps.
	authPort, _ := provider.As[provider.AuthPort](drv)
	ch, err := authPort.StartAuth(ctx, provider.StartAuthRequest{Method: "code"})
	if err != nil {
		t.Fatalf("StartAuth: %v", err)
	}
	if _, err := authPort.SubmitAuth(ctx, domain.AuthSubmission{
		SessionID: ch.SessionID,
		Kind:      domain.AuthStepKindCookie,
		Secret:    "xq_a_token=a; xq_id_token=id; xq_is_login=1; u=100001",
	}); err != nil {
		t.Fatalf("SubmitAuth: %v", err)
	}
	if got := drv.ResolveCapabilities(ctx).ActiveCaps.Len(); got != 27 {
		t.Fatalf("upgraded ActiveCaps = %d, want 27", got)
	}
	if _, err := pubPort.PublishContent(ctx, provider.PublishContentRequest{Kind: domain.ContentKindPost, Body: "upgraded"}); err != nil {
		t.Fatalf("PublishContent after upgrade: %v", err)
	}

	// Logout degrades back to anonymous 12 read-only/local-watch caps when allow_anonymous_fallback=true.
	if err := authPort.Logout(ctx); err != nil {
		t.Fatalf("Logout: %v", err)
	}
	if h := drv.Health(ctx); h.Status != domain.AccountStatusOnline {
		t.Fatalf("post-logout Health = %+v, want online fallback", h)
	}
	if got := drv.ResolveCapabilities(ctx).ActiveCaps.Len(); got != 12 {
		t.Fatalf("post-logout ActiveCaps = %d, want 12", got)
	}

	// With allow_anonymous_fallback=false, Logout enters AuthRequired (2 caps).
	drvStrict, err := NewFactory(WithTransport(NewMemoryTransport(time.Now))).NewDriver(ctx, provider.AccountConfig{
		AccountID:    "xq-strict",
		ProviderType: ProviderType,
		Platform:     Platform,
		Config:       map[string]any{"allow_anonymous_fallback": false},
	}, provider.HostServices{})
	if err != nil {
		t.Fatalf("NewDriver strict: %v", err)
	}
	_ = drvStrict.Start(ctx)
	defer drvStrict.Stop(ctx)
	ap, _ := provider.As[provider.AuthPort](drvStrict)
	_ = ap.Logout(ctx)
	if h := drvStrict.Health(ctx); h.Status != domain.AccountStatusAuthRequired {
		t.Fatalf("strict post-logout Health = %+v, want auth_required", h)
	}
	if got := drvStrict.ResolveCapabilities(ctx).ActiveCaps.Len(); got != 2 {
		t.Fatalf("strict post-logout ActiveCaps = %d, want 2", got)
	}
}

func TestXueqiuHTTPWireContractWAFAndRateLimit(t *testing.T) {
	var hqCalls atomic.Int32
	var postCalls atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/hq":
			n := hqCalls.Add(1)
			http.SetCookie(w, &http.Cookie{Name: "xq_a_token", Value: "anon-tok-" + string(rune('0'+n))})
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("ok"))
		case "/statuses/show.json":
			id := r.URL.Query().Get("id")
			switch id {
			case "retry-400016":
				n := postCalls.Add(1)
				if n == 1 {
					w.WriteHeader(http.StatusBadRequest)
					_ = json.NewEncoder(w).Encode(map[string]any{"error_code": "400016", "error_description": "expired"})
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"id": 12345, "user_id": 1955602780, "text": "<p>hello</p>", "created_at": 1735300000000})
			case "waf":
				w.Header().Set("Content-Type", "text/html")
				_, _ = w.Write([]byte("<html><script>var aliyun_waf_aa=1;</script></html>"))
			case "deleted":
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]any{"error_code": "20210", "error_description": "status deleted"})
			case "ratelimit":
				w.Header().Set("Retry-After", "17")
				w.WriteHeader(http.StatusTooManyRequests)
				_ = json.NewEncoder(w).Encode(map[string]any{"error_description": "too many requests"})
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		case "/statuses/stock_timeline.json":
			if !strings.Contains(r.Header.Get("Cookie"), "xq_a_token=") {
				t.Errorf("expected xq_a_token cookie header, got %q", r.Header.Get("Cookie"))
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"list":        []map[string]any{{"id": 777, "user_id": 99, "text": "SH600519 note", "created_at": 1735300000000}},
				"next_max_id": 700,
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	now := time.Date(2026, 12, 28, 4, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	tr := NewHTTPTransport(Config{
		APIBaseURL: srv.URL,
		WebBaseURL: srv.URL,
		UserAgent:  "test-ua",
	}, srv.Client(), clock)

	ctx := context.Background()
	// Lazy /hq fetch + single 400016 retry after advancing clock past 5s cooldown.
	// First call triggers /hq -> anon-tok-1 -> 400016; we advance clock inside test via direct stock call first.
	items, next, err := tr.ListStockTimeline(ctx, "SH600519", 10, "")
	if err != nil || len(items) != 1 || next != "700" {
		t.Fatalf("ListStockTimeline = %+v, next=%q, err=%v", items, next, err)
	}
	if hqCalls.Load() != 1 {
		t.Fatalf("expected 1 lazy /hq call, got %d", hqCalls.Load())
	}

	now = now.Add(10 * time.Second)
	pub, err := tr.GetPost(ctx, "retry-400016")
	if err != nil || pub.PublicationID != "12345" || pub.Body != "hello" {
		t.Fatalf("GetPost retry-400016 = %+v, err=%v", pub, err)
	}
	if hqCalls.Load() != 2 {
		t.Fatalf("expected second /hq refresh after 400016, got %d", hqCalls.Load())
	}

	if _, err := tr.GetPost(ctx, "waf"); !errors.Is(err, domain.ErrAuthRequired) {
		t.Fatalf("WAF HTML err = %v, want ErrAuthRequired", err)
	}
	if _, err := tr.GetPost(ctx, "deleted"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("error_code 20210 err = %v, want ErrNotFound", err)
	}
	_, err = tr.GetPost(ctx, "ratelimit")
	var derr *domain.DomainError
	if !errors.Is(err, domain.ErrRateLimited) || !errors.As(err, &derr) || derr.RetryAfter != 17*time.Second || !strings.Contains(derr.Remediation, "switching cookies") {
		t.Fatalf("429 err = %#v, want ErrRateLimited RetryAfter=17s and remediation", err)
	}
}

func TestXueqiuSubscriptionPollerAndNoLeak(t *testing.T) {
	now := time.Date(2026, 12, 28, 4, 0, 0, 0, time.UTC)
	mem := NewMemoryTransport(func() time.Time { return now })
	ctx := context.Background()

	drv, err := NewFactory(WithTransport(mem)).NewDriver(ctx, provider.AccountConfig{
		AccountID:    "xq-poll",
		ProviderType: ProviderType,
		Platform:     Platform,
		WriteEnabled: false,
		Config: map[string]any{
			"watch_users":           []string{"1955602780"},
			"poll_interval_seconds": 1,
		},
	}, provider.HostServices{Now: func() time.Time { return now }})
	if err != nil {
		t.Fatalf("NewDriver: %v", err)
	}
	d := drv.(*Driver)
	if err := d.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}

	// Verify baseline poll does not emit existing seeded posts.
	time.Sleep(50 * time.Millisecond)
	select {
	case ev := <-d.Events():
		t.Fatalf("unexpected baseline event: %+v", ev)
	default:
	}

	// Seed two posts out of order (older pinned first, newer second) via poller directly.
	idOlder := mem.SeedPost(domain.Publication{
		PublicationID: "2900000010",
		AuthorID:      "1955602780",
		AuthorName:    "不明真相的群众",
		Body:          "older new post",
		PublishedAt:   now.Add(time.Minute),
	})
	idNewer := mem.SeedPost(domain.Publication{
		PublicationID: "2900000020",
		AuthorID:      "1955602780",
		AuthorName:    "不明真相的群众",
		Body:          "newer new post",
		PublishedAt:   now.Add(2 * time.Minute),
	})
	d.poller.pollOnce(ctx)

	var gotIDs []string
	for len(gotIDs) < 2 {
		select {
		case ev := <-d.Events():
			if ev.Topic != domain.EventTopicInboundPublication || ev.Publication == nil {
				t.Fatalf("unexpected event envelope: %+v", ev)
			}
			gotIDs = append(gotIDs, ev.Publication.PublicationID)
		case <-time.After(time.Second):
			t.Fatalf("timed out waiting for polled publications, got %v", gotIDs)
		}
	}
	if gotIDs[0] != idOlder || gotIDs[1] != idNewer {
		t.Fatalf("expected chronological ascending [%s %s], got %v", idOlder, idNewer, gotIDs)
	}

	if err := d.Stop(ctx); err != nil {
		t.Fatalf("Stop: %v", err)
	}
}

func TestXueqiuNewEndpointsWire(t *testing.T) {
	var hitHome, hitPin, hitProfile, hitArticle atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v4/statuses/home_timeline.json":
			hitHome.Store(true)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"home_timeline": []map[string]any{{"id": 501, "user_id": 100001, "text": "home item", "created_at": 1735300000000}},
			})
		case "/statuses/top.json":
			hitPin.Store(true)
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true})
		case "/account/update_profile.json":
			hitProfile.Store(true)
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true})
		case "/statuses/update.json":
			_ = r.ParseForm()
			if r.FormValue("type") == "1" {
				hitArticle.Store(true)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 502, "user_id": 100001, "title": r.FormValue("title"), "text": r.FormValue("status")})
		case "/statuses/show.json":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": 501, "user_id": 100001, "text": "body", "like_count": 9, "reply_count": 3, "retweet_count": 2, "fav_count": 4, "view_count": 88,
			})
		case "/statuses/original/show.json":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"user": map[string]any{"id": 100001, "screen_name": "self", "followers_count": 120, "friends_count": 15},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	ctx := context.Background()
	drv, err := NewFactory(WithHTTPClient(srv.Client())).NewDriver(ctx, provider.AccountConfig{
		AccountID:    "xq-new-wire",
		ProviderType: ProviderType,
		Platform:     Platform,
		Config: map[string]any{
			"cookie":       "xq_a_token=a; xq_id_token=id; xq_is_login=1; u=100001",
			"api_base_url": srv.URL,
			"web_base_url": srv.URL,
		},
	}, provider.HostServices{})
	if err != nil {
		t.Fatal(err)
	}
	_ = drv.Start(ctx)
	defer drv.Stop(ctx)

	feed, _ := provider.As[provider.FeedPort](drv)
	if res, err := feed.ListFeed(ctx, provider.ListFeedRequest{FeedKind: "following"}); err != nil || len(res.Items) != 1 {
		t.Fatalf("ListFeed(following) = %+v, err=%v", res, err)
	}
	if _, err := feed.PinFeedItem(ctx, provider.PinFeedItemRequest{ItemID: "501", Pinned: true}); err != nil {
		t.Fatalf("PinFeedItem: %v", err)
	}
	prof, _ := provider.As[provider.ProfilePort](drv)
	bio := "investor"
	if _, err := prof.UpdateOwnProfile(ctx, provider.UpdateOwnProfileRequest{Bio: &bio}); err != nil {
		t.Fatalf("UpdateOwnProfile: %v", err)
	}
	pub, _ := provider.As[provider.PublishingPort](drv)
	if _, err := pub.PublishContent(ctx, provider.PublishContentRequest{Kind: domain.ContentKindArticle, Title: "T", Body: "<p>HTML</p>"}); err != nil {
		t.Fatalf("PublishContent(article): %v", err)
	}
	an, _ := provider.As[provider.AnalyticsPort](drv)
	if snap, err := an.GetAccountMetrics(ctx, provider.GetAccountMetricsRequest{}); err != nil || snap.Counters["followers"] != 120 {
		t.Fatalf("GetAccountMetrics = %+v, err=%v", snap, err)
	}
	if snap, err := an.GetContentMetrics(ctx, provider.GetContentMetricsRequest{ContentID: "501"}); err != nil || snap.Counters["favorites"] != 4 || snap.Counters["views"] != 88 {
		t.Fatalf("GetContentMetrics = %+v, err=%v", snap, err)
	}
	if !hitHome.Load() || !hitPin.Load() || !hitProfile.Load() || !hitArticle.Load() {
		t.Fatalf("expected all new endpoints hit: home=%v pin=%v profile=%v article=%v", hitHome.Load(), hitPin.Load(), hitProfile.Load(), hitArticle.Load())
	}
}

func TestXueqiuDefaultsLoginCookieAndHTTPUpdateCollection(t *testing.T) {
	if defaultAPIBaseURL != "https://xueqiu.com" {
		t.Fatalf("expected defaultAPIBaseURL=https://xueqiu.com, got %q", defaultAPIBaseURL)
	}
	if hasLoginCookie("u=1234567890; xq_a_token=anon") {
		t.Fatalf("anonymous guest cookie with numeric u and xq_a_token must not be treated as logged in")
	}
	if hasLoginCookie("xq_is_login=1; xq_id_token=id") {
		t.Fatalf("cookie missing xq_a_token must not be treated as logged in")
	}
	if !hasLoginCookie("xq_a_token=tok; xq_is_login=1") || !hasLoginCookie("xq_a_token=tok; xq_id_token=id") {
		t.Fatalf("expected valid logged-in cookie combinations to return true")
	}

	ctx := context.Background()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	drv, err := NewFactory(WithHTTPClient(srv.Client())).NewDriver(ctx, provider.AccountConfig{
		AccountID: "xq-http-col",
		Config: map[string]any{
			"cookie":       "xq_a_token=a; xq_is_login=1",
			"api_base_url": srv.URL,
			"web_base_url": srv.URL,
		},
	}, provider.HostServices{})
	if err != nil {
		t.Fatal(err)
	}
	if err := drv.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = drv.Stop(ctx) }()
	if _, err := drv.(provider.CollectionPort).UpdateCollection(ctx, provider.UpdateCollectionRequest{ItemID: "1"}); !errors.Is(err, domain.ErrUnsupportedCapability) {
		t.Fatalf("expected ErrUnsupportedCapability from HTTP UpdateCollection, got %v", err)
	}
}
