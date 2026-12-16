package models

import (
	"encoding/json"
	"strings"
	"time"
)

const (
	TaskPending         = "pending"
	TaskSending         = "sending"
	TaskDone            = "done"
	TaskCancelled       = "cancelled"
	TaskDeliveryUnknown = "delivery_unknown"
	TaskFailed          = "failed"

	TaskActionSendAttachment = "send_attachment"
	TaskActionSendSourceLink = "send_source_link"
	TaskActionSendText       = "send_text"
	TaskActionCopyMessage    = "copy_message"
	TaskActionForwardMessage = "forward_message"
	TaskActionReuploadMedia  = "reupload_media"
	TaskActionDeleteMessage  = "delete_message"
)

// TaskPayload holds the minimized execution fields for a DeliveryTask.
type TaskPayload struct {
	MessageID       int64   `json:"message_id,omitempty"`
	ReplyToID       int64   `json:"reply_to_id,omitempty"`
	FromChatID      int64   `json:"from_chat_id,omitempty"`
	MediaKind       string  `json:"media_kind,omitempty"`
	FileID          string  `json:"file_id,omitempty"`
	Text            string  `json:"text,omitempty"`
	Silent          bool    `json:"silent,omitempty"`
	RecordRelayLoop bool    `json:"record_relay_loop,omitempty"`
	SourceChatID    *int64  `json:"source_chat_id,omitempty"`
	SourceUsername  *string `json:"source_username,omitempty"`
	SourceMessageID *int64  `json:"source_message_id,omitempty"`
}

// DeliveryTask is a minimized, persisted outbound action awaiting delivery.
type DeliveryTask struct {
	ID                int64      `json:"id"`
	AccountID         int64      `json:"account_id"`
	ExecutorAccountID int64      `json:"executor_account_id"`
	TargetID          *int64     `json:"target_id"`
	PluginKey         string     `json:"plugin_key"`
	DedupeKey         string     `json:"dedupe_key"`
	TelegramUserID    int64      `json:"telegram_user_id" db:",default"`
	DestChatID        int64      `json:"dest_chat_id"`
	DestChatType      string     `json:"dest_chat_type" db:",default"`
	ActionType        string     `json:"action_type"`
	PayloadJSON       string     `json:"payload_json" db:"payload_json,default"`
	Status            string     `json:"status" db:",default"`
	Attempts          int        `json:"attempts" db:",default"`
	NextAttemptAt     *time.Time `json:"next_attempt_at"`
	ResultCode        *string    `json:"result_code"`
	CreatedAt         time.Time  `json:"created_at"`
	UpdatedAt         time.Time  `json:"updated_at"`
}

func (t *DeliveryTask) Payload() TaskPayload {
	if strings.TrimSpace(t.PayloadJSON) == "" {
		return TaskPayload{}
	}
	var payload TaskPayload
	if err := json.Unmarshal([]byte(t.PayloadJSON), &payload); err != nil {
		return TaskPayload{}
	}

	return payload
}

func (t *DeliveryTask) SetPayload(payload TaskPayload) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return
	}
	t.PayloadJSON = string(raw)
}

func (t *DeliveryTask) ClearPayload() {
	t.PayloadJSON = "{}"
}
