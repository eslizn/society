package feature_test

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"go.laravel.com/laraveltest"
	"go.laravel.com/model"
	"go.laravel.com/webtest"
	"go.laravel.com/workflowtest"

	"app/actions"
	"app/database/factories"
	"app/models"
	"app/plugins"
	"app/services"
	"app/tests"
	"app/workflows"
)

type xFake struct {
	server *httptest.Server

	mu            sync.Mutex
	tokenCalls    int
	refreshCalls  int
	lastVerifier  string
	mediaUploads  int
	createdTweets []map[string]any
	mentions      []map[string]any
	recentTweets  []map[string]any
	followers     int64
}

func newXFake(t *testing.T) *xFake {
	t.Helper()
	f := &xFake{
		followers: 2400,
		mentions: []map[string]any{
			{
				"id":              "m-901",
				"author_id":       "u-fan-1",
				"conversation_id": "conv-1",
				"text":            "@acmex can you share pricing?",
			},
		},
		recentTweets: []map[string]any{
			{
				"id":   "tw-existing-1",
				"text": "Launching Phase C multi-platform analytics",
				"public_metrics": map[string]any{
					"impression_count": 8500,
					"like_count":       320,
					"reply_count":      45,
					"retweet_count":    60,
					"quote_count":      12,
				},
			},
		},
	}

	f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")

		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/2/oauth2/token":
			_ = r.ParseForm()
			grant := r.FormValue("grant_type")
			if grant == "refresh_token" {
				f.refreshCalls++
				_ = json.NewEncoder(w).Encode(map[string]any{
					"token_type":    "bearer",
					"expires_in":    7200,
					"access_token":  "x_refreshed_atk_" + strconv.Itoa(f.refreshCalls),
					"refresh_token": "x_refreshed_rtk_" + strconv.Itoa(f.refreshCalls),
					"scope":         "tweet.read tweet.write users.read offline.access",
				})
				return
			}
			f.tokenCalls++
			f.lastVerifier = r.FormValue("code_verifier")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"token_type":    "bearer",
				"expires_in":    3600,
				"access_token":  "x_atk_" + strconv.Itoa(f.tokenCalls),
				"refresh_token": "x_rtk_" + strconv.Itoa(f.tokenCalls),
				"scope":         "tweet.read tweet.write users.read offline.access",
			})
		case r.Method == http.MethodGet && r.URL.Path == "/2/users/me":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{
					"id":       "x-user-42",
					"name":     "Acme X",
					"username": "acmex",
					"verified": true,
					"public_metrics": map[string]any{
						"followers_count": f.followers,
						"following_count": 110,
						"tweet_count":     58,
					},
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/1.1/media/upload.json":
			f.mediaUploads++
			_ = json.NewEncoder(w).Encode(map[string]any{
				"media_id_string": "x_media_" + strconv.Itoa(f.mediaUploads),
			})
		case r.Method == http.MethodPost && r.URL.Path == "/2/tweets":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			f.createdTweets = append(f.createdTweets, body)
			id := "tw-" + strconv.Itoa(100+len(f.createdTweets))
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{"id": id, "text": body["text"]},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/2/users/x-user-42/mentions":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": f.mentions,
				"includes": map[string]any{
					"users": []map[string]any{{"id": "u-fan-1", "username": "fan1", "name": "Fan One"}},
				},
				"meta": map[string]any{"newest_id": "m-901"},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/2/users/x-user-42/tweets":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": f.recentTweets,
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(f.server.Close)

	return f
}

func (f *xFake) wire(client *laraveltest.Client) {
	svc := services.From(client.Context())
	svc.X.BaseURL = f.server.URL
	svc.X.UploadURL = f.server.URL
	svc.X.OAuthURL = f.server.URL + "/i/oauth2/authorize"
	svc.X.ClientID = "x-test-client-id"
	svc.X.ClientSecret = "x-test-client-secret"
}

type instagramFake struct {
	server *httptest.Server

	mu              sync.Mutex
	hasBusinessPage bool
	statusSequence  []string
	statusCalls     int
	containerCalls  []url.Values
	publishCalls    []string
	commentReplies  []string
	followers       int64
}

