// Package x implements the connectors.Driver, OAuthDriver, TokenDriver,
// PollingDriver, and MetricsDriver for X (Twitter) API v2.
package x

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"go.laravel.com/date"
	"go.laravel.com/model"
	"go.laravel.com/storage"

	"app/capabilities"
	"app/connectors"
	"app/i18n"
	"app/models"
	"app/plugins"
	"app/services"
	"app/xapi"
)

const (
	maxXMediaCount = 4
	maxXImageBytes = 5 << 20
)

func init() {
	Register()
}

// Register installs the X (Twitter) driver in the global connectors registry.
func Register() {
	connectors.Register(Driver{})
}

// Driver implements connectors.Driver, OAuthDriver, TokenDriver, PollingDriver, and MetricsDriver.
type Driver struct{}

func (Driver) Meta() connectors.PlatformMeta {
	return connectors.PlatformMeta{
		Key:         models.PlatformX,
		Label:       "X (Twitter)",
		Description: "Post, multi-image upload, auto-thread publishing, mention replies, and analytics via X API v2 (OAuth2 PKCE).",
		Icon:        "paperAirplane",
		Tier:        connectors.TierOfficialAPI,
		Category:    "social",
		Integrated:  true,
		AuthOptions: []connectors.AuthOption{
			{
				AccountType: models.AccountTypeStandard,
				AuthType:    models.AuthTypeOAuth2,
				Label:       "X Account (OAuth2 PKCE)",
				Description: "One-click OAuth2 PKCE login with automatic token refresh. Capabilities adapt to your X API tier.",
				Available:   true,
			},
			{
				AccountType: models.AccountTypeStandard,
				AuthType:    models.AuthTypeToken,
				Label:       "X Access Token (Developer)",
				Description: "Connect directly with an OAuth2 user access token for sandbox or self-managed apps.",
				Available:   true,
			},
		},
	}
}

func (Driver) ResolveCapabilities(in capabilities.ResolveInput) capabilities.Resolution {
	tr := func(s string) string { return i18n.TextL(in.Locale, s) }
	account := in.Account
	target := in.Target
	tier := account.EffectiveAPITier()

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
		reason := tr("OAuth token expired or was revoked. Reconnect this X account in Settings.")
		for _, c := range []capabilities.Cap{
			capabilities.PublishText,
			capabilities.PublishImage,
			capabilities.PublishGallery,
			capabilities.PublishDelete,
			capabilities.EngageReadComments,
			capabilities.EngageReplyComment,
			capabilities.EngageReadDM,
			capabilities.EngageReplyDM,
			capabilities.EngageKeywordAutoReply,
			capabilities.RelayReadFeed,
			capabilities.AnalyticsAccount,
			capabilities.AnalyticsPost,
		} {
			missing[c] = reason
		}
	} else {
		if !account.WriteEnabled {
			reason := tr("Account is in Read-only Safe Mode. Enable active sending in Settings to post or reply.")
			for _, c := range []capabilities.Cap{
				capabilities.PublishText,
				capabilities.PublishImage,
				capabilities.PublishGallery,
				capabilities.PublishDelete,
				capabilities.EngageReplyComment,
				capabilities.EngageReplyDM,
				capabilities.EngageKeywordAutoReply,
			} {
				missing[c] = reason
			}
		} else {
			caps[capabilities.PublishText] = true
			caps[capabilities.PublishImage] = true
			caps[capabilities.PublishGallery] = true
			caps[capabilities.PublishDelete] = true
		}

		switch tier {
		case "pro":
			caps[capabilities.EngageReadComments] = true
			caps[capabilities.EngageReadDM] = true
			caps[capabilities.RelayReadFeed] = true
			caps[capabilities.AnalyticsAccount] = true
			caps[capabilities.AnalyticsPost] = true
			if account.WriteEnabled {
				caps[capabilities.EngageReplyComment] = true
				caps[capabilities.EngageReplyDM] = true
				caps[capabilities.EngageKeywordAutoReply] = true
			}
		case "basic":
			caps[capabilities.EngageReadComments] = true
			caps[capabilities.RelayReadFeed] = true
			caps[capabilities.AnalyticsAccount] = true
			caps[capabilities.AnalyticsPost] = true
			if account.WriteEnabled {
				caps[capabilities.EngageReplyComment] = true
			}
			missing[capabilities.EngageReadDM] = tr("Direct message automation on X requires the Pro API tier.")
			missing[capabilities.EngageReplyDM] = tr("Direct message automation on X requires the Pro API tier.")
			notes = append(notes, tr("X Basic API tier unlocks mention replies and analytics; DMs require Pro."))
		default:
			missing[capabilities.EngageReadComments] = tr("Reading mentions and comments on X requires the Basic or Pro API tier.")
			missing[capabilities.EngageReplyComment] = tr("Replying to mentions automatically requires the Basic or Pro API tier.")
			missing[capabilities.EngageReadDM] = tr("Direct message automation on X requires the Pro API tier.")
			missing[capabilities.EngageReplyDM] = tr("Direct message automation on X requires the Pro API tier.")
			missing[capabilities.RelayReadFeed] = tr("Feed polling on X requires the Basic or Pro API tier.")
			missing[capabilities.AnalyticsAccount] = tr("X analytics require the Basic or Pro API tier.")
			missing[capabilities.AnalyticsPost] = tr("X post analytics require the Basic or Pro API tier.")
			notes = append(notes, tr("X Free API tier supports posting, up to 4 images, and auto-thread splitting."))
		}
	}

	chips := []capabilities.SummaryChip{
		{Label: tr("Official API"), Color: "info"},
		{Label: fmt.Sprintf("X %s", strings.ToUpper(tier[:1])+tier[1:]), Color: tierChipColor(tier)},
	}
	if authBroken {
		chips = append(chips, capabilities.SummaryChip{Label: tr("Re-auth required"), Color: "danger"})
	} else if !account.WriteEnabled {
		chips = append(chips, capabilities.SummaryChip{Label: tr("Read-only safe mode"), Color: "warning"})
	} else {
		chips = append(chips, capabilities.SummaryChip{Label: tr("Thread & media ready"), Color: "success"})
	}
	if caps[capabilities.AnalyticsAccount] {
		chips = append(chips, capabilities.SummaryChip{Label: tr("Analytics"), Color: "info"})
	}

	return capabilities.Resolution{
		Caps:           caps,
		MissingReasons: missing,
		Notes:          notes,
		SummaryChips:   chips,
	}
}

