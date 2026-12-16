package feature_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"go.laravel.com/laraveltest"
	"go.laravel.com/model"
	"go.laravel.com/webtest"

	"app/actions"
	"app/capabilities"
	"app/database/factories"
	"app/models"
	"app/plugins"
	"app/tests"
)

func TestExecutorNodeCRUDTokenRotationAndLiveCapabilityGating(t *testing.T) {
	client := tests.New(t)
	ctx := client.Context()

	owner := client.Create(factories.User)
	authed := client.ActingAs(&owner)

	// 1. Register an executor node via /executors UI POST action.
	res := authed.WithoutRedirects().PostJSON("/executors", map[string]any{
		"name":            "mac-mini-rpa-01",
		"platforms":       []string{models.PlatformXiaohongshu, models.PlatformDouyin},
		"region_tag":      "cn-shanghai",
		"max_concurrency": 2,
	})
	res.AssertStatus(302)

	// Load /executors to read the one-time flashed bearer token.
	execPage := authed.Get("/executors")
	execPage.AssertOK().AssertInertia("Panel/Executors")
	var issuedToken string
	var nodeID int64
	execPage.AssertInertiaMatches(func(props *webtest.JSON) {
		props.Scope("issued_token", func(tok *webtest.JSON) {
			tok.Where("token", func(v string) bool {
				issuedToken = v
				return strings.HasPrefix(v, "exec_")
			}).Where("node_id", func(v int64) bool {
				nodeID = v
				return v > 0
			}).Etc()
		}).Etc()
	})

	// Token is one-time flash: reloading /executors clears issued_token.
	authed.Get("/executors").AssertOK().AssertProp("issued_token", nil)

	// 2. Connect a Xiaohongshu account via Cookie/StorageState onboarding.
	connectRes := authed.WithoutRedirects().PostJSON("/accounts/remote/cookie", map[string]any{
		"platform":         models.PlatformXiaohongshu,
		"account_type":     models.AccountTypeCreator,
		"display_name":     "Acme XHS Brand",
		"username":         "acme_xhs",
		"external_id":      "xhs-1001",
		"cookies":          `a1=cookie123; web_session=sess456`,
		"executor_node_id": nodeID,
	})
	connectRes.AssertStatus(302)

	accs, err := model.Query[models.Account]().
		WhereEq("owner_user_id", owner.ID).
		WhereEq("platform", models.PlatformXiaohongshu).
		Get(ctx)
	if err != nil || len(accs) != 1 {
		t.Fatalf("expected 1 xiaohongshu account, got %d (%v)", len(accs), err)
	}
	acc := accs[0]
	if acc.WriteEnabled {
		t.Fatalf("expected new RPA account to start in read-only safe mode (WriteEnabled=false)")
	}

	crossPub, _ := plugins.Lookup(plugins.CrossPublisherKey)
	responder, _ := plugins.Lookup(plugins.CommentDMResponderKey)
	analyticsPlugin, _ := plugins.Lookup(plugins.AnalyticsCollectorKey)

	// State 1: Node offline -> publishing, engagement, and analytics are unsupported.
	capOffline, err := capabilities.LoadContext(ctx, acc, nil)
	if err != nil {
		t.Fatal(err)
	}
	if rep := crossPub.Evaluate(capOffline); rep.Level != plugins.SupportUnsupported {
		t.Fatalf("expected cross_publisher unsupported while node offline, got %+v", rep)
	}
	if rep := analyticsPlugin.Evaluate(capOffline); rep.Level != plugins.SupportUnsupported {
		t.Fatalf("expected analytics_collector unsupported while node offline, got %+v", rep)
	}

	// State 2: Worker heartbeats -> node online, analytics supported (read-only), publishing still locked by WriteEnabled=false.
	worker := client.WithHeader("Authorization", "Bearer "+issuedToken)
	worker.PostJSON("/api/executors/heartbeat", map[string]any{
		"status":         "online",
		"platforms":      []string{models.PlatformXiaohongshu, models.PlatformDouyin},
		"worker_version": "0.1.0",
		"browser":        "chromium/133.0",
		"active_jobs":    0,
	}).AssertOK()

	capOnlineReadOnly, err := capabilities.LoadContext(ctx, acc, nil)
	if err != nil {
		t.Fatal(err)
	}
	if rep := analyticsPlugin.Evaluate(capOnlineReadOnly); rep.Level != plugins.SupportFull {
		t.Fatalf("expected analytics_collector full when node online even in read-only mode, got %+v", rep)
	}
	if rep := crossPub.Evaluate(capOnlineReadOnly); rep.Level != plugins.SupportUnsupported {
		t.Fatalf("expected cross_publisher unsupported while WriteEnabled=false, got %+v", rep)
	}

	// State 3: Operator unlocks active sending -> XHS publishing (full) and comment replies (partial, DMs disabled on XHS) unlock.
	authed.WithoutRedirects().PostJSON("/accounts/"+strconv.FormatInt(acc.ID, 10)+"/write-enabled", map[string]any{
		"write_enabled": true,
	}).AssertStatus(302)

	reloadedAcc, err := model.Find[models.Account](ctx, acc.ID)
	if err != nil {
		t.Fatal(err)
	}
	capUnlocked, err := capabilities.LoadContext(ctx, reloadedAcc, nil)
	if err != nil {
		t.Fatal(err)
	}
	if rep := crossPub.Evaluate(capUnlocked); rep.Level != plugins.SupportFull {
		t.Fatalf("expected cross_publisher full when node online + WriteEnabled=true, got %+v", rep)
	}
	if rep := responder.Evaluate(capUnlocked); rep.Level != plugins.SupportPartial {
		t.Fatalf("expected comment_dm_responder partial for Xiaohongshu (comments yes, DM disabled), got %+v", rep)
	}

	// State 4: Rotate node bearer token -> old token rejected, new token accepted.
	authed.WithoutRedirects().PostJSON("/executors/"+strconv.FormatInt(nodeID, 10)+"/rotate-token", map[string]any{}).AssertStatus(302)
	var rotatedToken string
	authed.Get("/executors").AssertOK().AssertInertiaMatches(func(props *webtest.JSON) {
		props.Scope("issued_token", func(tok *webtest.JSON) {
			tok.Where("token", func(v string) bool {
				rotatedToken = v
				return v != ""
			}).Etc()
		}).Etc()
	})
	if rotatedToken == "" || rotatedToken == issuedToken {
		t.Fatalf("expected new rotated token distinct from initial token")
	}

	worker.PostJSON("/api/executors/heartbeat", map[string]any{"status": "online"}).AssertStatus(http.StatusUnauthorized)
	rotatedWorker := client.WithHeader("Authorization", "Bearer "+rotatedToken)
	rotatedWorker.PostJSON("/api/executors/heartbeat", map[string]any{"status": "online"}).AssertOK()

	// State 5: Heartbeat TTL expires -> sweep marks node offline and revokes live caps.
	client.Travel(3 * time.Minute)
	offlined, _, err := actions.SweepExecutorNodesAndLeases(client.Context())
	if err != nil || offlined != 1 {
		t.Fatalf("expected 1 node offlined after heartbeat timeout, got offlined=%d err=%v", offlined, err)
	}
	capExpired, err := capabilities.LoadContext(client.Context(), reloadedAcc, nil)
	if err != nil {
		t.Fatal(err)
	}
	if rep := crossPub.Evaluate(capExpired); rep.Level != plugins.SupportUnsupported {
		t.Fatalf("expected cross_publisher degraded back to unsupported when node goes offline, got %+v", rep)
	}
}

