package webhooks

import (
	"crypto/subtle"
	"encoding/json"
	"io"
	"net/http"

	"go.laravel.com/model"
	"go.laravel.com/web"

	"app/actions"
	"app/models"
	"app/telegram"
)

const maxWebhookBodyBytes = 1 << 20

// Telegram stores one verified webhook update in the durable delivery queue
// and acknowledges it; delivery happens in the background worker.
func Telegram(r *web.Request) *web.Response {
	accounts, err := model.Query[models.Account]().
		WhereEq("kind", models.AccountKindBot).
		WhereEq("public_id", r.PathValue("bot")).
		Get(r)
	if err != nil {
		return web.Fail(err)
	}
	if len(accounts) == 0 {
		return web.Abort(http.StatusNotFound)
	}
	account := accounts[0]

	secret := r.Header.Get("X-Telegram-Bot-Api-Secret-Token")
	if subtle.ConstantTimeCompare([]byte(secret), []byte(account.WebhookSecretValue())) != 1 {
		return web.Abort(http.StatusNotFound)
	}

	if r.Body == nil {
		return web.Abort(http.StatusBadRequest)
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxWebhookBodyBytes+1))
	if err != nil {
		return web.Abort(http.StatusBadRequest)
	}
	if len(raw) > maxWebhookBodyBytes {
		return web.Abort(http.StatusRequestEntityTooLarge)
	}

	var update telegram.Update
	if err := json.Unmarshal(raw, &update); err != nil {
		return web.Abort(http.StatusBadRequest)
	}
	if !account.Enabled {
		return web.JSON(map[string]bool{"ok": true})
	}
	if err := actions.IngestBotUpdate(r, &account, update); err != nil {
		return web.Abort(http.StatusInternalServerError)
	}

	return web.JSON(map[string]bool{"ok": true})
}