func newInstagramFake(t *testing.T) *instagramFake {
	t.Helper()
	f := &instagramFake{
		hasBusinessPage: true,
		statusSequence:  []string{"IN_PROGRESS", "FINISHED"},
		followers:       5800,
	}

	f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")

		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/oauth/access_token":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token": "ig_long_lived_token",
				"token_type":   "bearer",
				"expires_in":   5184000,
			})
		case r.Method == http.MethodGet && r.URL.Path == "/me/accounts":
			if !f.hasBusinessPage {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"data": []map[string]any{{"id": "pg-1", "name": "Unlinked Page"}},
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []map[string]any{
					{
						"id":   "pg-99",
						"name": "Acme Brand Page",
						"instagram_business_account": map[string]any{
							"id":              "17841400999",
							"username":        "acme_studio",
							"name":            "Acme Studio",
							"followers_count": f.followers,
							"follows_count":   220,
							"media_count":     31,
						},
					},
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/17841400999":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":              "17841400999",
				"username":        "acme_studio",
				"name":            "Acme Studio",
				"followers_count": f.followers,
				"follows_count":   220,
				"media_count":     31,
			})
		case r.Method == http.MethodGet && r.URL.Path == "/17841400999/insights":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []map[string]any{
					{"name": "impressions", "values": []map[string]any{{"value": 12400}}},
					{"name": "reach", "values": []map[string]any{{"value": 9100}}},
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/17841400999/media":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []map[string]any{
					{
						"id":             "ig-media-77",
						"caption":        "Behind the scenes studio shot",
						"media_type":     "IMAGE",
						"permalink":      "https://www.instagram.com/p/STUDIO77/",
						"like_count":     640,
						"comments_count": 38,
					},
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/17841400999/media":
			_ = r.ParseForm()
			f.containerCalls = append(f.containerCalls, r.PostForm)
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "ig-container-1"})
		case r.Method == http.MethodGet && r.URL.Path == "/ig-container-1":
			idx := f.statusCalls
			f.statusCalls++
			code := "FINISHED"
			if idx < len(f.statusSequence) {
				code = f.statusSequence[idx]
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "ig-container-1", "status_code": code})
		case r.Method == http.MethodPost && r.URL.Path == "/17841400999/media_publish":
			_ = r.ParseForm()
			f.publishCalls = append(f.publishCalls, r.FormValue("creation_id"))
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "ig-published-500"})
		case r.Method == http.MethodGet && r.URL.Path == "/ig-published-500":
			_ = json.NewEncoder(w).Encode(map[string]any{"permalink": "https://www.instagram.com/p/LIVE500/"})
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/replies"):
			_ = r.ParseForm()
			f.commentReplies = append(f.commentReplies, r.FormValue("message"))
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "ig-reply-1"})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(f.server.Close)

	return f
}

func (f *instagramFake) wire(client *laraveltest.Client) {
	svc := services.From(client.Context())
	svc.Instagram.GraphBaseURL = f.server.URL
	svc.Instagram.OAuthURL = f.server.URL + "/dialog/oauth"
	svc.Instagram.AppID = "meta-app-id"
	svc.Instagram.AppSecret = "meta-app-secret"
}

