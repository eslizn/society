package dianpingpersonal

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

func newMockDianpingServer(t *testing.T, mu *sync.Mutex, seen map[string]bool) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if mu != nil && seen != nil {
			mu.Lock()
			seen[r.URL.Path] = true
			mu.Unlock()
		}
		if r.URL.Path == "/yoda/verify" {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`<html>yoda verification</html>`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/member/ajax/memberInfo", "/dianping/member":
			_, _ = w.Write([]byte(`{"code":200,"data":{"memberId":"m1","nickName":"Foodie","vipLevel":5,"reviewCount":12,"checkinCount":3,"fansCount":88}}`))
		case "/search/ajax/member", "/dianping/search_members":
			_, _ = w.Write([]byte(`{"code":200,"data":{"list":[{"memberId":"m2","nickName":"Critic"}]}}`))
		case "/member/ajax/NobleUserFeeds", "/dianping/user_feeds":
			_, _ = w.Write([]byte(`{"code":200,"data":{"list":[{"feedId":"feed-1","feedType":4208,"title":"Best Ramen","content":"Super tasty \uE123","shopId":"shop-1","shopName":"Ramen\uE001","star":50,"avgPrice":68,"userId":"m1","userNickName":"Foodie"}],"isEnd":true}}`))
		case "/member/ajax/feedDetail", "/dianping/feed":
			_, _ = w.Write([]byte(`{"code":200,"data":{"feedId":"feed-1","feedType":4208,"title":"Best Ramen","content":"Full review body","shopId":"shop-1","shopName":"Ramen","userId":"m1","userNickName":"Foodie"}}`))
		case "/ajax/json/shopDynamic/allReview", "/dianping/shop_reviews":
			_, _ = w.Write([]byte(`{"reviews":[{"reviewId":"rev-1","userId":"m2","userNickName":"Critic","reviewBody":"Great \uE100","star":45,"avgPrice":70,"flowerTotal":4}],"hasMore":false}`))
		case "/ajax/json/shopDynamic/reviewAndStar", "/dianping/shop_metrics":
			_, _ = w.Write([]byte(`{"shopName":"Ramen\uE001","shopPower":45,"reviewCount":120,"avgPrice":68,"tasteScore":9.1,"envScore":8.7,"serviceScore":8.9}`))
		case "/member/ajax/favorShops", "/dianping/collections":
			_, _ = w.Write([]byte(`{"code":200,"data":{"list":[{"shopId":"shop-1","shopName":"Ramen","address":"No.1 Road"}],"hasMore":false}}`))
		case "/member/ajax/favorTags", "/dianping/collection_tags":
			_, _ = w.Write([]byte(`{"code":200,"data":{"list":[{"tagId":"t1","name":"Lunch","count":2}]}}`))
		case "/member/ajax/follow", "/member/ajax/unfollow", "/review/ajax/flower", "/review/ajax/addComment":
			_, _ = w.Write([]byte(`{"code":200,"data":{"commentId":"cmt-1"}}`))
		default:
			_, _ = w.Write([]byte(`{"code":200,"data":{}}`))
		}
	}))
}

func TestDianpingTCKAuthenticated(t *testing.T) {
	srv := newMockDianpingServer(t, nil, nil)
	defer srv.Close()

	societytest.RunProviderTCK(t, societytest.TCKOptions{
		Factory: NewFactory(WithHTTPClient(srv.Client())),
		AccountConfig: provider.AccountConfig{
			AccountID: "dp-auth-1",
			Config: map[string]any{
				"cookie":          "dper=abc; ll=1",
				"member_id":       "m1",
				"web_base_url":    srv.URL,
				"mobile_base_url": srv.URL,
			},
		},
		ContentSubj: domain.PublicationSubject("feed-1", ""),
		ShopSubject: domain.ShopSubject("shop-1"),
		UserSubject: domain.UserSubject("m2"),
	})
}

