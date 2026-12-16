package actions

import (
	"context"
	"strconv"
	"strings"
	"time"

	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/model"

	"app/models"
	"app/modules"
	"app/services"
	"app/telegram"
)

const (
	maxAttempts = 5

	DefaultChatCooldown = time.Second
	UndeliverableNotice = "Unable to deliver this file, and no public source link is available."
)

type chatKey struct {
	botID  int64
	chatID int64
}

// Pacer tracks per-(bot, chat) cooldown windows so sequential delivery respects
// Telegram's per-chat rate budget without blocking other ready chats.
type Pacer struct {
	cooldown time.Duration
	until    map[chatKey]time.Time
}

func NewPacer(cooldown time.Duration) *Pacer {
	return &Pacer{
		cooldown: cooldown,
		until:    map[chatKey]time.Time{},
	}
}

func (p *Pacer) prune(now time.Time) {
	for key, readyAt := range p.until {
		if !readyAt.After(now) {
			delete(p.until, key)
		}
	}
}

func (p *Pacer) Record(botID, chatID int64, now time.Time) {
	if p == nil || p.cooldown <= 0 {
		return
	}
	p.until[chatKey{botID: botID, chatID: chatID}] = now.Add(p.cooldown)
}

func (p *Pacer) nextWait(now time.Time) time.Duration {
	if p == nil {
		return 0
	}
	var earliest time.Duration
	for _, readyAt := range p.until {
		if !readyAt.After(now) {
			continue
		}
		remaining := readyAt.Sub(now)
		if earliest == 0 || remaining < earliest {
			earliest = remaining
		}
	}

	return earliest
}

func terminalValues(status, code string) db.Values {
	return db.Values{
		"status":            status,
		"result_code":       code,
		"next_attempt_at":   nil,
		"file_id":           "",
		"source_chat_id":    nil,
		"source_username":   nil,
		"source_message_id": nil,
	}
}

func persistContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
}

func finish(ctx context.Context, update *models.TelegramUpdate, status, code string) error {
	pctx, cancel := persistContext(ctx)
	defer cancel()

	update.Status = status
	update.ResultCode = new(code)
	update.NextAttemptAt = nil
	update.ClearPayload()

	return model.Save(pctx, update)
}

func deferUpdate(ctx context.Context, update *models.TelegramUpdate, retryAfter time.Duration) error {
	if update.Attempts >= maxAttempts {
		return finish(ctx, update, models.UpdateFailed, "rate_limited")
	}

	pctx, cancel := persistContext(ctx)
	defer cancel()

	next := date.Now(pctx).Add(retryAfter)
	update.Status = models.UpdatePending
	update.NextAttemptAt = &next

	return model.Save(pctx, update)
}

func cancelPending(ctx context.Context, scope func(*model.Builder[models.TelegramUpdate]) *model.Builder[models.TelegramUpdate], code string) error {
	q := scope(model.Query[models.TelegramUpdate]()).WhereEq("status", models.UpdatePending)
	_, err := q.Update(ctx, terminalValues(models.UpdateCancelled, code))

	return err
}

func CancelPendingForBot(ctx context.Context, botID int64) error {
	return cancelPending(ctx, func(q *model.Builder[models.TelegramUpdate]) *model.Builder[models.TelegramUpdate] {
		return q.WhereEq("bot_id", botID)
	}, "bot_disabled")
}

func CancelPendingForMember(ctx context.Context, botID, telegramUserID int64) error {
	return cancelPending(ctx, func(q *model.Builder[models.TelegramUpdate]) *model.Builder[models.TelegramUpdate] {
		return q.WhereEq("bot_id", botID).WhereEq("telegram_user_id", telegramUserID)
	}, "member_revoked")
}

func CancelPendingForModule(ctx context.Context, botID int64, moduleKey string) error {
	return cancelPending(ctx, func(q *model.Builder[models.TelegramUpdate]) *model.Builder[models.TelegramUpdate] {
		return q.WhereEq("bot_id", botID).WhereEq("module_key", moduleKey)
	}, "module_disabled")
}

