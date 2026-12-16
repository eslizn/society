package feature_test

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"go.laravel.com/laraveltest"
	"go.laravel.com/model"
	"go.laravel.com/webtest"

	"app/actions"
	"app/database/factories"
	"app/models"
	"app/plugins"
	"app/services"
	"app/tests"
	"app/wechatoa"
)

type weChatFake struct {
	server *httptest.Server

	mu            sync.Mutex
	tokenCalls    int
	materialCalls int
	uploadImg     int
	draftCalls    []map[string]any
	publishCalls  []string
	csMessages    []map[string]any
}

func newWeChatFake(t *testing.T) *weChatFake {
	t.Helper()
	f := &weChatFake{}
	f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()

		switch r.URL.Path {
		case "/cgi-bin/token":
			f.tokenCalls++
			if r.URL.Query().Get("secret") == "bad_secret" {
				_ = json.NewEncoder(w).Encode(map[string]any{"errcode": 40125, "errmsg": "invalid appsecret"})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token": "wx_test_token_" + strconv.Itoa(f.tokenCalls),
				"expires_in":   7200,
			})
		case "/cgi-bin/material/add_material":
			f.materialCalls++
			_ = json.NewEncoder(w).Encode(map[string]any{
				"media_id": "wx_thumb_media_" + strconv.Itoa(f.materialCalls),
				"url":      "https://mmbiz.qpic.cn/thumb_" + strconv.Itoa(f.materialCalls) + ".png",
			})
		case "/cgi-bin/media/uploadimg":
			f.uploadImg++
			_ = json.NewEncoder(w).Encode(map[string]any{
				"url": "https://mmbiz.qpic.cn/inline_" + strconv.Itoa(f.uploadImg) + ".png",
			})
		case "/cgi-bin/draft/add":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			f.draftCalls = append(f.draftCalls, body)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"media_id": "wx_draft_" + strconv.Itoa(len(f.draftCalls)),
			})
		case "/cgi-bin/freepublish/submit":
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			f.publishCalls = append(f.publishCalls, body["media_id"])
			_ = json.NewEncoder(w).Encode(map[string]any{
				"errcode":    0,
				"publish_id": "wx_pub_" + strconv.Itoa(len(f.publishCalls)),
			})
		case "/cgi-bin/message/custom/send":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			f.csMessages = append(f.csMessages, body)
			_ = json.NewEncoder(w).Encode(map[string]any{"errcode": 0, "errmsg": "ok"})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(f.server.Close)

	return f
}

func (f *weChatFake) install(client *laraveltest.Client) {
	services.From(client.Context()).WeChatOA.BaseURL = f.server.URL
}

func tinyPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{R: 59, G: 130, B: 246, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}

	return buf.Bytes()
}

