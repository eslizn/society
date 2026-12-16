// Package wechatoa implements the connectors.Driver, WebhookDriver, and
// TokenDriver for WeChat Official Accounts (微信公众号).
package wechatoa

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"go.laravel.com/model"
	"go.laravel.com/storage"
	"go.laravel.com/web"

	"app/capabilities"
	"app/connectors"
	"app/i18n"
	"app/models"
	"app/plugins"
	"app/services"
	wxclient "app/wechatoa"
)

const (
	maxWebhookBodyBytes = 1 << 20
	maxWeChatImageBytes = 10 << 20
)

func init() {
	Register()
}

// Register installs the WeChat Official Account driver in the global connectors registry.
func Register() {
	connectors.Register(Driver{})
}

// Driver implements connectors.Driver, connectors.WebhookDriver, and connectors.TokenDriver.
type Driver struct{}

func (Driver) Meta() connectors.PlatformMeta {
	return connectors.PlatformMeta{
		Key:         models.PlatformWeChatOA,
		Label:       "WeChat Official Account",
		Description: "Draft box publishing, article distribution, customer service & keyword auto-replies via Official Account API.",
		Icon:        "megaphone",
		Tier:        connectors.TierOfficialAPI,
		Category:    "hybrid",
		Integrated:  true,
		AuthOptions: []connectors.AuthOption{
			{
				AccountType: models.AccountTypeService,
				AuthType:    models.AuthTypeToken,
				Label:       "Service Account (AppID & Secret)",
				Description: "Connect via Official Account AppID, AppSecret, and Webhook token.",
				Available:   true,
			},
			{
				AccountType: models.AccountTypeSubscription,
				AuthType:    models.AuthTypeToken,
				Label:       "Subscription Account (AppID & Secret)",
				Description: "Draft box & passive keyword auto-reply (verified accounts also unlock 48h customer service).",
				Available:   true,
			},
		},
	}
}

func (Driver) ResolveCapabilities(in capabilities.ResolveInput) capabilities.Resolution {
	tr := func(s string) string { return i18n.TextL(in.Locale, s) }
	account := in.Account
	target := in.Target
	meta := account.Meta()

	caps := capabilities.Set{
		capabilities.RuntimeOfficialAPI: true,
		capabilities.EngageReadDM:       true,
	}
	missing := map[capabilities.Cap]string{}
	notes := []string{}

	if target != nil {
		switch target.EffectiveTargetKind() {
		case models.TargetKindSocialDraftBox:
			caps[capabilities.TargetSocialDraftBox] = true
		case models.TargetKindSocialFeed:
			caps[capabilities.TargetSocialFeed] = true
		}
	}

	if !account.WriteEnabled {
		reason := tr("Account is in Read-only Safe Mode. Enable active sending in Settings to publish or reply.")
		for _, c := range []capabilities.Cap{
			capabilities.PublishDraft,
			capabilities.PublishArticleHTML,
			capabilities.PublishImage,
			capabilities.PublishText,
			capabilities.EngageKeywordAutoReply,
			capabilities.EngageReplyDM,
		} {
			missing[c] = reason
		}
	} else {
		caps[capabilities.PublishDraft] = true
		caps[capabilities.PublishArticleHTML] = true
		caps[capabilities.PublishImage] = true
		caps[capabilities.PublishText] = true
		caps[capabilities.EngageKeywordAutoReply] = true

		if target != nil && target.IsSocialDraftBox() {
			missing[capabilities.EngageReplyDM] = tr("Customer service replies operate at the account level rather than inside Draft Box.")
		} else if meta.Verified {
			caps[capabilities.EngageReplyDM] = true
			caps[capabilities.AnalyticsAccount] = true
			caps[capabilities.PublishDelete] = true
		} else {
			missing[capabilities.EngageReplyDM] = tr("Requires a verified WeChat Official Account for 48-hour customer service replies; passive 5-second webhook keyword replies remain available.")
			missing[capabilities.AnalyticsAccount] = tr("Account analytics require a verified WeChat Official Account.")
			notes = append(notes, tr("Unverified Official Accounts support Draft Box saving and 5-second passive keyword auto-replies."))
		}
	}

	chips := []capabilities.SummaryChip{
		{Label: tr("Official API"), Color: "info"},
	}
	if meta.Verified {
		chips = append(chips, capabilities.SummaryChip{Label: tr("Verified"), Color: "success"})
	} else {
		chips = append(chips, capabilities.SummaryChip{Label: tr("Unverified"), Color: "warning"})
	}
	if !account.WriteEnabled {
		chips = append(chips, capabilities.SummaryChip{Label: tr("Read-only safe mode"), Color: "warning"})
	} else {
		chips = append(chips, capabilities.SummaryChip{Label: tr("Draft box ready"), Color: "success"})
		if caps[capabilities.EngageReplyDM] {
			chips = append(chips, capabilities.SummaryChip{Label: tr("48h CS reply"), Color: "info"})
		}
	}

	return capabilities.Resolution{
		Caps:           caps,
		MissingReasons: missing,
		Notes:          notes,
		SummaryChips:   chips,
	}
}

