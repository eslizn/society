package admin

import (
	"context"
	"errors"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/eslizn/telegram/panel"
	"go.laravel.com/config"
	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/inertia"
	"go.laravel.com/model"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	"app/actions"
	"app/capabilities"
	"app/connectors"
	"app/i18n"
	"app/models"
	"app/plugins"
	"app/services"
	"app/telegram"
)

type memberView struct {
	TelegramUserID string `json:"telegram_user_id"`
	JoinedAt       string `json:"joined_at"`
}

type pluginSummaryView struct {
	Key         string                `json:"key"`
	Label       string                `json:"label"`
	Description string                `json:"description"`
	Category    plugins.Category      `json:"category"`
	Icon        string                `json:"icon"`
	Scopes      []plugins.Scope       `json:"scopes"`
	Enabled     bool                  `json:"enabled"`
	ActiveCount int                   `json:"active_count"`
	Degraded    bool                  `json:"degraded"`
	Support     plugins.SupportReport `json:"support"`
	PageKey     string                `json:"page_key"`
}

type accountSummaryView struct {
	ID                int64   `json:"id"`
	Platform          string  `json:"platform"`
	PlatformLabel     string  `json:"platform_label"`
	Kind              string  `json:"kind"`
	AccountType       string  `json:"account_type"`
	AuthType          string  `json:"auth_type"`
	ExternalID        string  `json:"external_id"`
	Username          string  `json:"username"`
	DisplayName       string  `json:"display_name"`
	TelegramID        string  `json:"telegram_id"`
	APITier           string  `json:"api_tier,omitempty"`
	TokenExpiringSoon bool    `json:"token_expiring_soon,omitempty"`
	ExecutorNodeID    *int64  `json:"executor_node_id,omitempty"`
	ExecutorNodeName  string  `json:"executor_node_name,omitempty"`
	RiskCooldownUntil string  `json:"risk_cooldown_until,omitempty"`
	Enabled           bool    `json:"enabled"`
	WriteEnabled      bool    `json:"write_enabled"`
	Status            string  `json:"status"`
	StatusError       *string `json:"status_error"`
	MemberCount       int     `json:"member_count"`
	TargetCount       int     `json:"target_count"`
	ManagedCount      int     `json:"managed_count"`
}

type accountContextView struct {
	ID                      int64                      `json:"id"`
	Platform                string                     `json:"platform"`
	PlatformLabel           string                     `json:"platform_label"`
	Kind                    string                     `json:"kind"`
	AccountType             string                     `json:"account_type"`
	AuthType                string                     `json:"auth_type"`
	ExternalID              string                     `json:"external_id"`
	Username                string                     `json:"username"`
	DisplayName             string                     `json:"display_name"`
	Label                   string                     `json:"label"`
	TelegramID              string                     `json:"telegram_id"`
	Enabled                 bool                       `json:"enabled"`
	WriteEnabled            bool                       `json:"write_enabled"`
	Status                  string                     `json:"status"`
	StatusError             *string                    `json:"status_error"`
	Verified                bool                       `json:"verified"`
	APITier                 string                     `json:"api_tier,omitempty"`
	InstagramPageName       string                     `json:"instagram_page_name,omitempty"`
	TokenExpiresAt          string                     `json:"token_expires_at,omitempty"`
	TokenExpiringSoon       bool                       `json:"token_expiring_soon,omitempty"`
	HasRefreshToken         bool                       `json:"has_refresh_token,omitempty"`
	ExecutorNodeID          *int64                     `json:"executor_node_id,omitempty"`
	ExecutorNodeName        string                     `json:"executor_node_name,omitempty"`
	ExecutorNodeOnline      bool                       `json:"executor_node_online,omitempty"`
	RiskCooldownUntil       string                     `json:"risk_cooldown_until,omitempty"`
	MetricsSyncedAt         string                     `json:"metrics_synced_at,omitempty"`
	WebhookURL              string                     `json:"webhook_url,omitempty"`
	WebhookToken            string                     `json:"webhook_token,omitempty"`
	HasEncodingAESKey       bool                       `json:"has_encoding_aes_key,omitempty"`
	WebhookOutdated         bool                       `json:"webhook_outdated"`
	CanReadAllGroupMessages bool                       `json:"can_read_all_group_messages"`
	PhoneHint               string                     `json:"phone_hint,omitempty"`
	LastDialogsSyncAt       string                     `json:"last_dialogs_sync_at,omitempty"`
	Capabilities            []capabilities.SummaryChip `json:"capabilities"`
}

func webhookBaseOf(r *web.Request) string {
	return strings.TrimRight(config.From(r).App.URL, "/")
}

func accountPageURL(key string, accountID int64) string {
	return "/" + key + "?account=" + strconv.FormatInt(accountID, 10)
}

func pluginPageKey(pluginKey string) string {
	return "plugin_" + pluginKey
}

func requestedAccountID(r *web.Request) (int64, bool) {
	raw := strings.TrimSpace(r.URL.Query().Get("account"))
	if raw == "" {
		raw = strings.TrimSpace(r.URL.Query().Get("bot"))
	}
	if raw == "" {
		return 0, false
	}
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		return 0, false
	}

	return id, true
}