func TestWeChatOAOnboardingDynamicSidebarAndSettingsUpdate(t *testing.T) {
	client := tests.New(t)
	wx := newWeChatFake(t)
	wx.install(client)

	owner := client.Create(factories.User)

	// Invalid secret is rejected cleanly without creating an account.
	client.ActingAs(&owner).PostJSON("/accounts/wechat-oa", map[string]any{
		"display_name": "Bad OA",
		"account_type": models.AccountTypeService,
		"verified":     true,
		"app_id":       "wx_bad_001",
		"app_secret":   "bad_secret",
	}).AssertRedirect("/accounts")

	count, err := model.Query[models.Account]().WhereEq("platform", models.PlatformWeChatOA).Count(client.Context())
	if err != nil || count != 0 {
		t.Fatalf("expected 0 WeChat OA accounts after invalid secret, got %d (err=%v)", count, err)
	}

	// Register two distinct WeChat OA accounts (proves partial unique indexes work with telegram_id=0).
	client.ActingAs(&owner).PostJSON("/accounts/wechat-oa", map[string]any{
		"display_name":  "Acme Service",
		"account_type":  models.AccountTypeService,
		"verified":      true,
		"app_id":        "wx_service_001",
		"app_secret":    "valid_secret_1",
		"webhook_token": "tok_service_1",
	}).AssertRedirect("/account_overview?account=1")

	client.ActingAs(&owner).PostJSON("/accounts/wechat-oa", map[string]any{
		"display_name": "Acme Sub",
		"account_type": models.AccountTypeSubscription,
		"verified":     false,
		"app_id":       "wx_sub_002",
		"app_secret":   "valid_secret_2",
	}).AssertRedirect("/account_overview?account=2")

	// Duplicate AppID is rejected.
	client.ActingAs(&owner).PostJSON("/accounts/wechat-oa", map[string]any{
		"display_name": "Duplicate",
		"account_type": models.AccountTypeService,
		"verified":     true,
		"app_id":       "wx_service_001",
		"app_secret":   "valid_secret_1",
	}).AssertRedirect("/accounts")

	// Verified WeChat OA sidebar dynamically shows Analytics + Cross publisher + Comment & DM responder + Analytics collector (Telegram plugins hidden).
	client.ActingAs(&owner).Get("/account_overview?account=1").
		AssertOK().
		AssertInertia("Panel/AccountOverview").
		AssertProp("account.platform", models.PlatformWeChatOA).
		AssertProp("account.verified", true).
		AssertProp("panel.navigation.1.items.0.key", "account_overview").
		AssertProp("panel.navigation.1.items.1.key", "account_targets").
		AssertProp("panel.navigation.1.items.2.key", "account_analytics").
		AssertProp("panel.navigation.1.items.3.key", "plugin_cross_publisher").
		AssertProp("panel.navigation.1.items.4.key", "plugin_comment_dm_responder").
		AssertProp("panel.navigation.1.items.5.key", "plugin_analytics_collector").
		AssertProp("panel.navigation.1.items.6.key", "account_settings").
		AssertPropMissing("panel.navigation.1.items.7")

	// Unverified subscription account evaluates Comment & DM responder as partial (passive works, 48h CS locked).
	client.ActingAs(&owner).Get("/plugins").
		AssertOK().
		AssertInertia("Panel/Plugins").
		AssertProp("plugins.3.key", plugins.CrossPublisherKey).
		AssertProp("plugins.3.evaluations.0.support.level", string(plugins.SupportFull)).
		AssertProp("plugins.4.key", plugins.CommentDMResponderKey).
		AssertProp("plugins.4.evaluations.0.support.level", string(plugins.SupportFull)).
		AssertProp("plugins.4.evaluations.1.support.level", string(plugins.SupportPartial))

	// Update WeChat OA credentials & enable Safe Mode AES key.
	aesKey := "abcdefghijklmnopqrstuvwxyz0123456789ABCDEFG"
	client.ActingAs(&owner).PostJSON("/accounts/2/wechat-oa", map[string]any{
		"display_name":     "Acme Sub Verified",
		"account_type":     models.AccountTypeSubscription,
		"verified":         true,
		"encoding_aes_key": aesKey,
	}).AssertRedirect("/account_settings?account=2")

	client.ActingAs(&owner).Get("/account_settings?account=2").
		AssertOK().
		AssertProp("account.display_name", "Acme Sub Verified").
		AssertProp("account.verified", true).
		AssertProp("account.has_encoding_aes_key", true)
}