func tierChipColor(tier string) string {
	switch tier {
	case "pro":
		return "primary"
	case "basic":
		return "success"
	default:
		return "gray"
	}
}

func (Driver) OAuthConfigured(ctx context.Context) bool {
	return services.From(ctx).X.Configured()
}

func (Driver) AuthURL(ctx context.Context, in connectors.OAuthStartInput) (string, error) {
	tier := normalizeTier(in.Extra["api_tier"])
	scopes := xapi.ScopesForTier(tier)

	return services.From(ctx).X.BuildAuthURL(in.RedirectURI, in.State, in.CodeChallenge, scopes)
}

func (Driver) ExchangeCode(ctx context.Context, in connectors.OAuthExchangeInput) (*connectors.AuthResult, error) {
	client := services.From(ctx).X
	tok, err := client.ExchangeCode(ctx, in.Code, in.RedirectURI, in.CodeVerifier)
	if err != nil {
		return nil, err
	}
	user, err := client.GetMe(ctx, tok.AccessToken)
	if err != nil {
		return nil, err
	}

	var expiresAt *time.Time
	if tok.ExpiresIn > 0 {
		exp := date.Now(ctx).Add(time.Duration(tok.ExpiresIn) * time.Second)
		expiresAt = &exp
	}

	scopes := strings.Fields(tok.Scope)
	tier := normalizeTier(in.Extra["api_tier"])

	creds := map[string]any{
		"access_token":  tok.AccessToken,
		"refresh_token": tok.RefreshToken,
		"token_type":    tok.TokenType,
		"scope":         tok.Scope,
	}

	return &connectors.AuthResult{
		ExternalID:     user.ID,
		Username:       user.Username,
		DisplayName:    user.Name,
		AccountType:    models.AccountTypeStandard,
		Credentials:    creds,
		TokenExpiresAt: expiresAt,
		Meta: models.AccountMeta{
			APITier:     tier,
			Verified:    user.Verified,
			OAuthScopes: scopes,
		},
	}, nil
}