func lookupOwnedAccount(ctx context.Context, userID, accountID int64) (*models.Account, error) {
	rows, err := model.Query[models.Account]().
		WhereEq("id", accountID).
		WhereEq("owner_user_id", userID).
		Get(ctx)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}

	return &rows[0], nil
}

func accountSwitcherData(ctx context.Context) *panel.AccountSwitcherData {
	user := models.CurrentUser(ctx)
	if user == nil {
		return nil
	}

	accounts, err := model.Query[models.Account]().
		WhereEq("owner_user_id", user.ID).
		OrderBy("id").
		Get(ctx)
	if err != nil {
		return nil
	}

	data := &panel.AccountSwitcherData{}
	for _, acc := range accounts {
		data.Accounts = append(data.Accounts, panel.AccountOption{
			ID:           acc.ID,
			Platform:     acc.EffectivePlatform(),
			Kind:         acc.Kind,
			Username:     acc.Username,
			DisplayName:  acc.DisplayName,
			Enabled:      acc.Enabled,
			WriteEnabled: acc.WriteEnabled,
			Status:       acc.Status,
		})
	}

	if req, ok := ctx.(*web.Request); ok {
		if id, ok := requestedAccountID(req); ok {
			for _, acc := range accounts {
				if acc.ID == id {
					data.CurrentID = id
					data.CurrentName = acc.Label()
				}
			}
		}
	}

	return data
}

func isBotAccountRequest(r *web.Request) bool {
	user := models.CurrentUser(r)
	if user == nil {
		return false
	}
	id, ok := requestedAccountID(r)
	if !ok {
		return false
	}
	acc, err := lookupOwnedAccount(r, user.ID, id)

	return err == nil && acc != nil && acc.IsBot()
}

func settingsNavBadge(r *web.Request) string {
	user := models.CurrentUser(r)
	if user == nil {
		return ""
	}
	id, ok := requestedAccountID(r)
	if !ok {
		return ""
	}
	acc, err := lookupOwnedAccount(r, user.ID, id)
	if err != nil || acc == nil {
		return ""
	}
	if acc.IsBot() && (acc.Status == models.AccountStatusFailed ||
		(acc.Status == models.AccountStatusOK && acc.Meta().WebhookUpdatesVersion < telegram.CurrentWebhookUpdatesVersion)) {
		return "!"
	}
	if acc.Status == models.AccountStatusRevoked || acc.Status == models.AccountStatusAuthRequired || acc.Status == models.AccountStatusCooldown {
		return "!"
	}
	if acc.TokenExpiringSoon(date.Now(r), 48*time.Hour) {
		return "!"
	}

	return ""
}

func currentAccount(r *web.Request) (*models.Account, *web.Response) {
	user := models.CurrentUser(r)
	if user == nil {
		return nil, web.Abort(404)
	}

	raw := strings.TrimSpace(r.URL.Query().Get("account"))
	if raw == "" {
		raw = strings.TrimSpace(r.URL.Query().Get("bot"))
	}
	if raw == "" {
		accounts, err := model.Query[models.Account]().
			WhereEq("owner_user_id", user.ID).
			OrderBy("id").
			Limit(1).
			Get(r)
		if err != nil {
			return nil, web.Fail(err)
		}
		if len(accounts) == 0 {
			return nil, web.Redirect("/accounts")
		}

		return nil, web.Redirect(accountPageURL("account_overview", accounts[0].ID))
	}

	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		return nil, web.Abort(404)
	}

	acc, err := lookupOwnedAccount(r, user.ID, id)
	if err != nil {
		return nil, web.Fail(err)
	}
	if acc == nil {
		return nil, web.Abort(404)
	}

	return acc, nil
}

func ownedAccount(r *web.Request) (*models.Account, *web.Response) {
	user := models.CurrentUser(r)
	if user == nil {
		return nil, web.Abort(404)
	}

	id, err := strconv.ParseInt(r.PathValue("account"), 10, 64)
	if err != nil || id <= 0 {
		return nil, web.Abort(404)
	}

	acc, err := lookupOwnedAccount(r, user.ID, id)
	if err != nil {
		return nil, web.Fail(err)
	}
	if acc == nil {
		return nil, web.Abort(404)
	}

	return acc, nil
}

