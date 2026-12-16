package admin

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/eslizn/telegram/panel"
	"go.laravel.com/config"
	"go.laravel.com/inertia"
	"go.laravel.com/model"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	"app/actions"
	"app/models"
	"app/modules"
)

type memberView struct {
	TelegramUserID string `json:"telegram_user_id"`
	JoinedAt       string `json:"joined_at"`
}

type moduleSummaryView struct {
	Key         string `json:"key"`
	Label       string `json:"label"`
	Description string `json:"description"`
	Enabled     bool   `json:"enabled"`
	PageKey     string `json:"page_key"`
}

type moduleView struct {
	Key         string   `json:"key"`
	Label       string   `json:"label"`
	Description string   `json:"description"`
	Enabled     bool     `json:"enabled"`
	Kinds       []string `json:"kinds"`
	Silent      bool     `json:"silent"`
	UpdatedAt   string   `json:"updated_at"`
}

type botSummaryView struct {
	ID            int64   `json:"id"`
	Username      string  `json:"username"`
	DisplayName   string  `json:"display_name"`
	TelegramBotID string  `json:"telegram_bot_id"`
	Enabled       bool    `json:"enabled"`
	WebhookStatus string  `json:"webhook_status"`
	WebhookError  *string `json:"webhook_error"`
	MemberCount   int     `json:"member_count"`
}

type botContextView struct {
	ID            int64   `json:"id"`
	Username      string  `json:"username"`
	DisplayName   string  `json:"display_name"`
	TelegramBotID string  `json:"telegram_bot_id"`
	Enabled       bool    `json:"enabled"`
	WebhookStatus string  `json:"webhook_status"`
	WebhookError  *string `json:"webhook_error"`
	WebhookURL    string  `json:"webhook_url"`
}

func webhookBaseOf(r *web.Request) string {
	return strings.TrimRight(config.From(r).App.URL, "/")
}

func botPageURL(key string, botID int64) string {
	return "/" + key + "?bot=" + strconv.FormatInt(botID, 10)
}

func modulePageKey(moduleKey string) string {
	return "module_" + moduleKey
}

func botSwitcherData(ctx context.Context) *panel.BotSwitcherData {
	user := models.CurrentUser(ctx)
	if user == nil {
		return nil
	}

	bots, err := model.Query[models.Bot]().
		WhereEq("owner_user_id", user.ID).
		OrderBy("id").
		Get(ctx)
	if err != nil {
		return nil
	}

	data := &panel.BotSwitcherData{}
	for _, bot := range bots {
		data.Bots = append(data.Bots, panel.BotOption{
			ID:            bot.ID,
			Username:      bot.Username,
			DisplayName:   bot.DisplayName,
			Enabled:       bot.Enabled,
			WebhookStatus: bot.WebhookStatus,
		})
	}

	if req, ok := ctx.(*web.Request); ok {
		if id, err := strconv.ParseInt(req.URL.Query().Get("bot"), 10, 64); err == nil {
			for _, bot := range bots {
				if bot.ID == id {
					data.CurrentID = id
					data.CurrentName = "@" + bot.Username
				}
			}
		}
	}

	return data
}

func currentBot(r *web.Request) (*models.Bot, *web.Response) {
	user := models.CurrentUser(r)
	if user == nil {
		return nil, web.Abort(404)
	}

	raw := strings.TrimSpace(r.URL.Query().Get("bot"))
	if raw == "" {
		bots, err := model.Query[models.Bot]().
			WhereEq("owner_user_id", user.ID).
			OrderBy("id").
			Get(r)
		if err != nil {
			return nil, web.Fail(err)
		}
		if len(bots) == 0 {
			return nil, web.Redirect("/bots")
		}

		return nil, web.Redirect(botPageURL("bot_overview", bots[0].ID))
	}

	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return nil, web.Abort(404)
	}

	bots, err := model.Query[models.Bot]().
		WhereEq("id", id).
		WhereEq("owner_user_id", user.ID).
		Get(r)
	if err != nil {
		return nil, web.Fail(err)
	}
	if len(bots) == 0 {
		return nil, web.Abort(404)
	}

	return &bots[0], nil
}