// ValidateAndConnect verifies AppID and AppSecret against WeChat's token endpoint.
func (Driver) ValidateAndConnect(ctx context.Context, input map[string]string) (*connectors.AuthResult, error) {
	appID := strings.TrimSpace(input["app_id"])
	appSecret := strings.TrimSpace(input["app_secret"])
	webhookToken := strings.TrimSpace(input["webhook_token"])
	encodingAESKey := strings.TrimSpace(input["encoding_aes_key"])
	displayName := strings.TrimSpace(input["display_name"])
	accountType := strings.TrimSpace(input["account_type"])
	verified := strings.EqualFold(strings.TrimSpace(input["verified"]), "true") || strings.TrimSpace(input["verified"]) == "1"

	if appID == "" || appSecret == "" {
		return nil, errors.New("app_id and app_secret are required")
	}
	if encodingAESKey != "" && len(encodingAESKey) != 43 {
		return nil, errors.New("encoding_aes_key must be exactly 43 characters when provided")
	}
	if accountType != models.AccountTypeService && accountType != models.AccountTypeSubscription {
		accountType = models.AccountTypeService
	}
	if displayName == "" {
		displayName = appID
	}

	if _, err := services.From(ctx).WeChatOA.VerifyCredentials(ctx, appID, appSecret); err != nil {
		return nil, err
	}

	creds := map[string]any{
		"app_id":        appID,
		"app_secret":    appSecret,
		"webhook_token": webhookToken,
	}
	if encodingAESKey != "" {
		creds["encoding_aes_key"] = encodingAESKey
	}

	return &connectors.AuthResult{
		ExternalID:  appID,
		DisplayName: displayName,
		AccountType: accountType,
		Credentials: creds,
		Meta: models.AccountMeta{
			Verified: verified,
		},
	}, nil
}

func credentialsOf(acc models.Account) (appID, appSecret, webhookToken, encodingAESKey string) {
	creds := acc.CredentialsMap()
	if v, ok := creds["app_id"].(string); ok {
		appID = strings.TrimSpace(v)
	}
	if appID == "" {
		appID = acc.EffectiveExternalID()
	}
	if v, ok := creds["app_secret"].(string); ok {
		appSecret = strings.TrimSpace(v)
	}
	if v, ok := creds["webhook_token"].(string); ok {
		webhookToken = strings.TrimSpace(v)
	}
	if webhookToken == "" {
		webhookToken = acc.WebhookSecretValue()
	}
	if v, ok := creds["encoding_aes_key"].(string); ok {
		encodingAESKey = strings.TrimSpace(v)
	}

	return appID, appSecret, webhookToken, encodingAESKey
}