func accountContextOf(acc models.Account, base string, capCtx capabilities.Context) accountContextView {
	meta := acc.Meta()
	platform := acc.EffectivePlatform()
	creds := acc.CredentialsMap()
	refreshTok, _ := creds["refresh_token"].(string)
	view := accountContextView{
		ID:                      acc.ID,
		Platform:                platform,
		PlatformLabel:           i18n.TextL(capCtx.Locale, connectors.PlatformLabel(platform)),
		Kind:                    acc.Kind,
		AccountType:             acc.EffectiveAccountType(),
		AuthType:                acc.EffectiveAuthType(),
		ExternalID:              acc.EffectiveExternalID(),
		Username:                acc.Username,
		DisplayName:             acc.DisplayName,
		Label:                   acc.Label(),
		TelegramID:              acc.EffectiveExternalID(),
		Enabled:                 acc.Enabled,
		WriteEnabled:            acc.WriteEnabled,
		Status:                  acc.Status,
		StatusError:             acc.StatusError,
		Verified:                meta.Verified,
		InstagramPageName:       meta.InstagramPageName,
		TokenExpiresAt:          formatTimeOptional(acc.TokenExpiresAt),
		TokenExpiringSoon:       acc.TokenExpiringSoon(time.Now().UTC(), 48*time.Hour),
		HasRefreshToken:         strings.TrimSpace(refreshTok) != "" || acc.IsInstagram(),
		ExecutorNodeID:          acc.ExecutorNodeID,
		RiskCooldownUntil:       formatTimeOptional(acc.RiskCooldownUntil),
		MetricsSyncedAt:         meta.MetricsSyncedAt,
		CanReadAllGroupMessages: meta.CanReadAllGroupMessages,
		PhoneHint:               meta.PhoneHint,
		LastDialogsSyncAt:       meta.LastDialogsSyncAt,
		Capabilities:            capCtx.Summary(),
	}
	if capCtx.ExecutorNode != nil {
		view.ExecutorNodeName = capCtx.ExecutorNode.Name
		view.ExecutorNodeOnline = capCtx.ExecutorNode.IsLive(time.Now().UTC())
	}
	if acc.IsX() {
		view.APITier = acc.EffectiveAPITier()
	}
	if acc.IsBot() && acc.PublicIDValue() != "" {
		view.WebhookURL = actions.WebhookURL(base, acc.PublicIDValue())
		view.WebhookOutdated = acc.Status == models.AccountStatusOK &&
			meta.WebhookUpdatesVersion < telegram.CurrentWebhookUpdatesVersion
	}
	if acc.IsWeChatOA() {
		if acc.PublicIDValue() != "" {
			view.WebhookURL = actions.PlatformWebhookURL(base, models.PlatformWeChatOA, acc.PublicIDValue())
		}
		if tok, ok := creds["webhook_token"].(string); ok && strings.TrimSpace(tok) != "" {
			view.WebhookToken = tok
		} else {
			view.WebhookToken = acc.WebhookSecretValue()
		}
		if aesKey, ok := creds["encoding_aes_key"].(string); ok && strings.TrimSpace(aesKey) != "" {
			view.HasEncodingAESKey = true
		}
	}
	if acc.IsInstagram() {
		if acc.PublicIDValue() != "" {
			view.WebhookURL = actions.PlatformWebhookURL(base, models.PlatformInstagram, acc.PublicIDValue())
		}
		if tok, ok := creds["webhook_token"].(string); ok && strings.TrimSpace(tok) != "" {
			view.WebhookToken = tok
		} else {
			view.WebhookToken = acc.WebhookSecretValue()
		}
	}

	return view
}

func accountsProps(r *web.Request) (string, inertia.Props, error) {
	user := models.CurrentUser(r)
	if user == nil {
		return "", nil, errors.New("unauthenticated")
	}

	accounts, err := model.Query[models.Account]().
		WhereEq("owner_user_id", user.ID).
		OrderBy("id").
		Get(r)
	if err != nil {
		return "", nil, err
	}

	memberCounts := map[int64]int{}
	targetCounts := map[int64]int{}
	managedCounts := map[int64]int{}

	if len(accounts) > 0 {
		ids := make([]int64, 0, len(accounts))
		for _, acc := range accounts {
			ids = append(ids, acc.ID)
		}

		type countRow struct {
			AccountID int64
			Total     int
		}
		mRows, err := db.Table("account_members").
			Select("account_id").
			SelectRaw("count(*) as total").
			WhereIn("account_id", ids).
			GroupBy("account_id").
			Get[countRow](r)
		if err != nil {
			return "", nil, err
		}
		for _, row := range mRows {
			memberCounts[row.AccountID] = row.Total
		}

		tRows, err := db.Table("account_targets").
			Select("account_id").
			SelectRaw("count(*) as total").
			WhereIn("account_id", ids).
			GroupBy("account_id").
			Get[countRow](r)
		if err != nil {
			return "", nil, err
		}
		for _, row := range tRows {
			targetCounts[row.AccountID] = row.Total
		}

		mgRows, err := db.Table("account_targets").
			Select("account_id").
			SelectRaw("count(*) as total").
			WhereIn("account_id", ids).
			WhereEq("managed", true).
			GroupBy("account_id").
			Get[countRow](r)
		if err != nil {
			return "", nil, err
		}
		for _, row := range mgRows {
			managedCounts[row.AccountID] = row.Total
		}
	}

	nodeViews, nodeByID, _ := executorNodeSummaries(r, user.ID)

	now := date.Now(r)
	views := make([]accountSummaryView, 0, len(accounts))
	for _, acc := range accounts {
		platform := acc.EffectivePlatform()
		tier := ""
		if acc.IsX() {
			tier = acc.EffectiveAPITier()
		}
		nodeName := ""
		if acc.ExecutorNodeID != nil {
			if n, ok := nodeByID[*acc.ExecutorNodeID]; ok {
				nodeName = n.Name
			}
		}
		views = append(views, accountSummaryView{
			ID:                acc.ID,
			Platform:          platform,
			PlatformLabel:     i18n.Text(r, connectors.PlatformLabel(platform)),
			Kind:              acc.Kind,
			AccountType:       acc.EffectiveAccountType(),
			AuthType:          acc.EffectiveAuthType(),
			ExternalID:        acc.EffectiveExternalID(),
			Username:          acc.Username,
			DisplayName:       acc.DisplayName,
			TelegramID:        acc.EffectiveExternalID(),
			APITier:           tier,
			TokenExpiringSoon: acc.TokenExpiringSoon(now, 48*time.Hour),
			ExecutorNodeID:    acc.ExecutorNodeID,
			ExecutorNodeName:  nodeName,
			RiskCooldownUntil: formatTimeOptional(acc.RiskCooldownUntil),
			Enabled:           acc.Enabled,
			WriteEnabled:      acc.WriteEnabled,
			Status:            acc.Status,
			StatusError:       acc.StatusError,
			MemberCount:       memberCounts[acc.ID],
			TargetCount:       targetCounts[acc.ID],
			ManagedCount:      managedCounts[acc.ID],
		})
	}

	svc := services.From(r)
	base := webhookBaseOf(r)

	return "Panel/Accounts", inertia.Props{
		"accounts":                   views,
		"platforms":                  localizedPlatforms(r),
		"executor_nodes":             nodeViews,
		"personal_auth_configured":   svc.PersonalAuthConfigured(),
		"x_oauth_configured":         svc.XOAuthConfigured(),
		"instagram_oauth_configured": svc.InstagramOAuthConfigured(),
		"x_callback_url":             actions.OAuthCallbackURL(base, models.PlatformX),
		"instagram_callback_url":     actions.OAuthCallbackURL(base, models.PlatformInstagram),
		"media_bridge_max_mb":        svc.MediaBridgeMaxMB,
	}, nil
}