func (Driver) RefreshToken(ctx context.Context, account models.Account) (*connectors.AuthResult, error) {
	creds := account.CredentialsMap()
	refreshToken, _ := creds["refresh_token"].(string)
	refreshToken = strings.TrimSpace(refreshToken)
	if refreshToken == "" {
		return nil, &connectors.AuthExpiredError{Code: "no_refresh_token", Err: errors.New("X refresh token is missing")}
	}

	tok, err := services.From(ctx).X.RefreshToken(ctx, refreshToken)
	if err != nil {
		return nil, classifyXError(err, "oauth_refresh_failed")
	}

	var expiresAt *time.Time
	if tok.ExpiresIn > 0 {
		exp := date.Now(ctx).Add(time.Duration(tok.ExpiresIn) * time.Second)
		expiresAt = &exp
	}

	nextCreds := map[string]any{
		"access_token":  tok.AccessToken,
		"refresh_token": tok.RefreshToken,
		"token_type":    tok.TokenType,
		"scope":         tok.Scope,
	}
	if strings.TrimSpace(tok.RefreshToken) == "" {
		nextCreds["refresh_token"] = refreshToken
	}

	meta := account.Meta()
	if scopes := strings.Fields(tok.Scope); len(scopes) > 0 {
		meta.OAuthScopes = scopes
	}

	return &connectors.AuthResult{
		ExternalID:     account.EffectiveExternalID(),
		Username:       account.Username,
		DisplayName:    account.DisplayName,
		AccountType:    account.EffectiveAccountType(),
		Credentials:    nextCreds,
		TokenExpiresAt: expiresAt,
		Meta:           meta,
	}, nil
}

func (Driver) ValidateAndConnect(ctx context.Context, input map[string]string) (*connectors.AuthResult, error) {
	accessToken := strings.TrimSpace(input["access_token"])
	if accessToken == "" {
		return nil, errors.New("access_token is required")
	}
	refreshToken := strings.TrimSpace(input["refresh_token"])
	tier := normalizeTier(input["api_tier"])

	user, err := services.From(ctx).X.GetMe(ctx, accessToken)
	if err != nil {
		return nil, err
	}

	creds := map[string]any{
		"access_token": accessToken,
		"token_type":   "bearer",
	}
	if refreshToken != "" {
		creds["refresh_token"] = refreshToken
	}

	return &connectors.AuthResult{
		ExternalID:  user.ID,
		Username:    user.Username,
		DisplayName: user.Name,
		AccountType: models.AccountTypeStandard,
		Credentials: creds,
		Meta: models.AccountMeta{
			APITier:  tier,
			Verified: user.Verified,
		},
	}, nil
}

func accessTokenOf(acc models.Account) string {
	if v, ok := acc.CredentialsMap()["access_token"].(string); ok {
		return strings.TrimSpace(v)
	}

	return strings.TrimSpace(acc.TokenValue())
}

func (Driver) Execute(ctx context.Context, req connectors.ExecRequest) (connectors.ExecResult, error) {
	task := req.Task
	executor := req.Executor
	payload := req.Payload

	token := accessTokenOf(executor)
	if token == "" {
		return connectors.ExecResult{Contacted: false}, &connectors.AuthExpiredError{Code: "token_missing", Err: errors.New("X access token is missing")}
	}
	client := services.From(ctx).X

	switch task.ActionType {
	case models.TaskActionPublishPost, models.TaskActionSendText:
		return executePublishTweet(ctx, client, executor, token, payload)
	case models.TaskActionReplyComment:
		replyTo := strings.TrimSpace(payload.ExternalReplyTo)
		if replyTo == "" {
			replyTo = task.EffectiveDestExternalID()
		}
		if replyTo == "" {
			return connectors.ExecResult{Contacted: false}, &connectors.PermanentError{Code: "missing_reply_target"}
		}
		tw, err := client.CreateTweet(ctx, token, strings.TrimSpace(payload.Text), nil, replyTo)
		if err != nil {
			return connectors.ExecResult{Contacted: true}, classifyXError(err, "reply_failed")
		}

		return connectors.ExecResult{
			Contacted:    true,
			ResultCode:   "replied_comment",
			RemotePostID: tw.ID,
			RemoteURL:    tweetURL(executor.Username, tw.ID),
		}, nil
	case models.TaskActionDeletePost:
		postID := strings.TrimSpace(payload.ExternalReplyTo)
		if postID == "" {
			postID = task.EffectiveDestExternalID()
		}
		if err := client.DeleteTweet(ctx, token, postID); err != nil {
			return connectors.ExecResult{Contacted: true}, classifyXError(err, "delete_failed")
		}

		return connectors.ExecResult{Contacted: true, ResultCode: "deleted_post"}, nil
	case models.TaskActionSendDM:
		recipient := strings.TrimSpace(payload.ExternalReplyTo)
		if recipient == "" {
			recipient = task.EffectiveDestExternalID()
		}
		if recipient == "" {
			return connectors.ExecResult{Contacted: false}, &connectors.PermanentError{Code: "missing_recipient"}
		}
		dmID, err := client.SendDM(ctx, token, recipient, strings.TrimSpace(payload.Text))
		if err != nil {
			return connectors.ExecResult{Contacted: true}, classifyXError(err, "dm_failed")
		}

		return connectors.ExecResult{Contacted: true, ResultCode: "sent_dm", RemotePostID: dmID}, nil
	default:
		return connectors.ExecResult{Contacted: false}, &connectors.PermanentError{Code: "unknown_action"}
	}
}

