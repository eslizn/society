package xweb_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/provider"
	xweb "github.com/eslizn/society/provider/x_web"
	"github.com/eslizn/society/testing/societytest"
)

func newMockXWebServer(t *testing.T) *httptest.Server {
	t.Helper()
	tweetJSON := func(id, text string) map[string]any {
		return map[string]any{
			"tweet_results": map[string]any{
				"result": map[string]any{
					"rest_id": id,
					"core":    map[string]any{"user_results": map[string]any{"result": map[string]any{"rest_id": "100", "legacy": map[string]any{"name": "Alice", "screen_name": "alice"}}}},
					"legacy":  map[string]any{"full_text": text, "created_at": "Wed Dec 01 12:00:00 +0000 2026", "favorite_count": 5},
					"article": map[string]any{"article_results": map[string]any{"result": map[string]any{"title": "Deep Dive", "plain_text": "Article body"}}},
				},
			},
		}
	}
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		p := r.URL.Path
		switch {
		case p == "/1.1/guest/activate.json":
			_ = json.NewEncoder(w).Encode(map[string]any{"guest_token": "gt-123"})
		case strings.Contains(p, "/UserByScreenName"), strings.Contains(p, "/UserByRestId"):
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"user": map[string]any{"result": map[string]any{"rest_id": "100", "legacy": map[string]any{"name": "Alice", "screen_name": "alice"}}}}})
		case strings.Contains(p, "/Following"), strings.Contains(p, "/SearchTimeline"), strings.Contains(p, "/HomeTimeline"), strings.Contains(p, "/UserTweets"), strings.Contains(p, "/UserOriginalsTimeline"), strings.Contains(p, "/Bookmarks"), strings.Contains(p, "/TweetDetail"):
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"entries": []any{tweetJSON("tw-1", "hello world"), tweetJSON("tw-2", "reply")}}})
		case strings.Contains(p, "/BookmarkFoldersSlice"):
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"viewer": map[string]any{"user_results": map[string]any{"result": map[string]any{"bookmark_collections_slice": map[string]any{"items": []map[string]any{{"id": "f1", "name": "Reading"}}}}}}}})
		case strings.Contains(p, "/CreateTweet"), strings.Contains(p, "/CreateNoteTweet"), strings.Contains(p, "/CreateScheduledTweet"):
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"create_tweet": tweetJSON("tw-new", "posted")}})
		case strings.Contains(p, "/DeleteTweet"), strings.Contains(p, "/FavoriteTweet"), strings.Contains(p, "/CreateBookmark"), strings.Contains(p, "/DeleteBookmark"):
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"ok": true}})
		case p == "/1.1/account/verify_credentials.json", p == "/1.1/account/update_profile.json":
			_ = json.NewEncoder(w).Encode(map[string]any{"id_str": "100", "screen_name": "alice", "name": "Alice", "followers_count": 10})
		case p == "/1.1/dm/inbox_initial_state.json":
			_ = json.NewEncoder(w).Encode(map[string]any{"inbox_initial_state": map[string]any{"conversations": map[string]any{"100-200": map[string]any{"conversation_id": "100-200", "type": "ONE_TO_ONE", "name": "Bob"}}}})
		case p == "/1.1/dm/new2.json":
			_ = json.NewEncoder(w).Encode(map[string]any{"entries": []map[string]any{{"message": map[string]any{"id": "dm-2", "time": "1700000000000", "message_data": map[string]any{"sender_id": "100"}}}}})
		case strings.HasPrefix(p, "/1.1/dm/conversation/"):
			_ = json.NewEncoder(w).Encode(map[string]any{"conversation_timeline": map[string]any{"status": "AT_END", "entries": []map[string]any{{"message": map[string]any{"id": "dm-1", "conversation_id": "100-200", "time": "1700000000000", "message_data": map[string]any{"text": "hi", "sender_id": "200"}}}}}})
		case p == "/1.1/friendships/create.json", p == "/1.1/friendships/destroy.json", p == "/1.1/account/pin_tweet.json", p == "/1.1/account/unpin_tweet.json":
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		case p == "/i/media/upload.json":
			_ = json.NewEncoder(w).Encode(map[string]any{"media_id_string": "9001"})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
}

