package xueqiupersonal

import (
	"context"
	"errors"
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

func TestXueqiuConfigAndSubscriptionsFixes(t *testing.T) {
	ctx := context.Background()

	// 1. parseConfig defaults and upgrades legacy xueqiu.com api_base_url while preserving custom URLs.
	if got := parseConfig(nil).APIBaseURL; got != "https://api.xueqiu.com" {
		t.Fatalf("default APIBaseURL = %q, want https://api.xueqiu.com", got)
	}
	for _, legacy := range []string{"https://xueqiu.com", "https://xueqiu.com/", "http://xueqiu.com"} {
		if got := parseConfig(map[string]any{"api_base_url": legacy}).APIBaseURL; got != "https://api.xueqiu.com" {
			t.Fatalf("legacy APIBaseURL(%q) = %q, want https://api.xueqiu.com", legacy, got)
		}
	}
	if got := parseConfig(map[string]any{"api_base_url": "http://127.0.0.1:9999/"}).APIBaseURL; got != "http://127.0.0.1:9999" {
		t.Fatalf("custom APIBaseURL altered: %q", got)
	}

	// 2. ListSubscriptions sends gid=0 and uid=<uid>.
	var gotGID, gotUID string
	subSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/friendships/groups/members.json":
			gotGID = r.URL.Query().Get("gid")
			gotUID = r.URL.Query().Get("uid")
			_, _ = w.Write([]byte(`{"list":[{"id":456,"screen_name":"ValueFriend"}]}`))
		case "/user/show.json":
			_, _ = w.Write([]byte(`{"id":999,"screen_name":"SelfUser"}`))
		case "/query/v1/search/user.json":
			_, _ = w.Write([]byte(`{"code":400016,"message":"","success":false}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer subSrv.Close()

	// Missing u resolves uid via /user/show.json and passes gid=0.
	tr := NewHTTPTransport(parseConfig(map[string]any{
		"cookie":       "xq_a_token=tok; xq_id_token=idtok",
		"api_base_url": subSrv.URL,
		"web_base_url": subSrv.URL,
	}), subSrv.Client(), nil)
	edges, err := tr.ListSubscriptions(ctx, "")
	if err != nil {
		t.Fatalf("ListSubscriptions via /user/show.json failed: %v", err)
	}
	if gotUID != "999" || gotGID != "0" || len(edges) != 1 || edges[0].Target.ID != "456" {
		t.Fatalf("unexpected ListSubscriptions result: uid=%q gid=%q edges=%+v", gotUID, gotGID, edges)
	}

	// Search returning HTTP 200 {"code":400016,"success":false} maps to ErrAuthRequired.
	if _, _, err := tr.SearchUsers(ctx, "test", 1, 5); !errors.Is(err, domain.ErrAuthRequired) {
		t.Fatalf("expected ErrAuthRequired for search code=400016, got %v", err)
	}

	// Missing u when /user/show.json returns 404 surfaces ErrAuthRequired mentioning missing user id (u).
	missingSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer missingSrv.Close()
	trMissing := NewHTTPTransport(parseConfig(map[string]any{
		"cookie":       "xq_a_token=tok; xq_id_token=idtok",
		"api_base_url": missingSrv.URL,
		"web_base_url": missingSrv.URL,
	}), missingSrv.Client(), nil)
	if _, err := trMissing.ListSubscriptions(ctx, ""); !errors.Is(err, domain.ErrAuthRequired) || !strings.Contains(strings.ToLower(err.Error()), "missing user id (u)") {
		t.Fatalf("expected missing user id (u) ErrAuthRequired, got %v", err)
	}

	// EdgeOne HTML challenge returns ErrAuthRequired with Details["reason"] == "waf_challenge".
	wafSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<!doctype html><html lang="en"><title>Security Verification</title><div>Protected by Tencent Cloud EdgeOne</div></html>`))
	}))
	defer wafSrv.Close()
	trWAF := NewHTTPTransport(parseConfig(map[string]any{
		"cookie":       "xq_a_token=tok; xq_id_token=idtok; u=123",
		"api_base_url": wafSrv.URL,
		"web_base_url": wafSrv.URL,
	}), wafSrv.Client(), nil)
	_, err = trWAF.ListSubscriptions(ctx, "")
	if !errors.Is(err, domain.ErrAuthRequired) {
		t.Fatalf("expected ErrAuthRequired on EdgeOne WAF HTML, got %v", err)
	}
	var de *domain.DomainError
	if !errors.As(err, &de) || de.Details["reason"] != "waf_challenge" {
		t.Fatalf("expected DomainError reason=waf_challenge, got %#v", err)
	}
}