func accountOverviewPage(p *panel.Panel, r *web.Request) *web.Response {
	acc, denied := currentAccount(r)
	if denied != nil {
		return denied
	}

	capCtx, err := capabilities.LoadContext(r, *acc, nil)
	if err != nil {
		return web.Fail(err)
	}

	members, err := model.Query[models.AccountMember]().WhereEq("account_id", acc.ID).Count(r)
	if err != nil {
		return web.Fail(err)
	}
	managedTargets, err := model.Query[models.AccountTarget]().
		WhereEq("account_id", acc.ID).
		WhereEq("managed", true).
		Count(r)
	if err != nil {
		return web.Fail(err)
	}
	totalTargets, err := model.Query[models.AccountTarget]().
		WhereEq("account_id", acc.ID).
		Count(r)
	if err != nil {
		return web.Fail(err)
	}
	pending, err := model.Query[models.DeliveryTask]().
		WhereEq("account_id", acc.ID).
		WhereEq("status", models.TaskPending).
		Count(r)
	if err != nil {
		return web.Fail(err)
	}

	bindings, err := model.Query[models.PluginBinding]().
		WhereEq("account_id", acc.ID).
		Get(r)
	if err != nil {
		return web.Fail(err)
	}

	accountBindings := map[string]models.PluginBinding{}
	activeTargetCounts := map[string]int{}
	for _, b := range bindings {
		if b.TargetKey == 0 {
			accountBindings[b.PluginKey] = b
		} else if b.Enabled && b.Mode == models.BindingModeOverride {
			activeTargetCounts[b.PluginKey]++
		}
	}

	summaries := make([]pluginSummaryView, 0, len(plugins.All()))
	activePlugins := 0
	for _, plugin := range plugins.All() {
		accRow := accountBindings[plugin.Key()]
		targetActive := activeTargetCounts[plugin.Key()]
		enabled := accRow.Enabled || targetActive > 0
		report := plugin.Evaluate(capCtx)
		if enabled {
			activePlugins++
		}
		summaries = append(summaries, pluginSummaryView{
			Key:         plugin.Key(),
			Label:       i18n.Text(r, plugin.Label()),
			Description: i18n.Text(r, plugin.Description()),
			Category:    plugin.Category(),
			Icon:        plugin.Icon(),
			Scopes:      plugin.SupportedScopes(),
			Enabled:     enabled,
			ActiveCount: targetActive,
			Degraded:    enabled && report.Level == plugins.SupportUnsupported,
			Support:     report,
			PageKey:     pluginPageKey(plugin.Key()),
		})
	}

	pendingColor := ""
	if pending > 0 {
		pendingColor = "warning"
	}
	pluginsColor := ""
	if activePlugins > 0 {
		pluginsColor = "success"
	}

	stats := []panel.Stat{
		{
			Label: i18n.Text(r, "Managed targets"),
			Value: strconv.Itoa(managedTargets),
			Hint:  i18n.Format(r, "%d discovered chats & channels", totalTargets),
			Icon:  "megaphone",
		},
		{
			Label: i18n.Text(r, "Pending deliveries"),
			Value: strconv.Itoa(pending),
			Hint:  i18n.Text(r, "Waiting in the queue"),
			Icon:  "clock",
			Color: pendingColor,
		},
		{
			Label: i18n.Text(r, "Active plugins"),
			Value: strconv.Itoa(activePlugins),
			Hint:  i18n.Format(r, "Of %d registered", len(summaries)),
			Icon:  "paperClip",
			Color: pluginsColor,
		},
	}
	if acc.IsBot() {
		stats = append([]panel.Stat{
			{
				Label: i18n.Text(r, "Authorized users"),
				Value: strconv.Itoa(members),
				Hint:  i18n.Text(r, "Allowed in private chats"),
				Icon:  "users",
			},
		}, stats...)
	}

	return p.Render(r, "Panel/AccountOverview", "Overview", inertia.Props{
		"account": accountContextOf(*acc, webhookBaseOf(r), capCtx),
		"stats":   stats,
		"plugins": summaries,
	})
}