func (Driver) Execute(ctx context.Context, req connectors.ExecRequest) (connectors.ExecResult, error) {
	task := req.Task
	executor := req.Executor
	payload := req.Payload

	appID, appSecret, _, _ := credentialsOf(executor)
	if appID == "" || appSecret == "" {
		return connectors.ExecResult{Contacted: false}, &connectors.AuthExpiredError{Code: "credentials_missing", Err: errors.New("WeChat OA credentials are missing")}
	}

	client := services.From(ctx).WeChatOA

	switch task.ActionType {
	case models.TaskActionSaveDraft, models.TaskActionPublishPost:
		return executeArticlePublish(ctx, client, executor, appID, appSecret, task.ActionType == models.TaskActionPublishPost, payload)
	case models.TaskActionSendDM, models.TaskActionSendText:
		openID := strings.TrimSpace(payload.ExternalReplyTo)
		if openID == "" {
			openID = task.EffectiveDestExternalID()
		}
		if openID == "" {
			return connectors.ExecResult{Contacted: false}, &connectors.PermanentError{Code: "missing_recipient"}
		}
		err := withFreshToken(ctx, client, appID, appSecret, func(token string) error {
			return client.SendCustomText(ctx, token, openID, payload.Text)
		})
		if err != nil {
			return connectors.ExecResult{Contacted: true}, classifyWeChatError(err, "cs_send_rejected")
		}

		return connectors.ExecResult{Contacted: true, ResultCode: "sent_dm"}, nil
	default:
		return connectors.ExecResult{Contacted: false}, &connectors.PermanentError{Code: "unknown_action"}
	}
}

func executeArticlePublish(
	ctx context.Context,
	client *wxclient.Client,
	executor models.Account,
	appID, appSecret string,
	publish bool,
	payload models.TaskPayload,
) (connectors.ExecResult, error) {
	title := strings.TrimSpace(payload.Title)
	if title == "" {
		title = "Untitled"
	}
	if runes := []rune(title); len(runes) > 64 {
		title = string(runes[:64])
	}

	digest := strings.TrimSpace(payload.Summary)
	if runes := []rune(digest); len(runes) > 120 {
		digest = string(runes[:120])
	}

	var thumbMediaID string
	var inlineURLs []string

	if payload.CoverAssetID > 0 {
		mediaID, err := ensureWeChatCoverMaterial(ctx, client, executor, appID, appSecret, payload.CoverAssetID)
		if err != nil {
			return connectors.ExecResult{Contacted: true}, classifyWeChatError(err, "cover_upload_failed")
		}
		thumbMediaID = mediaID
	}

	for _, assetID := range payload.MediaAssetIDs {
		if assetID <= 0 {
			continue
		}
		if thumbMediaID == "" {
			if mediaID, err := ensureWeChatCoverMaterial(ctx, client, executor, appID, appSecret, assetID); err == nil && mediaID != "" {
				thumbMediaID = mediaID
			}
		}
		imgURL, err := ensureWeChatArticleImage(ctx, client, executor, appID, appSecret, assetID)
		if err != nil {
			return connectors.ExecResult{Contacted: true}, classifyWeChatError(err, "image_upload_failed")
		}
		if imgURL != "" {
			inlineURLs = append(inlineURLs, imgURL)
		}
	}

	bodyHTML := strings.TrimSpace(payload.BodyHTML)
	if bodyHTML == "" {
		bodyHTML = wxclient.RenderWeChatHTML(payload.Text, inlineURLs)
	}
	if strings.TrimSpace(bodyHTML) == "" {
		bodyHTML = "<p></p>"
	}

	article := wxclient.DraftArticle{
		Title:        title,
		Author:       strings.TrimSpace(payload.Author),
		Digest:       digest,
		Content:      bodyHTML,
		ThumbMediaID: thumbMediaID,
	}

	var draftMediaID string
	err := withFreshToken(ctx, client, appID, appSecret, func(token string) error {
		id, addErr := client.AddDraft(ctx, token, article)
		if addErr != nil {
			return addErr
		}
		draftMediaID = id
		return nil
	})
	if err != nil {
		return connectors.ExecResult{Contacted: true}, classifyWeChatError(err, "draft_rejected")
	}

	if !publish {
		return connectors.ExecResult{
			Contacted:    true,
			ResultCode:   "draft_saved",
			RemotePostID: draftMediaID,
		}, nil
	}

	var publishID string
	err = withFreshToken(ctx, client, appID, appSecret, func(token string) error {
		id, pubErr := client.SubmitFreePublish(ctx, token, draftMediaID)
		if pubErr != nil {
			return pubErr
		}
		publishID = id
		return nil
	})
	if err != nil {
		return connectors.ExecResult{Contacted: true, RemotePostID: draftMediaID}, classifyWeChatError(err, "publish_rejected")
	}

	remoteID := publishID
	if remoteID == "" {
		remoteID = draftMediaID
	}

	return connectors.ExecResult{
		Contacted:    true,
		ResultCode:   "published",
		RemotePostID: remoteID,
	}, nil
}