func TestXWebAuthenticatedTCK(t *testing.T) {
	srv := newMockXWebServer(t)
	defer srv.Close()

	societytest.RunProviderTCK(t, societytest.TCKOptions{
		Factory: xweb.NewFactory(xweb.WithHTTPClient(srv.Client()), xweb.WithUploadChunkSize(8)),
		AccountConfig: provider.AccountConfig{
			AccountID: "x-web-auth",
			Config: map[string]any{
				"auth_token":         "tok-a",
				"ct0":                "csrf-b",
				"twid":               "100",
				"api_base_url":       srv.URL,
				"guest_api_base_url": srv.URL,
				"upload_base_url":    srv.URL,
				"web_base_url":       srv.URL,
			},
		},
		TargetSubject: domain.ConversationSubject("100-200"),
		ContentSubj:   domain.PublicationSubject("tw-1", ""),
	})
}

func TestXWebGuestFallbackAndHotUpgrade(t *testing.T) {
	srv := newMockXWebServer(t)
	defer srv.Close()

	var persisted map[string]any
	drv, err := xweb.NewFactory(xweb.WithHTTPClient(srv.Client())).NewDriver(context.Background(), provider.AccountConfig{
		AccountID: "x-web-guest",
		Config: map[string]any{
			"api_base_url":       srv.URL,
			"guest_api_base_url": srv.URL,
			"upload_base_url":    srv.URL,
			"web_base_url":       srv.URL,
		},
	}, provider.HostServices{
		PersistSessionConfig: func(_ context.Context, patch map[string]any, _ []string) error {
			persisted = patch
			return nil
		},
	})
	if err != nil {
		t.Fatalf("NewDriver: %v", err)
	}
	if err := drv.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = drv.Stop(context.Background()) }()

	if h := drv.Health(context.Background()); h.Status != domain.AccountStatusOnline || h.SessionTier != domain.SessionTierGuestReadOnly {
		t.Fatalf("expected online guest_readonly fallback, got %+v", h)
	}
	rep := drv.ResolveCapabilities(context.Background())
	if !rep.Has(capability.ContentRead) || !rep.Has(capability.InsightArticleExtract) || !rep.Has(capability.AuthCookie) {
		t.Fatalf("missing guest caps: %v", rep.ActiveCaps.Slice())
	}
	if rep.Has(capability.PublishText) || rep.Has(capability.MessagingSend) {
		t.Fatalf("guest tier must disable write caps: %v", rep.ActiveCaps.Slice())
	}
	insight, _ := provider.As[provider.InsightPort](drv)
	art, err := insight.ExtractArticle(context.Background(), provider.ExtractArticleRequest{Subject: domain.PublicationSubject("tw-1", "")})
	if err != nil || art.Markdown != "Article body" {
		t.Fatalf("ExtractArticle failed: %+v %v", art, err)
	}

	auth, _ := provider.As[provider.AuthPort](drv)
	ch, err := auth.StartAuth(context.Background(), provider.StartAuthRequest{})
	if err != nil {
		t.Fatalf("StartAuth: %v", err)
	}
	if _, err := auth.SubmitAuth(context.Background(), domain.AuthSubmission{
		SessionID: ch.SessionID,
		Fields:    map[string]string{"auth_token": "live-tok", "ct0": "live-ct0", "twid": "100"},
	}); err != nil {
		t.Fatalf("SubmitAuth hot-upgrade failed: %v", err)
	}
	if h := drv.Health(context.Background()); h.SessionTier != domain.SessionTierAuthenticated {
		t.Fatalf("expected authenticated tier after SubmitAuth, got %+v", h)
	}
	if persisted["auth_token"] != "live-tok" {
		t.Fatalf("expected PersistSessionConfig patch, got %+v", persisted)
	}
	if !drv.ResolveCapabilities(context.Background()).Has(capability.PublishText) {
		t.Fatal("expected PublishText active after hot-upgrade")
	}
}