func botContextOf(bot models.Bot, base string) botContextView {
	return botContextView{
		ID:            bot.ID,
		Username:      bot.Username,
		DisplayName:   bot.DisplayName,
		TelegramBotID: strconv.FormatInt(bot.TelegramBotID, 10),
		Enabled:       bot.Enabled,
		WebhookStatus: bot.WebhookStatus,
		WebhookError:  bot.WebhookError,
		WebhookURL:    actions.WebhookURL(base, bot.PublicID),
	}
}

func moduleRow(ctx context.Context, botID int64, key string) (models.BotModule, bool, error) {
	rows, err := model.Query[models.BotModule]().
		WhereEq("bot_id", botID).
		WhereEq("module_key", key).
		Get(ctx)
	if err != nil {
		return models.BotModule{}, false, err
	}
	if len(rows) == 0 {
		return models.BotModule{}, false, nil
	}

	return rows[0], true, nil
}

func botsProps(r *web.Request) (string, inertia.Props, error) {
	user := models.CurrentUser(r)
	if user == nil {
		return "", nil, errors.New("unauthenticated")
	}

	bots, err := model.Query[models.Bot]().
		WhereEq("owner_user_id", user.ID).
		OrderBy("id").
		Get(r)
	if err != nil {
		return "", nil, err
	}

	views := make([]botSummaryView, 0, len(bots))
	for _, bot := range bots {
		count, err := model.Query[models.BotMember]().
			WhereEq("bot_id", bot.ID).
			Count(r)
		if err != nil {
			return "", nil, err
		}
		views = append(views, botSummaryView{
			ID:            bot.ID,
			Username:      bot.Username,
			DisplayName:   bot.DisplayName,
			TelegramBotID: strconv.FormatInt(bot.TelegramBotID, 10),
			Enabled:       bot.Enabled,
			WebhookStatus: bot.WebhookStatus,
			WebhookError:  bot.WebhookError,
			MemberCount:   count,
		})
	}

	return "Panel/Bots", inertia.Props{"bots": views}, nil
}

func botOverviewPage(p *panel.Panel, r *web.Request) *web.Response {
	bot, denied := currentBot(r)
	if denied != nil {
		return denied
	}

	members, err := model.Query[models.BotMember]().WhereEq("bot_id", bot.ID).Count(r)
	if err != nil {
		return web.Fail(err)
	}
	pending, err := model.Query[models.TelegramUpdate]().
		WhereEq("bot_id", bot.ID).
		WhereEq("status", models.UpdatePending).
		Count(r)
	if err != nil {
		return web.Fail(err)
	}

	summaries := make([]moduleSummaryView, 0, len(modules.All()))
	enabledModules := 0
	for _, definition := range modules.All() {
		row, _, err := moduleRow(r, bot.ID, definition.Key)
		if err != nil {
			return web.Fail(err)
		}
		if row.Enabled {
			enabledModules++
		}
		summaries = append(summaries, moduleSummaryView{
			Key:         definition.Key,
			Label:       definition.Label,
			Description: definition.Description,
			Enabled:     row.Enabled,
			PageKey:     modulePageKey(definition.Key),
		})
	}

	pendingColor := ""
	if pending > 0 {
		pendingColor = "warning"
	}
	modulesColor := ""
	if enabledModules > 0 {
		modulesColor = "success"
	}

	return p.Render(r, "Panel/BotOverview", "Overview", inertia.Props{
		"bot": botContextOf(*bot, webhookBaseOf(r)),
		"stats": []panel.Stat{
			{Label: "Authorized users", Value: strconv.Itoa(members), Hint: "Allowed in private chats", Icon: "users"},
			{Label: "Pending deliveries", Value: strconv.Itoa(pending), Hint: "Waiting in the inbox", Icon: "clock", Color: pendingColor},
			{Label: "Modules enabled", Value: strconv.Itoa(enabledModules), Hint: "Of " + strconv.Itoa(len(summaries)) + " registered", Icon: "paperClip", Color: modulesColor},
		},
		"modules": summaries,
	})
}

