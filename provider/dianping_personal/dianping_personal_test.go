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