func executePublishTweet(
	ctx context.Context,
	client *xapi.Client,
	executor models.Account,
	token string,
	payload models.TaskPayload,
) (connectors.ExecResult, error) {
	assetIDs := collectXAssetIDs(payload)
	var mediaIDs []string
	for _, assetID := range assetIDs {
		if len(mediaIDs) >= maxXMediaCount {
			break
		}
		mediaID, err := ensureXMedia(ctx, client, executor, token, assetID)
		if err != nil {
			return connectors.ExecResult{Contacted: true}, classifyXError(err, "media_upload_failed")
		}
		if mediaID != "" {
			mediaIDs = append(mediaIDs, mediaID)
		}
	}

	text := strings.TrimSpace(payload.Text)
	if text == "" {
		text = strings.TrimSpace(payload.Title)
	}
	chunks := xapi.SplitThread(text, xapi.MaxTweetRunes)
	if len(chunks) == 0 && len(mediaIDs) > 0 {
		chunks = []string{""}
	}
	if len(chunks) == 0 {
		return connectors.ExecResult{Contacted: false}, &connectors.PermanentError{Code: "empty_post"}
	}

	var firstID string
	replyTo := strings.TrimSpace(payload.ExternalReplyTo)
	for i, chunk := range chunks {
		var attached []string
		if i == 0 {
			attached = mediaIDs
		}
		tw, err := client.CreateTweet(ctx, token, chunk, attached, replyTo)
		if err != nil {
			return connectors.ExecResult{Contacted: true}, classifyXError(err, "publish_failed")
		}
		if i == 0 {
			firstID = tw.ID
		}
		replyTo = tw.ID
	}

	code := "published"
	if len(chunks) > 1 {
		code = "published_thread"
	}

	return connectors.ExecResult{
		Contacted:    true,
		ResultCode:   code,
		RemotePostID: firstID,
		RemoteURL:    tweetURL(executor.Username, firstID),
	}, nil
}