func TestRemoteQRAuthFlowForNewAndReconnectAccount(t *testing.T) {
	client := tests.New(t)
	ctx := client.Context()

	owner := client.Create(factories.User)
	authed := client.ActingAs(&owner)

	node, token, err := actions.CreateExecutorNode(ctx, owner.ID, actions.CreateExecutorNodeInput{
		Name:      "qr-worker-01",
		Platforms: []string{models.PlatformXiaohongshu, models.PlatformWeChatChannels},
	})
	if err != nil {
		t.Fatal(err)
	}
	worker := client.WithHeader("Authorization", "Bearer "+token)

	// Offline node rejects starting QR auth cleanly.
	authed.PostJSON("/accounts/remote/auth/start", map[string]any{
		"platform":         models.PlatformXiaohongshu,
		"executor_node_id": node.ID,
	}).AssertStatus(http.StatusUnprocessableEntity)

	// Bring worker online via heartbeat.
	worker.PostJSON("/api/executors/heartbeat", map[string]any{"status": "online"}).AssertOK()

	// Start QR session from console.
	startRes := authed.PostJSON("/accounts/remote/auth/start", map[string]any{
		"platform":         models.PlatformXiaohongshu,
		"account_type":     models.AccountTypeCreator,
		"display_name":     "XHS Studio",
		"executor_node_id": node.ID,
	}).AssertOK()
	var started map[string]any
	if err := json.Unmarshal([]byte(startRes.Body), &started); err != nil {
		t.Fatal(err)
	}
	sessionID, _ := started["session_id"].(string)
	if sessionID == "" || started["status"] != models.RemoteAuthPending {
		t.Fatalf("unexpected QR start response: %#v", started)
	}

	// Next worker heartbeat discovers the pending QR session automatically.
	hbRes := worker.PostJSON("/api/executors/heartbeat", map[string]any{"status": "online"}).AssertOK()
	var hbBody struct {
		OK                  bool                            `json:"ok"`
		PendingAuthSessions []actions.PendingRemoteAuthView `json:"pending_auth_sessions"`
	}
	if err := json.Unmarshal([]byte(hbRes.Body), &hbBody); err != nil {
		t.Fatal(err)
	}
	if len(hbBody.PendingAuthSessions) != 1 || hbBody.PendingAuthSessions[0].SessionID != sessionID {
		t.Fatalf("expected heartbeat to return pending auth session %q, got %+v", sessionID, hbBody.PendingAuthSessions)
	}

	// Worker uploads captured QR image.
	worker.PostJSON("/api/executors/auth/"+sessionID+"/update", map[string]any{
		"status":            "qr_ready",
		"qr_image_data_url": "data:image/png;base64,iVBORw0KGgo=",
	}).AssertOK()

	// UI poll sees qr_ready + image.
	pollQRRes := authed.Get("/accounts/remote/auth/" + sessionID).AssertOK()
	var pollQR map[string]any
	if err := json.Unmarshal([]byte(pollQRRes.Body), &pollQR); err != nil {
		t.Fatal(err)
	}
	if pollQR["status"] != "qr_ready" || pollQR["qr_image_data_url"] == "" {
		t.Fatalf("expected qr_ready poll response, got %#v", pollQR)
	}

	// Worker completes scan authorization and sends Playwright storage_state cookies.
	worker.PostJSON("/api/executors/auth/"+sessionID+"/update", map[string]any{
		"status":       "authorized",
		"external_id":  "xhs-user-8899",
		"username":     "xhs_studio",
		"display_name": "XHS Studio Official",
		"credentials": map[string]any{
			"storage_state": map[string]any{
				"cookies": []map[string]any{
					{"name": "web_session", "value": "qr_fresh_cookie_value", "domain": ".xiaohongshu.com", "path": "/"},
				},
			},
		},
	}).AssertOK()

	pollDoneRes := authed.Get("/accounts/remote/auth/" + sessionID).AssertOK()
	var pollDone map[string]any
	if err := json.Unmarshal([]byte(pollDoneRes.Body), &pollDone); err != nil {
		t.Fatal(err)
	}
	if pollDone["status"] != "authorized" || pollDone["account_id"] == nil {
		t.Fatalf("expected authorized poll with account_id, got %#v", pollDone)
	}
	accountID := int64(pollDone["account_id"].(float64))

	acc, err := model.Find[models.Account](ctx, accountID)
	if err != nil {
		t.Fatal(err)
	}
	if acc.AuthType != models.AuthTypeQRSession || acc.CredentialsMap()["cookie_header"] != "web_session=qr_fresh_cookie_value" {
		t.Fatalf("unexpected provisioned QR account: %+v creds=%v", acc, acc.CredentialsMap())
	}

	// Simulate expiration and QR re-auth onto the same existing AccountID.
	acc.Status = models.AccountStatusAuthRequired
	errMsg := "cookie expired"
	acc.StatusError = &errMsg
	if err := model.Save(ctx, &acc); err != nil {
		t.Fatal(err)
	}

	reauthRes := authed.PostJSON("/accounts/remote/auth/start", map[string]any{
		"platform":         models.PlatformXiaohongshu,
		"executor_node_id": node.ID,
		"account_id":       acc.ID,
	}).AssertOK()
	var reauthStart map[string]any
	if err := json.Unmarshal([]byte(reauthRes.Body), &reauthStart); err != nil {
		t.Fatal(err)
	}
	reauthID := reauthStart["session_id"].(string)

	worker.PostJSON("/api/executors/auth/"+reauthID+"/update", map[string]any{
		"status":  "authorized",
		"cookies": `web_session=renewed_session_v2`,
	}).AssertOK()

	reloaded, err := model.Find[models.Account](ctx, acc.ID)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Status != models.AccountStatusConnected || reloaded.StatusError != nil ||
		reloaded.CredentialsMap()["cookie_header"] != "web_session=renewed_session_v2" {
		t.Fatalf("expected re-authed account connected with updated cookie, got status=%s err=%v creds=%v",
			reloaded.Status, reloaded.StatusError, reloaded.CredentialsMap())
	}
}