func TestXOAuth2PKCEFlowTierUpgradeAndTokenRefresh(t *testing.T) {
	client := tests.New(t)
	ctx := client.Context()
	xf := newXFake(t)
	xf.wire(client)

	owner := client.Create(factories.User)

	// 1. Start OAuth2 PKCE redirect flow.
	startResp := client.WithoutRedirects().ActingAs(&owner).Get("/oauth/x/start?api_tier=free")
	startResp.AssertStatus(http.StatusFound)
	loc := startResp.Header.Get("Location")
	parsedLoc, err := url.Parse(loc)
	if err != nil {
		t.Fatalf("parse oauth redirect %q: %v", loc, err)
	}
	state := parsedLoc.Query().Get("state")
	if state == "" || parsedLoc.Query().Get("code_challenge") == "" || parsedLoc.Query().Get("code_challenge_method") != "S256" {
		t.Fatalf("expected PKCE S256 redirect parameters, got %q", loc)
	}

	// 2. Complete OAuth2 callback and verify account + default timeline target creation.
	cbResp := client.ActingAs(&owner).Get("/oauth/x/callback?state=" + url.QueryEscape(state) + "&code=auth-code-1")
	cbResp.AssertOK()

	accs, err := model.Query[models.Account]().WhereEq("owner_user_id", owner.ID).WhereEq("platform", models.PlatformX).Get(ctx)
	if err != nil || len(accs) != 1 {
		t.Fatalf("expected 1 X account, got %d (err=%v)", len(accs), err)
	}
	acc := accs[0]
	if acc.Username != "acmex" || acc.AuthType != models.AuthTypeOAuth2 || acc.EffectiveAPITier() != "free" {
		t.Fatalf("unexpected X account: %+v", acc)
	}
	if xf.lastVerifier == "" {
		t.Fatal("expected PKCE code_verifier to be sent during token exchange")
	}

	// Replaying the consumed state must fail gracefully back to /accounts.
	replay := client.ActingAs(&owner).Get("/oauth/x/callback?state=" + url.QueryEscape(state) + "&code=auth-code-1")
	replay.AssertRedirect("/accounts")

	// 3. Free tier: sidebar hides account_analytics and plugin_analytics_collector.
	accID := strconv.FormatInt(acc.ID, 10)
	client.ActingAs(&owner).Get("/account_overview?account="+accID).
		AssertOK().
		AssertProp("panel.navigation.1.items.0.key", "account_overview").
		AssertProp("panel.navigation.1.items.1.key", "account_targets").
		AssertProp("panel.navigation.1.items.2.key", "plugin_cross_publisher").
		AssertProp("panel.navigation.1.items.3.key", "account_settings").
		AssertPropMissing("panel.navigation.1.items.4")

	// 4. Upgrade API tier to Basic -> dynamically unlocks Analytics nav + responder + analytics_collector!
	client.ActingAs(&owner).PostJSON("/accounts/"+accID+"/x", map[string]any{
		"api_tier": "basic",
	}).AssertRedirect("/account_settings?account=" + accID)

	client.ActingAs(&owner).Get("/account_overview?account="+accID).
		AssertOK().
		AssertProp("panel.navigation.1.items.2.key", "account_analytics").
		AssertProp("panel.navigation.1.items.3.key", "plugin_cross_publisher").
		AssertProp("panel.navigation.1.items.4.key", "plugin_comment_dm_responder").
		AssertProp("panel.navigation.1.items.5.key", "plugin_analytics_collector").
		AssertProp("panel.navigation.1.items.6.key", "account_settings")

	// 5. Travel forward so token is expiring within 30 minutes and run RefreshExpiringTokens.
	client.Travel(40 * time.Minute)
	refreshed, failed, err := actions.RefreshExpiringTokens(ctx)
	if err != nil || refreshed != 1 || failed != 0 {
		t.Fatalf("expected 1 refreshed token, got refreshed=%d failed=%d err=%v", refreshed, failed, err)
	}

	reloaded, err := model.Find[models.Account](ctx, acc.ID)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.CredentialsMap()["access_token"] != "x_refreshed_atk_1" {
		t.Fatalf("expected rotated access_token, got %v", reloaded.CredentialsMap()["access_token"])
	}
}

