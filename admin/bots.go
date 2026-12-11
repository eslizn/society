package admin

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"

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

type catalogView struct {
	Key         string `json:"key"`
	Label       string `json:"label"`
	Description string `json:"description"`
}

type botView struct {
	ID            int64        `json:"id"`
	Username      string       `json:"username"`
	DisplayName   string       `json:"display_name"`
	TelegramBotID string       `json:"telegram_bot_id"`
	Enabled       bool         `json:"enabled"`
	WebhookStatus string       `json:"webhook_status"`
	WebhookError  *string      `json:"webhook_error"`
	WebhookURL    string       `json:"webhook_url"`
	Members       []memberView `json:"members"`
	ModuleRows    []moduleView `json:"modules"`
}

func webhookBaseOf(r *web.Request) string {
	return strings.TrimRight(config.From(r).App.URL, "/")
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

	definitions := modules.All()
	catalog := make([]catalogView, 0, len(definitions))
	for _, definition := range definitions {
		catalog = append(catalog, catalogView{
			Key:         definition.Key,
			Label:       definition.Label,
			Description: definition.Description,
		})
	}

	base := webhookBaseOf(r)
	views := make([]botView, 0, len(bots))
	for _, bot := range bots {
		members, err := model.Query[models.BotMember]().
			WhereEq("bot_id", bot.ID).
			OrderBy("id").
			Get(r)
		if err != nil {
			return "", nil, err
		}
		memberViews := make([]memberView, 0, len(members))
		for _, member := range members {
			memberViews = append(memberViews, memberView{
				TelegramUserID: strconv.FormatInt(member.TelegramUserID, 10),
			})
		}

		rows, err := model.Query[models.BotModule]().
			WhereEq("bot_id", bot.ID).
			Get(r)
		if err != nil {
			return "", nil, err
		}
		byKey := make(map[string]models.BotModule, len(rows))
		for _, row := range rows {
			byKey[row.ModuleKey] = row
		}
		moduleViews := make([]moduleView, 0, len(definitions))
		for _, definition := range definitions {
			view := moduleView{
				Key:         definition.Key,
				Label:       definition.Label,
				Description: definition.Description,
				Kinds:       modules.MediaKinds(),
			}
			if row, ok := byKey[definition.Key]; ok {
				config := modules.DecodeFileReplyConfig(row.ConfigJSON)
				view.Enabled = row.Enabled
				view.Kinds = config.Kinds
				view.Silent = config.Silent
				view.UpdatedAt = row.UpdatedAt.Format("2006-01-02T15:04:05Z07:00")
			}
			moduleViews = append(moduleViews, view)
		}

		views = append(views, botView{
			ID:            bot.ID,
			Username:      bot.Username,
			DisplayName:   bot.DisplayName,
			TelegramBotID: strconv.FormatInt(bot.TelegramBotID, 10),
			Enabled:       bot.Enabled,
			WebhookStatus: bot.WebhookStatus,
			WebhookError:  bot.WebhookError,
			WebhookURL:    actions.WebhookURL(base, bot.PublicID),
			Members:       memberViews,
			ModuleRows:    moduleViews,
		})
	}

	return "Panel/Bots", inertia.Props{
		"bots":        views,
		"catalog":     catalog,
		"media_kinds": modules.MediaKinds(),
	}, nil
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

	return []panel.Stat{
		{Label: "Bots", Value: strconv.Itoa(len(bots)), Hint: "Registered bots"},
		{Label: "Enabled", Value: strconv.Itoa(enabled), Hint: "Bots accepting updates"},
		{Label: "Authorized users", Value: strconv.Itoa(members), Hint: "Across your bots"},
		{Label: "Pending deliveries", Value: strconv.Itoa(pending), Hint: "Waiting in the inbox"},
	}, nil
}

