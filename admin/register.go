package admin

import (
	"context"

	"github.com/eslizn/telegram/panel"
	"go.laravel.com/web"

	"app/models"
	"app/modules"
)

func Register(p *panel.Panel) {
	p.ResolveUser(account)
	p.Stats(overview)
	p.Search(searchBots)
	p.BotSwitcher(botSwitcherData)
	p.View("bots", "Bots", "paperAirplane", 0, botsProps)
	p.ViewPage("bot_overview", "Overview", "squares2x2", 0, true, func(r *web.Request) *web.Response {
		return botOverviewPage(p, r)
	})
	p.ViewPage("bot_members", "Members", "users", 1, true, func(r *web.Request) *web.Response {
		return botMembersPage(p, r)
	})
	for i, definition := range modules.All() {
		definition := definition
		icon := definition.Icon
		if icon == "" {
			icon = "paperClip"
		}
		p.ViewPage(modulePageKey(definition.Key), definition.Label, icon, 10+i, true, func(r *web.Request) *web.Response {
			return botModulePage(p, r, definition.Key)
		})
	}
	p.ViewPage("bot_settings", "Settings", "cog", 90, true, func(r *web.Request) *web.Response {
		return botSettingsPage(p, r)
	})
	p.Post("/bots", createBot)
	p.Post("/bots/{bot}/token", updateBotToken)
	p.Post("/bots/{bot}/enabled", setBotEnabled)
	p.Post("/bots/{bot}/webhook", syncBotWebhook)
	p.Post("/bots/{bot}/delete", deleteBot)
	p.Post("/bots/{bot}/members", addMember)
	p.Post("/bots/{bot}/members/remove", removeMember)
	p.Post("/bots/{bot}/modules", saveModule)
}

func account(ctx context.Context) *panel.Account {
	user := models.CurrentUser(ctx)
	if user == nil {
		return nil
	}

	return &panel.Account{Name: user.Name, Email: user.Email}
}
