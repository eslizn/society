package models

import "time"

// AccountMember allows one Telegram user to use a Bot account in private chat
// or as an authorized group member.
type AccountMember struct {
	ID             int64     `json:"id"`
	AccountID      int64     `json:"account_id"`
	TelegramUserID int64     `json:"telegram_user_id"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`

	Account *Account `json:"account,omitzero" model:"belongs_to"`
}
