package models

import (
	"time"

	"go.laravel.com/crypt"
)

const (
	WebhookPending = "pending"
	WebhookOK      = "ok"
	WebhookFailed  = "failed"
	WebhookRemoved = "removed"
)

// Bot is a Telegram bot registered by a web user.
type Bot struct {
	ID            int64                    `json:"id"`
	OwnerUserID   int64                    `json:"owner_user_id"`
	TelegramBotID int64                    `json:"telegram_bot_id"`
	Username      string                   `json:"username"`
	DisplayName   string                   `json:"display_name"`
	PublicID      string                   `json:"public_id"`
	Token         *crypt.Encrypted[string] `json:"-" db:"token_encrypted"`
	WebhookSecret *crypt.Encrypted[string] `json:"-" db:"webhook_secret_encrypted"`
	Enabled       bool                     `json:"enabled" db:",default"`
	WebhookStatus string                   `json:"webhook_status" db:",default"`
	WebhookError  *string                  `json:"webhook_error"`
	CreatedAt     time.Time                `json:"created_at"`
	UpdatedAt     time.Time                `json:"updated_at"`
}

func (b *Bot) TokenValue() string {
	if b.Token == nil {
		return ""
	}

	return b.Token.Value
}

func (b *Bot) WebhookSecretValue() string {
	if b.WebhookSecret == nil {
		return ""
	}

	return b.WebhookSecret.Value
}