func accountMembersPage(p *panel.Panel, r *web.Request) *web.Response {
	acc, denied := currentAccount(r)
	if denied != nil {
		return denied
	}
	if !acc.IsBot() {
		return web.Redirect(accountPageURL("account_overview", acc.ID))
	}

	capCtx, err := capabilities.LoadContext(r, *acc, nil)
	if err != nil {
		return web.Fail(err)
	}

	members, err := model.Query[models.AccountMember]().
		WhereEq("account_id", acc.ID).
		OrderBy("id").
		Get(r)
	if err != nil {
		return web.Fail(err)
	}

	views := make([]memberView, 0, len(members))
	for _, member := range members {
		views = append(views, memberView{
			TelegramUserID: strconv.FormatInt(member.TelegramUserID, 10),
			JoinedAt:       member.CreatedAt.Format("2006-01-02"),
		})
	}

	return p.Render(r, "Panel/AccountMembers", "Members", inertia.Props{
		"account": accountContextOf(*acc, webhookBaseOf(r), capCtx),
		"members": views,
	})
}

func accountSettingsPage(p *panel.Panel, r *web.Request) *web.Response {
	acc, denied := currentAccount(r)
	if denied != nil {
		return denied
	}
	capCtx, err := capabilities.LoadContext(r, *acc, nil)
	if err != nil {
		return web.Fail(err)
	}
	svc := services.From(r)

	nodeViews, _, _ := executorNodeSummaries(r, acc.OwnerUserID)

	return p.Render(r, "Panel/AccountSettings", "Settings", inertia.Props{
		"account":                    accountContextOf(*acc, webhookBaseOf(r), capCtx),
		"executor_nodes":             nodeViews,
		"personal_auth_configured":   svc.PersonalAuthConfigured(),
		"x_oauth_configured":         svc.XOAuthConfigured(),
		"instagram_oauth_configured": svc.InstagramOAuthConfigured(),
	})
}

func overview(ctx context.Context) ([]panel.Stat, error) {
	user := models.CurrentUser(ctx)
	if user == nil {
		return nil, nil
	}

	accounts, err := model.Query[models.Account]().WhereEq("owner_user_id", user.ID).Get(ctx)
	if err != nil {
		return nil, err
	}

	now := date.Now(ctx)
	enabled, attention := 0, 0
	ids := make([]int64, 0, len(accounts))
	for _, acc := range accounts {
		if acc.Enabled {
			enabled++
		}
		if acc.Status == models.AccountStatusAuthRequired || acc.Status == models.AccountStatusRevoked ||
			acc.Status == models.AccountStatusFailed || acc.Status == models.AccountStatusCooldown ||
			acc.TokenExpiringSoon(now, 48*time.Hour) {
			attention++
		}
		ids = append(ids, acc.ID)
	}

	targets, pending, scheduledPubs := 0, 0, 0
	if len(ids) > 0 {
		targets, err = model.Query[models.AccountTarget]().
			WhereIn("account_id", ids).
			WhereEq("managed", true).
			Count(ctx)
		if err != nil {
			return nil, err
		}
		pending, err = model.Query[models.DeliveryTask]().
			WhereIn("account_id", ids).
			WhereEq("status", models.TaskPending).
			Count(ctx)
		if err != nil {
			return nil, err
		}
		scheduledPubs, err = model.Query[models.ContentPublication]().
			WhereIn("account_id", ids).
			WhereEq("status", models.PublicationStatusScheduled).
			Count(ctx)
		if err != nil {
			return nil, err
		}
	}

	enabledColor := ""
	if enabled > 0 {
		enabledColor = "success"
	}
	pendingColor := ""
	if pending > 0 || scheduledPubs > 0 {
		pendingColor = "warning"
	}
	if attention > 0 {
		enabledColor = "warning"
	}
	enabledHint := i18n.Text(ctx, "Accepting live updates")
	if attention > 0 {
		enabledHint = i18n.Format(ctx, "%d account(s) need attention", attention)
	}
	queueHint := i18n.Text(ctx, "Waiting in the queue")
	if scheduledPubs > 0 {
		queueHint = i18n.Format(ctx, "%d scheduled publication(s)", scheduledPubs)
	}

	return []panel.Stat{
		{Label: i18n.Text(ctx, "Accounts"), Value: strconv.Itoa(len(accounts)), Hint: i18n.Text(ctx, "Connected IM & social accounts"), Icon: "paperAirplane"},
		{Label: i18n.Text(ctx, "Enabled"), Value: strconv.Itoa(enabled), Hint: enabledHint, Icon: "checkCircle", Color: enabledColor},
		{Label: i18n.Text(ctx, "Managed targets"), Value: strconv.Itoa(targets), Hint: i18n.Text(ctx, "Active groups, channels & feeds"), Icon: "megaphone"},
		{Label: i18n.Text(ctx, "Pending deliveries"), Value: strconv.Itoa(pending), Hint: queueHint, Icon: "clock", Color: pendingColor},
	}, nil
}

