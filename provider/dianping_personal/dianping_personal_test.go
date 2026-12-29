package dianpingpersonal

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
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
	if desc.StaticCaps.Len() != 20 {
		t.Fatalf("StaticCaps len = %d, want 20 (%v)", desc.StaticCaps.Len(), desc.StaticCaps.Strings())
	}
	if !desc.StaticCaps.Has(capability.RuntimePrivateWeb) {
		t.Fatalf("expected runtime.private_web")
	}
	secrets := provider.SecretFieldNames(desc.ConfigSchema)
	if !secrets["cookie"] || !secrets["data_gateway_api_key"] {
		t.Fatalf("expected cookie and data_gateway_api_key marked secret: %v", secrets)
	}
}

func TestDianpingTCK(t *testing.T) {
	now := time.Date(2026, 12, 28, 4, 0, 0, 0, time.UTC)
	societytest.RunProviderTCK(t, societytest.TCKOptions{
		Factory: NewFactory(),
		AccountConfig: provider.AccountConfig{
			AccountID:    "dp-acc-1",
			ProviderType: ProviderType,
			Platform:     Platform,
			WriteEnabled: true,
			Config: map[string]any{
				"use_in_memory_transport": true,
				"cookie":                  "dper=ok; ll=123",
				"member_id":               "88001001",
				"watch_users":             []string{"88002002"},
			},
		},
		AuthMethod: "code",
		AuthCode:   "dper=refreshed; ll=456",
		ContentID:  "G123456",
		ContactID:  "88002002",
		Now:        func() time.Time { return now },
	})
}