func loadOwnedImageAsset(ctx context.Context, ownerUserID, assetID int64) (*models.MediaAsset, []byte, error) {
	rows, err := model.Query[models.MediaAsset]().
		WhereEq("id", assetID).
		WhereEq("owner_user_id", ownerUserID).
		Get(ctx)
	if err != nil {
		return nil, nil, err
	}
	if len(rows) == 0 {
		return nil, nil, nil
	}
	asset := rows[0]
	if !asset.IsImage() {
		return nil, nil, nil
	}

	disk := storage.From(ctx)
	if asset.Disk != "" {
		disk = disk.Disk(asset.Disk)
	}
	data, err := disk.GetWithLimit(ctx, asset.Path, maxWeChatImageBytes)
	if err != nil {
		return nil, nil, err
	}

	return &asset, data, nil
}

func ensureWeChatCoverMaterial(
	ctx context.Context,
	client *wxclient.Client,
	executor models.Account,
	appID, appSecret string,
	assetID int64,
) (string, error) {
	rows, err := model.Query[models.MediaAsset]().
		WhereEq("id", assetID).
		WhereEq("owner_user_id", executor.OwnerUserID).
		Get(ctx)
	if err != nil || len(rows) == 0 || !rows[0].IsImage() {
		return "", err
	}
	asset := rows[0]
	cacheKey := fmt.Sprintf("wechat_oa_thumb:%d", executor.ID)
	if existing, ok := asset.PlatformRefs()[cacheKey]; ok && existing.MediaID != "" {
		return existing.MediaID, nil
	}

	loaded, data, err := loadOwnedImageAsset(ctx, executor.OwnerUserID, assetID)
	if err != nil || loaded == nil {
		return "", err
	}

	var uploaded wxclient.MaterialResult
	err = withFreshToken(ctx, client, appID, appSecret, func(token string) error {
		res, upErr := client.UploadPermanentMaterial(ctx, token, "image", loaded.OriginalName, data)
		if upErr != nil {
			return upErr
		}
		uploaded = res
		return nil
	})
	if err != nil {
		return "", err
	}

	loaded.SetPlatformRef(cacheKey, models.PlatformMediaRef{
		MediaID: uploaded.MediaID,
		URL:     uploaded.URL,
	})
	_ = model.Save(ctx, loaded)

	return uploaded.MediaID, nil
}

func ensureWeChatArticleImage(
	ctx context.Context,
	client *wxclient.Client,
	executor models.Account,
	appID, appSecret string,
	assetID int64,
) (string, error) {
	rows, err := model.Query[models.MediaAsset]().
		WhereEq("id", assetID).
		WhereEq("owner_user_id", executor.OwnerUserID).
		Get(ctx)
	if err != nil || len(rows) == 0 || !rows[0].IsImage() {
		return "", err
	}
	asset := rows[0]
	cacheKey := fmt.Sprintf("wechat_oa_img:%d", executor.ID)
	if existing, ok := asset.PlatformRefs()[cacheKey]; ok && existing.URL != "" {
		return existing.URL, nil
	}

	loaded, data, err := loadOwnedImageAsset(ctx, executor.OwnerUserID, assetID)
	if err != nil || loaded == nil {
		return "", err
	}

	var uploadedURL string
	err = withFreshToken(ctx, client, appID, appSecret, func(token string) error {
		imgURL, upErr := client.UploadArticleImage(ctx, token, loaded.OriginalName, data)
		if upErr != nil {
			return upErr
		}
		uploadedURL = imgURL
		return nil
	})
	if err != nil {
		return "", err
	}

	loaded.SetPlatformRef(cacheKey, models.PlatformMediaRef{URL: uploadedURL})
	_ = model.Save(ctx, loaded)

	return uploadedURL, nil
}