func searchAccounts(ctx context.Context, query string) ([]panel.SearchHit, error) {
	user := models.CurrentUser(ctx)
	if user == nil {
		return nil, nil
	}

	cleaned := strings.TrimPrefix(strings.TrimSpace(query), "@")
	if cleaned == "" {
		return []panel.SearchHit{}, nil
	}
	pattern := "%" + cleaned + "%"

	accounts, err := model.Query[models.Account]().
		WhereEq("owner_user_id", user.ID).
		WhereGroup(func(q *model.Builder[models.Account]) *model.Builder[models.Account] {
			return q.WhereLike("username", pattern, false).
				OrWhereLike("display_name", pattern, false).
				OrWhereLike("external_id", pattern, false)
		}).
		OrderBy("id").
		Get(ctx)
	if err != nil {
		return nil, err
	}

	hits := make([]panel.SearchHit, 0, len(accounts))
	for _, acc := range accounts {
		state := i18n.Text(ctx, "Disabled")
		if acc.Enabled {
			state = i18n.Text(ctx, "Enabled")
		}
		var kindLabel string
		switch acc.EffectiveAccountType() {
		case models.AccountKindPersonal:
			kindLabel = i18n.Text(ctx, "Personal")
		case models.AccountTypeService:
			kindLabel = i18n.Text(ctx, "Service Account")
		case models.AccountTypeSubscription:
			kindLabel = i18n.Text(ctx, "Subscription Account")
		case models.AccountTypeBusiness:
			kindLabel = i18n.Text(ctx, "Business")
		case models.AccountTypeCreator:
			kindLabel = i18n.Text(ctx, "Creator")
		case models.AccountTypeStandard:
			kindLabel = i18n.Text(ctx, "Standard")
		default:
			kindLabel = i18n.Text(ctx, "Bot")
		}
		platformLabel := i18n.Text(ctx, connectors.PlatformLabel(acc.EffectivePlatform()))
		detail := platformLabel + " · " + kindLabel + " · " + state
		if acc.DisplayName != "" && acc.DisplayName != acc.Label() {
			detail = acc.DisplayName + " · " + detail
		}
		hits = append(hits, panel.SearchHit{
			Title:  acc.Label(),
			Detail: detail,
			Href:   accountPageURL("account_overview", acc.ID),
		})
	}

	return hits, nil
}

func backOr(r *web.Request, fallback string) *web.Response {
	if referer := strings.TrimSpace(r.Header.Get("Referer")); referer != "" {
		if target, ok := sameOriginTarget(r, referer); ok {
			return web.Redirect(target)
		}
	}

	return web.Redirect(fallback)
}

func sameOriginTarget(r *web.Request, referer string) (string, bool) {
	parsed, err := url.Parse(referer)
	if err != nil {
		return "", false
	}
	if parsed.Scheme == "" && parsed.Host == "" {
		if !strings.HasPrefix(parsed.Path, "/") || strings.HasPrefix(parsed.Path, "//") {
			return "", false
		}

		return parsed.RequestURI(), true
	}
	if parsed.Host != "" && strings.EqualFold(parsed.Host, r.Host) {
		return parsed.RequestURI(), true
	}

	return "", false
}

func backWith(r *web.Request, fallback, title string) *web.Response {
	panel.FlashNotification(r, panel.Notification{Status: "success", Title: title})

	return backOr(r, fallback)
}

func backError(r *web.Request, fallback, title, body string) *web.Response {
	panel.FlashNotification(r, panel.Notification{Status: "danger", Title: title, Body: body})

	return backOr(r, fallback)
}

func backWarning(r *web.Request, fallback, title, body string) *web.Response {
	panel.FlashNotification(r, panel.Notification{Status: "warning", Title: title, Body: body})

	return backOr(r, fallback)
}

type botTokenForm struct {
	Token string `json:"token"`
}

func (f *botTokenForm) Rules() validation.Rules {
	return validation.For(f, rule.Field(&f.Token, rule.Required))
}

func createBot(r *web.Request) *web.Response {
	form, err := r.Validate[botTokenForm]()
	if err != nil {
		return web.Fail(err)
	}

	user := models.CurrentUser(r)
	acc, err := actions.RegisterBot(r, user.ID, strings.TrimSpace(form.Token), webhookBaseOf(r))
	if errors.Is(err, actions.ErrAccountAlreadyRegistered) {
		return backError(r, "/accounts", i18n.Text(r, "Bot already registered"), i18n.Text(r, "This bot is already managed by an account."))
	}
	if err != nil {
		return backError(r, "/accounts", i18n.Text(r, "Could not register bot"), i18n.Format(r, "Telegram rejected this token: %s", err.Error()))
	}

	if acc.Status == models.AccountStatusFailed {
		panel.FlashNotification(r, panel.Notification{
			Status: "warning",
			Title:  i18n.Text(r, "Bot registered, but webhook failed"),
			Body:   i18n.Text(r, "Check the webhook error below and retry before enabling the bot."),
		})
	} else {
		panel.FlashNotification(r, panel.Notification{
			Status: "success",
			Title:  i18n.Text(r, "Bot registered"),
			Body:   i18n.Text(r, "Confirm the webhook status, then enable the bot."),
		})
	}

	return web.Redirect(accountPageURL("account_overview", acc.ID))
}