func TestWeChatOAWebhookChallengePassiveSafeModeAndAsyncCSReply(t *testing.T) {
	client := tests.New(t)
	ctx := client.Context()
	wx := newWeChatFake(t)
	wx.install(client)

	owner := client.Create(factories.User)
	aesKey := "abcdefghijklmnopqrstuvwxyz0123456789ABCDEFG"
	token := "wx_verify_tok_99"
	appID := "wx_hook_test_01"

	acc, err := actions.RegisterWeChatOA(ctx, owner.ID, actions.RegisterWeChatOAInput{
		AppID:          appID,
		AppSecret:      "good_secret",
		DisplayName:    "Hook OA",
		AccountType:    models.AccountTypeService,
		Verified:       true,
		WebhookToken:   token,
		EncodingAESKey: aesKey,
	})
	if err != nil {
		t.Fatal(err)
	}
	acc.Enabled = true
	if err := model.Save(ctx, acc); err != nil {
		t.Fatal(err)
	}

	hookPath := "/api/hooks/wechat_oa/" + acc.PublicIDValue()
	ts := "1734301000"
	nonce := "abc987"
	sig := wechatoa.Sign(token, ts, nonce)

	// 1. GET echostr verification: bad sig -> 403, valid sig -> echoes echostr.
	client.Get(hookPath + "?signature=bad&timestamp=" + ts + "&nonce=" + nonce + "&echostr=hello_wx").
		AssertStatus(http.StatusForbidden)
	client.Get(hookPath + "?signature=" + sig + "&timestamp=" + ts + "&nonce=" + nonce + "&echostr=hello_wx").
		AssertOK().
		AssertSee("hello_wx")

	// Enable Comment & DM responder with welcome greeting, passive keyword, and async 48h CS keyword.
	client.ActingAs(&owner).PostJSON("/accounts/"+strconv.FormatInt(acc.ID, 10)+"/plugins", map[string]any{
		"plugin_key": plugins.CommentDMResponderKey,
		"mode":       models.BindingModeOverride,
		"enabled":    true,
		"config": map[string]any{
			"welcome_enabled": true,
			"welcome_text":    "Welcome to Hook OA!",
			"keyword_rules": []map[string]any{
				{
					"keywords":   []string{"pricing"},
					"match_mode": "contains",
					"reply_mode": "passive",
					"reply_text": "Plans start at $9/mo.",
				},
				{
					"keywords":   []string{"vip"},
					"match_mode": "exact",
					"reply_mode": "dm",
					"reply_text": "Connecting you to VIP 48h support.",
				},
			},
			"fallback_enabled": false,
		},
	}).AssertRedirect("/plugin_comment_dm_responder?account=" + strconv.FormatInt(acc.ID, 10))

	// 2. Plaintext subscribe event -> synchronous passive XML welcome reply.
	subXML := `<xml><ToUserName><![CDATA[gh_hook]]></ToUserName><FromUserName><![CDATA[oSubUser1]]></FromUserName><CreateTime>1734301001</CreateTime><MsgType><![CDATA[event]]></MsgType><Event><![CDATA[subscribe]]></Event></xml>`
	client.PostBody(hookPath+"?signature="+sig+"&timestamp="+ts+"&nonce="+nonce, "application/xml", []byte(subXML)).
		AssertOK().
		AssertSee("Welcome to Hook OA!")

	// 3. Safe Mode (AES-256-CBC) text message matching "pricing" -> returns encrypted XML reply.
	pricingXML := `<xml><ToUserName><![CDATA[gh_hook]]></ToUserName><FromUserName><![CDATA[oUserPricing]]></FromUserName><CreateTime>1734301002</CreateTime><MsgType><![CDATA[text]]></MsgType><Content><![CDATA[Tell me about PRICING please]]></Content><MsgId>90001</MsgId></xml>`
	encPayload, err := wechatoa.EncryptMessage(aesKey, appID, []byte(pricingXML))
	if err != nil {
		t.Fatal(err)
	}
	msgSig := wechatoa.Sign(token, ts, nonce, encPayload)
	encReqXML := `<xml><ToUserName><![CDATA[gh_hook]]></ToUserName><Encrypt><![CDATA[` + encPayload + `]]></Encrypt></xml>`

	resp := client.PostBody(hookPath+"?signature="+sig+"&timestamp="+ts+"&nonce="+nonce+"&encrypt_type=aes&msg_signature="+msgSig, "application/xml", []byte(encReqXML)).
		AssertOK()

	var replyEnv struct {
		Encrypt      string `xml:"Encrypt"`
		MsgSignature string `xml:"MsgSignature"`
		TimeStamp    string `xml:"TimeStamp"`
		Nonce        string `xml:"Nonce"`
	}
	if err := xml.Unmarshal([]byte(resp.Body), &replyEnv); err != nil {
		t.Fatalf("expected encrypted XML reply, got %q: %v", resp.Body, err)
	}
	if !wechatoa.VerifyMsgSignature(token, replyEnv.TimeStamp, replyEnv.Nonce, replyEnv.Encrypt, replyEnv.MsgSignature) {
		t.Fatal("encrypted passive reply msg_signature invalid")
	}
	decryptedReply, err := wechatoa.DecryptMessage(aesKey, replyEnv.Encrypt, appID)
	if err != nil {
		t.Fatalf("failed to decrypt passive reply: %v", err)
	}
	if !strings.Contains(string(decryptedReply), "Plans start at $9/mo.") {
		t.Fatalf("unexpected decrypted passive reply: %s", decryptedReply)
	}

	// 4. Async 48h CS API keyword ("vip") -> returns "success", enqueues DeliveryTask, delivers via custom/send.
	vipXML := `<xml><ToUserName><![CDATA[gh_hook]]></ToUserName><FromUserName><![CDATA[oVipUser]]></FromUserName><CreateTime>1734301003</CreateTime><MsgType><![CDATA[text]]></MsgType><Content><![CDATA[vip]]></Content><MsgId>90002</MsgId></xml>`
	client.PostBody(hookPath+"?signature="+sig+"&timestamp="+ts+"&nonce="+nonce, "application/xml", []byte(vipXML)).
		AssertOK().
		AssertSee("success")

	processed, err := actions.ProcessNext(ctx)
	if err != nil || !processed {
		t.Fatalf("expected async WeChat CS task to be processed (processed=%v, err=%v)", processed, err)
	}

	wx.mu.Lock()
	defer wx.mu.Unlock()
	if len(wx.csMessages) != 1 || wx.csMessages[0]["touser"] != "oVipUser" {
		t.Fatalf("expected 1 WeChat CS message to oVipUser, got %+v", wx.csMessages)
	}
}