func withFreshToken(ctx context.Context, client *wxclient.Client, appID, appSecret string, fn func(token string) error) error {
	token, err := client.AccessToken(ctx, appID, appSecret)
	if err != nil {
		return err
	}
	err = fn(token)
	if err != nil && wxclient.IsTokenError(err) {
		client.InvalidateToken(appID)
		token, refreshErr := client.VerifyCredentials(ctx, appID, appSecret)
		if refreshErr != nil {
			return refreshErr
		}

		return fn(token)
	}

	return err
}

func classifyWeChatError(err error, rejectedCode string) error {
	if wxclient.IsRateLimitError(err) {
		return &connectors.RateLimitError{RetryAfter: 5 * time.Minute, Err: err}
	}
	if wxclient.IsAuthCredentialError(err) || wxclient.IsTokenError(err) {
		return &connectors.AuthExpiredError{Code: "wechat_auth_invalid", Err: err}
	}
	if wxclient.IsExplicit(err) {
		return &connectors.PermanentError{Code: rejectedCode, Err: err}
	}

	return &connectors.InconclusiveError{Code: "delivery_unknown", Err: err}
}

// ParseWebhook handles both WeChat GET server verification (echostr) and POST
// inbound XML messages/events (both plaintext and AES Safe Mode).
func (Driver) ParseWebhook(r *web.Request, account models.Account) connectors.WebhookOutcome {
	appID, _, webhookToken, encodingAESKey := credentialsOf(account)
	query := r.URL.Query()
	signature := query.Get("signature")
	timestamp := query.Get("timestamp")
	nonce := query.Get("nonce")

	if !wxclient.VerifySignature(webhookToken, timestamp, nonce, signature) {
		return connectors.WebhookOutcome{ImmediateResponse: web.Abort(http.StatusForbidden)}
	}

	if r.Method == http.MethodGet {
		echostr := query.Get("echostr")
		if echostr == "" {
			return connectors.WebhookOutcome{ImmediateResponse: web.Abort(http.StatusBadRequest)}
		}

		return connectors.WebhookOutcome{ImmediateResponse: web.Text(echostr)}
	}

	if r.Method != http.MethodPost || r.Body == nil {
		return connectors.WebhookOutcome{ImmediateResponse: web.Abort(http.StatusMethodNotAllowed)}
	}

	raw, err := io.ReadAll(io.LimitReader(r.Body, maxWebhookBodyBytes+1))
	if err != nil || len(raw) > maxWebhookBodyBytes {
		return connectors.WebhookOutcome{ImmediateResponse: web.Abort(http.StatusBadRequest)}
	}

	safeMode := strings.EqualFold(query.Get("encrypt_type"), "aes")
	xmlBytes := raw
	if safeMode {
		var env wxclient.EncryptedEnvelope
		if err := xml.Unmarshal(raw, &env); err != nil || strings.TrimSpace(env.Encrypt) == "" {
			return connectors.WebhookOutcome{ImmediateResponse: web.Abort(http.StatusBadRequest)}
		}
		if !wxclient.VerifyMsgSignature(webhookToken, timestamp, nonce, env.Encrypt, query.Get("msg_signature")) {
			return connectors.WebhookOutcome{ImmediateResponse: web.Abort(http.StatusForbidden)}
		}
		plain, err := wxclient.DecryptMessage(encodingAESKey, env.Encrypt, appID)
		if err != nil {
			return connectors.WebhookOutcome{ImmediateResponse: web.Abort(http.StatusForbidden)}
		}
		xmlBytes = plain
	}

	msg, err := wxclient.ParseInboundXML(xmlBytes)
	if err != nil {
		return connectors.WebhookOutcome{ImmediateResponse: web.Abort(http.StatusBadRequest)}
	}

	ack := web.Text("success")
	evt, ok := toPluginEvent(account, msg)
	if !ok {
		return connectors.WebhookOutcome{AckResponse: ack}
	}

	dedupeID := msg.MsgId
	if dedupeID == "" {
		dedupeID = fmt.Sprintf("%s:%d:%s", msg.FromUserName, msg.CreateTime, strings.ToLower(msg.Event))
	}

	return connectors.WebhookOutcome{
		Events:       []plugins.Event{evt},
		DedupePrefix: "wechat_oa:" + dedupeID,
		AckResponse:  ack,
		ReplyBuilder: func(replyText string) *web.Response {
			plainReply, buildErr := wxclient.BuildPassiveTextReply(msg.FromUserName, msg.ToUserName, time.Now().Unix(), replyText)
			if buildErr != nil {
				return ack
			}
			if safeMode && encodingAESKey != "" {
				encReply, encErr := wxclient.BuildEncryptedReply(webhookToken, encodingAESKey, appID, strconv.FormatInt(time.Now().Unix(), 10), nonce, plainReply)
				if encErr != nil {
					return ack
				}

				return web.Text(string(encReply)).WithHeader("Content-Type", "application/xml; charset=utf-8")
			}

			return web.Text(string(plainReply)).WithHeader("Content-Type", "application/xml; charset=utf-8")
		},
	}
}