func TestRemoteRPAContentPublishingSignedMediaLeaseRecoveryAndEvents(t *testing.T) {
	client := tests.New(t)
	ctx := client.Context()
	laraveltest.FakeDisk("local")

	owner := client.Create(factories.User)
	authed := client.ActingAs(&owner)

	node, token, err := actions.CreateExecutorNode(ctx, owner.ID, actions.CreateExecutorNodeInput{
		Name:      "xhs-worker-02",
		Platforms: []string{models.PlatformXiaohongshu},
	})
	if err != nil {
		t.Fatal(err)
	}
	worker := client.WithHeader("Authorization", "Bearer "+token)
	worker.PostJSON("/api/executors/heartbeat", map[string]any{"status": "online"}).AssertOK()

	acc, err := actions.ConnectRemoteCookieAccount(ctx, owner.ID, actions.ConnectRemoteCookieInput{
		Platform:       models.PlatformXiaohongshu,
		AccountType:    models.AccountTypeCreator,
		DisplayName:    "XHS Creator",
		ExternalID:     "xhs-creator-1",
		CookiesOrState: `a1=init; web_session=s1`,
		ExecutorNodeID: node.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := actions.SetAccountWriteEnabled(ctx, acc, true); err != nil {
		t.Fatal(err)
	}

	// Enable cross_publisher, comment_dm_responder, and analytics_collector.
	for _, key := range []string{plugins.CrossPublisherKey, plugins.CommentDMResponderKey, plugins.AnalyticsCollectorKey} {
		var cfg map[string]any
		switch key {
		case plugins.CommentDMResponderKey:
			cfg = map[string]any{
				"keyword_rules": []map[string]any{
					{"keywords": []string{"price"}, "match_mode": "contains", "reply_mode": plugins.ReplyModeComment, "reply_text": "Sent DM with pricing link!"},
				},
			}
		case plugins.CrossPublisherKey:
			cfg = map[string]any{"default_mode": "publish", "append_tags": true}
		default:
			cfg = map[string]any{"collect_account_metrics": true, "collect_post_metrics": true, "interval_hours": "6", "retention_days": 90}
		}
		authed.WithoutRedirects().PostJSON("/accounts/"+strconv.FormatInt(acc.ID, 10)+"/plugins", map[string]any{
			"plugin_key": key,
			"enabled":    true,
			"config":     cfg,
		}).AssertStatus(302)
	}

	// Upload cover image asset.
	pngBytes := tinyPNG(t)
	upRes := authed.WithoutRedirects().Upload("/media", nil, webtest.File{
		Field:   "file",
		Name:    "xhs-cover.png",
		Content: pngBytes,
	})
	upRes.AssertStatus(302)

	assets, err := model.Query[models.MediaAsset]().WhereEq("owner_user_id", owner.ID).Get(ctx)
	if err != nil || len(assets) == 0 {
		t.Fatalf("expected uploaded media asset, got %d err=%v", len(assets), err)
	}

	// Create draft and distribute to Xiaohongshu feed target.
	item, err := actions.CreateContentItem(ctx, owner.ID, actions.ContentItemInput{
		Title:         "Autumn Lookbook",
		BodyMarkdown:  "Fresh multi-platform notes.",
		Tags:          []string{"OOTD", "Autumn"},
		CoverAssetID:  new(assets[0].ID),
		MediaAssetIDs: []int64{assets[0].ID},
	})
	if err != nil {
		t.Fatal(err)
	}

	feedTargets, err := model.Query[models.AccountTarget]().
		WhereEq("account_id", acc.ID).
		WhereEq("target_kind", models.TargetKindSocialFeed).
		Get(ctx)
	if err != nil || len(feedTargets) == 0 {
		t.Fatalf("expected default social_feed target, got %d err=%v", len(feedTargets), err)
	}

	pubs, err := actions.PublishContentItem(ctx, owner.ID, item.ID, []actions.PublishDestinationInput{{
		AccountID:   acc.ID,
		TargetID:    new(feedTargets[0].ID),
		PublishMode: models.PublishModePublish,
	}})
	if err != nil || len(pubs) != 1 {
		t.Fatalf("PublishContentItem failed: pubs=%d err=%v", len(pubs), err)
	}

	// Native worker MUST skip remote tasks cleanly.
	processedNative, err := actions.ProcessNext(ctx)
	if err != nil || processedNative {
		t.Fatalf("expected native ProcessNext to skip remote tasks, processed=%v err=%v", processedNative, err)
	}

	// Worker claims task -> gets credentials + signed media URL.
	claimRes := worker.PostJSON("/api/executors/tasks/claim", map[string]any{
		"platforms":     []string{models.PlatformXiaohongshu},
		"lease_seconds": 60,
	}).AssertOK()
	var claimBody struct {
		OK   bool                     `json:"ok"`
		Task *actions.RemoteTaskClaim `json:"task"`
	}
	if err := json.Unmarshal([]byte(claimRes.Body), &claimBody); err != nil {
		t.Fatal(err)
	}
	if claimBody.Task == nil || len(claimBody.Task.Media) != 1 || claimBody.Task.Media[0].SignedURL == "" {
		t.Fatalf("expected remote task claim with signed media URL, got %+v", claimBody.Task)
	}
	if claimBody.Task.Account.Credentials["cookie_header"] != "a1=init; web_session=s1" {
		t.Fatalf("expected decrypted credentials in claim payload, got %#v", claimBody.Task.Account.Credentials)
	}

	// Verify signed URL streams the exact uploaded PNG bytes cleanly.
	signedURL := claimBody.Task.Media[0].SignedURL
	idx := strings.Index(signedURL, "/api/media/signed/")
	if idx < 0 {
		t.Fatalf("unexpected signed media url %q", signedURL)
	}
	mediaRes := client.Get(signedURL[idx:]).AssertOK()
	if !bytes.Equal([]byte(mediaRes.Body), pngBytes) {
		t.Fatalf("expected signed media download to match uploaded PNG bytes")
	}

	// Simulate worker crash & lease expiration -> sweep reclaims task -> worker re-claims cleanly!
	client.Travel(2 * time.Minute)
	worker.PostJSON("/api/executors/heartbeat", map[string]any{"status": "online"}).AssertOK()

	reclaimRes := worker.PostJSON("/api/executors/tasks/claim", map[string]any{
		"lease_seconds": 120,
	}).AssertOK()
	var reclaimBody struct {
		OK   bool                     `json:"ok"`
		Task *actions.RemoteTaskClaim `json:"task"`
	}
	if err := json.Unmarshal([]byte(reclaimRes.Body), &reclaimBody); err != nil {
		t.Fatal(err)
	}
	if reclaimBody.Task == nil || reclaimBody.Task.TaskID != claimBody.Task.TaskID || reclaimBody.Task.Attempts != 2 {
		t.Fatalf("expected reclaimed task id=%d attempts=2, got %+v", claimBody.Task.TaskID, reclaimBody.Task)
	}

	// Worker reports completion + refreshed cookie.
	worker.PostJSON("/api/executors/tasks/"+strconv.FormatInt(reclaimBody.Task.TaskID, 10)+"/report", map[string]any{
		"outcome":         "done",
		"remote_post_id":  "xhs-note-7788",
		"remote_url":      "https://www.xiaohongshu.com/explore/xhs-note-7788",
		"updated_cookies": "a1=init; web_session=refreshed_after_post",
	}).AssertOK()

	updatedPub, err := model.Find[models.ContentPublication](client.Context(), pubs[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if updatedPub.Status != models.PublicationStatusPublished || updatedPub.RemotePostID != "xhs-note-7788" {
		t.Fatalf("expected publication published with remote_post_id, got %+v", updatedPub)
	}

	// Worker pushes scraped comment + metrics -> triggers comment reply task & records snapshots.
	worker.PostJSON("/api/executors/events", map[string]any{
		"account_id": acc.ID,
		"events": []map[string]any{
			{
				"external_message_id": "c-901",
				"event_kind":          "comment",
				"external_target_id":  "xhs-note-7788",
				"sender_id":           "fan-1",
				"sender_name":         "Reader Alice",
				"text":                "What is the price?",
			},
		},
		"metrics": []map[string]any{
			{
				"scope":       "account",
				"followers":   12500,
				"posts_count": 34,
				"views":       98000,
				"likes":       4200,
			},
			{
				"scope":              "post",
				"external_object_id": "xhs-note-7788",
				"object_title":       "Autumn Lookbook",
				"views":              6500,
				"likes":              420,
				"comments":           38,
				"shares":             19,
			},
		},
	}).AssertOK()

	// Worker claims the queued comment reply task generated by comment_dm_responder!
	replyClaimRes := worker.PostJSON("/api/executors/tasks/claim", map[string]any{}).AssertOK()
	var replyClaim struct {
		OK   bool                     `json:"ok"`
		Task *actions.RemoteTaskClaim `json:"task"`
	}
	if err := json.Unmarshal([]byte(replyClaimRes.Body), &replyClaim); err != nil {
		t.Fatal(err)
	}
	if replyClaim.Task == nil || replyClaim.Task.ActionType != models.TaskActionReplyComment ||
		replyClaim.Task.Payload.Text != "Sent DM with pricing link!" {
		t.Fatalf("expected queued remote engage.reply_comment task, got %+v", replyClaim.Task)
	}

	// Verify risk_challenge report triggers cooldown and blocks writes until cleared.
	worker.PostJSON("/api/executors/tasks/"+strconv.FormatInt(replyClaim.Task.TaskID, 10)+"/report", map[string]any{
		"outcome":          "risk_challenge",
		"cooldown_seconds": 1800,
		"error_message":    "slider captcha triggered",
	}).AssertOK()

	cooledAcc, _ := model.Find[models.Account](client.Context(), acc.ID)
	if cooledAcc.Status != models.AccountStatusCooldown || cooledAcc.RiskCooldownUntil == nil {
		t.Fatalf("expected account in cooldown status, got %+v", cooledAcc)
	}

	// Analytics dashboard displays pushed XHS metrics & inbound events!
	authed.Get("/analytics").AssertOK().
		AssertInertia("Panel/Analytics").
		AssertProp("summary.total_followers", float64(12500))

	// Clear cooldown via AccountSettings route.
	authed.WithoutRedirects().PostJSON("/accounts/"+strconv.FormatInt(acc.ID, 10)+"/remote", map[string]any{
		"clear_cooldown": true,
	}).AssertStatus(302)
	cleared, _ := model.Find[models.Account](client.Context(), acc.ID)
	if cleared.Status != models.AccountStatusConnected || cleared.RiskCooldownUntil != nil {
		t.Fatalf("expected cooldown cleared, got status=%s until=%v", cleared.Status, cleared.RiskCooldownUntil)
	}
}

func TestExecutorNodeIsolationAndSecurityBoundaries(t *testing.T) {
	client := tests.New(t)
	ctx := client.Context()

	userA := client.Create(factories.User)
	userB := client.Create(factories.User)

	nodeA, tokA, err := actions.CreateExecutorNode(ctx, userA.ID, actions.CreateExecutorNodeInput{
		Name:      "node-a",
		Platforms: []string{models.PlatformDouyin},
	})
	if err != nil {
		t.Fatal(err)
	}
	nodeB, tokB, err := actions.CreateExecutorNode(ctx, userB.ID, actions.CreateExecutorNodeInput{
		Name:      "node-b",
		Platforms: []string{models.PlatformDouyin},
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = nodeA

	accB, err := actions.ConnectRemoteCookieAccount(ctx, userB.ID, actions.ConnectRemoteCookieInput{
		Platform:       models.PlatformDouyin,
		DisplayName:    "UserB Douyin",
		ExternalID:     "dy-b-1",
		CookiesOrState: `sessionid=secret_b`,
		ExecutorNodeID: nodeB.ID,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Missing / invalid bearer returns 401.
	client.PostJSON("/api/executors/heartbeat", map[string]any{"status": "online"}).AssertStatus(http.StatusUnauthorized)
	client.WithHeader("Authorization", "Bearer exec_invalid").
		PostJSON("/api/executors/heartbeat", map[string]any{"status": "online"}).
		AssertStatus(http.StatusUnauthorized)

	// NodeA cannot push events/metrics to UserB's account (403 Forbidden).
	client.WithHeader("Authorization", "Bearer "+tokA).
		PostJSON("/api/executors/events", map[string]any{
			"account_id": accB.ID,
			"metrics":    []map[string]any{{"scope": "account", "followers": 999}},
		}).AssertStatus(http.StatusForbidden)

	// UserA web UI cannot delete NodeB.
	client.ActingAs(&userA).WithoutRedirects().PostJSON("/executors/"+strconv.FormatInt(nodeB.ID, 10)+"/delete", map[string]any{}).AssertStatus(http.StatusNotFound)

	// NodeB authenticates fine.
	client.WithHeader("Authorization", "Bearer "+tokB).
		PostJSON("/api/executors/heartbeat", map[string]any{"status": "online"}).
		AssertOK()
}