func TestXueqiuCubeAsSubjectSymbol(t *testing.T) {
	ctx := context.Background()

	// 1. isCubeSymbol & inferSymbolFacet classify ZH/SP cubes distinctly from stocks.
	for _, sym := range []string{"ZH000881", "sp1000001"} {
		if !isCubeSymbol(sym) {
			t.Fatalf("expected isCubeSymbol(%q) = true", sym)
		}
		f := inferSymbolFacet(sym)
		if f.Market != "CUBE" || f.Exchange != "XUEQIU_CUBE" || f.Currency != "CNY" {
			t.Fatalf("unexpected cube facet for %q: %+v", sym, f)
		}
	}
	for _, sym := range []string{"SH600519", "AAPL", "ZH12"} {
		if isCubeSymbol(sym) {
			t.Fatalf("expected isCubeSymbol(%q) = false", sym)
		}
	}

	var hitTimeline bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/cubes/quote.json":
			_, _ = w.Write([]byte(`{"ZH000881":{"symbol":"ZH000881","name":"稳健红利","description":"<b>高股息</b>","market":"cn","net_value":2.3456,"daily_gain":1.25,"total_gain":134.56,"follower_count":8888}}`))
		case "/cubes/rebalancing/history.json":
			_, _ = w.Write([]byte(`{
				"maxPage": 1,
				"list": [
					{"id": 9003, "status": "pending", "updated_at": 1735500003000, "rebalancing_histories": [{"stock_symbol":"SH600519","stock_name":"贵州茅台","prev_weight":10,"target_weight":20,"price":1500}]},
					{"id": 9002, "status": "failed", "updated_at": 1735500002000, "rebalancing_histories": [{"stock_symbol":"SZ000858","stock_name":"五粮液","prev_weight":5,"target_weight":0,"price":140}]},
					{"id": 9001, "status": "success", "cash_value": 15.5, "comment": "逢低加仓", "updated_at": 1735500001000, "rebalancing_histories": [{"stock_symbol":"SH600519","stock_name":"贵州茅台","prev_weight_adjusted":10,"target_weight":15.5,"price":1520}]}
				]
			}`))
		case "/statuses/stock_timeline.json":
			hitTimeline = true
			_, _ = w.Write([]byte(`{"list":[{"id":7001,"user_id":123,"text":"cube discussion"}]}`))
		case "/cubes/search.json":
			_, _ = w.Write([]byte(`{"list":[{"symbol":"ZH111222","name":"价值精选","market":"cn","net_value":1.8,"daily_gain":-0.4}],"maxPage":1}`))
		case "/cubes/list/v2.json":
			_, _ = w.Write([]byte(`{"list":[{"symbol":"ZH000881","name":"稳健红利","market":"cn","net_value":2.3456,"daily_gain":1.25}]}`))
		case "/stock/portfolio/stocks.json":
			_, _ = w.Write([]byte(`{"stocks":[{"code":"ZH000881","stockName":"忽略旧名"},{"code":"SH600519","stockName":"贵州茅台"},{"code":"SP1000001","stockName":"实盘一号"}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	drv, err := NewFactory(WithHTTPClient(srv.Client())).NewDriver(ctx, provider.AccountConfig{
		AccountID: "xq-cube-1",
		Config: map[string]any{
			"cookie":       "xq_a_token=tok; xq_id_token=idtok; u=1001",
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

	// 2. GetEntity(SubjectSymbol) fetches cube quote and caches cube name.
	ent, err := drv.(provider.EntityPort).GetEntity(ctx, provider.GetEntityRequest{Subject: domain.SymbolSubject("zh000881")})
	if err != nil {
		t.Fatalf("GetEntity(cube) failed: %v", err)
	}
	if ent.Subject.ID != "ZH000881" || ent.Name != "稳健红利" || ent.Symbol == nil || ent.Symbol.Market != "CUBE" || ent.Symbol.Price != 2.3456 || ent.Extras["xueqiu.is_cube"] != true {
		t.Fatalf("unexpected cube entity: %+v", ent)
	}

	// 3. ListContent(SubjectSymbol) emits ONLY status=="success" rebalancings with formatted body & extras.
	res, err := drv.(provider.ContentPort).ListContent(ctx, provider.ListContentRequest{Target: domain.SymbolSubject("ZH000881")})
	if err != nil {
		t.Fatalf("ListContent(cube) failed: %v", err)
	}
	if len(res.Items) != 1 || res.Items[0].PublicationID != "9001" {
		t.Fatalf("expected only success rebalancing 9001, got %+v", res.Items)
	}
	pub := res.Items[0]
	if !strings.Contains(pub.Title, "稳健红利(ZH000881)") || !strings.Contains(pub.Body, "贵州茅台(SH600519): 10.00% ↑ 15.50%") || !strings.Contains(pub.Body, "现金仓位: 15.50%") || !strings.Contains(pub.Body, "备注: 逢低加仓") {
		t.Fatalf("unexpected rebalancing publication: title=%q body=%q", pub.Title, pub.Body)
	}
	if pub.Extras["xueqiu.cube_symbol"] != "ZH000881" || pub.Extras["xueqiu.rebalancing_status"] != "success" || pub.Extras["xueqiu.rebalancing_id"] != "9001" {
		t.Fatalf("unexpected rebalancing extras: %+v", pub.Extras)
	}

	// FeedKind=comments falls back to stock timeline.
	tlRes, err := drv.(provider.ContentPort).ListContent(ctx, provider.ListContentRequest{Target: domain.SymbolSubject("ZH000881"), FeedKind: "comments"})
	if err != nil || !hitTimeline || len(tlRes.Items) != 1 {
		t.Fatalf("expected comments fallback to stock_timeline, hit=%v items=%d err=%v", hitTimeline, len(tlRes.Items), err)
	}

	// 4. ListEntities(SubjectSymbol) empty query merges cubes first + dedupes richer cube quote.
	followed, err := drv.(provider.EntityPort).ListEntities(ctx, provider.ListEntitiesRequest{Kind: domain.SubjectSymbol})
	if err != nil {
		t.Fatalf("ListEntities(SubjectSymbol, '') failed: %v", err)
	}
	if len(followed.Entities) != 3 {
		t.Fatalf("expected 3 deduped symbols, got %d: %+v", len(followed.Entities), followed.Entities)
	}
	if followed.Entities[0].Subject.ID != "ZH000881" || followed.Entities[0].Name != "稳健红利" || followed.Entities[1].Subject.ID != "SP1000001" || followed.Entities[2].Subject.ID != "SH600519" {
		t.Fatalf("unexpected followed symbol order/dedupe: %+v", followed.Entities)
	}

	// Keyword query hits /cubes/search.json.
	searched, err := drv.(provider.EntityPort).ListEntities(ctx, provider.ListEntitiesRequest{Kind: domain.SubjectSymbol, Query: "价值"})
	if err != nil || len(searched.Entities) != 1 || searched.Entities[0].Subject.ID != "ZH111222" {
		t.Fatalf("unexpected cube search result: %+v err=%v", searched, err)
	}
}