func TestDianpingGatewayFallbackMemberIDGatingAndPUA(t *testing.T) {
	ctx := context.Background()
	var mu sync.Mutex
	seen := map[string]bool{}
	srv := newMockDianpingServer(t, &mu, seen)
	defer srv.Close()

	// Without member_id: 10 read-only caps (no EntityReadSelf/InsightMetricsAccount/CollectionRead).
	drvNoMem, err := NewFactory(WithHTTPClient(srv.Client())).NewDriver(ctx, provider.AccountConfig{
		AccountID: "dp-gw-nomem",
		Config: map[string]any{
			"web_base_url":     srv.URL,
			"mobile_base_url":  srv.URL,
			"data_gateway_url": srv.URL,
		},
	}, provider.HostServices{})
	if err != nil {
		t.Fatal(err)
	}
	if err := drvNoMem.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = drvNoMem.Stop(ctx) }()

	if h := drvNoMem.Health(ctx); h.Status != domain.AccountStatusOnline || h.SessionTier != domain.SessionTierGuestReadOnly {
		t.Fatalf("expected online+guest_readonly, got %+v", h)
	}
	repNoMem := drvNoMem.ResolveCapabilities(ctx)
	if repNoMem.Has(capability.EntityReadSelf) || repNoMem.Has(capability.CollectionRead) || repNoMem.Has(capability.PublishReviewShop) {
		t.Fatalf("unexpected caps without member_id: %v", repNoMem.ActiveCaps.Slice())
	}
	if !repNoMem.Has(capability.EntityReadShop) || !repNoMem.Has(capability.TagRead) || !repNoMem.Has(capability.InsightMetricsEntity) {
		t.Fatalf("missing shop/tag/metrics caps in gateway mode: %v", repNoMem.ActiveCaps.Slice())
	}

	// Verify PUA obfuscation flag on ShopFacet and Publication.
	shop, err := drvNoMem.(provider.EntityPort).GetEntity(ctx, provider.GetEntityRequest{Subject: domain.ShopSubject("shop-1")})
	if err != nil || shop.Shop == nil || !shop.Shop.Obfuscated {
		t.Fatalf("expected shop.Shop.Obfuscated=true, got %+v err=%v", shop, err)
	}
	reviews, err := drvNoMem.(provider.ContentPort).ListContent(ctx, provider.ListContentRequest{Target: domain.ShopSubject("shop-1")})
	if err != nil || len(reviews.Items) != 1 || reviews.Items[0].Kind != domain.ContentKindReview {
		t.Fatalf("ListContent(shop): %+v err=%v", reviews, err)
	}
	if obf, _ := reviews.Items[0].Extras.GetBool("dianping.text_obfuscated"); !obf {
		t.Fatalf("expected dianping.text_obfuscated=true on review, got %#v", reviews.Items[0].Extras)
	}

	// With member_id: also enables EntityReadSelf, InsightMetricsAccount, CollectionRead.
	drvMem, err := NewFactory(WithHTTPClient(srv.Client())).NewDriver(ctx, provider.AccountConfig{
		AccountID: "dp-gw-mem",
		Config: map[string]any{
			"member_id":        "m1",
			"web_base_url":     srv.URL,
			"mobile_base_url":  srv.URL,
			"data_gateway_url": srv.URL,
		},
	}, provider.HostServices{})
	if err != nil {
		t.Fatal(err)
	}
	if err := drvMem.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = drvMem.Stop(ctx) }()

	repMem := drvMem.ResolveCapabilities(ctx)
	if !repMem.Has(capability.EntityReadSelf) || !repMem.Has(capability.InsightMetricsAccount) || !repMem.Has(capability.CollectionRead) {
		t.Fatalf("expected account/collection read caps with member_id, got %v", repMem.ActiveCaps.Slice())
	}
	if _, err := drvMem.(provider.RelationPort).ListRelations(ctx, provider.ListRelationsRequest{}); !errors.Is(err, domain.ErrUnsupportedCapability) {
		t.Fatalf("expected ListRelations unsupported, got %v", err)
	}
	if _, err := drvMem.(provider.ContentPort).PublishContent(ctx, provider.PublishContentRequest{Kind: domain.ContentKindReview, Body: "hi"}); !errors.Is(err, domain.ErrUnsupportedCapability) {
		t.Fatalf("expected PublishContent unsupported, got %v", err)
	}
	if _, err := drvMem.(provider.RelationPort).ActRelation(ctx, provider.ActRelationRequest{Target: domain.ShopSubject("shop-1"), Action: domain.RelationActionFollow}); !errors.Is(err, domain.ErrAuthRequired) {
		t.Fatalf("expected ErrAuthRequired on unauthenticated ActRelation, got %v", err)
	}
}

