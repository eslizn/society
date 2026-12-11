package actions

import (
	"context"
	"strconv"
	"strings"
	"time"

	"go.laravel.com/date"
	"go.laravel.com/model"

	"app/models"
	"app/modules"
	"app/services"
	"app/telegram"
)

const maxAttempts = 5

func finish(ctx context.Context, update *models.TelegramUpdate, status, code string) error {
	update.Status = status
	update.ResultCode = new(code)
	update.NextAttemptAt = nil
	update.ClearPayload()

	return model.Save(ctx, update)
}

func deferUpdate(ctx context.Context, update *models.TelegramUpdate, retryAfter time.Duration) error {
	if update.Attempts >= maxAttempts {
		return finish(ctx, update, models.UpdateFailed, "rate_limited")
	}
	next := date.Now(ctx).Add(retryAfter)
	update.Status = models.UpdatePending
	update.NextAttemptAt = &next

	return model.Save(ctx, update)
}

func cancelRows(ctx context.Context, rows []models.TelegramUpdate, code string) error {
	for i := range rows {
		if err := finish(ctx, &rows[i], models.UpdateCancelled, code); err != nil {
			return err
		}
	}

	return nil
}

func pendingWhere(ctx context.Context, botID int64) ([]models.TelegramUpdate, error) {
	return model.Query[models.TelegramUpdate]().
		WhereEq("bot_id", botID).
		WhereEq("status", models.UpdatePending).
		Get(ctx)
}

func CancelPendingForBot(ctx context.Context, botID int64) error {
	rows, err := pendingWhere(ctx, botID)
	if err != nil {
		return err
	}

	return cancelRows(ctx, rows, "bot_disabled")
}

func CancelPendingForMember(ctx context.Context, botID, telegramUserID int64) error {
	rows, err := model.Query[models.TelegramUpdate]().
		WhereEq("bot_id", botID).
		WhereEq("telegram_user_id", telegramUserID).
		WhereEq("status", models.UpdatePending).
		Get(ctx)
	if err != nil {
		return err
	}

	return cancelRows(ctx, rows, "member_revoked")
}

func CancelPendingForModule(ctx context.Context, botID int64, moduleKey string) error {
	rows, err := model.Query[models.TelegramUpdate]().
		WhereEq("bot_id", botID).
		WhereEq("module_key", moduleKey).
		WhereEq("status", models.UpdatePending).
		Get(ctx)
	if err != nil {
		return err
	}

	return cancelRows(ctx, rows, "module_disabled")
}

// ProcessNext claims the oldest due pending update, if any. It reports
// whether an update was processed.
func ProcessNext(ctx context.Context) (bool, error) {
	now := date.Now(ctx)
	rows, err := model.Query[models.TelegramUpdate]().
		WhereEq("status", models.UpdatePending).
		WhereGroup(func(q *model.Builder[models.TelegramUpdate]) *model.Builder[models.TelegramUpdate] {
			return q.WhereNull("next_attempt_at").OrWhere("next_attempt_at", "<=", now)
		}).
		OrderBy("id").
		Get(ctx)
	if err != nil {
		return false, err
	}
	if len(rows) == 0 {
		return false, nil
	}

	update := rows[0]
	if err := ProcessUpdate(ctx, update); err != nil {
		return true, err
	}

	return true, nil
}

// ProcessUpdate delivers one inbox row. Sending state is persisted before
// the Bot API call; an outcome Telegram never confirmed stays
// delivery_unknown and is never resent automatically.
func ProcessUpdate(ctx context.Context, claimed models.TelegramUpdate) error {
	update, err := model.Find[models.TelegramUpdate](ctx, claimed.ID)
	if err != nil {
		return err
	}
	if update.Status != models.UpdatePending {
		return nil
	}

	bot, err := model.Find[models.Bot](ctx, update.BotID)
	if err != nil {
		return finish(ctx, &update, models.UpdateCancelled, "bot_missing")
	}
	if !bot.Enabled {
		return finish(ctx, &update, models.UpdateCancelled, "bot_disabled")
	}

	module, enabled, err := enabledModule(ctx, bot.ID, update.ModuleKey)
	if err != nil {
		return err
	}
	if !enabled {
		return finish(ctx, &update, models.UpdateCancelled, "module_disabled")
	}
	config := modules.DecodeFileReplyConfig(module.ConfigJSON)
	if !config.Allows(update.MediaKind) {
		return finish(ctx, &update, models.UpdateCancelled, "module_disabled")
	}

	member, err := memberExists(ctx, bot.ID, update.TelegramUserID)
	if err != nil {
		return err
	}
	if !member {
		return finish(ctx, &update, models.UpdateCancelled, "member_revoked")
	}

	update.Attempts++
	update.Status = models.UpdateSending
	if err := model.Save(ctx, &update); err != nil {
		return err
	}

	token := bot.TokenValue()
	client := services.From(ctx).Telegram

	switch update.Action {
	case models.ActionSendSourceLink:
		return sendSourceLink(ctx, client, token, &bot, &update, config.Silent)
	default:
		err := client.SendByFileID(ctx, token, update.MediaKind, update.ChatID, update.FileID, update.MessageID, config.Silent)
		if err == nil {
			return finish(ctx, &update, models.UpdateDone, "delivered")
		}
		if telegram.IsRateLimit(err) {
			return deferUpdate(ctx, &update, telegram.RetryAfter(err))
		}
		if telegram.IsExplicit(err) {
			return sendSourceLink(ctx, client, token, &bot, &update, config.Silent)
		}

		return finish(ctx, &update, models.UpdateDeliveryUnknown, "delivery_unknown")
	}
}

