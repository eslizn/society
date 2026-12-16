package models

import (
	"encoding/json"
	"strconv"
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

	ExecutorKindNative = "native"
	ExecutorKindRemote = "remote"

	// Telegram & IM action types.
	TaskActionSendAttachment = "send_attachment"
	TaskActionSendSourceLink = "send_source_link"
	TaskActionSendText       = "send_text"
	TaskActionCopyMessage    = "copy_message"
	TaskActionForwardMessage = "forward_message"
	TaskActionReuploadMedia  = "reupload_media"
	TaskActionDeleteMessage  = "delete_message"

	// Generic social publishing & engagement action types.
	TaskActionPublishPost   = "social.publish_post"
	TaskActionSaveDraft     = "social.save_draft"
	TaskActionDeletePost    = "social.delete_post"
	TaskActionReplyComment  = "engage.reply_comment"
	TaskActionDeleteComment = "engage.delete_comment"
	TaskActionSendDM        = "engage.send_dm"
)

// TaskPayload holds the minimized execution fields for a DeliveryTask.
type TaskPayload struct {
	PublicationID   int64    `json:"publication_id,omitempty"`
	PublishMode     string   `json:"publish_mode,omitempty"`
	MessageID       int64    `json:"message_id,omitempty"`
	ReplyToID       int64    `json:"reply_to_id,omitempty"`
	FromChatID      int64    `json:"from_chat_id,omitempty"`
	MediaKind       string   `json:"media_kind,omitempty"`
	FileID          string   `json:"file_id,omitempty"`
	Text            string   `json:"text,omitempty"`
	Title           string   `json:"title,omitempty"`
	Summary         string   `json:"summary,omitempty"`
	BodyHTML        string   `json:"body_html,omitempty"`
	Author          string   `json:"author,omitempty"`
	Tags            []string `json:"tags,omitempty"`
	CoverAssetID    int64    `json:"cover_asset_id,omitempty"`
	MediaAssetIDs   []int64  `json:"media_asset_ids,omitempty"`
	ExternalReplyTo string   `json:"external_reply_to,omitempty"`
	Silent          bool     `json:"silent,omitempty"`
	RecordRelayLoop bool     `json:"record_relay_loop,omitempty"`
	SourceChatID    *int64   `json:"source_chat_id,omitempty"`
	SourceUsername  *string  `json:"source_username,omitempty"`
	SourceMessageID *int64   `json:"source_message_id,omitempty"`
}

// DeliveryTask is a minimized, persisted outbound action awaiting native or remote delivery.
type DeliveryTask struct {
	ID                int64      `json:"id"`
	Platform          string     `json:"platform" db:",default"`
	ExecutorKind      string     `json:"executor_kind" db:",default"`
	ExecutorNodeID    *int64     `json:"executor_node_id"`
	AccountID         int64      `json:"account_id"`
	ExecutorAccountID int64      `json:"executor_account_id"`
	TargetID          *int64     `json:"target_id"`
	PluginKey         string     `json:"plugin_key"`
	DedupeKey         string     `json:"dedupe_key"`
	TelegramUserID    int64      `json:"telegram_user_id" db:",default"`
	DestChatID        int64      `json:"dest_chat_id"`
	DestChatType      string     `json:"dest_chat_type" db:",default"`
	DestExternalID    string     `json:"dest_external_id" db:",default"`
	DestKind          string     `json:"dest_kind" db:",default"`
	ActionType        string     `json:"action_type"`
	PayloadJSON       string     `json:"payload_json" db:"payload_json,default"`
	Status            string     `json:"status" db:",default"`
	Attempts          int        `json:"attempts" db:",default"`
	NextAttemptAt     *time.Time `json:"next_attempt_at"`
	LeaseOwner        *string    `json:"lease_owner"`
	LeaseExpiresAt    *time.Time `json:"lease_expires_at"`
	ResultCode        *string    `json:"result_code"`
	CreatedAt         time.Time  `json:"created_at"`
	UpdatedAt         time.Time  `json:"updated_at"`
}

func (t *DeliveryTask) EffectivePlatform() string {
	if p := strings.TrimSpace(t.Platform); p != "" {
		return p
	}

	return PlatformTelegram
}

func (t *DeliveryTask) EffectiveExecutorKind() string {
	if k := strings.TrimSpace(t.ExecutorKind); k != "" {
		return k
	}

	return ExecutorKindNative
}

func (t *DeliveryTask) EffectiveDestExternalID() string {
	if id := strings.TrimSpace(t.DestExternalID); id != "" {
		return id
	}
	if t.DestChatID != 0 {
		return strconv.FormatInt(t.DestChatID, 10)
	}

	return ""
}

func (t *DeliveryTask) EffectiveDestKind() string {
	if k := strings.TrimSpace(t.DestKind); k != "" {
		return k
	}

	return TargetKindForChatType(t.DestChatType)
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