func searchBots(ctx context.Context, query string) ([]panel.SearchHit, error) {
	user := models.CurrentUser(ctx)
	if user == nil {
		return nil, nil
	}

	bots, err := model.Query[models.Bot]().
		WhereEq("owner_user_id", user.ID).
		WhereLike("username", "%"+query+"%", false).
		Get(ctx)
	if err != nil {
		return nil, err
	}

	hits := make([]panel.SearchHit, 0, len(bots))
	for _, bot := range bots {
		hits = append(hits, panel.SearchHit{
			Title:  "@" + bot.Username,
			Detail: bot.DisplayName,
			Href:   "/bots",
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

func backWith(r *web.Request, toast string) *web.Response {
	inertia.Flash(r, "toast", toast)

	return web.Redirect("/bots")
}

func backError(r *web.Request, message string) *web.Response {
	inertia.Flash(r, "error", message)

	return web.Redirect("/bots")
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
		return backError(r, "This bot is already registered.")
	}
	if err != nil {
		return backError(r, "Telegram rejected this token: "+err.Error())
	}
	_ = bot

	return backWith(r, "Bot registered. Confirm the webhook status, then enable it.")
}

func updateBotToken(r *web.Request) *web.Response {
	bot, denied := ownedBot(r)
	if denied != nil {
		return denied
	}

	form, err := r.Validate[botTokenForm]()
	if err != nil {
		return web.Fail(err)
	}

	err = actions.UpdateBotToken(r, bot, strings.TrimSpace(form.Token), webhookBaseOf(r))
	if errors.Is(err, actions.ErrBotIdentityMismatch) {
		return backError(r, "That token belongs to a different bot.")
	}
	if err != nil {
		return backError(r, "Could not update the token: "+err.Error())
	}

	return backWith(r, "Bot token updated.")
}

type enabledForm struct {
	Enabled bool `json:"enabled"`
}

func setBotEnabled(r *web.Request) *web.Response {
	bot, denied := ownedBot(r)
	if denied != nil {
		return denied
	}

	form, err := r.Bind[enabledForm]()
	if err != nil {
		return web.Fail(err)
	}

	if err := actions.SetBotEnabled(r, bot, form.Enabled, webhookBaseOf(r)); err != nil {
		return backError(r, "Could not change the bot state: "+err.Error())
	}

	if form.Enabled {
		return backWith(r, "Bot enabled.")
	}

	return backWith(r, "Bot disabled.")
}

func syncBotWebhook(r *web.Request) *web.Response {
	bot, denied := ownedBot(r)
	if denied != nil {
		return denied
	}

	if err := actions.SyncBotWebhook(r, bot, webhookBaseOf(r)); err != nil {
		return backError(r, "Could not register the webhook: "+err.Error())
	}

	return backWith(r, "Webhook registered.")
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

	form, err := r.Validate[memberForm]()
	if err != nil {
		return web.Fail(err)
	}

	telegramUserID, ok := parseTelegramUserID(form.TelegramUserID)
	if !ok {
		return backError(r, "Enter a positive numeric Telegram user ID.")
	}

	count, err := model.Query[models.BotMember]().
		WhereEq("bot_id", bot.ID).
		WhereEq("telegram_user_id", telegramUserID).
		Count(r)
	if err != nil {
		return web.Fail(err)
	}
	if count > 0 {
		return backError(r, "That user is already authorized.")
	}

	member := models.BotMember{BotID: bot.ID, TelegramUserID: telegramUserID}
	if err := model.Create(r, &member); err != nil {
		return web.Fail(err)
	}

	return backWith(r, "User authorized.")
}

func removeMember(r *web.Request) *web.Response {
	bot, denied := ownedBot(r)
	if denied != nil {
		return denied
	}

	form, err := r.Bind[memberForm]()
	if err != nil {
		return web.Fail(err)
	}

	telegramUserID, ok := parseTelegramUserID(form.TelegramUserID)
	if !ok {
		return backError(r, "Enter a positive numeric Telegram user ID.")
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

	return backWith(r, "User removed.")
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

	definition, ok := modules.Lookup(form.ModuleKey)
	if !ok {
		return backError(r, "Unknown module.")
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
		return backError(r, err.Error())
	}

	rows, err := model.Query[models.BotModule]().
		WhereEq("bot_id", bot.ID).
		WhereEq("module_key", definition.Key).
		Get(r)
	if err != nil {
		return web.Fail(err)
	}

	row := models.BotModule{
		BotID:         bot.ID,
		ModuleKey:     definition.Key,
		SchemaVersion: definition.SchemaVersion,
		Enabled:       form.Enabled,
		ConfigJSON:    string(raw),
	}
	if len(rows) > 0 {
		row.ID = rows[0].ID
		row.CreatedAt = rows[0].CreatedAt
		if err := model.Save(r, &row); err != nil {
			return web.Fail(err)
		}
	} else if err := model.Create(r, &row); err != nil {
		return web.Fail(err)
	}

	if !form.Enabled {
		if err := actions.CancelPendingForModule(r, bot.ID, definition.Key); err != nil {
			return web.Fail(err)
		}
	}

	return backWith(r, "Module settings saved.")
}