func TestDianpingYodaChallengeMapping(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "allReview") {
			w.Header().Set("Location", "https://verify.meituan.com/v2/app/general_page")
			w.WriteHeader(http.StatusFound)
			return
		}
		w.WriteHeader(http.StatusForbidden)
	}))
	defer srv.Close()

	tr := NewHTTPTransport(Config{
		Cookie:        "dper=abc",
		WebBaseURL:    srv.URL,
		MobileBaseURL: srv.URL,
	}, srv.Client(), nil)
	if _, _, err := tr.ListShopReviews(context.Background(), "shop-1", 10, ""); !errors.Is(err, domain.ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied on yoda redirect, got %v", err)
	}
}

func TestDianpingWave2Fixes(t *testing.T) {
	ctx := context.Background()
	var (
		gotCollectionsMemberID string
		gotShopSearchPath      string
		gotShopSearchKeyword   string
		gotSavedShopID         string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/dianping/collections", "/member/ajax/favorShops":
			gotCollectionsMemberID = r.URL.Query().Get("memberId")
			_, _ = w.Write([]byte(`{"code":200,"data":{"list":[{"shopId":"shop-1","shopName":"Ramen","address":"No.1"}],"hasMore":false}}`))
		case "/dianping/search/shops":
			gotShopSearchPath = r.URL.Path
			gotShopSearchKeyword = r.URL.Query().Get("keyword")
			_, _ = w.Write([]byte(`{"code":200,"data":{"list":[{"shopId":"shop-9","shopName":"Noodle\uE001","shopPower":45,"reviewCount":42,"avgPrice":55,"address":"Main St"}],"hasMore":true}}`))
		case "/member/ajax/memberInfo", "/dianping/member":
			_, _ = w.Write([]byte(`{"code":200,"data":{"memberId":"m99","nickName":"Chef","vipLevel":4,"reviewCount":15,"checkinCount":7,"fansCount":200,"followCount":33}}`))
		case "/member/ajax/addFavorShop":
			_ = r.ParseForm()
			gotSavedShopID = r.Form.Get("shopId")
			_, _ = w.Write([]byte(`{"code":200,"data":{"shopId":"` + gotSavedShopID + `"}}`))
		default:
			if strings.HasPrefix(r.URL.Path, "/search/keyword/") {
				gotShopSearchPath = r.URL.Path
				gotShopSearchKeyword = r.URL.Query().Get("keyword")
				_, _ = w.Write([]byte(`{"code":200,"data":{"list":[{"shopId":"shop-10","shopName":"Tea","shopPower":50,"reviewCount":10,"avgPrice":30}],"hasMore":false}}`))
				return
			}
			_, _ = w.Write([]byte(`{"code":200,"data":{}}`))
		}
	}))
	defer srv.Close()

	var persistedPatch map[string]any
	var persistedClear []string
	drv, err := NewFactory(WithHTTPClient(srv.Client())).NewDriver(ctx, provider.AccountConfig{
		AccountID: "dp-w2",
		Config: map[string]any{
			"web_base_url":     srv.URL,
			"mobile_base_url":  srv.URL,
			"data_gateway_url": srv.URL,
		},
	}, provider.HostServices{
		PersistSessionConfig: func(_ context.Context, patch map[string]any, clearKeys []string) error {
			if patch != nil {
				persistedPatch = patch
			}
			if clearKeys != nil {
				persistedClear = clearKeys
			}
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

	// 1. Guest mode without member_id: ListContent(home) returns empty.
	homeRes, err := drv.(provider.ContentPort).ListContent(ctx, provider.ListContentRequest{Target: domain.FeedSubject("home")})
	if err != nil || len(homeRes.Items) != 0 {
		t.Fatalf("expected empty home feed in guest mode without member_id, got %+v err=%v", homeRes, err)
	}

	// 2. ListEntities(SubjectShop) hits gateway /dianping/search/shops and empty query returns empty.
	if empty, err := drv.(provider.EntityPort).ListEntities(ctx, provider.ListEntitiesRequest{Kind: domain.SubjectShop, Query: ""}); err != nil || len(empty.Entities) != 0 {
		t.Fatalf("expected empty shop search for empty query, got %+v err=%v", empty, err)
	}
	shops, err := drv.(provider.EntityPort).ListEntities(ctx, provider.ListEntitiesRequest{Kind: domain.SubjectShop, Query: "noodle"})
	if err != nil || gotShopSearchPath != "/dianping/search/shops" || gotShopSearchKeyword != "noodle" || len(shops.Entities) != 1 || shops.NextPageToken != "2" || !shops.Entities[0].Shop.Obfuscated {
		t.Fatalf("unexpected SearchShops result: path=%q kw=%q res=%+v err=%v", gotShopSearchPath, gotShopSearchKeyword, shops, err)
	}

	// 3. Invalid SubmitAuth cookie (empty dper= or unrelated key) rejected without mutating state.
	ch, err := drv.(provider.AuthPort).StartAuth(ctx, provider.StartAuthRequest{Method: domain.AuthMethodTicket})
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"dper=", "foo_dper=abc; unrelated=1"} {
		if _, err := drv.(provider.AuthPort).SubmitAuth(ctx, domain.AuthSubmission{
			SessionID: ch.SessionID,
			Kind:      domain.AuthStepKindTicket,
			Secret:    bad,
			Fields:    map[string]string{"member_id": "should-not-stick"},
		}); !errors.Is(err, domain.ErrAuthRequired) {
			t.Fatalf("expected ErrAuthRequired for bad cookie %q, got %v", bad, err)
		}
	}
	if drv.(*Driver).transport.SelfMemberID() != "" || drv.Health(ctx).SessionTier != domain.SessionTierGuestReadOnly {
		t.Fatalf("expected state unmutated after invalid SubmitAuth, selfID=%q health=%+v", drv.(*Driver).transport.SelfMemberID(), drv.Health(ctx))
	}
	if gotCh, err := drv.(provider.AuthPort).GetAuth(ctx, ch.SessionID); err != nil || gotCh.Kind != domain.AuthStepKindTicket {
		t.Fatalf("expected authMgr challenge preserved, got %+v err=%v", gotCh, err)
	}

	// 4. Valid SubmitAuth without member_id disables EntityReadSelf and InsightMetricsAccount.
	if _, err := drv.(provider.AuthPort).SubmitAuth(ctx, domain.AuthSubmission{
		SessionID: ch.SessionID,
		Kind:      domain.AuthStepKindTicket,
		Secret:    "dper=valid123",
	}); err != nil {
		t.Fatalf("SubmitAuth without member_id failed: %v", err)
	}
	repNoMid := drv.ResolveCapabilities(ctx)
	if repNoMid.Has(capability.EntityReadSelf) || repNoMid.Has(capability.InsightMetricsAccount) {
		t.Fatalf("expected EntityReadSelf and InsightMetricsAccount disabled without member_id, got %v", repNoMid.ActiveCaps.Slice())
	}

	// 5. SubmitAuth with member_id updates transport SelfMemberID, persists member_id, enables self caps, and sends memberId on ListCollections.
	if _, err := drv.(provider.AuthPort).SubmitAuth(ctx, domain.AuthSubmission{
		Kind:   domain.AuthStepKindTicket,
		Secret: "lxsdk_s=valid456",
		Fields: map[string]string{"member_id": "m99"},
	}); err != nil {
		t.Fatalf("SubmitAuth with member_id failed: %v", err)
	}
	if drv.(*Driver).transport.SelfMemberID() != "m99" || persistedPatch["member_id"] != "m99" {
		t.Fatalf("expected member_id=m99 updated and persisted, selfID=%q patch=%#v", drv.(*Driver).transport.SelfMemberID(), persistedPatch)
	}
	repMid := drv.ResolveCapabilities(ctx)
	if !repMid.Has(capability.EntityReadSelf) || !repMid.Has(capability.InsightMetricsAccount) {
		t.Fatalf("expected self caps enabled with member_id, got %v", repMid.ActiveCaps.Slice())
	}
	if _, err := drv.(provider.CollectionPort).ListCollections(ctx, provider.ListCollectionsRequest{}); err != nil || gotCollectionsMemberID != "m99" {
		t.Fatalf("expected memberId=m99 on ListCollections, got %q err=%v", gotCollectionsMemberID, err)
	}
	selfList, err := drv.(provider.EntityPort).ListEntities(ctx, provider.ListEntitiesRequest{Kind: domain.SubjectSelf})
	if err != nil || len(selfList.Entities) != 1 || selfList.Entities[0].Subject.Kind != domain.SubjectSelf {
		t.Fatalf("ListEntities(SubjectSelf) = %+v err=%v", selfList, err)
	}

	// 6. SaveCollection via Extras["dianping.shop_id"] when Source is nil.
	if _, err := drv.(provider.CollectionPort).SaveCollection(ctx, provider.SaveCollectionRequest{
		Extras: domain.Extras{"dianping.shop_id": "shop-77"},
	}); err != nil || gotSavedShopID != "shop-77" {
		t.Fatalf("SaveCollection via extra shop_id failed: got=%q err=%v", gotSavedShopID, err)
	}

	// 7. GetMetrics(SubjectUser) returns followers, following, reviews.
	um, err := drv.(provider.InsightPort).GetMetrics(ctx, provider.GetMetricsRequest{Subject: domain.UserSubject("m99")})
	if err != nil {
		t.Fatalf("GetMetrics(SubjectUser) failed: %v", err)
	}
	if um.Counters["followers"] != 200 || um.Counters["following"] != 33 || um.Counters["reviews"] != 15 {
		t.Fatalf("unexpected user metrics counters: %+v", um.Counters)
	}

	// 8. Logout clears member_id too.
	if err := drv.(provider.AuthPort).Logout(ctx); err != nil {
		t.Fatalf("Logout failed: %v", err)
	}
	if drv.(*Driver).transport.SelfMemberID() != "" || len(persistedClear) < 2 {
		t.Fatalf("expected member_id cleared on Logout, selfID=%q clear=%v", drv.(*Driver).transport.SelfMemberID(), persistedClear)
	}
	if !errors.Is(wrapTransportError("op", context.Canceled), context.Canceled) {
		t.Fatalf("expected context.Canceled preserved")
	}

	// 9. DownloadMedia sends Referer and classifies redirect finalURL anti-bot challenges.
	var gotReferer string
	mediaSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotReferer = r.Header.Get("Referer")
		switch r.URL.Path {
		case "/ok.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write([]byte("dp-img"))
		case "/redir":
			http.Redirect(w, r, "/yoda/verify", http.StatusFound)
		case "/yoda/verify":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("<html>ok</html>"))
		}
	}))
	defer mediaSrv.Close()
	drvMedia, err := NewFactory(WithHTTPClient(mediaSrv.Client())).NewDriver(ctx, provider.AccountConfig{
		AccountID: "dp-media-rem",
		Config:    map[string]any{"web_base_url": mediaSrv.URL, "mobile_base_url": mediaSrv.URL, "cookie": "dper=ok"},
	}, provider.HostServices{})
	if err != nil {
		t.Fatal(err)
	}
	if err := drvMedia.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = drvMedia.Stop(ctx) }()
	rc, _, err := drvMedia.(provider.MediaPort).DownloadMedia(ctx, domain.MediaRef{RemoteURL: mediaSrv.URL + "/ok.png"})
	if err != nil {
		t.Fatalf("DownloadMedia(/ok.png) failed: %v", err)
	}
	_ = rc.Close()
	if gotReferer != mediaSrv.URL+"/" {
		t.Fatalf("expected Referer %q on DownloadMedia, got %q", mediaSrv.URL+"/", gotReferer)
	}
	if _, _, err := drvMedia.(provider.MediaPort).DownloadMedia(ctx, domain.MediaRef{RemoteURL: mediaSrv.URL + "/redir"}); !errors.Is(err, domain.ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied on redirect to /yoda/verify, got %v", err)
	}
}