func toPluginEvent(account models.Account, msg wxclient.InboundMessage) (plugins.Event, bool) {
	base := plugins.Event{
		Platform:          models.PlatformWeChatOA,
		AccountID:         account.ID,
		ExternalChatID:    msg.FromUserName,
		ExternalSenderID:  msg.FromUserName,
		ExternalMessageID: msg.MsgId,
		SenderName:        msg.FromUserName,
		SenderAuthorized:  true,
	}

	switch strings.ToLower(strings.TrimSpace(msg.MsgType)) {
	case "text":
		base.Kind = plugins.EventDirectMessage
		base.Text = strings.TrimSpace(msg.Content)
		return base, true
	case "event":
		switch strings.ToLower(strings.TrimSpace(msg.Event)) {
		case "subscribe":
			base.Kind = plugins.EventMemberJoined
			base.JoinedNames = []string{msg.FromUserName}
			return base, true
		case "click":
			base.Kind = plugins.EventDirectMessage
			base.Text = strings.TrimSpace(msg.EventKey)
			return base, base.Text != ""
		}
	}

	return plugins.Event{}, false
}

// FetchMetrics pulls cumulative follower statistics for verified WeChat Official Accounts.
func (Driver) FetchMetrics(ctx context.Context, account models.Account) ([]connectors.MetricPoint, error) {
	if !account.Meta().Verified {
		return nil, nil
	}
	appID, appSecret, _, _ := credentialsOf(account)
	if appID == "" || appSecret == "" {
		return nil, &connectors.AuthExpiredError{Code: "credentials_missing", Err: errors.New("WeChat OA credentials are missing")}
	}
	client := services.From(ctx).WeChatOA
	yesterday := time.Now().UTC().AddDate(0, 0, -1).Format("2006-01-02")

	var items []wxclient.UserCumulateItem
	err := withFreshToken(ctx, client, appID, appSecret, func(token string) error {
		var callErr error
		items, callErr = client.GetUserCumulate(ctx, token, yesterday, yesterday)
		return callErr
	})
	if err != nil {
		return nil, classifyWeChatError(err, "metrics_cumulate_failed")
	}

	var followers int64
	if len(items) > 0 {
		followers = items[len(items)-1].CumulateUser
	}

	return []connectors.MetricPoint{
		{
			Scope:            models.MetricScopeAccount,
			ExternalObjectID: appID,
			ObjectTitle:      account.Label(),
			Followers:        followers,
		},
	}, nil
}