func updateBotToken(r *web.Request) *web.Response {
	acc, denied := ownedAccount(r)
	if denied != nil {
		return denied
	}
	if !acc.IsBot() {
		return web.Abort(404)
	}
	fallback := accountPageURL("account_settings", acc.ID)

	form, err := r.Validate[botTokenForm]()
	if err != nil {
		return web.Fail(err)
	}

	err = actions.UpdateBotToken(r, acc, strings.TrimSpace(form.Token), webhookBaseOf(r))
	if errors.Is(err, actions.ErrAccountIdentityMismatch) {
		return backError(r, fallback, i18n.Text(r, "Token not updated"), i18n.Text(r, "That token belongs to a different bot."))
	}
	if errors.Is(err, actions.ErrWebhookSyncFailed) {
		return backWarning(r, fallback, i18n.Text(r, "Token updated, but webhook failed"), i18n.Text(r, "The new token was saved. Check the webhook error below and retry."))
	}
	if err != nil {
		return backError(r, fallback, i18n.Text(r, "Token not updated"), i18n.Format(r, "Could not update the token: %s", err.Error()))
	}

	return backWith(r, fallback, i18n.Text(r, "Token updated"))
}

type weChatOAForm struct {
	AppID          string `json:"app_id"`
	AppSecret      string `json:"app_secret"`
	DisplayName    string `json:"display_name"`
	AccountType    string `json:"account_type"`
	Verified       bool   `json:"verified"`
	WebhookToken   string `json:"webhook_token"`
	EncodingAESKey string `json:"encoding_aes_key"`
}

func (f *weChatOAForm) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.AppID, rule.Required, rule.Max(128)),
		rule.Field(&f.AppSecret, rule.Required, rule.Max(255)),
		rule.Field(&f.DisplayName, rule.Max(128)),
		rule.Field(&f.WebhookToken, rule.Max(128)),
		rule.Field(&f.EncodingAESKey, rule.Max(64)),
	)
}

func createWeChatOA(r *web.Request) *web.Response {
	form, err := r.Validate[weChatOAForm]()
	if err != nil {
		return web.Fail(err)
	}

	user := models.CurrentUser(r)
	acc, err := actions.RegisterWeChatOA(r, user.ID, actions.RegisterWeChatOAInput{
		AppID:          form.AppID,
		AppSecret:      form.AppSecret,
		DisplayName:    form.DisplayName,
		AccountType:    form.AccountType,
		Verified:       form.Verified,
		WebhookToken:   form.WebhookToken,
		EncodingAESKey: form.EncodingAESKey,
	})
	if errors.Is(err, actions.ErrAccountAlreadyRegistered) {
		return backError(r, "/accounts", i18n.Text(r, "WeChat Official Account already registered"), i18n.Text(r, "An account with this AppID is already registered."))
	}
	if err != nil {
		return backError(r, "/accounts", i18n.Text(r, "Could not connect WeChat Official Account"), i18n.Format(r, "WeChat rejected these credentials: %s", err.Error()))
	}

	panel.FlashNotification(r, panel.Notification{
		Status: "success",
		Title:  i18n.Text(r, "WeChat Official Account registered"),
		Body:   i18n.Text(r, "Configure the Webhook URL and Token in WeChat MP Console, then enable the account."),
	})

	return web.Redirect(accountPageURL("account_overview", acc.ID))
}

type updateWeChatOAForm struct {
	DisplayName    string `json:"display_name"`
	AccountType    string `json:"account_type"`
	Verified       bool   `json:"verified"`
	AppSecret      string `json:"app_secret"`
	WebhookToken   string `json:"webhook_token"`
	EncodingAESKey string `json:"encoding_aes_key"`
	ClearAESKey    bool   `json:"clear_aes_key"`
}

func updateWeChatOA(r *web.Request) *web.Response {
	acc, denied := ownedAccount(r)
	if denied != nil {
		return denied
	}
	if !acc.IsWeChatOA() {
		return web.Abort(404)
	}
	fallback := accountPageURL("account_settings", acc.ID)

	form, err := r.Bind[updateWeChatOAForm]()
	if err != nil {
		return web.Fail(err)
	}

	if err := actions.UpdateWeChatOA(r, acc, actions.UpdateWeChatOAInput{
		DisplayName:    form.DisplayName,
		AccountType:    form.AccountType,
		Verified:       form.Verified,
		AppSecret:      form.AppSecret,
		WebhookToken:   form.WebhookToken,
		EncodingAESKey: form.EncodingAESKey,
		ClearAESKey:    form.ClearAESKey,
	}); err != nil {
		return backError(r, fallback, i18n.Text(r, "WeChat settings not updated"), err.Error())
	}

	return backWith(r, fallback, i18n.Text(r, "WeChat settings updated"))
}

type enabledForm struct {
	Enabled bool `json:"enabled"`
}

func setAccountEnabled(r *web.Request) *web.Response {
	acc, denied := ownedAccount(r)
	if denied != nil {
		return denied
	}
	fallback := accountPageURL("account_overview", acc.ID)

	form, err := r.Bind[enabledForm]()
	if err != nil {
		return web.Fail(err)
	}

	if err := actions.SetAccountEnabled(r, acc, form.Enabled, webhookBaseOf(r)); err != nil {
		return backError(r, fallback, i18n.Text(r, "Account state unchanged"), i18n.Format(r, "Could not change the account state: %s", err.Error()))
	}

	if form.Enabled {
		return backWith(r, fallback, i18n.Text(r, "Account enabled"))
	}
	if acc.IsBot() && acc.Status == models.AccountStatusFailed {
		return backWarning(r, fallback, i18n.Text(r, "Account disabled, but webhook removal failed"), i18n.Text(r, "New updates are ignored locally, though Telegram still has the old webhook URL."))
	}

	return backWith(r, fallback, i18n.Text(r, "Account disabled"))
}