func collectXAssetIDs(payload models.TaskPayload) []int64 {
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

func ensureXMedia(ctx context.Context, client *xapi.Client, executor models.Account, token string, assetID int64) (string, error) {
	asset, err := model.Find[models.MediaAsset](ctx, assetID)
	if err != nil {
		return "", err
	}
	if asset.OwnerUserID != executor.OwnerUserID || !asset.IsImage() {
		return "", nil
	}

	cacheKey := fmt.Sprintf("x:%d", executor.ID)
	if ref, ok := asset.PlatformRefs()[cacheKey]; ok && ref.MediaID != "" {
		if ref.ExpiresAt == nil || ref.ExpiresAt.After(date.Now(ctx)) {
			return ref.MediaID, nil
		}
	}

	disk := storage.From(ctx)
	if asset.Disk != "" {
		disk = disk.Disk(asset.Disk)
	}
	data, err := disk.Get(ctx, asset.Path)
	if err != nil {
		return "", err
	}
	if len(data) == 0 || len(data) > maxXImageBytes {
		return "", fmt.Errorf("image %s exceeds X 5 MB upload limit", asset.OriginalName)
	}

	mediaID, err := client.UploadMedia(ctx, token, asset.OriginalName, data)
	if err != nil {
		return "", err
	}
	exp := date.Now(ctx).Add(20 * time.Hour)
	asset.SetPlatformRef(cacheKey, models.PlatformMediaRef{MediaID: mediaID, ExpiresAt: &exp})
	_ = model.Save(ctx, &asset)

	return mediaID, nil
}

func (Driver) PollInterval() time.Duration {
	return 2 * time.Minute
}

func (Driver) PollEvents(ctx context.Context, account models.Account, cursor string) ([]plugins.Event, string, error) {
	if account.EffectiveAPITier() == "free" {
		return nil, cursor, nil
	}
	token := accessTokenOf(account)
	if token == "" {
		return nil, cursor, &connectors.AuthExpiredError{Code: "token_missing", Err: errors.New("X access token is missing")}
	}
	userID := account.EffectiveExternalID()
	if userID == "" {
		return nil, cursor, nil
	}

	mentions, nextCursor, err := services.From(ctx).X.ListMentions(ctx, token, userID, cursor)
	if err != nil {
		return nil, cursor, classifyXError(err, "poll_mentions_failed")
	}

	events := make([]plugins.Event, 0, len(mentions))
	for _, tw := range mentions {
		if tw.AuthorID == userID {
			continue
		}
		senderName := tw.AuthorName
		if tw.AuthorUsername != "" {
			senderName = "@" + tw.AuthorUsername
		}
		events = append(events, plugins.Event{
			Kind:              plugins.EventComment,
			Platform:          models.PlatformX,
			AccountID:         account.ID,
			ExternalChatID:    tw.ConversationID,
			ExternalMessageID: tw.ID,
			ExternalSenderID:  tw.AuthorID,
			SenderName:        senderName,
			Text:              tw.Text,
		})
	}

	return events, nextCursor, nil
}

func (Driver) FetchMetrics(ctx context.Context, account models.Account) ([]connectors.MetricPoint, error) {
	if account.EffectiveAPITier() == "free" {
		return nil, nil
	}
	token := accessTokenOf(account)
	if token == "" {
		return nil, &connectors.AuthExpiredError{Code: "token_missing", Err: errors.New("X access token is missing")}
	}

	client := services.From(ctx).X
	user, err := client.GetMe(ctx, token)
	if err != nil {
		return nil, classifyXError(err, "metrics_user_failed")
	}

	points := []connectors.MetricPoint{
		{
			Scope:            models.MetricScopeAccount,
			ExternalObjectID: user.ID,
			ObjectTitle:      "@" + user.Username,
			Followers:        user.PublicMetrics.FollowersCount,
			Following:        user.PublicMetrics.FollowingCount,
			PostsCount:       user.PublicMetrics.TweetCount,
		},
	}

	tweets, err := client.ListRecentTweets(ctx, token, user.ID, 10)
	if err == nil {
		var totalViews, totalLikes, totalComments, totalShares int64
		for _, tw := range tweets {
			shares := tw.PublicMetrics.RetweetCount + tw.PublicMetrics.QuoteCount
			totalViews += tw.PublicMetrics.ImpressionCount
			totalLikes += tw.PublicMetrics.LikeCount
			totalComments += tw.PublicMetrics.ReplyCount
			totalShares += shares
			points = append(points, connectors.MetricPoint{
				Scope:            models.MetricScopePost,
				ExternalObjectID: tw.ID,
				ObjectTitle:      truncateTitle(tw.Text, 120),
				Views:            tw.PublicMetrics.ImpressionCount,
				Likes:            tw.PublicMetrics.LikeCount,
				Comments:         tw.PublicMetrics.ReplyCount,
				Shares:           shares,
			})
		}
		points[0].Views = totalViews
		points[0].Likes = totalLikes
		points[0].Comments = totalComments
		points[0].Shares = totalShares
	}

	return points, nil
}

func tweetURL(username, tweetID string) string {
	if strings.TrimSpace(tweetID) == "" {
		return ""
	}
	if strings.TrimSpace(username) != "" {
		return fmt.Sprintf("https://x.com/%s/status/%s", strings.TrimPrefix(username, "@"), tweetID)
	}

	return fmt.Sprintf("https://x.com/i/web/status/%s", tweetID)
}

func normalizeTier(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "basic", "pro":
		return strings.ToLower(strings.TrimSpace(raw))
	default:
		return "free"
	}
}

func truncateTitle(s string, maxRunes int) string {
	clean := strings.Join(strings.Fields(s), " ")
	runes := []rune(clean)
	if len(runes) <= maxRunes {
		return clean
	}

	return string(runes[:maxRunes-1]) + "…"
}

func classifyXError(err error, fallbackCode string) error {
	var apiErr *xapi.APIError
	if errors.As(err, &apiErr) {
		switch {
		case apiErr.IsUnauthorized():
			return &connectors.AuthExpiredError{Code: "x_unauthorized", Err: err}
		case apiErr.IsRateLimited():
			wait := apiErr.RetryAfter
			if wait <= 0 {
				wait = 60 * time.Second
			}
			return &connectors.RateLimitError{RetryAfter: wait, Err: err}
		case apiErr.StatusCode == http.StatusForbidden:
			return &connectors.PermanentError{Code: "x_forbidden", Err: err}
		case apiErr.StatusCode >= 400 && apiErr.StatusCode < 500:
			return &connectors.PermanentError{Code: fallbackCode, Err: err}
		default:
			return &connectors.InconclusiveError{Code: "x_server_error", Err: err}
		}
	}

	return &connectors.InconclusiveError{Code: fallbackCode, Err: err}
}