func botMembersPage(p *panel.Panel, r *web.Request) *web.Response {
	bot, denied := currentBot(r)
	if denied != nil {
		return denied
	}

	members, err := model.Query[models.BotMember]().
		WhereEq("bot_id", bot.ID).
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

	return p.Render(r, "Panel/BotMembers", "Members", inertia.Props{
		"bot":     botContextOf(*bot, webhookBaseOf(r)),
		"members": views,
	})
}

func botSettingsPage(p *panel.Panel, r *web.Request) *web.Response {
	bot, denied := currentBot(r)
	if denied != nil {
		return denied
	}

	return p.Render(r, "Panel/BotSettings", "Settings", inertia.Props{
		"bot": botContextOf(*bot, webhookBaseOf(r)),
	})
}

func botModulePage(p *panel.Panel, r *web.Request, key string) *web.Response {
	if key != modules.FileReplyKey {
		return web.Abort(404)
	}
	definition, _ := modules.Lookup(key)

	bot, denied := currentBot(r)
	if denied != nil {
		return denied
	}

	row, _, err := moduleRow(r, bot.ID, key)
	if err != nil {
		return web.Fail(err)
	}

	view := moduleView{
		Key:         definition.Key,
		Label:       definition.Label,
		Description: definition.Description,
		Kinds:       modules.MediaKinds(),
	}
	if row.ID != 0 {
		config := modules.DecodeFileReplyConfig(row.ConfigJSON)
		view.Enabled = row.Enabled
		view.Kinds = config.Kinds
		view.Silent = config.Silent
		view.UpdatedAt = row.UpdatedAt.Format(time.RFC3339Nano)
	}

	return p.Render(r, "Panel/ModuleFileReply", definition.Label, inertia.Props{
		"bot":         botContextOf(*bot, webhookBaseOf(r)),
		"module":      view,
		"media_kinds": modules.MediaKinds(),
	})
}