func TestXWebGuestOnlyLockdown(t *testing.T) {
	srv := newMockXWebServer(t)
	defer srv.Close()

	drv, err := xweb.NewFactory(xweb.WithHTTPClient(srv.Client())).NewDriver(context.Background(), provider.AccountConfig{
		AccountID: "x-web-only",
		Config: map[string]any{
			"guest_only":         true,
			"auth_token":         "ignored",
			"ct0":                "ignored",
			"guest_api_base_url": srv.URL,
			"api_base_url":       srv.URL,
		},
	}, provider.HostServices{})
	if err != nil {
		t.Fatalf("NewDriver: %v", err)
	}
	if err := drv.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = drv.Stop(context.Background()) }()

	rep := drv.ResolveCapabilities(context.Background())
	if rep.Has(capability.AuthCookie) || rep.Has(capability.PublishText) {
		t.Fatalf("guest_only must disable AuthCookie and writes: %v", rep.ActiveCaps.Slice())
	}
	auth, _ := provider.As[provider.AuthPort](drv)
	if _, err := auth.StartAuth(context.Background(), provider.StartAuthRequest{}); !errors.Is(err, domain.ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied on guest_only StartAuth, got %v", err)
	}
}

func TestXWebCookieHeaderPrefixAndCaseNormalization(t *testing.T) {
	srv := newMockXWebServer(t)
	defer srv.Close()

	drv, err := xweb.NewFactory(xweb.WithHTTPClient(srv.Client())).NewDriver(context.Background(), provider.AccountConfig{
		AccountID: "x-web-cookie-prefix",
		Config: map[string]any{
			"cookie":             "Cookie: Auth_Token=tok-a; CT0=csrf-b; TWID=u%3D100",
			"api_base_url":       srv.URL,
			"guest_api_base_url": srv.URL,
			"upload_base_url":    srv.URL,
			"web_base_url":       srv.URL,
		},
	}, provider.HostServices{})
	if err != nil {
		t.Fatalf("NewDriver: %v", err)
	}
	if err := drv.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = drv.Stop(context.Background()) }()

	if h := drv.Health(context.Background()); h.SessionTier != domain.SessionTierAuthenticated {
		t.Fatalf("expected SessionTierAuthenticated from Cookie:-prefixed header, got %+v", h)
	}
	auth, _ := provider.As[provider.AuthPort](drv)
	st, err := auth.SessionState(context.Background())
	if err != nil {
		t.Fatalf("SessionState: %v", err)
	}
	if st.Patch["auth_token"] != "tok-a" || st.Patch["ct0"] != "csrf-b" || st.Patch["twid"] != "100" {
		t.Fatalf("unexpected normalized SessionState patch from NewDriver: %+v", st.Patch)
	}

	if _, err := auth.SubmitAuth(context.Background(), domain.AuthSubmission{
		SessionID: "sess-prefix",
		Fields:    map[string]string{"cookie": "  cookie: Cookie: Auth_Token=tok-2; Ct0=csrf-2; TwId=u%3D200"},
	}); err != nil {
		t.Fatalf("SubmitAuth with Cookie: prefix failed: %v", err)
	}
	st, err = auth.SessionState(context.Background())
	if err != nil {
		t.Fatalf("SessionState after SubmitAuth: %v", err)
	}
	if st.Patch["auth_token"] != "tok-2" || st.Patch["ct0"] != "csrf-2" || st.Patch["twid"] != "200" {
		t.Fatalf("unexpected normalized SessionState patch after SubmitAuth: %+v", st.Patch)
	}
}