func TestXMultiImageThreadPublishingMentionPollingAndAutoReply(t *testing.T) {
	client := tests.New(t, laraveltest.FakeDisk("local"))
	ctx := client.Context()
	xf := newXFake(t)
	xf.wire(client)

	owner := client.Create(factories.User)
	acc, err := actions.ConnectSocialToken(ctx, owner.ID, models.PlatformX, map[string]string{
		"access_token": "x_dev_token",
		"api_tier":     "basic",
	})
	if err != nil {
		t.Fatalf("ConnectSocialToken X: %v", err)
	}

	// Upload a real PNG cover via HTTP so storage + MediaAsset pipeline runs end-to-end.
	client.ActingAs(&owner).Upload("/media", nil, webtest.File{
		Field:   "file",
		Name:    "x-cover.png",
		Content: tinyPNG(t),
	}).AssertRedirect("/content")
	mediaRows, err := model.Query[models.MediaAsset]().WhereEq("owner_user_id", owner.ID).Get(ctx)
	if err != nil || len(mediaRows) != 1 {
		t.Fatalf("expected 1 media asset, got %d (err=%v)", len(mediaRows), err)
	}

	targets, err := model.Query[models.AccountTarget]().WhereEq("account_id", acc.ID).Get(ctx)
	if err != nil || len(targets) != 1 {
		t.Fatalf("expected default X timeline target, got %d (err=%v)", len(targets), err)
	}

	// Create a long draft (> 280 chars) so X auto-splits into a 2+ tweet thread with attached image.
	longBody := strings.Repeat("Shipping unified OAuth2 social publishing with auto-threading and analytics. ", 6)
	item, err := actions.CreateContentItem(ctx, owner.ID, actions.ContentItemInput{
		Title:        "Phase C Launch",
		BodyMarkdown: longBody,
		CoverAssetID: &mediaRows[0].ID,
	})
	if err != nil {
		t.Fatal(err)
	}

	pubs, err := actions.PublishContentItem(ctx, owner.ID, item.ID, []actions.PublishDestinationInput{
		{AccountID: acc.ID, TargetID: &targets[0].ID, PublishMode: models.PublishModePublish},
	})
	if err != nil || len(pubs) != 1 {
		t.Fatalf("PublishContentItem X failed: %v", err)
	}

	processed, _, err := actions.ProcessNextWithPacer(ctx, nil)
	if err != nil || !processed {
		t.Fatalf("ProcessNextWithPacer failed: processed=%v err=%v", processed, err)
	}

	if xf.mediaUploads != 1 {
		t.Fatalf("expected 1 X media upload, got %d", xf.mediaUploads)
	}
	if len(xf.createdTweets) < 2 {
		t.Fatalf("expected auto-split X thread (>=2 tweets), got %d", len(xf.createdTweets))
	}
	replyObj, _ := xf.createdTweets[1]["reply"].(map[string]any)
	if replyObj["in_reply_to_tweet_id"] != "tw-101" {
		t.Fatalf("expected 2nd tweet to chain reply to tw-101, got %+v", xf.createdTweets[1])
	}

	reloadedPub, err := model.Find[models.ContentPublication](ctx, pubs[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if reloadedPub.Status != models.PublicationStatusPublished || !strings.Contains(reloadedPub.RemoteURL, "x.com/acmex/status/tw-101") {
		t.Fatalf("unexpected X publication outcome: %+v", reloadedPub)
	}

	// Enable comment_dm_responder keyword rule and poll X mentions.
	responderCfg := `{"welcome_enabled":false,"keyword_rules":[{"keywords":["pricing"],"match_mode":"contains","reply_mode":"comment","reply_text":"Check https://acme.example/pricing!"}],"fallback_enabled":false}`
	if _, err := model.Query[models.PluginBinding]().
		WhereEq("account_id", acc.ID).
		WhereEq("plugin_key", plugins.CommentDMResponderKey).
		Update(ctx, map[string]any{"enabled": true, "config_json": responderCfg}); err != nil {
		t.Fatal(err)
	}

	ingested, err := actions.PollPlatformEvents(ctx)
	if err != nil || ingested != 1 {
		t.Fatalf("expected 1 polled X mention, got %d (err=%v)", ingested, err)
	}

	// Verify InboundEvent persisted and reply task delivers a reply tweet to m-901.
	evCount, err := model.Query[models.InboundEvent]().WhereEq("account_id", acc.ID).Count(ctx)
	if err != nil || evCount != 1 {
		t.Fatalf("expected 1 recorded InboundEvent, got %d (err=%v)", evCount, err)
	}
	processed, _, err = actions.ProcessNextWithPacer(ctx, nil)
	if err != nil || !processed {
		t.Fatalf("expected mention reply task to process: processed=%v err=%v", processed, err)
	}
	lastTweet := xf.createdTweets[len(xf.createdTweets)-1]
	lastReply, _ := lastTweet["reply"].(map[string]any)
	if lastReply["in_reply_to_tweet_id"] != "m-901" || lastTweet["text"] != "Check https://acme.example/pricing!" {
		t.Fatalf("unexpected mention reply tweet: %+v", lastTweet)
	}
}

func TestInstagramWorkflowSleepResumeSignedMediaAndWebhook(t *testing.T) {
	client := tests.New(t, laraveltest.FakeDisk("local"))
	ctx := client.Context()
	igf := newInstagramFake(t)
	igf.wire(client)

	owner := client.Create(factories.User)

	// 1. Unlinked Facebook Page returns actionable business-account error.
	igf.hasBusinessPage = false
	if _, err := actions.ConnectSocialToken(ctx, owner.ID, models.PlatformInstagram, map[string]string{
		"access_token": "ig_tok_1",
	}); err == nil || !strings.Contains(err.Error(), "Business") {
		t.Fatalf("expected ErrNoBusinessAccount guidance, got %v", err)
	}

	// 2. Linked Business Page connects cleanly and creates default social_feed target.
	igf.hasBusinessPage = true
	acc, err := actions.ConnectSocialToken(ctx, owner.ID, models.PlatformInstagram, map[string]string{
		"access_token":  "ig_tok_1",
		"webhook_token": "ig-verify-secret",
	})
	if err != nil {
		t.Fatalf("ConnectSocialToken Instagram: %v", err)
	}
	if acc.Username != "acme_studio" || acc.Meta().InstagramPageName != "Acme Brand Page" {
		t.Fatalf("unexpected Instagram account: %+v", acc)
	}

	// 3. Upload PNG media and verify HMAC-signed public media endpoint.
	pngBytes := tinyPNG(t)
	client.ActingAs(&owner).Upload("/media", nil, webtest.File{
		Field:   "file",
		Name:    "ig-photo.png",
		Content: pngBytes,
	}).AssertRedirect("/content")
	mediaRows, err := model.Query[models.MediaAsset]().WhereEq("owner_user_id", owner.ID).Get(ctx)
	if err != nil || len(mediaRows) != 1 {
		t.Fatalf("expected 1 media asset, got %d", len(mediaRows))
	}
	signedURL, err := services.From(ctx).SignedMediaURL(ctx, mediaRows[0].ID, 10*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	parsedSigned, _ := url.Parse(signedURL)
	reqPath := parsedSigned.Path + "?" + parsedSigned.RawQuery

	signedResp := client.Get(reqPath)
	signedResp.AssertOK()
	if !bytes.Equal([]byte(signedResp.Body), pngBytes) {
		t.Fatalf("signed media response bytes mismatch (got %d bytes, want %d)", len(signedResp.Body), len(pngBytes))
	}
	client.Get(parsedSigned.Path + "?expires=9999999999&sig=bad").AssertStatus(http.StatusForbidden)

	// 4. Instagram rejects text-only drafts early.
	textDraft, err := actions.CreateContentItem(ctx, owner.ID, actions.ContentItemInput{
		Title:        "No media draft",
		BodyMarkdown: "Text only",
	})
	if err != nil {
		t.Fatal(err)
	}
	targets, _ := model.Query[models.AccountTarget]().WhereEq("account_id", acc.ID).Get(ctx)
	if _, err := actions.PublishContentItem(ctx, owner.ID, textDraft.ID, []actions.PublishDestinationInput{
		{AccountID: acc.ID, TargetID: &targets[0].ID, PublishMode: models.PublishModePublish},
	}); err == nil {
		t.Fatal("expected Instagram text-only draft publication to be rejected")
	}

	// 5. Durable InstagramPublish workflow: IN_PROGRESS -> durable sleep -> FINISHED -> published!
	photoDraft, err := actions.CreateContentItem(ctx, owner.ID, actions.ContentItemInput{
		Title:        "Studio Release",
		BodyMarkdown: "Fresh photo shoot",
		CoverAssetID: &mediaRows[0].ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	pub := models.ContentPublication{
		ContentItemID: photoDraft.ID,
		AccountID:     acc.ID,
		TargetID:      &targets[0].ID,
		Platform:      models.PlatformInstagram,
		PublishMode:   models.PublishModePublish,
		Status:        models.PublicationStatusPublishing,
	}
	if err := model.Create(ctx, &pub); err != nil {
		t.Fatal(err)
	}

	run := workflowtest.Start(client, workflows.InstagramPublish{
		AccountID:     acc.ID,
		PublicationID: pub.ID,
		Caption:       "Fresh photo shoot",
		Media: []workflows.InstagramMediaSpec{
			{AssetID: mediaRows[0].ID, MediaKind: models.MediaKindImage, URL: signedURL},
		},
		PollDelaySec: 5,
		MaxPolls:     4,
	})
	run.AssertStepRan("create_container").
		AssertStepRan("check_status_1").
		AssertSleeping()

	client.Travel(5 * time.Second)
	run.Advance().
		AssertStepRan("check_status_2").
		AssertStepRan("publish_container").
		AssertCompleted()

	reloadedPub, err := model.Find[models.ContentPublication](ctx, pub.ID)
	if err != nil {
		t.Fatal(err)
	}
	if reloadedPub.Status != models.PublicationStatusPublished || reloadedPub.RemotePostID != "ig-published-500" || reloadedPub.RemoteURL != "https://www.instagram.com/p/LIVE500/" {
		t.Fatalf("unexpected Instagram publication after workflow completion: %+v", reloadedPub)
	}

	// 6. Instagram Webhook GET verification + POST HMAC-SHA256 comment auto-reply!
	hookBase := "/api/hooks/instagram/" + acc.PublicIDValue()
	client.Get(hookBase + "?hub.mode=subscribe&hub.verify_token=ig-verify-secret&hub.challenge=hello-ig").
		AssertOK().
		AssertSee("hello-ig")
	client.Get(hookBase + "?hub.mode=subscribe&hub.verify_token=wrong&hub.challenge=hello-ig").
		AssertStatus(http.StatusForbidden)

	responderCfg := `{"welcome_enabled":false,"keyword_rules":[{"keywords":["link"],"match_mode":"contains","reply_mode":"comment","reply_text":"Link in bio!"}],"fallback_enabled":false}`
	if _, err := model.Query[models.PluginBinding]().
		WhereEq("account_id", acc.ID).
		WhereEq("plugin_key", plugins.CommentDMResponderKey).
		Update(ctx, map[string]any{"enabled": true, "config_json": responderCfg}); err != nil {
		t.Fatal(err)
	}

	hookBody := []byte(`{"object":"instagram","entry":[{"id":"17841400999","time":1700000000,"changes":[{"field":"comments","value":{"id":"ig-c-1","text":"send link please","media":{"id":"ig-media-77"},"from":{"id":"u-5","username":"viewer"}}}]}]}`)
	mac := hmac.New(sha256.New, []byte("meta-app-secret"))
	_, _ = mac.Write(hookBody)
	sig := "sha256=" + hex.EncodeToString(mac.Sum(nil))

	client.WithHeader("X-Hub-Signature-256", sig).
		PostBody(hookBase, "application/json", hookBody).
		AssertOK()

	processed, _, err := actions.ProcessNextWithPacer(ctx, nil)
	if err != nil || !processed {
		t.Fatalf("expected Instagram comment reply task to execute: processed=%v err=%v", processed, err)
	}
	if len(igf.commentReplies) != 1 || igf.commentReplies[0] != "Link in bio!" {
		t.Fatalf("unexpected Instagram comment replies: %+v", igf.commentReplies)
	}
}

func TestAnalyticsCollectorScheduledSyncAndDashboardProps(t *testing.T) {
	client := tests.New(t)
	ctx := client.Context()
	xf := newXFake(t)
	xf.wire(client)
	igf := newInstagramFake(t)
	igf.wire(client)

	owner := client.Create(factories.User)
	xAcc, err := actions.ConnectSocialToken(ctx, owner.ID, models.PlatformX, map[string]string{
		"access_token": "x_tok",
		"api_tier":     "basic",
	})
	if err != nil {
		t.Fatal(err)
	}
	igAcc, err := actions.ConnectSocialToken(ctx, owner.ID, models.PlatformInstagram, map[string]string{
		"access_token": "ig_tok",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Enable analytics_collector on both accounts.
	for _, id := range []int64{xAcc.ID, igAcc.ID} {
		if _, err := model.Query[models.PluginBinding]().
			WhereEq("account_id", id).
			WhereEq("plugin_key", plugins.AnalyticsCollectorKey).
			Update(ctx, map[string]any{
				"enabled":     true,
				"config_json": `{"collect_account_metrics":true,"collect_post_metrics":true,"interval_hours":"6","retention_days":90}`,
			}); err != nil {
			t.Fatal(err)
		}
	}

	synced, failed, err := actions.SyncDueAnalytics(ctx)
	if err != nil || synced != 2 || failed != 0 {
		t.Fatalf("expected 2 synced accounts, got synced=%d failed=%d err=%v", synced, failed, err)
	}

	// Calling again immediately skips accounts within the 6-hour cadence.
	synced2, _, err := actions.SyncDueAnalytics(ctx)
	if err != nil || synced2 != 0 {
		t.Fatalf("expected 0 synced within cadence window, got %d (err=%v)", synced2, err)
	}

	// Verify /analytics global dashboard aggregates X (2400) + Instagram (5800) = 8200 followers.
	client.ActingAs(&owner).Get("/analytics").
		AssertOK().
		AssertInertia("Panel/Analytics").
		AssertProp("summary.total_followers", float64(8200)).
		AssertProp("summary.synced_accounts", float64(2)).
		AssertProp("summary.eligible_count", float64(2))

	// Verify per-account /account_analytics page scopes to X (2400 followers).
	client.ActingAs(&owner).Get("/account_analytics?account="+strconv.FormatInt(xAcc.ID, 10)).
		AssertOK().
		AssertInertia("Panel/Analytics").
		AssertProp("summary.total_followers", float64(2400)).
		AssertProp("account.platform", models.PlatformX)

	// Verify manual POST /analytics/sync endpoint works after advancing follower count.
	xf.followers = 2550
	client.ActingAs(&owner).Post("/analytics/sync", nil).AssertRedirect("/analytics")
	client.ActingAs(&owner).Get("/analytics").
		AssertOK().
		AssertProp("summary.total_followers", float64(8350))
}