func overview(ctx context.Context) ([]panel.Stat, error) {
	user := models.CurrentUser(ctx)
	if user == nil {
		return nil, nil
	}

	bots, err := model.Query[models.Bot]().WhereEq("owner_user_id", user.ID).Get(ctx)
	if err != nil {
		return nil, err
	}

	enabled := 0
	ids := make([]any, 0, len(bots))
	for _, bot := range bots {
		if bot.Enabled {
			enabled++
		}
		ids = append(ids, bot.ID)
	}

	members, pending := 0, 0
	if len(ids) > 0 {
		members, err = model.Query[models.BotMember]().WhereIn("bot_id", ids).Count(ctx)
		if err != nil {
			return nil, err
		}
		pending, err = model.Query[models.TelegramUpdate]().
			WhereIn("bot_id", ids).
			WhereEq("status", models.UpdatePending).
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
	if pending > 0 {
		pendingColor = "warning"
	}

	return []panel.Stat{
		{Label: "Bots", Value: strconv.Itoa(len(bots)), Hint: "Registered to your account", Icon: "paperAirplane"},
		{Label: "Enabled", Value: strconv.Itoa(enabled), Hint: "Accepting webhook updates", Icon: "checkCircle", Color: enabledColor},
		{Label: "Authorized users", Value: strconv.Itoa(members), Hint: "Across all bots", Icon: "users"},
		{Label: "Pending deliveries", Value: strconv.Itoa(pending), Hint: "Waiting in the inbox", Icon: "clock", Color: pendingColor},
	}, nil
}

func searchBots(ctx context.Context, query string) ([]panel.SearchHit, error) {
	user := models.CurrentUser(ctx)
	if user == nil {
		return nil, nil
	}

	cleaned := strings.TrimPrefix(strings.TrimSpace(query), "@")
	if cleaned == "" {
		return []panel.SearchHit{}, nil
	}
	pattern := "%" + cleaned + "%"

	bots, err := model.Query[models.Bot]().
		WhereEq("owner_user_id", user.ID).
		WhereGroup(func(q *model.Builder[models.Bot]) *model.Builder[models.Bot] {
			return q.WhereLike("username", pattern, false).OrWhereLike("display_name", pattern, false)
		}).
		OrderBy("id").
		Get(ctx)
	if err != nil {
		return nil, err
	}

	hits := make([]panel.SearchHit, 0, len(bots))
	for _, bot := range bots {
		state := "Disabled"
		if bot.Enabled {
			state = "Enabled"
		}
		detail := state
		if bot.DisplayName != "" {
			detail = bot.DisplayName + " · " + state
		}
		hits = append(hits, panel.SearchHit{
			Title:  "@" + bot.Username,
			Detail: detail,
			Href:   botPageURL("bot_overview", bot.ID),
		})
	}

	return hits, nil
}

func ownedBot(r *web.Request) (*models.Bot, *web.Response) {
	user := models.CurrentUser(r)
	if user == nil {
		return nil, web.Abort(404)
	}

	id, err := strconv.ParseInt(r.PathValue("bot"), 10, 64)
	if err != nil {
		return nil, web.Abort(404)
	}

	bots, err := model.Query[models.Bot]().
		WhereEq("id", id).
		WhereEq("owner_user_id", user.ID).
		Get(r)
	if err != nil {
		return nil, web.Fail(err)
	}
	if len(bots) == 0 {
		return nil, web.Abort(404)
	}

	return &bots[0], nil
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
	bot, err := actions.RegisterBot(r, user.ID, strings.TrimSpace(form.Token), webhookBaseOf(r))
	if errors.Is(err, actions.ErrBotAlreadyRegistered) {
		return backError(r, "/bots", "Bot already registered", "This bot is already managed by an account.")
	}
	if err != nil {
		return backError(r, "/bots", "Could not register bot", "Telegram rejected this token: "+err.Error())
	}

	panel.FlashNotification(r, panel.Notification{
		Status: "success",
		Title:  "Bot registered",
		Body:   "Confirm the webhook status, then enable the bot.",
	})

	return web.Redirect(botPageURL("bot_overview", bot.ID))
}

func updateBotToken(r *web.Request) *web.Response {
	bot, denied := ownedBot(r)
	if denied != nil {
		return denied
	}
	fallback := botPageURL("bot_settings", bot.ID)

	form, err := r.Validate[botTokenForm]()
	if err != nil {
		return web.Fail(err)
	}

	err = actions.UpdateBotToken(r, bot, strings.TrimSpace(form.Token), webhookBaseOf(r))
	if errors.Is(err, actions.ErrBotIdentityMismatch) {
		return backError(r, fallback, "Token not updated", "That token belongs to a different bot.")
	}
	if err != nil {
		return backError(r, fallback, "Token not updated", "Could not update the token: "+err.Error())
	}

	return backWith(r, fallback, "Token updated")
}

type enabledForm struct {
	Enabled bool `json:"enabled"`
}

func setBotEnabled(r *web.Request) *web.Response {
	bot, denied := ownedBot(r)
	if denied != nil {
		return denied
	}
	fallback := botPageURL("bot_overview", bot.ID)

	form, err := r.Bind[enabledForm]()
	if err != nil {
		return web.Fail(err)
	}

	if err := actions.SetBotEnabled(r, bot, form.Enabled, webhookBaseOf(r)); err != nil {
		return backError(r, fallback, "Bot state unchanged", "Could not change the bot state: "+err.Error())
	}

	if form.Enabled {
		return backWith(r, fallback, "Bot enabled")
	}

	return backWith(r, fallback, "Bot disabled")
}

func syncBotWebhook(r *web.Request) *web.Response {
	bot, denied := ownedBot(r)
	if denied != nil {
		return denied
	}

	if err := actions.SyncBotWebhook(r, bot, webhookBaseOf(r)); err != nil {
		return backError(r, botPageURL("bot_settings", bot.ID), "Webhook not registered",
			"Could not register the webhook: "+err.Error())
	}

	return backWith(r, botPageURL("bot_settings", bot.ID), "Webhook registered")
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
	bot, denied := ownedBot(r)
	if denied != nil {
		return denied
	}
	fallback := botPageURL("bot_members", bot.ID)

	form, err := r.Validate[memberForm]()
	if err != nil {
		return web.Fail(err)
	}

	telegramUserID, ok := parseTelegramUserID(form.TelegramUserID)
	if !ok {
		return backError(r, fallback, "User not authorized", "Enter a positive numeric Telegram user ID.")
	}

	count, err := model.Query[models.BotMember]().
		WhereEq("bot_id", bot.ID).
		WhereEq("telegram_user_id", telegramUserID).
		Count(r)
	if err != nil {
		return web.Fail(err)
	}
	if count > 0 {
		return backError(r, fallback, "User not authorized", "That user is already authorized.")
	}

	member := models.BotMember{BotID: bot.ID, TelegramUserID: telegramUserID}
	if err := model.Create(r, &member); err != nil {
		return web.Fail(err)
	}

	return backWith(r, fallback, "User authorized")
}

func removeMember(r *web.Request) *web.Response {
	bot, denied := ownedBot(r)
	if denied != nil {
		return denied
	}
	fallback := botPageURL("bot_members", bot.ID)

	form, err := r.Bind[memberForm]()
	if err != nil {
		return web.Fail(err)
	}

	telegramUserID, ok := parseTelegramUserID(form.TelegramUserID)
	if !ok {
		return backError(r, fallback, "User not removed", "Enter a positive numeric Telegram user ID.")
	}

	if _, err := model.Query[models.BotMember]().
		WhereEq("bot_id", bot.ID).
		WhereEq("telegram_user_id", telegramUserID).
		Delete(r); err != nil {
		return web.Fail(err)
	}
	if err := actions.CancelPendingForMember(r, bot.ID, telegramUserID); err != nil {
		return web.Fail(err)
	}

	return backWith(r, fallback, "User removed")
}

type moduleForm struct {
	ModuleKey string   `json:"module_key"`
	Enabled   bool     `json:"enabled"`
	Kinds     []string `json:"kinds"`
	Silent    bool     `json:"silent"`
}

func (f *moduleForm) Rules() validation.Rules {
	return validation.For(f, rule.Field(&f.ModuleKey, rule.Required))
}

func saveModule(r *web.Request) *web.Response {
	bot, denied := ownedBot(r)
	if denied != nil {
		return denied
	}

	form, err := r.Validate[moduleForm]()
	if err != nil {
		return web.Fail(err)
	}

	fallback := botPageURL(modulePageKey(form.ModuleKey), bot.ID)

	definition, ok := modules.Lookup(form.ModuleKey)
	if !ok {
		return backError(r, fallback, "Module not found", "Unknown module.")
	}

	kinds := form.Kinds
	if kinds == nil {
		kinds = []string{}
	}
	raw, err := json.Marshal(modules.FileReplyConfig{Kinds: kinds, Silent: form.Silent})
	if err != nil {
		return web.Fail(err)
	}
	if err := modules.ValidateFileReplyConfig(raw); err != nil {
		return backError(r, fallback, "Configuration not saved", err.Error())
	}

	row, found, err := moduleRow(r, bot.ID, definition.Key)
	if err != nil {
		return web.Fail(err)
	}

	saved := models.BotModule{
		BotID:         bot.ID,
		ModuleKey:     definition.Key,
		SchemaVersion: definition.SchemaVersion,
		Enabled:       form.Enabled,
		ConfigJSON:    string(raw),
	}
	if found {
		saved.ID = row.ID
		saved.CreatedAt = row.CreatedAt
		if err := model.Save(r, &saved); err != nil {
			return web.Fail(err)
		}
	} else if err := model.Create(r, &saved); err != nil {
		return web.Fail(err)
	}

	if !form.Enabled {
		if err := actions.CancelPendingForModule(r, bot.ID, definition.Key); err != nil {
			return web.Fail(err)
		}
	}

	return backWith(r, fallback, "Module settings saved")
}