// ProcessNext claims the oldest due pending update, if any. It reports
// whether an update was processed.
func ProcessNext(ctx context.Context) (bool, error) {
	processed, _, err := ProcessNextWithPacer(ctx, nil)

	return processed, err
}

// ProcessNextWithPacer claims the oldest due pending update whose (bot, chat)
// is not currently cooling down. When no ready update exists, wait reports
// when the earliest cooling-down chat becomes eligible again.
func ProcessNextWithPacer(ctx context.Context, pacer *Pacer) (bool, time.Duration, error) {
	now := date.Now(ctx)
	q := model.Query[models.TelegramUpdate]().
		WhereEq("status", models.UpdatePending).
		WhereGroup(func(q *model.Builder[models.TelegramUpdate]) *model.Builder[models.TelegramUpdate] {
			return q.WhereNull("next_attempt_at").OrWhere("next_attempt_at", "<=", now)
		})

	if pacer != nil {
		pacer.prune(now)
		for key := range pacer.until {
			q = q.WhereRaw("NOT (bot_id = ? AND chat_id = ?)", key.botID, key.chatID)
		}
	}

	rows, err := q.OrderBy("id").Limit(1).Get(ctx)
	if err != nil {
		return false, 0, err
	}
	if len(rows) == 0 {
		return false, pacer.nextWait(now), nil
	}

	contacted, err := processUpdate(ctx, rows[0])
	if contacted {
		pacer.Record(rows[0].BotID, rows[0].ChatID, date.Now(ctx))
	}
	if err != nil {
		return true, 0, err
	}

	return true, 0, nil
}

// ProcessUpdate delivers one inbox row. Sending state is claimed atomically
// before the Bot API call; an outcome Telegram never confirmed stays
// delivery_unknown and is never resent automatically.
func ProcessUpdate(ctx context.Context, claimed models.TelegramUpdate) error {
	_, err := processUpdate(ctx, claimed)

	return err
}

func processUpdate(ctx context.Context, claimed models.TelegramUpdate) (bool, error) {
	update, err := model.Find[models.TelegramUpdate](ctx, claimed.ID)
	if err != nil {
		return false, err
	}
	if update.Status != models.UpdatePending {
		return false, nil
	}

	bot, err := model.Find[models.Bot](ctx, update.BotID)
	if err != nil {
		return false, finish(ctx, &update, models.UpdateCancelled, "bot_missing")
	}
	if !bot.Enabled {
		return false, finish(ctx, &update, models.UpdateCancelled, "bot_disabled")
	}

	module, enabled, err := enabledModule(ctx, bot.ID, update.ModuleKey)
	if err != nil {
		return false, err
	}
	if !enabled {
		return false, finish(ctx, &update, models.UpdateCancelled, "module_disabled")
	}
	config := modules.DecodeFileReplyConfig(module.ConfigJSON)
	if !config.Allows(update.MediaKind) {
		return false, finish(ctx, &update, models.UpdateCancelled, "module_disabled")
	}

	member, err := memberExists(ctx, bot.ID, update.TelegramUserID)
	if err != nil {
		return false, err
	}
	if !member {
		return false, finish(ctx, &update, models.UpdateCancelled, "member_revoked")
	}

	affected, err := model.Query[models.TelegramUpdate]().
		WhereEq("id", update.ID).
		WhereEq("status", models.UpdatePending).
		Update(ctx, db.Values{
			"status":   models.UpdateSending,
			"attempts": update.Attempts + 1,
		})
	if err != nil {
		return false, err
	}
	if affected == 0 {
		return false, nil
	}
	update.Attempts++
	update.Status = models.UpdateSending

	token := bot.TokenValue()
	client := services.From(ctx).Telegram

	switch update.Action {
	case models.ActionSendSourceLink:
		return true, sendSourceLink(ctx, client, token, &update, config.Silent)
	default:
		err := client.SendByFileID(ctx, token, update.MediaKind, update.ChatID, update.FileID, update.MessageID, config.Silent)
		if err == nil {
			return true, finish(ctx, &update, models.UpdateDone, "delivered")
		}
		if telegram.IsRateLimit(err) {
			return true, deferUpdate(ctx, &update, telegram.RetryAfter(err))
		}
		if telegram.IsExplicit(err) {
			// Transition action before entering fallback so any subsequent
			// rate-limit or getChat retry resumes directly at source-link.
			update.Action = models.ActionSendSourceLink
			update.FileID = ""

			return true, sendSourceLink(ctx, client, token, &update, config.Silent)
		}

		return true, finish(ctx, &update, models.UpdateDeliveryUnknown, "delivery_unknown")
	}
}