func sendSourceLink(ctx context.Context, client *telegram.Client, token string, bot *models.Bot, update *models.TelegramUpdate, silent bool) error {
	if update.SourceChatID == nil || update.SourceUsername == nil || update.SourceMessageID == nil {
		return finish(ctx, update, models.UpdateFailed, "undeliverable")
	}

	chat, err := client.GetChat(ctx, token, *update.SourceChatID)
	if err != nil {
		if telegram.IsRateLimit(err) {
			return deferUpdate(ctx, update, telegram.RetryAfter(err))
		}
		if telegram.IsExplicit(err) {
			return finish(ctx, update, models.UpdateFailed, "source_unavailable")
		}
		// getChat has no side effects, so an inconclusive read may simply
		// be retried later instead of being marked unknown.
		if update.Attempts >= maxAttempts {
			return finish(ctx, update, models.UpdateFailed, "source_unavailable")
		}
		next := date.Now(ctx).Add(30 * time.Second)
		update.Status = models.UpdatePending
		update.NextAttemptAt = &next

		return model.Save(ctx, update)
	}

	if chat.ID != *update.SourceChatID || chat.Type != "channel" || chat.Username == "" ||
		!strings.EqualFold(chat.Username, *update.SourceUsername) {
		return finish(ctx, update, models.UpdateFailed, "source_unavailable")
	}

	link := "https://t.me/" + chat.Username + "/" + strconv.FormatInt(*update.SourceMessageID, 10)
	err = client.SendMessage(ctx, token, update.ChatID, link, update.MessageID, silent)
	if err == nil {
		return finish(ctx, update, models.UpdateDone, "source_link")
	}
	if telegram.IsRateLimit(err) {
		return deferUpdate(ctx, update, telegram.RetryAfter(err))
	}
	if telegram.IsExplicit(err) {
		return finish(ctx, update, models.UpdateFailed, "source_link_rejected")
	}

	return finish(ctx, update, models.UpdateDeliveryUnknown, "delivery_unknown")
}

// SweepStuckSending marks rows left in sending state by a previous worker
// as delivery_unknown; their sends were never confirmed.
func SweepStuckSending(ctx context.Context) error {
	rows, err := model.Query[models.TelegramUpdate]().
		WhereEq("status", models.UpdateSending).
		Get(ctx)
	if err != nil {
		return err
	}
	for i := range rows {
		if err := finish(ctx, &rows[i], models.UpdateDeliveryUnknown, "interrupted"); err != nil {
			return err
		}
	}

	return nil
}

// Prune expires unfinished work after 24 hours and deletes terminal rows
// after 48 hours, bounding inbox growth and any retained payload.
func Prune(ctx context.Context) error {
	now := date.Now(ctx)

	pending, err := model.Query[models.TelegramUpdate]().
		WhereEq("status", models.UpdatePending).
		Where("created_at", "<", now.Add(-24*time.Hour)).
		Get(ctx)
	if err != nil {
		return err
	}
	if err := cancelRows(ctx, pending, "expired"); err != nil {
		return err
	}

	sending, err := model.Query[models.TelegramUpdate]().
		WhereEq("status", models.UpdateSending).
		Where("created_at", "<", now.Add(-24*time.Hour)).
		Get(ctx)
	if err != nil {
		return err
	}
	for i := range sending {
		if err := finish(ctx, &sending[i], models.UpdateDeliveryUnknown, "interrupted"); err != nil {
			return err
		}
	}

	for _, status := range []string{models.UpdateDone, models.UpdateCancelled, models.UpdateFailed, models.UpdateDeliveryUnknown} {
		if _, err := model.Query[models.TelegramUpdate]().
			WhereEq("status", status).
			Where("created_at", "<", now.Add(-48*time.Hour)).
			Delete(ctx); err != nil {
			return err
		}
	}

	return nil
}
