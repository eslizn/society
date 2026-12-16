// Package instagram implements connectors.Driver, OAuthDriver, TokenDriver,
// WebhookDriver, and MetricsDriver for Instagram Business / Creator accounts
// via Meta Graph API and durable go.laravel.com/workflow orchestration.
package instagram

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"go.laravel.com/date"
	"go.laravel.com/model"
	"go.laravel.com/web"
	"go.laravel.com/workflow"

	"app/capabilities"
	"app/connectors"
	"app/i18n"
	igclient "app/instagram"
	"app/models"
	"app/plugins"
	"app/services"
	"app/workflows"
)

const (
	maxIGCarouselItems = 10
	maxWebhookBody     = 1 << 20
)

func init() {
	Register()
}

// Register installs the Instagram driver in the global connectors registry.
func Register() {
	connectors.Register(Driver{})
}

// Driver implements connectors.Driver, OAuthDriver, TokenDriver, WebhookDriver, and MetricsDriver.
type Driver struct{}

func (Driver) Meta() connectors.PlatformMeta {
	return connectors.PlatformMeta{
		Key:         models.PlatformInstagram,
		Label:       "Instagram",
		Description: "Image, carousel, and Reels publishing via durable async workflows, comment auto-replies, and account/post insights.",
		Icon:        "photo",
		Tier:        connectors.TierOfficialAPI,
		Category:    "social",
		Integrated:  true,
		AuthOptions: []connectors.AuthOption{
			{
				AccountType: models.AccountTypeBusiness,
				AuthType:    models.AuthTypeOAuth2,
				Label:       "Business / Creator (Meta OAuth)",
				Description: "Connect an Instagram Professional account linked to a Facebook Page.",
				Available:   true,
			},
			{
				AccountType: models.AccountTypeBusiness,
				AuthType:    models.AuthTypeToken,
				Label:       "Meta Graph Access Token (Developer)",
				Description: "Connect directly with a Meta Graph API User/System access token.",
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
	}
	missing := map[capabilities.Cap]string{}
	notes := []string{}

	if target != nil && target.IsSocialFeed() {
		caps[capabilities.TargetSocialFeed] = true
	}

	authBroken := account.Status == models.AccountStatusAuthRequired || account.Status == models.AccountStatusRevoked
	if authBroken {
		reason := tr("Meta access token expired or was revoked. Reconnect this Instagram account in Settings.")
		for _, c := range []capabilities.Cap{
			capabilities.PublishImage,
			capabilities.PublishGallery,
			capabilities.PublishVideo,
			capabilities.EngageReadComments,
			capabilities.EngageReplyComment,
			capabilities.EngageDeleteComment,
			capabilities.EngageReadDM,
			capabilities.EngageReplyDM,
			capabilities.AnalyticsAccount,
			capabilities.AnalyticsPost,
		} {
			missing[c] = reason
		}
	} else {
		caps[capabilities.EngageReadComments] = true
		caps[capabilities.RelayReadFeed] = true
		caps[capabilities.AnalyticsAccount] = true
		caps[capabilities.AnalyticsPost] = true

		missing[capabilities.PublishText] = tr("Instagram requires at least one image or video attachment for every post.")
		missing[capabilities.PublishDraft] = tr("Instagram Graph API does not expose a remote Draft Box; posts publish directly via async workflow.")

		if !account.WriteEnabled {
			reason := tr("Account is in Read-only Safe Mode. Enable active sending in Settings to publish or reply.")
			for _, c := range []capabilities.Cap{
				capabilities.PublishImage,
				capabilities.PublishGallery,
				capabilities.PublishVideo,
				capabilities.EngageReplyComment,
				capabilities.EngageDeleteComment,
				capabilities.EngageReplyDM,
				capabilities.EngageKeywordAutoReply,
			} {
				missing[c] = reason
			}
		} else {
			caps[capabilities.PublishImage] = true
			caps[capabilities.PublishGallery] = true
			caps[capabilities.PublishVideo] = true
			caps[capabilities.EngageReplyComment] = true
			caps[capabilities.EngageDeleteComment] = true

			hasDMScope := len(meta.OAuthScopes) == 0 || slices.Contains(meta.OAuthScopes, "instagram_manage_messages")
			if hasDMScope {
				caps[capabilities.EngageReadDM] = true
				caps[capabilities.EngageReplyDM] = true
				caps[capabilities.EngageKeywordAutoReply] = true
			} else {
				missing[capabilities.EngageReadDM] = tr("Instagram DM automation requires the instagram_manage_messages Meta permission.")
				missing[capabilities.EngageReplyDM] = tr("Instagram DM automation requires the instagram_manage_messages Meta permission.")
			}
		}
	}

	chips := []capabilities.SummaryChip{
		{Label: tr("Meta Graph API"), Color: "info"},
	}
	if authBroken {
		chips = append(chips, capabilities.SummaryChip{Label: tr("Re-auth required"), Color: "danger"})
	} else if !account.WriteEnabled {
		chips = append(chips, capabilities.SummaryChip{Label: tr("Read-only safe mode"), Color: "warning"})
	} else {
		chips = append(chips, capabilities.SummaryChip{Label: tr("Workflow publishing"), Color: "success"})
	}
	if caps[capabilities.AnalyticsAccount] {
		chips = append(chips, capabilities.SummaryChip{Label: tr("Insights"), Color: "primary"})
	}

	return capabilities.Resolution{
		Caps:           caps,
		MissingReasons: missing,
		Notes:          notes,
		SummaryChips:   chips,
	}
}

func (Driver) OAuthConfigured(ctx context.Context) bool {
	return services.From(ctx).Instagram.Configured()
}

func (Driver) AuthURL(ctx context.Context, in connectors.OAuthStartInput) (string, error) {
	return services.From(ctx).Instagram.BuildAuthURL(in.RedirectURI, in.State, igclient.DefaultScopes)
}

func (Driver) ExchangeCode(ctx context.Context, in connectors.OAuthExchangeInput) (*connectors.AuthResult, error) {
	client := services.From(ctx).Instagram
	shortTok, err := client.ExchangeCode(ctx, in.Code, in.RedirectURI)
	if err != nil {
		return nil, err
	}

	tok := shortTok
	if longTok, longErr := client.ExchangeLongLivedToken(ctx, shortTok.AccessToken); longErr == nil && longTok != nil && longTok.AccessToken != "" {
		tok = longTok
	}

	igAcc, err := client.DiscoverBusinessAccount(ctx, tok.AccessToken)
	if err != nil {
		return nil, err
	}

	var expiresAt *time.Time
	if tok.ExpiresIn > 0 {
		exp := date.Now(ctx).Add(time.Duration(tok.ExpiresIn) * time.Second)
		expiresAt = &exp
	}

	accType := strings.TrimSpace(in.AccountType)
	if accType != models.AccountTypeBusiness && accType != models.AccountTypeCreator {
		accType = models.AccountTypeBusiness
	}

	return &connectors.AuthResult{
		ExternalID:     igAcc.ID,
		Username:       igAcc.Username,
		DisplayName:    firstNonEmpty(igAcc.Name, igAcc.Username, igAcc.ID),
		AccountType:    accType,
		TokenExpiresAt: expiresAt,
		Credentials: map[string]any{
			"access_token": tok.AccessToken,
			"token_type":   tok.TokenType,
		},
		Meta: models.AccountMeta{
			Verified:          true,
			OAuthScopes:       igclient.DefaultScopes,
			InstagramPageID:   igAcc.PageID,
			InstagramPageName: igAcc.PageName,
		},
	}, nil
}

func (Driver) RefreshToken(ctx context.Context, account models.Account) (*connectors.AuthResult, error) {
	token := accessTokenOf(account)
	if token == "" {
		return nil, &connectors.AuthExpiredError{Code: "token_missing", Err: errors.New("instagram access token is missing")}
	}
	client := services.From(ctx).Instagram
	if !client.Configured() {
		return nil, &connectors.PermanentError{Code: "meta_oauth_unconfigured", Err: errors.New("META_APP_ID and META_APP_SECRET are required to refresh tokens")}
	}

	tok, err := client.ExchangeLongLivedToken(ctx, token)
	if err != nil {
		return nil, classifyIGError(err, "oauth_refresh_failed")
	}

	var expiresAt *time.Time
	if tok.ExpiresIn > 0 {
		exp := date.Now(ctx).Add(time.Duration(tok.ExpiresIn) * time.Second)
		expiresAt = &exp
	}

	creds := account.CredentialsMap()
	creds["access_token"] = tok.AccessToken
	if tok.TokenType != "" {
		creds["token_type"] = tok.TokenType
	}

	return &connectors.AuthResult{
		ExternalID:     account.EffectiveExternalID(),
		Username:       account.Username,
		DisplayName:    account.DisplayName,
		AccountType:    account.EffectiveAccountType(),
		Credentials:    creds,
		TokenExpiresAt: expiresAt,
		Meta:           account.Meta(),
	}, nil
}

func (Driver) ValidateAndConnect(ctx context.Context, input map[string]string) (*connectors.AuthResult, error) {
	accessToken := strings.TrimSpace(input["access_token"])
	if accessToken == "" {
		return nil, errors.New("access_token is required")
	}
	igUserID := strings.TrimSpace(input["ig_user_id"])
	verifyToken := strings.TrimSpace(input["webhook_token"])
	accType := strings.TrimSpace(input["account_type"])
	if accType != models.AccountTypeBusiness && accType != models.AccountTypeCreator {
		accType = models.AccountTypeBusiness
	}

	client := services.From(ctx).Instagram
	var igAcc *igclient.BusinessAccount
	var err error
	if igUserID != "" {
		igAcc, err = client.GetAccountProfile(ctx, accessToken, igUserID)
	} else {
		igAcc, err = client.DiscoverBusinessAccount(ctx, accessToken)
	}
	if err != nil {
		return nil, err
	}

	creds := map[string]any{
		"access_token": accessToken,
		"token_type":   "bearer",
	}
	if verifyToken != "" {
		creds["webhook_token"] = verifyToken
	}

	return &connectors.AuthResult{
		ExternalID:  igAcc.ID,
		Username:    igAcc.Username,
		DisplayName: firstNonEmpty(igAcc.Name, igAcc.Username, igAcc.ID),
		AccountType: accType,
		Credentials: creds,
		Meta: models.AccountMeta{
			Verified:          true,
			InstagramPageID:   igAcc.PageID,
			InstagramPageName: igAcc.PageName,
		},
	}, nil
}

func accessTokenOf(acc models.Account) string {
	if v, ok := acc.CredentialsMap()["access_token"].(string); ok {
		return strings.TrimSpace(v)
	}

	return strings.TrimSpace(acc.TokenValue())
}

func webhookVerifyTokenOf(acc models.Account) string {
	if v, ok := acc.CredentialsMap()["webhook_token"].(string); ok && strings.TrimSpace(v) != "" {
		return strings.TrimSpace(v)
	}

	return strings.TrimSpace(acc.WebhookSecretValue())
}

func (Driver) Execute(ctx context.Context, req connectors.ExecRequest) (connectors.ExecResult, error) {
	task := req.Task
	executor := req.Executor
	payload := req.Payload

	token := accessTokenOf(executor)
	if token == "" {
		return connectors.ExecResult{Contacted: false}, &connectors.AuthExpiredError{Code: "token_missing", Err: errors.New("instagram access token is missing")}
	}
	client := services.From(ctx).Instagram

	switch task.ActionType {
	case models.TaskActionPublishPost:
		return startInstagramPublishWorkflow(ctx, executor, payload)
	case models.TaskActionReplyComment:
		commentID := strings.TrimSpace(payload.ExternalReplyTo)
		if commentID == "" {
			commentID = task.EffectiveDestExternalID()
		}
		if commentID == "" {
			return connectors.ExecResult{Contacted: false}, &connectors.PermanentError{Code: "missing_comment_id"}
		}
		replyID, err := client.ReplyComment(ctx, token, commentID, strings.TrimSpace(payload.Text))
		if err != nil {
			return connectors.ExecResult{Contacted: true}, classifyIGError(err, "comment_reply_failed")
		}

		return connectors.ExecResult{Contacted: true, ResultCode: "replied_comment", RemotePostID: replyID}, nil
	case models.TaskActionDeleteComment:
		commentID := strings.TrimSpace(payload.ExternalReplyTo)
		if commentID == "" {
			commentID = task.EffectiveDestExternalID()
		}
		if err := client.DeleteComment(ctx, token, commentID); err != nil {
			return connectors.ExecResult{Contacted: true}, classifyIGError(err, "comment_delete_failed")
		}

		return connectors.ExecResult{Contacted: true, ResultCode: "deleted_comment"}, nil
	case models.TaskActionSendDM:
		recipient := strings.TrimSpace(payload.ExternalReplyTo)
		if recipient == "" {
			recipient = task.EffectiveDestExternalID()
		}
		if recipient == "" {
			return connectors.ExecResult{Contacted: false}, &connectors.PermanentError{Code: "missing_recipient"}
		}
		msgID, err := client.SendDM(ctx, token, executor.EffectiveExternalID(), recipient, strings.TrimSpace(payload.Text))
		if err != nil {
			return connectors.ExecResult{Contacted: true}, classifyIGError(err, "dm_failed")
		}

		return connectors.ExecResult{Contacted: true, ResultCode: "sent_dm", RemotePostID: msgID}, nil
	default:
		return connectors.ExecResult{Contacted: false}, &connectors.PermanentError{Code: "unknown_action"}
	}
}

func startInstagramPublishWorkflow(ctx context.Context, executor models.Account, payload models.TaskPayload) (connectors.ExecResult, error) {
	assetIDs := collectIGAssetIDs(payload)
	svc := services.From(ctx)

	specs := make([]workflows.InstagramMediaSpec, 0, len(assetIDs))
	for _, assetID := range assetIDs {
		if len(specs) >= maxIGCarouselItems {
			break
		}
		asset, err := model.Find[models.MediaAsset](ctx, assetID)
		if err != nil || asset.OwnerUserID != executor.OwnerUserID {
			continue
		}
		if asset.MediaKind != models.MediaKindImage && asset.MediaKind != models.MediaKindVideo {
			continue
		}
		signedURL, err := svc.SignedMediaURL(ctx, asset.ID, 30*time.Minute)
		if err != nil {
			return connectors.ExecResult{Contacted: false}, &connectors.PermanentError{Code: "media_url_sign_failed", Err: err}
		}
		specs = append(specs, workflows.InstagramMediaSpec{
			AssetID:   asset.ID,
			MediaKind: asset.MediaKind,
			URL:       signedURL,
		})
	}
	if len(specs) == 0 {
		return connectors.ExecResult{Contacted: false}, &connectors.PermanentError{
			Code: "media_required",
			Err:  errors.New("Instagram posts require at least one image or video attachment"),
		}
	}

	caption := strings.TrimSpace(payload.Text)
	if caption == "" {
		caption = strings.TrimSpace(payload.Title)
	}
	if runes := []rune(caption); len(runes) > 2200 {
		caption = string(runes[:2199]) + "…"
	}

	runID, err := workflow.Start(ctx, workflows.InstagramPublish{
		AccountID:     executor.ID,
		PublicationID: payload.PublicationID,
		Caption:       caption,
		Media:         specs,
	})
	if err != nil {
		return connectors.ExecResult{Contacted: false}, &connectors.InconclusiveError{Code: "workflow_start_failed", Err: err}
	}

	return connectors.ExecResult{
		Contacted:     true,
		ResultCode:    "workflow_started",
		AsyncWorkflow: true,
		WorkflowRunID: string(runID),
	}, nil
}

func collectIGAssetIDs(payload models.TaskPayload) []int64 {
	seen := map[int64]bool{}
	var out []int64
	if payload.CoverAssetID > 0 {
		seen[payload.CoverAssetID] = true
		out = append(out, payload.CoverAssetID)
	}
	for _, id := range payload.MediaAssetIDs {
		if id > 0 && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}

	return out
}

func (Driver) ParseWebhook(r *web.Request, account models.Account) connectors.WebhookOutcome {
	if r.Method == http.MethodGet {
		mode := r.URL.Query().Get("hub.mode")
		token := r.URL.Query().Get("hub.verify_token")
		challenge := r.URL.Query().Get("hub.challenge")
		expected := webhookVerifyTokenOf(account)
		if mode != "subscribe" || expected == "" || subtle.ConstantTimeCompare([]byte(token), []byte(expected)) != 1 {
			return connectors.WebhookOutcome{ImmediateResponse: web.Abort(http.StatusForbidden)}
		}

		return connectors.WebhookOutcome{ImmediateResponse: web.Text(challenge)}
	}

	if r.Method != http.MethodPost || r.Body == nil {
		return connectors.WebhookOutcome{ImmediateResponse: web.Abort(http.StatusMethodNotAllowed)}
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, maxWebhookBody+1))
	if err != nil || len(body) > maxWebhookBody {
		return connectors.WebhookOutcome{ImmediateResponse: web.Abort(http.StatusBadRequest)}
	}

	appSecret := services.From(r).Instagram.AppSecret
	if !igclient.VerifyWebhookSignature(appSecret, r.Header.Get("X-Hub-Signature-256"), body) {
		return connectors.WebhookOutcome{ImmediateResponse: web.Abort(http.StatusForbidden)}
	}

	parsed, err := igclient.ParseWebhookPayload(body)
	if err != nil {
		return connectors.WebhookOutcome{ImmediateResponse: web.Abort(http.StatusBadRequest)}
	}

	events := make([]plugins.Event, 0, len(parsed))
	for _, item := range parsed {
		kind := plugins.EventComment
		switch item.Kind {
		case "direct_message":
			kind = plugins.EventDirectMessage
		case "mention":
			kind = plugins.EventMention
		}
		events = append(events, plugins.Event{
			Kind:              kind,
			Platform:          models.PlatformInstagram,
			AccountID:         account.ID,
			ExternalChatID:    item.ObjectID,
			ExternalMessageID: item.EventID,
			ExternalSenderID:  item.SenderID,
			SenderName:        item.Sender,
			Text:              item.Text,
		})
	}

	dedupe := fmt.Sprintf("ig:%d", account.ID)
	if len(events) == 1 && events[0].ExternalMessageID != "" {
		dedupe = "ig:" + events[0].ExternalMessageID
	}

	return connectors.WebhookOutcome{
		Events:       events,
		DedupePrefix: dedupe,
		AckResponse:  web.JSON(map[string]bool{"ok": true}),
	}
}

func (Driver) FetchMetrics(ctx context.Context, account models.Account) ([]connectors.MetricPoint, error) {
	token := accessTokenOf(account)
	if token == "" {
		return nil, &connectors.AuthExpiredError{Code: "token_missing", Err: errors.New("instagram access token is missing")}
	}
	igUserID := account.EffectiveExternalID()
	client := services.From(ctx).Instagram

	profile, err := client.GetAccountProfile(ctx, token, igUserID)
	if err != nil {
		return nil, classifyIGError(err, "metrics_profile_failed")
	}

	impressions, reach, _ := client.GetAccountInsights(ctx, token, igUserID)
	views := impressions
	if views == 0 {
		views = reach
	}

	points := []connectors.MetricPoint{
		{
			Scope:            models.MetricScopeAccount,
			ExternalObjectID: profile.ID,
			ObjectTitle:      firstNonEmpty("@"+profile.Username, profile.Name, profile.ID),
			Followers:        profile.FollowersCount,
			Following:        profile.FollowsCount,
			PostsCount:       profile.MediaCount,
			Views:            views,
			Extra:            map[string]any{"reach": reach, "impressions": impressions},
		},
	}

	mediaItems, err := client.ListRecentMedia(ctx, token, igUserID, 10)
	if err == nil {
		var totalLikes, totalComments int64
		for _, item := range mediaItems {
			totalLikes += item.LikeCount
			totalComments += item.CommentsCount
			points = append(points, connectors.MetricPoint{
				Scope:            models.MetricScopePost,
				ExternalObjectID: item.ID,
				ObjectTitle:      truncateCaption(item.Caption, item.MediaType, 120),
				Likes:            item.LikeCount,
				Comments:         item.CommentsCount,
				Extra:            map[string]any{"permalink": item.Permalink, "media_type": item.MediaType},
			})
		}
		points[0].Likes = totalLikes
		points[0].Comments = totalComments
	}

	return points, nil
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if trimmed := strings.TrimSpace(v); trimmed != "" && trimmed != "@" {
			return trimmed
		}
	}

	return ""
}

func truncateCaption(caption, mediaType string, maxRunes int) string {
	clean := strings.Join(strings.Fields(caption), " ")
	if clean == "" {
		if mediaType != "" {
			return mediaType
		}
		return "Instagram Post"
	}
	runes := []rune(clean)
	if len(runes) <= maxRunes {
		return clean
	}

	return string(runes[:maxRunes-1]) + "…"
}

func classifyIGError(err error, fallbackCode string) error {
	var apiErr *igclient.APIError
	if errors.As(err, &apiErr) {
		switch {
		case apiErr.IsUnauthorized():
			return &connectors.AuthExpiredError{Code: "instagram_unauthorized", Err: err}
		case apiErr.IsRateLimited():
			return &connectors.RateLimitError{RetryAfter: 60 * time.Second, Err: err}
		case apiErr.StatusCode >= 400 && apiErr.StatusCode < 500:
			return &connectors.PermanentError{Code: fallbackCode, Err: err}
		default:
			return &connectors.InconclusiveError{Code: "instagram_server_error", Err: err}
		}
	}

	return &connectors.InconclusiveError{Code: fallbackCode, Err: err}
}