func notifyUndeliverable(ctx context.Context, client *telegram.Client, token string, update *models.TelegramUpdate, silent bool) {
	// Best-effort notice per R5: a failure here must not retry or alter the
	// terminal failure status of the original attachment delivery.
	_ = client.SendMessage(ctx, token, update.ChatID, UndeliverableNotice, update.MessageID, silent)
}

func sendSourceLink(ctx context.Context, client *telegram.Client, token string, update *models.TelegramUpdate, silent bool) error {
	if update.SourceChatID == nil || update.SourceUsername == nil || update.SourceMessageID == nil {
		notifyUndeliverable(ctx, client, token, update, silent)

		return finish(ctx, update, models.UpdateFailed, "undeliverable")
	}

	chat, err := client.GetChat(ctx, token, *update.SourceChatID)
	if err != nil {
		if telegram.IsRateLimit(err) {
			return deferUpdate(ctx, update, telegram.RetryAfter(err))
		}
		if telegram.IsExplicit(err) {
			notifyUndeliverable(ctx, client, token, update, silent)

			return finish(ctx, update, models.UpdateFailed, "source_unavailable")
		}
		// getChat has no side effects, so an inconclusive read may simply
		// be retried later instead of being marked unknown.
		if update.Attempts >= maxAttempts {
			notifyUndeliverable(ctx, client, token, update, silent)

			return finish(ctx, update, models.UpdateFailed, "source_unavailable")
		}

		pctx, cancel := persistContext(ctx)
		defer cancel()

		next := date.Now(pctx).Add(30 * time.Second)
		update.Status = models.UpdatePending
		update.NextAttemptAt = &next

		return model.Save(pctx, update)
	}

	if chat.ID != *update.SourceChatID || chat.Type != "channel" || chat.Username == "" ||
		chat.HasProtectedContent || !strings.EqualFold(chat.Username, *update.SourceUsername) {
		notifyUndeliverable(ctx, client, token, update, silent)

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
	_, err := model.Query[models.TelegramUpdate]().
		WhereEq("status", models.UpdateSending).
		Update(ctx, terminalValues(models.UpdateDeliveryUnknown, "interrupted"))

	return err
}

// Prune expires unfinished work after 24 hours and deletes terminal rows
// after 48 hours, bounding inbox growth and any retained payload.
func Prune(ctx context.Context) error {
	now := date.Now(ctx)

	if _, err := model.Query[models.TelegramUpdate]().
		WhereEq("status", models.UpdatePending).
		Where("created_at", "<", now.Add(-24*time.Hour)).
		Update(ctx, terminalValues(models.UpdateCancelled, "expired")); err != nil {
		return err
	}

	if _, err := model.Query[models.TelegramUpdate]().
		WhereEq("status", models.UpdateSending).
		Where("created_at", "<", now.Add(-24*time.Hour)).
		Update(ctx, terminalValues(models.UpdateDeliveryUnknown, "interrupted")); err != nil {
		return err
	}

	_, err := model.Query[models.TelegramUpdate]().
		WhereIn("status", []any{
			models.UpdateDone,
			models.UpdateCancelled,
			models.UpdateFailed,
			models.UpdateDeliveryUnknown,
		}).
		Where("created_at", "<", now.Add(-48*time.Hour)).
		Delete(ctx)

	return err
}
