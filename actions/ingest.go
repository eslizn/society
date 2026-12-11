package actions

import (
	"context"

	"go.laravel.com/model"

	"app/models"
	"app/modules"
	"app/telegram"
)

func enabledModule(ctx context.Context, botID int64, key string) (*models.BotModule, bool, error) {
	rows, err := model.Query[models.BotModule]().
		WhereEq("bot_id", botID).
		WhereEq("module_key", key).
		Get(ctx)
	if err != nil {
		return nil, false, err
	}
	if len(rows) == 0 {
		return nil, false, nil
	}

	return &rows[0], rows[0].Enabled, nil
}

func memberExists(ctx context.Context, botID, telegramUserID int64) (bool, error) {
	count, err := model.Query[models.BotMember]().
		WhereEq("bot_id", botID).
		WhereEq("telegram_user_id", telegramUserID).
		Count(ctx)

	return count > 0, err
}

func updateExists(ctx context.Context, botID, updateID int64) (bool, error) {
	count, err := model.Query[models.TelegramUpdate]().
		WhereEq("bot_id", botID).
		WhereEq("update_id", updateID).
		Count(ctx)

	return count > 0, err
}

// Ingest stores one minimized private-chat message in the persistent inbox
// when it is in scope: an authorized sender, an enabled module, and a single
// supported attachment. Out-of-scope updates are dropped without an error so
// the webhook can acknowledge them. File bodies never enter the inbox; only
// the bot-scoped file_id reference is kept.
func Ingest(ctx context.Context, bot *models.Bot, update telegram.Update) error {
	if update.Message == nil {
		return nil
	}

	if exists, err := updateExists(ctx, bot.ID, update.UpdateID); err != nil {
		return err
	} else if exists {
		return nil
	}

	message := update.Message
	if message.Chat.Type != "private" || message.From == nil {
		return nil
	}
	if message.HasProtectedContent || message.MediaGroupID != "" {
		return nil
	}

	kind, fileID, ok := modules.AttachmentFromMessage(*message)
	if !ok {
		return nil
	}

	module, enabled, err := enabledModule(ctx, bot.ID, modules.FileReplyKey)
	if err != nil {
		return err
	}
	if !enabled {
		return nil
	}
	if !modules.DecodeFileReplyConfig(module.ConfigJSON).Allows(kind) {
		return nil
	}

	member, err := memberExists(ctx, bot.ID, message.From.ID)
	if err != nil {
		return err
	}
	if !member {
		return nil
	}

	row := models.TelegramUpdate{
		BotID:          bot.ID,
		UpdateID:       update.UpdateID,
		ModuleKey:      modules.FileReplyKey,
		TelegramUserID: message.From.ID,
		ChatID:         message.Chat.ID,
		MessageID:      message.MessageID,
		MediaKind:      kind,
		FileID:         fileID,
		Action:         models.ActionSendAttachment,
		Status:         models.UpdatePending,
	}
	if origin := message.ForwardOrigin; origin != nil && origin.Type == "channel" {
		row.SourceChatID = new(origin.Chat.ID)
		if origin.Chat.Username != "" {
			row.SourceUsername = new(origin.Chat.Username)
		}
		row.SourceMessageID = new(origin.MessageID)
	}

	if err := model.Create(ctx, &row); err != nil {
		// A concurrent redelivery may have inserted the row first; the
		// unique (bot_id, update_id) constraint decides.
		if exists, lookupErr := updateExists(ctx, bot.ID, update.UpdateID); lookupErr == nil && exists {
			return nil
		}

		return err
	}

	return nil
}
