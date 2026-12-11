package models

import "time"

// BotMember allows one Telegram user to use one bot.
type BotMember struct {
	ID             int64     `json:"id"`
	BotID          int64     `json:"bot_id"`
	TelegramUserID int64     `json:"telegram_user_id"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`

	Bot *Bot `json:"bot,omitzero" model:"belongs_to"`
}
