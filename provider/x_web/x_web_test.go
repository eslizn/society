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
	if !rep.Has(capability.ContentRead) || !rep.Has(capability.InsightArticleExtract) || !rep.Has(capability.AuthTicket) {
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
	if rep.Has(capability.AuthTicket) || rep.Has(capability.PublishText) {
		t.Fatalf("guest_only must disable AuthTicket and writes: %v", rep.ActiveCaps.Slice())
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

func TestXWebSelfProfileViaAccountSettingsWhenVerifyCredentialsReturns404(t *testing.T) {
	userFail := false
	var followingFeatures string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		cookie := r.Header.Get("Cookie")
		hasValidTok := strings.Contains(cookie, "auth_token=tok-ok")
		switch {
		case r.URL.Path == "/1.1/account/verify_credentials.json":
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"errors":[{"message":"Sorry, that page does not exist","code":34}]}`))
		case r.URL.Path == "/1.1/account/settings.json":
			if !hasValidTok {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"errors":[{"code":32,"message":"Could not authenticate you."}]}`))
				return
			}
			_, _ = w.Write([]byte(`{"screen_name":"alice"}`))
		case r.URL.Path == "/1.1/account/multi/list.json":
			if !hasValidTok {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"errors":[{"code":32,"message":"Could not authenticate you."}]}`))
				return
			}
			if !userFail {
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"errors":[{"message":"Sorry, that page does not exist","code":34}]}`))
				return
			}
			_, _ = w.Write([]byte(`{"users":[{"user_id":100,"user_id_str":"100","screen_name":"alice","name":"Alice Multi","avatar_image_url":"https://pbs.twimg.com/profile_images/alice.png"}]}`))
		case strings.Contains(r.URL.Path, "/Viewer"):
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"errors":[{"message":"Sorry, that page does not exist","code":34}]}`))
		case strings.Contains(r.URL.Path, "/UserByScreenName"):
			if userFail {
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`{"errors":[{"code":215,"message":"forbidden"}]}`))
				return
			}
			_, _ = w.Write([]byte(`{"data":{"user":{"result":{"rest_id":"100","core":{"name":"Alice","screen_name":"alice"}}}}}`))
		case strings.Contains(r.URL.Path, "/Following"):
			followingFeatures = r.URL.Query().Get("features")
			_, _ = w.Write([]byte(`{"data":{"user":{"result":{"timeline":{"timeline":{"instructions":[{"entries":[{"user_results":{"result":{"rest_id":"200","core":{"name":"Bob","screen_name":"bob"}}}}]}]}}}}}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	newDrv := func(id, tok string) provider.AccountDriver {
		drv, err := xweb.NewFactory(xweb.WithHTTPClient(srv.Client())).NewDriver(context.Background(), provider.AccountConfig{
			AccountID: id,
			Config: map[string]any{
				"auth_token":         tok,
				"ct0":                "csrf-ok",
				"api_base_url":       srv.URL,
				"guest_api_base_url": srv.URL,
				"upload_base_url":    srv.URL,
				"web_base_url":       srv.URL,
			},
		}, provider.HostServices{})
		if err != nil {
			t.Fatalf("NewDriver(%s): %v", id, err)
		}
		if err := drv.Start(context.Background()); err != nil {
			t.Fatalf("Start(%s): %v", id, err)
		}
		t.Cleanup(func() { _ = drv.Stop(context.Background()) })
		return drv
	}

	drv := newDrv("x-web-settings-ok", "tok-ok")
	ep, _ := provider.As[provider.EntityPort](drv)
	ent, err := ep.GetEntity(context.Background(), provider.GetEntityRequest{Subject: domain.SelfSubject()})
	if err != nil {
		t.Fatalf("GetEntity(Self) failed: %v", err)
	}
	if ent.Handle != "alice" || ent.Name != "Alice" || ent.Extras["x.rest_id"] != "100" {
		t.Fatalf("unexpected self entity: %+v", ent)
	}

	// ListRelations(Following) succeeds without explicit twid and sends updated feedFeaturesJSON flags.
	rp, _ := provider.As[provider.RelationPort](drv)
	relRes, err := rp.ListRelations(context.Background(), provider.ListRelationsRequest{Kind: domain.RelationKindFollowing})
	if err != nil {
		t.Fatalf("ListRelations(Following) failed: %v", err)
	}
	if len(relRes.Edges) != 1 || relRes.Edges[0].Entity == nil || relRes.Edges[0].Entity.Handle != "bob" {
		t.Fatalf("unexpected Following edges: %+v", relRes.Edges)
	}
	if !strings.Contains(followingFeatures, `"rweb_cashtags_enabled":true`) || !strings.Contains(followingFeatures, `"responsive_web_profile_redirect_enabled":true`) {
		t.Fatalf("expected updated feedFeaturesJSON on Following request, got: %s", followingFeatures)
	}

	// When UserByScreenName fails, multi/list.json fallback still hydrates self entity cleanly.
	userFail = true
	drvFB := newDrv("x-web-settings-fb", "tok-ok")
	epFB, _ := provider.As[provider.EntityPort](drvFB)
	entFB, err := epFB.GetEntity(context.Background(), provider.GetEntityRequest{Subject: domain.SelfSubject()})
	if err != nil {
		t.Fatalf("GetEntity(Self) fallback failed: %v", err)
	}
	if entFB.Handle != "alice" || entFB.Extras["x.rest_id"] != "100" || entFB.Name != "Alice Multi" || entFB.AvatarURL != "https://pbs.twimg.com/profile_images/alice.png" {
		t.Fatalf("unexpected fallback self entity: %+v", entFB)
	}

	// When multi/list.json returns 401, GetEntity(Self) must return ErrAuthRequired.
	drvBad := newDrv("x-web-settings-bad", "tok-bad")
	epBad, _ := provider.As[provider.EntityPort](drvBad)
	if _, err := epBad.GetEntity(context.Background(), provider.GetEntityRequest{Subject: domain.SelfSubject()}); !errors.Is(err, domain.ErrAuthRequired) {
		t.Fatalf("expected ErrAuthRequired for 401 multi/list.json, got %v", err)
	}
}

