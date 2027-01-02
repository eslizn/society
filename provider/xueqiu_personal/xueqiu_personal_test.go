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

func TestXueqiuStockNamesSearchAndColdStartPolling(t *testing.T) {
	ctx := context.Background()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/hq", "/":
			http.SetCookie(w, &http.Cookie{Name: "xq_a_token", Value: "anon-tok"})
			_, _ = w.Write([]byte("ok"))
		case "/v5/stock/quote.json":
			switch r.URL.Query().Get("symbol") {
			case "SH600519":
				_, _ = w.Write([]byte(`{"data":{"quote":{"symbol":"SH600519","name":"贵州茅台","exchange":"SH","currency":"CNY","current":1520.5,"percent":1.23}}}`))
			case "SZ000858":
				http.NotFound(w, r)
			default:
				http.NotFound(w, r)
			}
		case "/v4/stock/quote.json":
			if r.URL.Query().Get("code") == "SZ000858" {
				_, _ = w.Write([]byte(`{"SZ000858":{"symbol":"SZ000858","name":"五粮液","current":"142.30","percentage":"-0.45"}}`))
				return
			}
			http.NotFound(w, r)
		case "/stock/search.json":
			q := r.URL.Query().Get("code")
			switch q {
			case "600519":
				_, _ = w.Write([]byte(`{"stocks":[{"code":"SH600519","name":"贵州茅台","current":1520.5,"percent":1.23}]}`))
			case "茅台":
				_, _ = w.Write([]byte(`{"stocks":[{"code":"SH600519","name":"贵州茅台","current":1520.5,"percent":1.23}]}`))
			default:
				_, _ = w.Write([]byte(`{"stocks":[]}`))
			}
		case "/cubes/search.json":
			q := r.URL.Query().Get("q")
			switch q {
			case "600519":
				_, _ = w.Write([]byte(`{"list":[{"symbol":"ZH999001","name":"600519观察组合","market":"cn","net_value":1.5,"daily_gain":0.2}],"maxPage":1}`))
			case "茅台":
				_, _ = w.Write([]byte(`{"list":[{"symbol":"ZH888001","name":"茅台","market":"cn","net_value":2.0,"daily_gain":0.5},{"symbol":"ZH888002","name":"茅台价值组合","market":"cn","net_value":1.8,"daily_gain":-0.1}],"maxPage":1}`))
			case "ZH000881":
				_, _ = w.Write([]byte(`{"list":[{"symbol":"ZH000881","name":"稳健红利","market":"cn","net_value":2.3456,"daily_gain":1.25}],"maxPage":1}`))
			default:
				_, _ = w.Write([]byte(`{"list":[],"maxPage":1}`))
			}
		case "/cubes/quote.json":
			_, _ = w.Write([]byte(`{"ZH000881":{"symbol":"ZH000881","name":"稳健红利","market":"cn","net_value":2.3456,"daily_gain":1.25}}`))
		case "/cubes/rebalancing/history.json":
			_, _ = w.Write([]byte(`{"maxPage":1,"list":[{"id":9100,"status":"success","cash_value":10,"updated_at":1735500001000,"rebalancing_histories":[{"stock_symbol":"SH600519","stock_name":"贵州茅台","prev_weight":10,"target_weight":20,"price":1520}]}]}`))
		case "/statuses/stock_timeline.json":
			sym := r.URL.Query().Get("symbol_id")
			if sym == "SZ000858" {
				_, _ = w.Write([]byte(`{"list":[{"id":8002,"user_id":123,"text":"看好 $五粮液(SZ000858)$ 估值修复"}]}`))
				return
			}
			_, _ = w.Write([]byte(`{"list":[{"id":8001,"user_id":123,"text":"讨论酒类行情"}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	drv, err := NewFactory(WithHTTPClient(srv.Client())).NewDriver(ctx, provider.AccountConfig{
		AccountID: "xq-stock-names",
		Config: map[string]any{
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

	// 1. GetEntity resolves v5 stock quote Chinese name + extras.
	ent, err := drv.(provider.EntityPort).GetEntity(ctx, provider.GetEntityRequest{Subject: domain.SymbolSubject("SH600519")})
	if err != nil {
		t.Fatalf("GetEntity(SH600519) failed: %v", err)
	}
	if ent.Name != "贵州茅台" || ent.Extras["xueqiu.symbol_name"] != "贵州茅台" || ent.Symbol == nil || ent.Symbol.Price != 1520.5 || ent.Symbol.Pct != 1.23 {
		t.Fatalf("unexpected v5 stock entity: %+v", ent)
	}

	// 2. GetEntity falls back to v4 quote when v5 returns 404.
	entV4, err := drv.(provider.EntityPort).GetEntity(ctx, provider.GetEntityRequest{Subject: domain.SymbolSubject("SZ000858")})
	if err != nil {
		t.Fatalf("GetEntity(SZ000858) fallback failed: %v", err)
	}
	if entV4.Name != "五粮液" || entV4.Extras["xueqiu.symbol_name"] != "五粮液" || entV4.Symbol == nil || entV4.Symbol.Price != 142.3 || entV4.Symbol.Pct != -0.45 {
		t.Fatalf("unexpected v4 stock entity: %+v", entV4)
	}

	// 3. Cold-start ListCubeRebalancings resolves cube Chinese name without prior GetCube call.
	rbRes, err := drv.(provider.ContentPort).ListContent(ctx, provider.ListContentRequest{Target: domain.SymbolSubject("ZH000881")})
	if err != nil || len(rbRes.Items) != 1 {
		t.Fatalf("cold-start rebalancing failed: res=%+v err=%v", rbRes, err)
	}
	rb := rbRes.Items[0]
	if !strings.Contains(rb.Title, "稳健红利(ZH000881)") || rb.Extras["xueqiu.cube_name"] != "稳健红利" || rb.Extras["xueqiu.symbol_name"] != "稳健红利" {
		t.Fatalf("expected cold-start cube Chinese name & extras, got title=%q extras=%+v", rb.Title, rb.Extras)
	}

	// 4. ListStockTimeline sets xueqiu.symbol_name from cashtag or cached/quote lookup.
	tlCashtag, err := drv.(provider.ContentPort).ListContent(ctx, provider.ListContentRequest{Target: domain.SymbolSubject("SZ000858")})
	if err != nil || len(tlCashtag.Items) != 1 || tlCashtag.Items[0].Extras["xueqiu.symbol_name"] != "五粮液" {
		t.Fatalf("expected stock timeline symbol_name=五粮液, got %+v err=%v", tlCashtag, err)
	}
	tlCached, err := drv.(provider.ContentPort).ListContent(ctx, provider.ListContentRequest{Target: domain.SymbolSubject("SH600519")})
	if err != nil || len(tlCached.Items) != 1 || tlCached.Items[0].Extras["xueqiu.symbol_name"] != "贵州茅台" {
		t.Fatalf("expected stock timeline cached symbol_name=贵州茅台, got %+v err=%v", tlCached, err)
	}

	// 5. Smart priority search ordering:
	// 5a. Numeric/stock query puts exact SH600519 stock first.
	byCode, err := drv.(provider.EntityPort).ListEntities(ctx, provider.ListEntitiesRequest{Kind: domain.SubjectSymbol, Query: "600519"})
	if err != nil || len(byCode.Entities) < 2 || byCode.Entities[0].Subject.ID != "SH600519" || byCode.Entities[0].Name != "贵州茅台" {
		t.Fatalf("expected SH600519 ranked first for query 600519, got %+v err=%v", byCode, err)
	}
	// 5b. Chinese keyword blends stocks and cubes with exact > prefix > contains.
	byKW, err := drv.(provider.EntityPort).ListEntities(ctx, provider.ListEntitiesRequest{Kind: domain.SubjectSymbol, Query: "茅台"})
	if err != nil || len(byKW.Entities) < 3 || byKW.Entities[0].Subject.ID != "ZH888001" || byKW.Entities[1].Subject.ID != "ZH888002" || byKW.Entities[2].Subject.ID != "SH600519" {
		t.Fatalf("expected ZH888001 (exact) -> ZH888002 (prefix) -> SH600519 (contains) for query 茅台, got %+v err=%v", byKW, err)
	}
	// 5c. ZH/SP cube query puts cube first.
	byCube, err := drv.(provider.EntityPort).ListEntities(ctx, provider.ListEntitiesRequest{Kind: domain.SubjectSymbol, Query: "ZH000881"})
	if err != nil || len(byCube.Entities) == 0 || byCube.Entities[0].Subject.ID != "ZH000881" || byCube.Entities[0].Name != "稳健红利" {
		t.Fatalf("expected ZH000881 ranked first for cube query, got %+v err=%v", byCube, err)
	}
}

func TestXueqiuFeedRealWorldSchemaAndFallbacks(t *testing.T) {
	ctx := context.Background()
	var (
		hotMode        string
		userTypeSeen   []string
		userOrigHit    bool
		homeSourceSeen string
		stockMode      string
		hitPubSearch   bool
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/hq" || r.URL.Path == "/" {
			if stockMode == "waf_pub" {
				w.Header().Set("Content-Type", "text/html")
				_, _ = w.Write([]byte(`<!doctype html><title>Security Verification</title><div>Protected by Tencent Cloud EdgeOne</div>`))
				return
			}
			http.SetCookie(w, &http.Cookie{Name: "xq_a_token", Value: "anon-tok"})
			w.WriteHeader(http.StatusOK)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/statuses/hot/listV2.json":
			switch hotMode {
			case "schema":
				_, _ = w.Write([]byte(`{
					"items": [
						{"original_status": {"id": 2001, "user_id": 100, "title": "Hot Item", "text": "<p>Body 1</p>", "type": "3", "is_original": 1, "created_at": 1700000001000, "column": {"id": 1}, "answer_comment": {"id": 2}, "retweeted_status": {"id": 1999, "type": "0", "text": "RT body"}, "symbols": [{"symbol": "SH600519"}], "user": {"id": 100, "screen_name": "Alice", "verified": 1, "followers_count": "1234"}}},
						{"data": "{\"id\":2002,\"user_id\":101,\"text\":\"From string data\",\"type\":\"0\",\"created_at\":\"1700000002000\"}"},
						{"data": {"id": 2003, "user_id": 102, "text": "", "type": "3", "retweeted_status": {"id": 1998, "type": "0", "description": "Fallback RT body"}}}
					],
					"next_max_id": "2000"
				}`))
			case "hots_fallback", "public_fallback":
				http.Error(w, `{"error_code":"400016","error_description":"relogin"}`, http.StatusBadRequest)
			}
		case "/statuses/hots.json":
			if hotMode == "hots_fallback" {
				_, _ = w.Write([]byte(`[{"id": 3001, "user_id": 200, "text": "Top level array hot", "type": "0", "created_at": 1700000003000}]`))
				return
			}
			_, _ = w.Write([]byte(`[]`))
		case "/v4/statuses/public_timeline_by_category.json":
			if hotMode == "public_fallback" {
				_, _ = w.Write([]byte(`{"list":[{"id": 4001, "user_id": 300, "text": "Public category hot", "type": "3", "created_at": 1700000004000}]}`))
				return
			}
			_, _ = w.Write([]byte(`{"list":[]}`))
		case "/v4/statuses/user_timeline.json":
			typ := r.URL.Query().Get("type")
			userTypeSeen = append(userTypeSeen, typ)
			if typ == "99" || r.URL.Query().Get("user_id") == "fallback_user" {
				http.Error(w, `{"error_code":"400016","error_description":"relogin"}`, http.StatusBadRequest)
				return
			}
			_, _ = w.Write([]byte(`{"statuses":[{"id": 5001, "user_id": 123, "text": "User post", "type": "0", "created_at": 1700000005000}], "maxPage": "2"}`))
		case "/statuses/original/timeline.json":
			userOrigHit = true
			_, _ = w.Write([]byte(`{"list":[{"id": 5002, "user_id": 123, "title": "Column", "text": "Column body", "type": "2", "created_at": 1700000006000}], "maxPage": 1}`))
		case "/v4/statuses/home_timeline.json":
			homeSourceSeen = r.URL.Query().Get("source")
			_, _ = w.Write([]byte(`{"home_timeline":[{"id": 6001, "user_id": 456, "text": "Home post", "type": "3", "created_at": 1700000007000}], "next_max_id": "5999"}`))
		case "/statuses/stock_timeline.json":
			if stockMode == "search_json" || stockMode == "waf_pub" {
				http.NotFound(w, r)
				return
			}
			_, _ = w.Write([]byte(`{"list":[]}`))
		case "/query/v1/symbol/search/status.json":
			if stockMode == "search_json" {
				_, _ = w.Write([]byte(`{"list":[{"id": 7001, "user_id": 789, "text": "看好 $贵州茅台(SH600519)$", "type": "3", "created_at": 1700000008000}], "maxPage": "3"}`))
				return
			}
			http.Error(w, `{"code":400016,"success":false}`, http.StatusOK)
		case "/query/v1/symbol/search/status":
			hitPubSearch = true
			if r.URL.Query().Get("u") != "11111" {
				http.Error(w, `{"code":400016,"success":false}`, http.StatusOK)
				return
			}
			_, _ = w.Write([]byte(`{"list":[{"id": 7002, "user_id": 790, "text": "Public $贵州茅台(SH600519)$ discussion", "type": "3", "created_at": 1700000009000}], "maxPage": 2}`))
		case "/v5/stock/quote.json":
			_, _ = w.Write([]byte(`{"data":{"quote":{"symbol":"SH600519","name":"贵州茅台","current":1520.5,"percent":1.2}}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	drv, err := NewFactory(WithHTTPClient(srv.Client())).NewDriver(ctx, provider.AccountConfig{
		AccountID: "xq-feed-fix",
		Config: map[string]any{
			"cookie":       "xq_a_token=tok; xq_is_login=1; u=100",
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

	cp := drv.(provider.ContentPort)

	// 1. Real-world schema decoding: string "type", string next_max_id, polymorphic column/answer_comment/symbols, data string & object, RT fallback.
	hotMode = "schema"
	hotRes, err := cp.ListContent(ctx, provider.ListContentRequest{PageSize: 10})
	if err != nil || len(hotRes.Items) != 3 || hotRes.NextPageToken != "2000" {
		t.Fatalf("expected 3 hot items + next=2000, got res=%+v err=%v", hotRes, err)
	}
	if hotRes.Items[0].Extras["xueqiu.is_original"] != true || len(hotRes.Items[0].Tags) != 1 || hotRes.Items[0].Tags[0] != "SH600519" {
		t.Fatalf("unexpected first hot item extras/tags: %+v", hotRes.Items[0])
	}
	if hotRes.Items[1].Body != "From string data" || hotRes.Items[2].Body != "Fallback RT body" {
		t.Fatalf("unexpected hot item bodies: [1]=%q [2]=%q", hotRes.Items[1].Body, hotRes.Items[2].Body)
	}

	// 2. ListHotFeed fallbacks: top-level array hots.json and public_timeline_by_category.json.
	hotMode = "hots_fallback"
	hotsRes, err := cp.ListContent(ctx, provider.ListContentRequest{PageSize: 5})
	if err != nil || len(hotsRes.Items) != 1 || hotsRes.Items[0].PublicationID != "3001" {
		t.Fatalf("expected hots.json fallback item 3001, got res=%+v err=%v", hotsRes, err)
	}
	hotMode = "public_fallback"
	pubHotRes, err := cp.ListContent(ctx, provider.ListContentRequest{PageSize: 5})
	if err != nil || len(pubHotRes.Items) != 1 || pubHotRes.Items[0].PublicationID != "4001" {
		t.Fatalf("expected public_timeline fallback item 4001, got res=%+v err=%v", pubHotRes, err)
	}

	// 3. ListUserTimeline omits type by default, uses type=0 for originals, and falls back to original/timeline.json.
	if _, err := cp.ListContent(ctx, provider.ListContentRequest{Target: domain.UserSubject("123")}); err != nil {
		t.Fatalf("default user timeline failed: %v", err)
	}
	if _, err := cp.ListContent(ctx, provider.ListContentRequest{Target: domain.UserSubject("123"), FeedKind: "originals"}); err != nil {
		t.Fatalf("originals user timeline failed: %v", err)
	}
	if len(userTypeSeen) < 2 || userTypeSeen[0] != "" || userTypeSeen[1] != "0" {
		t.Fatalf("expected user timeline type params [\"\", \"0\"], got %v", userTypeSeen)
	}
	fbUserRes, err := cp.ListContent(ctx, provider.ListContentRequest{Target: domain.UserSubject("fallback_user")})
	if err != nil || !userOrigHit || len(fbUserRes.Items) != 1 || fbUserRes.Items[0].PublicationID != "5002" {
		t.Fatalf("expected original/timeline fallback item 5002, hit=%v res=%+v err=%v", userOrigHit, fbUserRes, err)
	}

	// 4. ListHomeTimeline sends source=user and ListContent routes SubjectFeed("home"), SubjectFeed("SH600519"), Extras["xueqiu.symbol"].
	homeRes, err := cp.ListContent(ctx, provider.ListContentRequest{Target: domain.FeedSubject("home")})
	if err != nil || homeSourceSeen != "user" || len(homeRes.Items) != 1 || homeRes.Items[0].PublicationID != "6001" || homeRes.NextPageToken != "5999" {
		t.Fatalf("expected SubjectFeed(home) with source=user, source=%q res=%+v err=%v", homeSourceSeen, homeRes, err)
	}

	// 5. Stock timeline falls back to /query/v1/symbol/search/status.json (and routes SubjectFeed("SH600519") + Extras["xueqiu.symbol"]).
	stockMode = "search_json"
	symFeedRes, err := cp.ListContent(ctx, provider.ListContentRequest{Target: domain.FeedSubject("SH600519")})
	if err != nil || len(symFeedRes.Items) != 1 || symFeedRes.Items[0].PublicationID != "7001" || symFeedRes.NextPageToken != "2" || symFeedRes.Items[0].Extras["xueqiu.symbol_name"] != "贵州茅台" {
		t.Fatalf("expected symbol search.json fallback for SubjectFeed(SH600519), got res=%+v err=%v", symFeedRes, err)
	}
	extrasRes, err := cp.ListContent(ctx, provider.ListContentRequest{Extras: domain.Extras{"xueqiu.symbol": "SH600519"}})
	if err != nil || len(extrasRes.Items) != 1 || extrasRes.Items[0].PublicationID != "7001" {
		t.Fatalf("expected Extras[xueqiu.symbol] routing, got res=%+v err=%v", extrasRes, err)
	}

	// 6. Unauthenticated public symbol/search/status fallback works even when /hq returns EdgeOne WAF HTML.
	anonDrv, err := NewFactory(WithHTTPClient(srv.Client())).NewDriver(ctx, provider.AccountConfig{
		AccountID: "xq-feed-anon-waf",
		Config: map[string]any{
			"api_base_url":             srv.URL,
			"web_base_url":             srv.URL,
			"allow_anonymous_fallback": true,
		},
	}, provider.HostServices{})
	if err != nil {
		t.Fatal(err)
	}
	if err := anonDrv.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = anonDrv.Stop(ctx) }()
	stockMode = "waf_pub"
	pubRes, err := anonDrv.(provider.ContentPort).ListContent(ctx, provider.ListContentRequest{Target: domain.SymbolSubject("SH600519")})
	if err != nil || !hitPubSearch || len(pubRes.Items) != 1 || pubRes.Items[0].PublicationID != "7002" {
		t.Fatalf("expected unauthenticated symbol/search/status fallback under /hq WAF, hit=%v res=%+v err=%v", hitPubSearch, pubRes, err)
	}
}

func TestXueqiuWave2Fixes(t *testing.T) {
	ctx := context.Background()
	var (
		hitHot       bool
		hitFollowers bool
		rejectAuth   bool
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/hq" || r.URL.Path == "/" {
			http.SetCookie(w, &http.Cookie{Name: "xq_a_token", Value: "anon-tok"})
			w.WriteHeader(http.StatusOK)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/statuses/hot/listV2.json":
			hitHot = true
			_, _ = w.Write([]byte(`{"items":[{"original_status":{"id":1001,"user_id":12345,"text":"Hot feed fallback"}}]}`))
		case "/statuses/show.json":
			_, _ = w.Write([]byte(`{"id":1001,"user_id":12345,"title":"Moutai Note","text":"<p>Body</p>","like_count":12,"reply_count":3,"retweet_count":1,"fav_count":5,"view_count":99}`))
		case "/statuses/original/show.json", "/user/show.json":
			if rejectAuth || strings.Contains(r.Header.Get("Cookie"), "bad_tok") {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"error_code":"400016","error_description":"invalid token"}`))
				return
			}
			if r.URL.Path == "/user/show.json" {
				_, _ = w.Write([]byte(`{"id":12345,"screen_name":"ValueInvestor"}`))
				return
			}
			_, _ = w.Write([]byte(`{"user":{"id":12345,"screen_name":"ValueInvestor","followers_count":100,"friends_count":20}}`))
		case "/friendships/followers.json":
			hitFollowers = true
			_, _ = w.Write([]byte(`{"followers":[{"id":777,"screen_name":"FanUser"}]}`))
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	defer srv.Close()

	// 1. Guest read-only ListEntities(SubjectUser|SubjectSymbol) empty query and ListContent(home).
	guestDrv, err := NewFactory(WithHTTPClient(srv.Client())).NewDriver(ctx, provider.AccountConfig{
		AccountID: "xq-guest-w2",
		Config: map[string]any{
			"api_base_url":             srv.URL,
			"web_base_url":             srv.URL,
			"allow_anonymous_fallback": true,
		},
	}, provider.HostServices{})
	if err != nil {
		t.Fatal(err)
	}
	if err := guestDrv.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = guestDrv.Stop(ctx) }()

	if res, err := guestDrv.(provider.EntityPort).ListEntities(ctx, provider.ListEntitiesRequest{Kind: domain.SubjectUser}); err != nil || len(res.Entities) != 0 {
		t.Fatalf("guest ListEntities(user, '') = %+v err=%v, want empty nil err", res, err)
	}
	if res, err := guestDrv.(provider.EntityPort).ListEntities(ctx, provider.ListEntitiesRequest{Kind: domain.SubjectSymbol}); err != nil || len(res.Entities) != 0 {
		t.Fatalf("guest ListEntities(symbol, '') = %+v err=%v, want empty nil err", res, err)
	}
	homeRes, err := guestDrv.(provider.ContentPort).ListContent(ctx, provider.ListContentRequest{Target: domain.FeedSubject("home")})
	if err != nil || !hitHot || len(homeRes.Items) != 1 || homeRes.Items[0].PublicationID != "1001" {
		t.Fatalf("guest ListContent(home) = %+v hitHot=%v err=%v", homeRes, hitHot, err)
	}

	// 2. GetMetrics(Publication) populates favorites and views.
	metrics, err := guestDrv.(provider.InsightPort).GetMetrics(ctx, provider.GetMetricsRequest{
		Subject: domain.PublicationSubject("1001", ""),
	})
	if err != nil {
		t.Fatalf("GetMetrics(Publication) failed: %v", err)
	}
	if metrics.Counters["favorites"] != 5 || metrics.Counters["views"] != 99 {
		t.Fatalf("expected favorites=5 views=99, got %+v", metrics.Counters)
	}

	// 3. Invalid SubmitAuth before mutation (missing login flags) and after failed GetOwnProfile rollback.
	ch, err := guestDrv.(provider.AuthPort).StartAuth(ctx, provider.StartAuthRequest{Method: domain.AuthMethodTicket})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := guestDrv.(provider.AuthPort).SubmitAuth(ctx, domain.AuthSubmission{
		SessionID: ch.SessionID,
		Kind:      domain.AuthStepKindTicket,
		Secret:    "xq_a_token=only_anon",
	}); !errors.Is(err, domain.ErrAuthRequired) {
		t.Fatalf("expected ErrAuthRequired for cookie without login flags, got %v", err)
	}
	rejectAuth = true
	if _, err := guestDrv.(provider.AuthPort).SubmitAuth(ctx, domain.AuthSubmission{
		SessionID: ch.SessionID,
		Kind:      domain.AuthStepKindTicket,
		Secret:    "xq_a_token=bad_tok; xq_is_login=1; u=99999",
	}); !errors.Is(err, domain.ErrAuthRequired) {
		t.Fatalf("expected ErrAuthRequired for rejected cookie, got %v", err)
	}
	if h := guestDrv.Health(ctx); h.SessionTier != domain.SessionTierGuestReadOnly {
		t.Fatalf("expected rollback to guest_readonly, got %+v", h)
	}
	if gotCh, err := guestDrv.(provider.AuthPort).GetAuth(ctx, ch.SessionID); err != nil || gotCh.Kind != domain.AuthStepKindTicket {
		t.Fatalf("expected authMgr session not preempted on failure, got %+v err=%v", gotCh, err)
	}

	// 4. Authenticated ListEntities(SubjectSelf), ListRelations(RelationKindFollower), and rollback preserving previous authed state.
	rejectAuth = false
	if _, err := guestDrv.(provider.AuthPort).SubmitAuth(ctx, domain.AuthSubmission{
		SessionID: ch.SessionID,
		Kind:      domain.AuthStepKindTicket,
		Secret:    "xq_a_token=good_tok; xq_is_login=1; u=12345",
	}); err != nil {
		t.Fatalf("valid SubmitAuth failed: %v", err)
	}
	selfList, err := guestDrv.(provider.EntityPort).ListEntities(ctx, provider.ListEntitiesRequest{Kind: domain.SubjectSelf})
	if err != nil || len(selfList.Entities) != 1 || selfList.Entities[0].Subject.Kind != domain.SubjectSelf {
		t.Fatalf("ListEntities(SubjectSelf) = %+v err=%v", selfList, err)
	}
	followers, err := guestDrv.(provider.RelationPort).ListRelations(ctx, provider.ListRelationsRequest{Kind: domain.RelationKindFollower})
	if err != nil || !hitFollowers || len(followers.Edges) != 1 || followers.Edges[0].Kind != domain.RelationKindFollower {
		t.Fatalf("ListRelations(Follower) = %+v hit=%v err=%v", followers, hitFollowers, err)
	}
	// Rollback from authenticated to previous authenticated cookie on bad upgrade.
	if _, err := guestDrv.(provider.AuthPort).SubmitAuth(ctx, domain.AuthSubmission{
		Kind:   domain.AuthStepKindTicket,
		Secret: "xq_a_token=bad_tok; xq_is_login=1; u=99999",
	}); !errors.Is(err, domain.ErrAuthRequired) {
		t.Fatalf("expected ErrAuthRequired on bad re-auth, got %v", err)
	}
	if guestDrv.Health(ctx).SessionTier != domain.SessionTierAuthenticated || guestDrv.(*Driver).transport.SelfUserID() != "12345" {
		t.Fatalf("expected previous authenticated state preserved, health=%+v selfID=%q", guestDrv.Health(ctx), guestDrv.(*Driver).transport.SelfUserID())
	}

	// 5. stock_base_url present in configSchema & context cancellation preserved.
	if !strings.Contains(string(NewFactory().Descriptor().ConfigSchema), `"stock_base_url"`) {
		t.Fatalf("expected stock_base_url in configSchema")
	}
	if !errors.Is(wrapTransportError("op", context.Canceled), context.Canceled) {
		t.Fatalf("expected context.Canceled preserved")
	}
	if !errors.Is(wrapTransportError("op", context.DeadlineExceeded), context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded preserved")
	}

	// 6. DownloadMedia sends Referer header.
	var gotReferer string
	mediaSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotReferer = r.Header.Get("Referer")
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write([]byte("img-bytes"))
	}))
	defer mediaSrv.Close()
	rc, _, err := guestDrv.(provider.MediaPort).DownloadMedia(ctx, domain.MediaRef{RemoteURL: mediaSrv.URL + "/a.png"})
	if err != nil {
		t.Fatalf("DownloadMedia failed: %v", err)
	}
	_ = rc.Close()
	if gotReferer != srv.URL+"/" {
		t.Fatalf("expected Referer %q on DownloadMedia, got %q", srv.URL+"/", gotReferer)
	}
}
