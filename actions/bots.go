package actions

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"

	"go.laravel.com/crypt"
	"go.laravel.com/db"
	"go.laravel.com/model"

	"app/models"
	"app/modules"
	"app/services"
)

var (
	ErrBotAlreadyRegistered = errors.New("bot is already registered")
	ErrBotIdentityMismatch  = errors.New("token belongs to a different bot")
	ErrWebhookSyncFailed    = errors.New("webhook sync failed")
	ErrWebhookDeleteFailed  = errors.New("webhook delete failed")
)

func encrypted(value string) *crypt.Encrypted[string] {
	return new(crypt.NewEncrypted(value))
}

func randomHex(bytes int) (string, error) {
	buf := make([]byte, bytes)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate random id: %w", err)
	}

	return hex.EncodeToString(buf), nil
}

func randomSecret() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate webhook secret: %w", err)
	}

	return base64.RawURLEncoding.EncodeToString(buf), nil
}

// WebhookURL builds the public webhook endpoint for a bot. The public ID
// selects the bot; the secret token header authenticates the call.
func WebhookURL(base, publicID string) string {
	return base + "/api/hooks/telegram/" + publicID
}

func botByTelegramID(ctx context.Context, telegramBotID int64) (models.Bot, bool, error) {
	bots, err := model.Query[models.Bot]().WhereEq("telegram_bot_id", telegramBotID).Get(ctx)
	if err != nil {
		return models.Bot{}, false, err
	}
	if len(bots) == 0 {
		return models.Bot{}, false, nil
	}

	return bots[0], true, nil
}

// RegisterBot verifies a token with Telegram, stores it encrypted, creates
// the default (disabled) module rows, and registers the webhook. A webhook
// failure is recorded on the bot instead of failing the registration.
func RegisterBot(ctx context.Context, ownerID int64, token, webhookBase string) (*models.Bot, error) {
	info, err := services.From(ctx).Telegram.GetMe(ctx, token)
	if err != nil {
		return nil, err
	}
	if info.ID == 0 {
		return nil, fmt.Errorf("telegram getMe returned no bot id")
	}
	if _, exists, err := botByTelegramID(ctx, info.ID); err != nil {
		return nil, err
	} else if exists {
		return nil, ErrBotAlreadyRegistered
	}

	publicID, err := randomHex(16)
	if err != nil {
		return nil, err
	}
	secret, err := randomSecret()
	if err != nil {
		return nil, err
	}

	bot := models.Bot{
		OwnerUserID:   ownerID,
		TelegramBotID: info.ID,
		Username:      info.Username,
		DisplayName:   info.FirstName,
		PublicID:      publicID,
		Token:         encrypted(token),
		WebhookSecret: encrypted(secret),
		Enabled:       false,
		WebhookStatus: models.WebhookPending,
	}

	err = db.Transaction(ctx, func(ctx context.Context) error {
		if err := model.Create(ctx, &bot); err != nil {
			return err
		}

		for _, definition := range modules.All() {
			raw, err := definition.DefaultConfigJSON()
			if err != nil {
				return err
			}
			row := models.BotModule{
				BotID:         bot.ID,
				ModuleKey:     definition.Key,
				SchemaVersion: definition.SchemaVersion,
				Enabled:       false,
				ConfigJSON:    string(raw),
			}
			if err := model.Create(ctx, &row); err != nil {
				return err
			}
		}

		return nil
	})
	if err != nil {
		if db.IsUniqueViolation(err) {
			if _, exists, lookupErr := botByTelegramID(ctx, info.ID); lookupErr == nil && exists {
				return nil, ErrBotAlreadyRegistered
			}
		}

		return nil, err
	}

	_ = SyncBotWebhook(ctx, &bot, webhookBase)

	return &bot, nil
}

// SyncBotWebhook registers or refreshes the bot's webhook and records the
// outcome on the bot row.
func SyncBotWebhook(ctx context.Context, bot *models.Bot, webhookBase string) error {
	err := services.From(ctx).Telegram.SetWebhook(ctx, bot.TokenValue(), WebhookURL(webhookBase, bot.PublicID), bot.WebhookSecretValue())
	if err != nil {
		bot.WebhookStatus = models.WebhookFailed
		message := err.Error()
		bot.WebhookError = &message
	} else {
		bot.WebhookStatus = models.WebhookOK
		bot.WebhookError = nil
	}
	if saveErr := model.Save(ctx, bot); saveErr != nil {
		return saveErr
	}

	return err
}

// SetBotEnabled flips a bot's processing state. Enabling first makes sure
// the webhook is registered; disabling blocks new work locally, cancels
// pending deliveries, then removes the webhook with Telegram.
func SetBotEnabled(ctx context.Context, bot *models.Bot, enabled bool, webhookBase string) error {
	if enabled {
		if bot.WebhookStatus != models.WebhookOK {
			if err := SyncBotWebhook(ctx, bot, webhookBase); err != nil {
				return err
			}
		}
		bot.Enabled = true
		if err := model.Save(ctx, bot); err != nil {
			return err
		}

		return nil
	}

	if err := db.Transaction(ctx, func(ctx context.Context) error {
		bot.Enabled = false
		if err := model.Save(ctx, bot); err != nil {
			return err
		}

		return CancelPendingForBot(ctx, bot.ID)
	}); err != nil {
		return err
	}

	if err := services.From(ctx).Telegram.DeleteWebhook(ctx, bot.TokenValue()); err != nil {
		bot.WebhookStatus = models.WebhookFailed
		message := err.Error()
		bot.WebhookError = &message
	} else {
		bot.WebhookStatus = models.WebhookRemoved
		bot.WebhookError = nil
	}

	return model.Save(ctx, bot)
}

// UpdateBotToken replaces a bot's token after verifying it still belongs to
// the same Telegram bot, then refreshes the webhook registration.
func UpdateBotToken(ctx context.Context, bot *models.Bot, token, webhookBase string) error {
	info, err := services.From(ctx).Telegram.GetMe(ctx, token)
	if err != nil {
		return err
	}
	if info.ID != bot.TelegramBotID {
		return ErrBotIdentityMismatch
	}

	bot.Token = encrypted(token)
	bot.Username = info.Username
	bot.DisplayName = info.FirstName
	if err := model.Save(ctx, bot); err != nil {
		return err
	}

	if err := SyncBotWebhook(ctx, bot, webhookBase); err != nil {
		return fmt.Errorf("%w: %w", ErrWebhookSyncFailed, err)
	}

	return nil
}

// DeleteBot removes the bot and its cascaded members, modules, and queued
// updates locally, then clears its webhook on Telegram. A webhook deletion
// failure is wrapped in ErrWebhookDeleteFailed after local removal completes.
func DeleteBot(ctx context.Context, bot *models.Bot) error {
	token := bot.TokenValue()
	if _, err := model.Query[models.Bot]().WhereEq("id", bot.ID).Delete(ctx); err != nil {
		return err
	}

	if err := services.From(ctx).Telegram.DeleteWebhook(ctx, token); err != nil {
		return fmt.Errorf("%w: %w", ErrWebhookDeleteFailed, err)
	}

	return nil
}