func TestXWebSelfProfileCascadeWhenLegacyV11EndpointsReturn404(t *testing.T) {
	notFound34 := func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"errors":[{"message":"Sorry, that page does not exist","code":34}]}`))
	}
	newDrv := func(t *testing.T, srv *httptest.Server, id string) provider.AccountDriver {
		t.Helper()
		drv, err := xweb.NewFactory(xweb.WithHTTPClient(srv.Client())).NewDriver(context.Background(), provider.AccountConfig{
			AccountID: id,
			Config: map[string]any{
				"auth_token":         "tok-ok",
				"ct0":                "csrf-ok",
				"api_base_url":       srv.URL,
				"guest_api_base_url": srv.URL,
				"upload_base_url":    srv.URL,
				"web_base_url":       srv.URL,
			},
		}, provider.HostServices{})
		if err != nil {
			t.Fatalf("NewDriver(%s): %v", id, err)
		}
		if err := drv.Start(context.Background()); err != nil {
			t.Fatalf("Start(%s): %v", id, err)
		}
		t.Cleanup(func() { _ = drv.Stop(context.Background()) })
		return drv
	}

	t.Run("multi_list_string_user_id_and_following", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch {
			case r.URL.Path == "/1.1/account/settings.json", r.URL.Path == "/1.1/account/verify_credentials.json":
				notFound34(w)
			case r.URL.Path == "/1.1/account/multi/list.json":
				_, _ = w.Write([]byte(`{"users":[{"user_id":"100","screen_name":"alice","name":"Alice StringID","is_auth_valid":true,"avatar_image_url":"https://pbs.twimg.com/a.png"}]}`))
			case strings.Contains(r.URL.Path, "/UserByScreenName"):
				_, _ = w.Write([]byte(`{"data":{"user":{"result":{"rest_id":"100","core":{"name":"Alice Full","screen_name":"alice"}}}}}`))
			case strings.Contains(r.URL.Path, "/Following"):
				_, _ = w.Write([]byte(`{"data":{"user":{"result":{"timeline":{"timeline":{"instructions":[{"entries":[{"user_results":{"result":{"rest_id":"200","core":{"name":"Bob","screen_name":"bob"}}}}]}]}}}}}}`))
			default:
				notFound34(w)
			}
		}))
		defer srv.Close()

		drv := newDrv(t, srv, "x-web-ml-ok")
		ep, _ := provider.As[provider.EntityPort](drv)
		ent, err := ep.GetEntity(context.Background(), provider.GetEntityRequest{Subject: domain.SelfSubject()})
		if err != nil {
			t.Fatalf("GetEntity(Self) failed: %v", err)
		}
		if ent.Handle != "alice" || ent.Name != "Alice Full" || ent.Extras["x.rest_id"] != "100" {
			t.Fatalf("unexpected entity: %+v", ent)
		}
		rp, _ := provider.As[provider.RelationPort](drv)
		rels, err := rp.ListRelations(context.Background(), provider.ListRelationsRequest{Kind: domain.RelationKindFollowing})
		if err != nil || len(rels.Edges) != 1 || rels.Edges[0].Entity.Handle != "bob" {
			t.Fatalf("ListRelations(Following) failed: edges=%+v err=%v", rels.Edges, err)
		}
	})

	t.Run("multi_list_is_auth_valid_false", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if r.URL.Path == "/1.1/account/multi/list.json" {
				_, _ = w.Write([]byte(`{"users":[{"user_id":"100","screen_name":"alice","is_auth_valid":false}]}`))
				return
			}
			t.Fatalf("unexpected fallback request to %s after is_auth_valid=false", r.URL.Path)
		}))
		defer srv.Close()

		drv := newDrv(t, srv, "x-web-ml-invalid")
		ep, _ := provider.As[provider.EntityPort](drv)
		if _, err := ep.GetEntity(context.Background(), provider.GetEntityRequest{Subject: domain.SelfSubject()}); !errors.Is(err, domain.ErrAuthRequired) {
			t.Fatalf("expected ErrAuthRequired, got %v", err)
		}
	})

	t.Run("multi_list_is_suspended", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if r.URL.Path == "/1.1/account/multi/list.json" {
				_, _ = w.Write([]byte(`{"users":[{"user_id":"100","screen_name":"alice","is_auth_valid":true,"is_suspended":true}]}`))
				return
			}
			t.Fatalf("unexpected fallback request to %s after is_suspended=true", r.URL.Path)
		}))
		defer srv.Close()

		drv := newDrv(t, srv, "x-web-ml-suspended")
		ep, _ := provider.As[provider.EntityPort](drv)
		if _, err := ep.GetEntity(context.Background(), provider.GetEntityRequest{Subject: domain.SelfSubject()}); !errors.Is(err, domain.ErrAuthRequired) {
			t.Fatalf("expected ErrAuthRequired, got %v", err)
		}
	})

	t.Run("graphql_viewer_fallback", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/graphql/TpQxQtWMTMnIAMPlMGMqNw/Viewer" {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"data":{"viewer":{"user_results":{"result":{"rest_id":"783214","core":{"name":"Alice Viewer","screen_name":"alice_v"},"relationship_counts":{"followers":42,"following":7},"tweet_counts":{"tweets":15}}}}}}`))
				return
			}
			notFound34(w)
		}))
		defer srv.Close()

		drv := newDrv(t, srv, "x-web-viewer")
		ep, _ := provider.As[provider.EntityPort](drv)
		ent, err := ep.GetEntity(context.Background(), provider.GetEntityRequest{Subject: domain.SelfSubject()})
		if err != nil {
			t.Fatalf("GetEntity(Self) via Viewer failed: %v", err)
		}
		if ent.Handle != "alice_v" || ent.Name != "Alice Viewer" || ent.Extras["x.rest_id"] != "783214" || ent.Extras["x.followers_count"] != int64(42) {
			t.Fatalf("unexpected Viewer entity: %+v", ent)
		}
		rp, _ := provider.As[provider.RelationPort](drv)
		// Calling ensureSelfUserID must reuse recorded TWID without re-failing.
		_, err = rp.ListRelations(context.Background(), provider.ListRelationsRequest{Kind: domain.RelationKindFollowing})
		// Expect Following 404 (not auth error) because TWID was already populated by Viewer.
		if !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("expected Following ErrNotFound using Viewer TWID, got %v", err)
		}
	})

	t.Run("settings_account_html_fallback_without_auth_header", func(t *testing.T) {
		sawAuthHeader := false
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/settings/account" {
				if r.Header.Get("Authorization") != "" {
					sawAuthHeader = true
				}
				w.Header().Set("Content-Type", "text/html")
				_, _ = w.Write([]byte(`<html><script>self.__next_f.push("{\"name\":\"Alice HTML\",\"screen_name\":\"alice_html\"}")</script><a href="/settings?user_id=100">id</a></html>`))
				return
			}
			notFound34(w)
		}))
		defer srv.Close()

		drv := newDrv(t, srv, "x-web-html")
		ep, _ := provider.As[provider.EntityPort](drv)
		ent, err := ep.GetEntity(context.Background(), provider.GetEntityRequest{Subject: domain.SelfSubject()})
		if err != nil {
			t.Fatalf("GetEntity(Self) via HTML failed: %v", err)
		}
		if sawAuthHeader {
			t.Fatal("settings/account navigation request must not send Authorization header")
		}
		if ent.Handle != "alice_html" || ent.Name != "Alice HTML" || ent.Extras["x.rest_id"] != "100" {
			t.Fatalf("unexpected HTML self entity: %+v", ent)
		}
	})

	t.Run("settings_account_redirect_to_login", func(t *testing.T) {
		var srv *httptest.Server
		srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/settings/account" {
				w.Header().Set("Location", srv.URL+"/i/flow/login")
				w.WriteHeader(http.StatusFound)
				return
			}
			notFound34(w)
		}))
		defer srv.Close()

		drv := newDrv(t, srv, "x-web-login-redir")
		ep, _ := provider.As[provider.EntityPort](drv)
		if _, err := ep.GetEntity(context.Background(), provider.GetEntityRequest{Subject: domain.SelfSubject()}); !errors.Is(err, domain.ErrAuthRequired) {
			t.Fatalf("expected ErrAuthRequired on login redirect, got %v", err)
		}
	})

	t.Run("empty_multi_list_and_viewer_returns_auth_required", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch {
			case r.URL.Path == "/1.1/account/multi/list.json":
				_, _ = w.Write([]byte(`{"users":[]}`))
			case strings.Contains(r.URL.Path, "/Viewer"):
				_, _ = w.Write([]byte(`{"data":{"viewer":{}}}`))
			default:
				notFound34(w)
			}
		}))
		defer srv.Close()

		drv := newDrv(t, srv, "x-web-empty-auth")
		ep, _ := provider.As[provider.EntityPort](drv)
		if _, err := ep.GetEntity(context.Background(), provider.GetEntityRequest{Subject: domain.SelfSubject()}); !errors.Is(err, domain.ErrAuthRequired) {
			t.Fatalf("expected ErrAuthRequired for empty multi/list and Viewer, got %v", err)
		}
	})
}