type writeEnabledForm struct {
	WriteEnabled bool `json:"write_enabled"`
}

func setAccountWriteEnabled(r *web.Request) *web.Response {
	acc, denied := ownedAccount(r)
	if denied != nil {
		return denied
	}
	fallback := accountPageURL("account_settings", acc.ID)

	form, err := r.Bind[writeEnabledForm]()
	if err != nil {
		return web.Fail(err)
	}
	if err := actions.SetAccountWriteEnabled(r, acc, form.WriteEnabled); err != nil {
		return backError(r, fallback, i18n.Text(r, "Write guardrail unchanged"), err.Error())
	}
	if form.WriteEnabled {
		return backWith(r, fallback, i18n.Text(r, "Active sending enabled"))
	}

	return backWith(r, fallback, i18n.Text(r, "Read-only safe mode enabled"))
}

func syncAccountWebhook(r *web.Request) *web.Response {
	acc, denied := ownedAccount(r)
	if denied != nil {
		return denied
	}
	if !acc.IsBot() {
		return web.Abort(404)
	}

	if err := actions.SyncAccountWebhook(r, acc, webhookBaseOf(r)); err != nil {
		return backError(r, accountPageURL("account_settings", acc.ID), i18n.Text(r, "Webhook not registered"),
			i18n.Format(r, "Could not register the webhook: %s", err.Error()))
	}

	return backWith(r, accountPageURL("account_settings", acc.ID), i18n.Text(r, "Webhook registered"))
}

func deleteAccount(r *web.Request) *web.Response {
	acc, denied := ownedAccount(r)
	if denied != nil {
		return denied
	}

	err := actions.DeleteAccount(r, acc)
	if errors.Is(err, actions.ErrWebhookDeleteFailed) {
		panel.FlashNotification(r, panel.Notification{
			Status: "warning",
			Title:  i18n.Text(r, "Account deleted, but webhook removal failed"),
			Body:   i18n.Format(r, "%s and its local data were removed, though Telegram could not clear the old webhook.", acc.Label()),
		})

		return web.Redirect("/accounts")
	}
	if err != nil {
		return backError(r, accountPageURL("account_settings", acc.ID), i18n.Text(r, "Account not deleted"), i18n.Format(r, "Could not delete the account: %s", err.Error()))
	}

	panel.FlashNotification(r, panel.Notification{
		Status: "success",
		Title:  i18n.Text(r, "Account deleted"),
		Body:   i18n.Format(r, "%s and its local data were removed.", acc.Label()),
	})

	return web.Redirect("/accounts")
}

type memberForm struct {
	TelegramUserID string `json:"telegram_user_id"`
}

func (f *memberForm) Rules() validation.Rules {
	return validation.For(f, rule.Field(&f.TelegramUserID, rule.Required))
}

func parseTelegramUserID(raw string) (int64, bool) {
	id, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)

	return id, err == nil && id > 0
}

func addMember(r *web.Request) *web.Response {
	acc, denied := ownedAccount(r)
	if denied != nil {
		return denied
	}
	if !acc.IsBot() {
		return web.Abort(404)
	}
	fallback := accountPageURL("account_members", acc.ID)

	form, err := r.Validate[memberForm]()
	if err != nil {
		return web.Fail(err)
	}

	telegramUserID, ok := parseTelegramUserID(form.TelegramUserID)
	if !ok {
		return backError(r, fallback, i18n.Text(r, "User not authorized"), i18n.Text(r, "Enter a positive numeric Telegram user ID."))
	}

	member := models.AccountMember{AccountID: acc.ID, TelegramUserID: telegramUserID}
	if err := model.Create(r, &member); err != nil {
		if db.IsUniqueViolation(err) {
			return backError(r, fallback, i18n.Text(r, "User not authorized"), i18n.Text(r, "That user is already authorized."))
		}

		return web.Fail(err)
	}

	return backWith(r, fallback, i18n.Text(r, "User authorized"))
}

func removeMember(r *web.Request) *web.Response {
	acc, denied := ownedAccount(r)
	if denied != nil {
		return denied
	}
	if !acc.IsBot() {
		return web.Abort(404)
	}
	fallback := accountPageURL("account_members", acc.ID)

	form, err := r.Bind[memberForm]()
	if err != nil {
		return web.Fail(err)
	}

	telegramUserID, ok := parseTelegramUserID(form.TelegramUserID)
	if !ok {
		return backError(r, fallback, i18n.Text(r, "User not removed"), i18n.Text(r, "Enter a positive numeric Telegram user ID."))
	}

	if err := db.Transaction(r, func(ctx context.Context) error {
		if _, err := model.Query[models.AccountMember]().
			WhereEq("account_id", acc.ID).
			WhereEq("telegram_user_id", telegramUserID).
			Delete(ctx); err != nil {
			return err
		}

		return actions.CancelPendingForMember(ctx, acc.ID, telegramUserID)
	}); err != nil {
		return web.Fail(err)
	}

	return backWith(r, fallback, i18n.Text(r, "User removed"))
}
