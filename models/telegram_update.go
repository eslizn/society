package models

import "time"

const (
	UpdatePending         = "pending"
	UpdateSending         = "sending"
	UpdateDone            = "done"
	UpdateCancelled       = "cancelled"
	UpdateDeliveryUnknown = "delivery_unknown"
	UpdateFailed          = "failed"

	ActionSendAttachment = "send_attachment"
	ActionSendSourceLink = "send_source_link"
)

// TelegramUpdate is a minimized, persisted webhook event awaiting delivery.
type TelegramUpdate struct {
	ID              int64      `json:"id"`
	BotID           int64      `json:"bot_id"`
	UpdateID        int64      `json:"update_id"`
	ModuleKey       string     `json:"module_key"`
	TelegramUserID  int64      `json:"telegram_user_id"`
	ChatID          int64      `json:"chat_id"`
	MessageID       int64      `json:"message_id"`
	MediaKind       string     `json:"media_kind"`
	FileID          string     `json:"file_id"`
	SourceChatID    *int64     `json:"source_chat_id"`
	SourceUsername  *string    `json:"source_username"`
	SourceMessageID *int64     `json:"source_message_id"`
	Action          string     `json:"action" db:",default"`
	Status          string     `json:"status" db:",default"`
	Attempts        int        `json:"attempts" db:",default"`
	NextAttemptAt   *time.Time `json:"next_attempt_at"`
	ResultCode      *string    `json:"result_code"`
	CreatedAt       time.Time  `json:"created_at"`
	UpdatedAt       time.Time  `json:"updated_at"`

	Bot *Bot `json:"bot,omitzero" model:"belongs_to"`
}

func (u *TelegramUpdate) ClearPayload() {
	u.FileID = ""
	u.SourceChatID = nil
	u.SourceUsername = nil
	u.SourceMessageID = nil
}