func TestDianpingHTTPWireRedirectsGatewayAndMedia(t *testing.T) {
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer gw-secret" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.Path == "/dianping/user_feeds" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{
					"list": []map[string]any{
						{"feedId": "9001", "feedType": 1101, "title": "打卡", "content": "周末打卡 \uE123", "star": 50, "shopId": "G9", "addTime": 1735300000},
						{"feedId": "9002", "feedType": 4208, "title": "攻略", "content": "咖啡攻略", "star": 45, "shopId": "G10", "addTime": 1735300100},
					},
				},
			})
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer gateway.Close()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/mlogin/smslogin":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("<html>login</html>"))
		case "/verify/yoda":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("<html>verify.meituan.com yoda</html>"))
		case "/error/error_page":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("<html>not found</html>"))
		case "/member/ajax/NobleUserFeeds":
			switch r.URL.Query().Get("memberId") {
			case "redirect-login":
				http.Redirect(w, r, "/mlogin/smslogin", http.StatusFound)
			case "redirect-yoda":
				http.Redirect(w, r, "/verify/yoda", http.StatusFound)
			case "redirect-error":
				http.Redirect(w, r, "/error/error_page", http.StatusFound)
			case "null-data":
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"code":0,"msg":null,"data":null}`))
			case "gateway-fallback":
				http.Redirect(w, r, "/verify/yoda", http.StatusFound)
			default:
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{
					"code": 0,
					"data": map[string]any{
						"list": []map[string]any{
							{"feedId": "101", "feedType": 101, "title": "Review", "content": "口味\uE001不错", "star": 50, "shopId": "G1", "addTime": 1735300000},
						},
					},
				})
			}
		case "/ajax/json/shopDynamic/allReview":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"reviews": []map[string]any{
					{"reviewId": "r1", "userId": "u1", "userNickName": "Alice", "reviewBody": "很\uE321好吃", "star": 50, "addTime": 1735300000},
				},
			})
		case "/ajax/json/shopDynamic/reviewAndStar":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"shopName": "Test Shop", "shopPower": 45, "reviewCount": 321, "avgPrice": 99,
			})
		case "/img/test.jpg":
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write([]byte("fake-jpeg-bytes"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	ctx := context.Background()
	trNoGW := NewHTTPTransport(Config{
		WebBaseURL:    srv.URL,
		MobileBaseURL: srv.URL,
		Cookie:        "dper=123",
	}, srv.Client(), time.Now)

	if _, _, err := trNoGW.ListUserFeeds(ctx, "redirect-login", "", 10, ""); !errors.Is(err, domain.ErrAuthRequired) || domain.IsRetryable(err) {
		t.Fatalf("redirect-login err = %v, want non-retryable ErrAuthRequired", err)
	}
	if _, _, err := trNoGW.ListUserFeeds(ctx, "redirect-yoda", "", 10, ""); !errors.Is(err, domain.ErrPermissionDenied) || domain.IsRetryable(err) {
		t.Fatalf("redirect-yoda err = %v, want non-retryable ErrPermissionDenied", err)
	}
	if _, _, err := trNoGW.ListUserFeeds(ctx, "redirect-error", "", 10, ""); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("redirect-error err = %v, want ErrNotFound", err)
	}
	if _, _, err := trNoGW.ListUserFeeds(ctx, "null-data", "", 10, ""); !errors.Is(err, domain.ErrAuthRequired) {
		t.Fatalf("null-data err = %v, want ErrAuthRequired", err)
	}

	// PUA detection in reviews & feeds.
	feeds, _, err := trNoGW.ListUserFeeds(ctx, "ok", "", 10, "")
	if err != nil || len(feeds) != 1 || feeds[0].Extras["dianping.text_obfuscated"] != true {
		t.Fatalf("ListUserFeeds PUA check failed: %+v err=%v", feeds, err)
	}
	if feeds[0].Extras["dianping.star"] != float64(5.0) {
		t.Fatalf("expected star=5.0, got %v", feeds[0].Extras["dianping.star"])
	}
	revs, _, err := trNoGW.ListShopReviews(ctx, "G1", 10, "")
	if err != nil || len(revs) != 1 || revs[0].Extras["dianping.text_obfuscated"] != true {
		t.Fatalf("ListShopReviews PUA check failed: %+v err=%v", revs, err)
	}
	snap, err := trNoGW.GetShopMetrics(ctx, "G1")
	if err != nil || snap.Counters["review_count"] != 321 || snap.Counters["star"] != 4.5 {
		t.Fatalf("GetShopMetrics = %+v err=%v", snap, err)
	}

	// Direct MediaPort download & resolve unit tests (RunMediaSuite skips when MediaUpload absent).
	ref, err := trNoGW.ResolveMediaRef(ctx, domain.MediaRef{RemoteURL: srv.URL + "/img/test.jpg", MimeType: "image/jpeg"})
	if err != nil || ref.RemoteURL == "" {
		t.Fatalf("ResolveMediaRef = %+v err=%v", ref, err)
	}
	rc, meta, err := trNoGW.DownloadMedia(ctx, ref)
	if err != nil {
		t.Fatalf("DownloadMedia: %v", err)
	}
	defer rc.Close()
	data, _ := io.ReadAll(rc)
	if string(data) != "fake-jpeg-bytes" || meta.SizeBytes != int64(len("fake-jpeg-bytes")) || !strings.HasPrefix(meta.MimeType, "image/jpeg") {
		t.Fatalf("DownloadMedia got %q meta=%+v", data, meta)
	}

	// Optional data_gateway_url fallback on yoda challenge.
	trGW := NewHTTPTransport(Config{
		WebBaseURL:        srv.URL,
		MobileBaseURL:     srv.URL,
		DataGatewayURL:    gateway.URL,
		DataGatewayAPIKey: "gw-secret",
		Cookie:            "dper=123",
	}, srv.Client(), time.Now)
	gwFeeds, _, err := trGW.ListUserFeeds(ctx, "gateway-fallback", "", 10, "")
	if err != nil || len(gwFeeds) != 2 {
		t.Fatalf("gateway fallback ListUserFeeds = %+v err=%v", gwFeeds, err)
	}
	if gwFeeds[0].Kind != domain.ContentKindMoment || gwFeeds[0].Extras["dianping.text_obfuscated"] != true {
		t.Fatalf("expected checkin feed 1101 with text_obfuscated=true, got %+v", gwFeeds[0])
	}
	if gwFeeds[1].Kind != domain.ContentKindArticle {
		t.Fatalf("expected guide feed 4208 mapped to article, got %+v", gwFeeds[1])
	}
}

func TestDianpingSubscriptionPollerAndNoLeak(t *testing.T) {
	now := time.Date(2026, 12, 28, 4, 0, 0, 0, time.UTC)
	mem := NewMemoryTransport(func() time.Time { return now })
	ctx := context.Background()

	drv, err := NewFactory(WithTransport(mem)).NewDriver(ctx, provider.AccountConfig{
		AccountID:    "dp-poll",
		ProviderType: ProviderType,
		Platform:     Platform,
		WriteEnabled: false,
		Config: map[string]any{
			"watch_users":           []string{"88002002"},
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
	time.Sleep(50 * time.Millisecond)

	// No baseline spam.
	select {
	case ev := <-d.Events():
		t.Fatalf("unexpected baseline event: %+v", ev)
	default:
	}

	mem.SeedFeed(domain.Publication{
		PublicationID: "4100000050",
		AuthorID:      "88002002",
		AuthorName:    "点评美食家林夕",
		Title:         "新店打卡",
		Body:          "环境很好",
		PublishedAt:   now.Add(time.Minute),
	})
	d.poller.pollOnce(ctx)

	select {
	case ev := <-d.Events():
		if ev.Topic != domain.EventTopicInboundPublication || ev.Publication == nil || ev.Publication.PublicationID != "4100000050" {
			t.Fatalf("unexpected polled event: %+v", ev)
		}
	case <-time.After(time.Second):
		t.Fatalf("timed out waiting for Dianping polled publication")
	}
	if err := d.Stop(ctx); err != nil {
		t.Fatalf("Stop: %v", err)
	}
}

func TestDianpingEmptyAuthorIDAndDynamicPoller(t *testing.T) {
	now := time.Date(2026, 12, 28, 4, 0, 0, 0, time.UTC)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/member/ajax/NobleUserFeeds":
			mid := r.URL.Query().Get("memberId")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{
					"list": []map[string]any{
						{"feedId": "f-" + mid, "feedType": 1101, "title": "Feed " + mid, "content": "ok", "addTime": now.Unix()},
					},
				},
			})
		case "/member/ajax/follow":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	ctx := context.Background()
	tr := NewHTTPTransport(Config{WebBaseURL: srv.URL, MobileBaseURL: srv.URL, Cookie: "dper=123"}, srv.Client(), func() time.Time { return now })
	drv, err := NewFactory(WithTransport(tr)).NewDriver(ctx, provider.AccountConfig{
		AccountID:    "dp-agg",
		ProviderType: ProviderType,
		Platform:     Platform,
		Config: map[string]any{
			"cookie":                "dper=123",
			"poll_interval_seconds": 1,
		},
	}, provider.HostServices{Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	d := drv.(*Driver)
	if err := d.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer d.Stop(ctx)

	// Empty watch_users + empty AuthorID + empty MemberID returns empty list instead of ErrInvalidArgument.
	res, err := d.ListFeed(ctx, provider.ListFeedRequest{PageSize: 10})
	if err != nil || len(res.Items) != 0 {
		t.Fatalf("expected empty aggregated feed, got %+v err=%v", res, err)
	}

	// Dynamic Follow starts poller and populates watched feed aggregation.
	if _, err := d.HandleSubscription(ctx, provider.HandleSubscriptionRequest{
		Action:    domain.SubscriptionActionFollow,
		TargetRef: "88002002",
	}); err != nil {
		t.Fatalf("HandleSubscription(follow): %v", err)
	}
	d.mu.RLock()
	pollStarted := d.pollCancel != nil
	d.mu.RUnlock()
	if !pollStarted {
		t.Fatal("expected HandleSubscription(follow) to start poller when poll_interval_seconds > 0")
	}
	res, err = d.ListFeed(ctx, provider.ListFeedRequest{PageSize: 10})
	if err != nil || len(res.Items) != 1 || res.Items[0].PublicationID != "f-88002002" {
		t.Fatalf("expected aggregated watched feed [f-88002002], got %+v err=%v", res, err)
	}
}

func TestDianpingGatewayReadOnlyAndHotUpgrade(t *testing.T) {
	now := time.Date(2026, 12, 28, 4, 0, 0, 0, time.UTC)
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0})
	}))
	defer gw.Close()

	mem := NewMemoryTransport(func() time.Time { return now })
	ctx := context.Background()
	_ = mem.ClearCookie(ctx)
	mem.setSelfID("")

	drv, err := NewFactory(WithTransport(mem)).NewDriver(ctx, provider.AccountConfig{
		AccountID:    "dp-gw-ro",
		ProviderType: ProviderType,
		Platform:     Platform,
		WriteEnabled: true,
		Config: map[string]any{
			"data_gateway_url": gw.URL,
		},
	}, provider.HostServices{Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	d := drv.(*Driver)
	if err := d.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer d.Stop(ctx)

	health := d.Health(ctx)
	if health.Status != domain.AccountStatusOnline || health.Details["session_mode"] != "gateway_read_only" {
		t.Fatalf("unexpected gateway health: %+v", health)
	}
	rep := d.ResolveCapabilities(ctx)
	if rep.ActiveCaps.Len() != 12 {
		t.Fatalf("gateway_read_only without member_id ActiveCaps = %d, want 12 (%v)", rep.ActiveCaps.Len(), rep.ActiveCaps.Strings())
	}
	if rep.ActiveCaps.Has(capability.ProfileRead) || rep.ActiveCaps.Has(capability.AnalyticsAccount) || rep.ActiveCaps.Has(capability.CollectionRead) {
		t.Fatalf("expected self-read caps disabled without member_id: %v", rep.ActiveCaps.Strings())
	}
	if !rep.ActiveCaps.Has(capability.FeedArticleRead) || rep.ActiveCaps.Has(capability.EngageCommentsReply) {
		t.Fatalf("unexpected gateway capability gating: %v", rep.ActiveCaps.Strings())
	}
	if _, err := d.ReplyComment(ctx, provider.ReplyCommentRequest{ContentID: "G123456", Text: "hi"}); !errors.Is(err, domain.ErrAuthRequired) {
		t.Fatalf("expected ErrAuthRequired in gateway read-only mode, got %v", err)
	}
	if _, err := d.ReadArticle(ctx, provider.ReadArticleRequest{SourceID: "4100000002"}); err != nil {
		t.Fatalf("expected ReadArticle available in gateway read-only mode, got %v", err)
	}

	// Gateway-only mode with member_id enables ProfileRead, AnalyticsAccount, and CollectionRead (15 caps).
	memWithID := NewMemoryTransport(func() time.Time { return now })
	_ = memWithID.ClearCookie(ctx)
	drvWithID, err := NewFactory(WithTransport(memWithID)).NewDriver(ctx, provider.AccountConfig{
		AccountID:    "dp-gw-ro-id",
		ProviderType: ProviderType,
		Platform:     Platform,
		WriteEnabled: true,
		Config: map[string]any{
			"data_gateway_url": gw.URL,
			"member_id":        "88001001",
		},
	}, provider.HostServices{Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	if err := drvWithID.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer drvWithID.Stop(ctx)
	if repID := drvWithID.ResolveCapabilities(ctx); repID.ActiveCaps.Len() != 15 {
		t.Fatalf("gateway_read_only with member_id ActiveCaps = %d, want 15 (%v)", repID.ActiveCaps.Len(), repID.ActiveCaps.Strings())
	}

	// Hot-upgrade via SubmitAuth activates all 20 capabilities.
	ch, err := d.StartAuth(ctx, provider.StartAuthRequest{Method: "code"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.SubmitAuth(ctx, domain.AuthSubmission{SessionID: ch.SessionID, Secret: "dper=fresh-token"}); err != nil {
		t.Fatal(err)
	}
	if h := d.Health(ctx); h.Details["session_mode"] != "authenticated" {
		t.Fatalf("expected authenticated mode after SubmitAuth, got %+v", h)
	}
	if rep := d.ResolveCapabilities(ctx); rep.ActiveCaps.Len() != 20 {
		t.Fatalf("authenticated ActiveCaps = %d, want 20 (%v)", rep.ActiveCaps.Len(), rep.ActiveCaps.Strings())
	}
	if _, err := d.ReplyComment(ctx, provider.ReplyCommentRequest{ContentID: "G123456", Text: "nice"}); err != nil {
		t.Fatalf("ReplyComment after upgrade: %v", err)
	}

	// Logout returns to gateway_read_only without dropping gateway access.
	if err := d.Logout(ctx); err != nil {
		t.Fatal(err)
	}
	if h := d.Health(ctx); h.Details["session_mode"] != "gateway_read_only" {
		t.Fatalf("expected gateway_read_only after Logout, got %+v", h)
	}
	if rep := d.ResolveCapabilities(ctx); rep.ActiveCaps.Len() != 12 {
		t.Fatalf("post-logout ActiveCaps without member_id = %d, want 12", rep.ActiveCaps.Len())
	}
}

func TestDianpingNewEndpointsWire(t *testing.T) {
	now := time.Date(2026, 12, 28, 4, 0, 0, 0, time.UTC)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/search/ajax/member":
			if r.URL.Query().Get("keyword") != "coffee" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{
					"list": []map[string]any{{"memberId": "77001", "nickName": "Coffee Hunter", "vipLevel": 6}},
				},
			})
		case "/review/ajax/addComment":
			_ = r.ParseForm()
			if r.FormValue("contentId") != "G1" || r.FormValue("content") != "great" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"commentId": "cmt-55", "addTime": now.Unix()}})
		case "/review/ajax/deleteComment":
			_ = r.ParseForm()
			if r.FormValue("commentId") != "cmt-55" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0})
		case "/review/ajax/flower":
			_ = r.ParseForm()
			if r.FormValue("contentId") != "G1" || r.FormValue("commentId") != "cmt-55" || r.FormValue("action") != "1" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0})
		case "/member/ajax/updateProfile":
			_ = r.ParseForm()
			if r.FormValue("nickName") != "NewName" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"memberId": "88001", "nickName": "NewName", "userDesc": "Updated"}})
		case "/member/ajax/feedDetail":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{"feedId": "f1", "feedType": 4208, "title": "Guide", "content": "Pua \uE100 body", "addTime": now.Unix()},
			})
		case "/member/ajax/addFavorShop":
			_ = r.ParseForm()
			if r.FormValue("shopId") != "G1" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"shopId": "G1", "shopName": "Cafe One"}})
		case "/member/ajax/delFavorShop":
			_ = r.ParseForm()
			if r.FormValue("shopId") != "G1" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0})
		case "/member/ajax/favorTags":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"list": []map[string]any{{"tagId": "t1", "name": "Coffee", "count": 3}}}})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	ctx := context.Background()
	tr := NewHTTPTransport(Config{WebBaseURL: srv.URL, MobileBaseURL: srv.URL, Cookie: "dper=1", MemberID: "88001"}, srv.Client(), func() time.Time { return now })
	members, err := tr.SearchMembers(ctx, "coffee", 10)
	if err != nil || len(members) != 1 || members[0].ContactID != "77001" {
		t.Fatalf("SearchMembers = %+v err=%v", members, err)
	}
	cmt, err := tr.ReplyReview(ctx, "G1", "", "great")
	if err != nil || cmt.CommentID != "cmt-55" {
		t.Fatalf("ReplyReview = %+v err=%v", cmt, err)
	}
	if ok, err := tr.SetReaction(ctx, "G1", "cmt-55", "like", true); err != nil || !ok {
		t.Fatalf("SetReaction = %v err=%v", ok, err)
	}
	if err := tr.DeleteReviewComment(ctx, "G1", "cmt-55"); err != nil {
		t.Fatalf("DeleteReviewComment: %v", err)
	}
	prof, err := tr.UpdateOwnProfile(ctx, "NewName", "Updated", "")
	if err != nil || prof.DisplayName != "NewName" {
		t.Fatalf("UpdateOwnProfile = %+v err=%v", prof, err)
	}
	art, err := tr.ReadArticle(ctx, "f1")
	if err != nil || art.Extras["dianping.text_obfuscated"] != true {
		t.Fatalf("ReadArticle = %+v err=%v", art, err)
	}
	saved, err := tr.SaveCollection(ctx, domain.CollectionItem{SourceID: "G1", Title: "Cafe One"})
	if err != nil || saved.ItemID != "G1" {
		t.Fatalf("SaveCollection = %+v err=%v", saved, err)
	}
	tags, err := tr.ListCollectionTags(ctx)
	if err != nil || len(tags) != 1 || tags[0].Name != "Coffee" {
		t.Fatalf("ListCollectionTags = %+v err=%v", tags, err)
	}
	if err := tr.DeleteCollection(ctx, "G1"); err != nil {
		t.Fatalf("DeleteCollection: %v", err)
	}
}

func TestDianpingShopWatchPolling(t *testing.T) {
	now := time.Date(2026, 12, 28, 4, 0, 0, 0, time.UTC)
	mem := NewMemoryTransport(func() time.Time { return now })
	ctx := context.Background()
	drv, err := NewFactory(WithTransport(mem)).NewDriver(ctx, provider.AccountConfig{
		AccountID:    "dp-shop-poll",
		ProviderType: ProviderType,
		Platform:     Platform,
		Config: map[string]any{
			"watch_shops":           []string{"G123456"},
			"poll_interval_seconds": 1,
		},
	}, provider.HostServices{Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	d := drv.(*Driver)
	if err := d.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer d.Stop(ctx)
	time.Sleep(50 * time.Millisecond)

	if _, err := mem.ReplyReview(ctx, "G123456", "", "brand new shop review"); err != nil {
		t.Fatal(err)
	}
	d.poller.pollOnce(ctx)
	select {
	case ev := <-d.Events():
		if ev.Topic != domain.EventTopicInboundPublication || ev.Publication == nil || ev.Publication.Extras["dianping.shop_id"] != "G123456" {
			t.Fatalf("unexpected shop review event: %+v", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for watch_shops polled review event")
	}
}

type aggregateTransport struct {
	Transport
	allFail bool
}

func (t *aggregateTransport) SelfMemberID() string { return "" }
func (t *aggregateTransport) HasSession() bool     { return true }
func (t *aggregateTransport) ListUserFeeds(_ context.Context, id, _ string, _ int32, _ string) ([]domain.Publication, string, error) {
	if t.allFail || id == "222" {
		return nil, "", domain.ErrRateLimited
	}
	return []domain.Publication{{PublicationID: "test"}}, "", nil
}
func TestAggregatePartialAndAllFailed(t *testing.T) {
	ctx := context.Background()
	tr := &aggregateTransport{Transport: NewMemoryTransport(time.Now)}
	drv, err := NewFactory(WithTransport(tr)).NewDriver(ctx, provider.AccountConfig{AccountID: "test", Config: map[string]any{"watch_users": []string{"111", "222"}}}, provider.HostServices{})
	if err != nil {
		t.Fatal(err)
	}
	if err := drv.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer drv.Stop(ctx)
	port, _ := provider.As[provider.FeedPort](drv)
	r, err := port.ListFeed(ctx, provider.ListFeedRequest{})
	if err != nil || !r.Partial || len(r.Items) != 1 || len(r.Failures) != 1 || r.Failures[0].TargetID != "222" {
		t.Fatal(r, err)
	}
	tr.allFail = true
	if _, err = port.ListFeed(ctx, provider.ListFeedRequest{}); !errors.Is(err, domain.ErrRateLimited) {
		t.Fatal(err)
	}
}

func TestDianpingSearchKeywordHippoNoFalseCaptcha(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/search/ajax/member" && r.URL.Query().Get("keyword") == "hippo" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{
					"list": []map[string]any{{"memberId": "901", "nickName": "HippoFan"}},
				},
			})
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	tr := NewHTTPTransport(Config{WebBaseURL: srv.URL, MobileBaseURL: srv.URL, Cookie: "dper=1"}, srv.Client(), time.Now)
	members, err := tr.SearchMembers(context.Background(), "hippo", 10)
	if err != nil || len(members) != 1 || members[0].ContactID != "901" {
		t.Fatalf("expected keyword=hippo search to succeed without false captcha, got %+v err=%v", members, err)
	}
}

func TestDianpingAPICodeErrorCheck(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":401,"msg":"not logged in"}`))
	}))
	defer srv.Close()

	tr := NewHTTPTransport(Config{WebBaseURL: srv.URL, MobileBaseURL: srv.URL, Cookie: "dper=stale"}, srv.Client(), time.Now)
	if _, err := tr.ReplyReview(context.Background(), "G1", "", "hello"); !errors.Is(err, domain.ErrAuthRequired) {
		t.Fatalf("expected HTTP 200 code=401 to return ErrAuthRequired, got %v", err)
	}
}
