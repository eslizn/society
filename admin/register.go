package admin

import (
	"context"

	"github.com/eslizn/telegram/panel"

	"app/models"
)

func Register(p *panel.Panel) {
	p.ResolveUser(account)
	p.Stats(overview)
	p.Search(searchBots)
	p.View("bots", "Bots", "bell", 0, botsProps)
	p.Post("/bots", createBot)
	p.Post("/bots/{bot}/token", updateBotToken)
	p.Post("/bots/{bot}/enabled", setBotEnabled)
	p.Post("/bots/{bot}/webhook", syncBotWebhook)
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