func TestMediaLibraryAndCrossPlatformContentHubPublishingEndToEnd(t *testing.T) {
	client := tests.New(t, laraveltest.FakeDisk("local"))
	ctx := client.Context()

	tg := newTelegramFake(t)
	tg.install(client)
	wx := newWeChatFake(t)
	wx.install(client)

	owner := client.Create(factories.User)
	stranger := client.Create(factories.User)

	// 1. Upload PNG cover asset via Media Library (go.laravel.com/storage).
	pngBytes := tinyPNG(t)
	client.ActingAs(&owner).Upload("/media", nil, webtest.File{
		Field:   "file",
		Name:    "hero-cover.png",
		Content: pngBytes,
	}).AssertRedirect("/content")

	assets, err := model.Query[models.MediaAsset]().WhereEq("owner_user_id", owner.ID).Get(ctx)
	if err != nil || len(assets) != 1 {
		t.Fatalf("expected 1 stored media asset, got %d (err=%v)", len(assets), err)
	}
	asset := assets[0]
	if asset.MediaKind != models.MediaKindImage || asset.SHA256 == "" {
		t.Fatalf("unexpected media asset metadata: %+v", asset)
	}
	client.Disk("local").AssertExists(asset.Path)

	// Owner can fetch the media file; stranger gets 404.
	filePath := "/media/" + strconv.FormatInt(asset.ID, 10) + "/file"
	client.ActingAs(&owner).Get(filePath).AssertOK()
	client.ActingAs(&stranger).Get(filePath).AssertNotFound()

	// 2. Connect enabled WeChat OA + enabled Telegram Bot with a managed Channel.
	wxAcc, err := actions.RegisterWeChatOA(ctx, owner.ID, actions.RegisterWeChatOAInput{
		AppID:       "wx_pub_001",
		AppSecret:   "good_secret",
		DisplayName: "Tech Weekly OA",
		AccountType: models.AccountTypeService,
		Verified:    true,
	})
	if err != nil {
		t.Fatal(err)
	}
	wxAcc.Enabled = true
	if err := model.Save(ctx, wxAcc); err != nil {
		t.Fatal(err)
	}

	tgBot := client.Create(factories.Account, func(a *models.Account) {
		a.OwnerUserID = owner.ID
		a.Username = "publish_bot"
		a.Enabled = true
		a.WriteEnabled = true
		a.Status = models.AccountStatusOK
	})
	tgChannel := client.Create(factories.AccountTarget, func(tgT *models.AccountTarget) {
		tgT.AccountID = tgBot.ID
		tgT.TelegramChatID = -100555666777
		tgT.ChatType = models.ChatTypeChannel
		tgT.Title = "Product News Channel"
		tgT.Managed = true
		tgT.Role = models.RoleAdministrator
		tgT.PermissionsJSON = `{"can_post_messages":true,"can_delete_messages":true}`
	})

	// 3. Author a master draft with cover image and distribute to BOTH WeChat OA (Draft Box) and Telegram Channel (Direct Publish).
	client.ActingAs(&owner).PostJSON("/content", map[string]any{
		"title":          "Spring Launch Notes",
		"summary":        "Multi-platform hosting is now live.",
		"body_markdown":  "# Launch\n\nWrite once, distribute **everywhere**.",
		"tags":           "launch, engineering",
		"cover_asset_id": asset.ID,
	}).AssertRedirect("/content")

	items, err := model.Query[models.ContentItem]().WhereEq("owner_user_id", owner.ID).Get(ctx)
	if err != nil || len(items) != 1 {
		t.Fatalf("expected 1 content draft, got %d (err=%v)", len(items), err)
	}
	item := items[0]

	client.ActingAs(&owner).PostJSON("/content/"+strconv.FormatInt(item.ID, 10)+"/publish", map[string]any{
		"destinations": []map[string]any{
			{"account_id": wxAcc.ID, "publish_mode": models.PublishModeDraft},
			{"account_id": tgBot.ID, "target_id": tgChannel.ID, "publish_mode": models.PublishModePublish},
		},
	}).AssertRedirect("/content")

	// Drain both delivery tasks.
	for range 2 {
		processed, procErr := actions.ProcessNext(ctx)
		if procErr != nil || !processed {
			t.Fatalf("expected publishing task to succeed (processed=%v, err=%v)", processed, procErr)
		}
	}

	pubs, err := model.Query[models.ContentPublication]().WhereEq("content_item_id", item.ID).OrderBy("id").Get(ctx)
	if err != nil || len(pubs) != 2 {
		t.Fatalf("expected 2 publications, got %d (err=%v)", len(pubs), err)
	}
	if pubs[0].Status != models.PublicationStatusDraftSaved || pubs[0].RemotePostID != "wx_draft_1" {
		t.Fatalf("unexpected WeChat publication state: %+v", pubs[0])
	}
	if pubs[1].Status != models.PublicationStatusPublished || pubs[1].RemotePostID == "" {
		t.Fatalf("unexpected Telegram publication state: %+v", pubs[1])
	}

	reloadedItem, err := model.Find[models.ContentItem](ctx, item.ID)
	if err != nil || reloadedItem.Status != models.ContentStatusPublished {
		t.Fatalf("expected parent ContentItem status=published, got %q (err=%v)", reloadedItem.Status, err)
	}

	// Verify cover media_id was cached on MediaAsset so a second WeChat draft skips add_material.
	if _, err := actions.PublishContentItem(ctx, owner.ID, item.ID, []actions.PublishDestinationInput{
		{AccountID: wxAcc.ID, PublishMode: models.PublishModePublish},
	}); err != nil {
		t.Fatal(err)
	}
	if processed, err := actions.ProcessNext(ctx); err != nil || !processed {
		t.Fatalf("expected second WeChat publish to succeed (processed=%v, err=%v)", processed, err)
	}

	wx.mu.Lock()
	materialCalls := wx.materialCalls
	draftCount := len(wx.draftCalls)
	publishCount := len(wx.publishCalls)
	wx.mu.Unlock()

	if materialCalls != 1 {
		t.Fatalf("expected cached WeChat cover material to upload only once, got %d uploads", materialCalls)
	}
	if draftCount != 2 || publishCount != 1 {
		t.Fatalf("expected 2 WeChat drafts and 1 freepublish, got drafts=%d publish=%d", draftCount, publishCount)
	}

	// Verify Telegram received multipart sendPhoto.
	if photoCalls := tg.callsFor("sendPhoto"); len(photoCalls) != 1 {
		t.Fatalf("expected 1 Telegram Bot API sendPhoto call, got %d", len(photoCalls))
	}

	// 4. Scheduled publication stays scheduled until its time arrives, then dispatches cleanly.
	future := time.Now().UTC().Add(2 * time.Hour).Truncate(time.Minute)
	schedPubs, err := actions.PublishContentItem(ctx, owner.ID, item.ID, []actions.PublishDestinationInput{
		{AccountID: wxAcc.ID, PublishMode: models.PublishModeDraft, ScheduledAt: &future},
	})
	if err != nil || len(schedPubs) != 1 || schedPubs[0].Status != models.PublicationStatusScheduled {
		t.Fatalf("expected scheduled publication, got %+v (err=%v)", schedPubs, err)
	}
	if n, err := actions.DispatchDuePublications(ctx); err != nil || n != 0 {
		t.Fatalf("expected 0 due publications before scheduled time, got %d (err=%v)", n, err)
	}
	client.Travel(3 * time.Hour)
	if n, err := actions.DispatchDuePublications(ctx); err != nil || n != 1 {
		t.Fatalf("expected 1 due publication after traveling forward, got %d (err=%v)", n, err)
	}

	// 5. Content Hub page renders items, media, and destinations cleanly.
	client.ActingAs(&owner).Get("/content").
		AssertOK().
		AssertInertia("Panel/ContentHub").
		AssertProp("items.0.title", "Spring Launch Notes").
		AssertProp("media.0.original_name", "hero-cover.png")

	// 6. Deleting media asset cleans up both DB row and storage disk file.
	client.ActingAs(&owner).Post("/media/"+strconv.FormatInt(asset.ID, 10)+"/delete", nil).
		AssertRedirect("/content")
	client.Disk("local").AssertMissing(asset.Path)
}
