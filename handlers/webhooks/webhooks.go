package webhooks

import (
	"crypto/subtle"
	"encoding/json"
	"io"
	"net/http"

	"go.laravel.com/model"
	"go.laravel.com/web"

	"app/actions"
	"app/connectors"
	"app/models"
	"app/telegram"
)

const maxWebhookBodyBytes = 1 << 20

// Platform dispatches inbound webhooks (GET verification and POST events) for
// any integrated platform connector.
func Platform(r *web.Request) *web.Response {
	platform := r.PathValue("platform")
	publicID := r.PathValue("account")
	if platform == "" || publicID == "" {
		return web.Abort(http.StatusNotFound)
	}
	if platform == models.PlatformTelegram {
		if r.Method != http.MethodPost {
			return web.Abort(http.StatusMethodNotAllowed)
		}
		return handleTelegramWebhook(r, publicID)
	}

	driver, ok := connectors.Lookup(platform)
	if !ok {
		return web.Abort(http.StatusNotFound)
	}
	webhookDriver, ok := driver.(connectors.WebhookDriver)
	if !ok {
		return web.Abort(http.StatusNotFound)
	}

	accounts, err := model.Query[models.Account]().
		WhereEq("platform", platform).
		WhereEq("public_id", publicID).
		Get(r)
	if err != nil {
		return web.Fail(err)
	}
	if len(accounts) == 0 {
		return web.Abort(http.StatusNotFound)
	}
	account := accounts[0]

	outcome := webhookDriver.ParseWebhook(r, account)
	if outcome.ImmediateResponse != nil {
		return outcome.ImmediateResponse
	}
	if !account.Enabled {
		if outcome.AckResponse != nil {
			return outcome.AckResponse
		}
		return web.JSON(map[string]bool{"ok": true})
	}

	passiveReply, err := actions.IngestPlatformEvents(r, &account, outcome.DedupePrefix, outcome.Events)
	if err != nil {
		return web.Abort(http.StatusInternalServerError)
	}
	if passiveReply != "" && outcome.ReplyBuilder != nil {
		return outcome.ReplyBuilder(passiveReply)
	}
	if outcome.AckResponse != nil {
		return outcome.AckResponse
	}

	return web.JSON(map[string]bool{"ok": true})
}

// Telegram stores one verified webhook update in the durable delivery queue
// and acknowledges it; delivery happens in the background worker.
func Telegram(r *web.Request) *web.Response {
	return handleTelegramWebhook(r, r.PathValue("bot"))
}

func handleTelegramWebhook(r *web.Request, publicID string) *web.Response {
	accounts, err := model.Query[models.Account]().
		WhereEq("kind", models.AccountKindBot).
		WhereEq("public_id", publicID).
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
