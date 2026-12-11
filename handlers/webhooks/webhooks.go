package webhooks

import (
	"crypto/subtle"
	"net/http"

	"go.laravel.com/model"
	"go.laravel.com/web"

	"app/actions"
	"app/models"
	"app/telegram"
)

// Telegram stores one verified message update in the durable inbox and
// acknowledges it; delivery happens in the background worker.
func Telegram(r *web.Request) *web.Response {
	bots, err := model.Query[models.Bot]().WhereEq("public_id", r.PathValue("bot")).Get(r)
	if err != nil {
		return web.Fail(err)
	}
	if len(bots) == 0 {
		return web.Abort(http.StatusNotFound)
	}
	bot := bots[0]

	secret := r.Header.Get("X-Telegram-Bot-Api-Secret-Token")
	if subtle.ConstantTimeCompare([]byte(secret), []byte(bot.WebhookSecretValue())) != 1 {
		return web.Abort(http.StatusNotFound)
	}

	var update telegram.Update
	if err := r.JSONInto(&update); err != nil {
		return web.Abort(http.StatusBadRequest)
	}
	if !bot.Enabled {
		return web.JSON(map[string]bool{"ok": true})
	}
	if err := actions.Ingest(r, &bot, update); err != nil {
		return web.Abort(http.StatusInternalServerError)
	}

	return web.JSON(map[string]bool{"ok": true})
}
