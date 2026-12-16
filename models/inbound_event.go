package models

import "time"

// InboundEvent stores a normalized, deduplicated summary of an inbound comment,
// direct message, mention, or subscribe event for auditing and engagement stats.
type InboundEvent struct {
	ID               int64     `json:"id"`
	AccountID        int64     `json:"account_id"`
	Platform         string    `json:"platform"`
	EventKind        string    `json:"event_kind"`
	ExternalEventID  string    `json:"external_event_id" db:",default"`
	TargetExternalID string    `json:"target_external_id" db:",default"`
	SenderExternalID string    `json:"sender_external_id" db:",default"`
	SenderName       string    `json:"sender_name" db:",default"`
	BodyExcerpt      string    `json:"body_excerpt" db:",default"`
	PayloadJSON      string    `json:"payload_json" db:"payload_json,default"`
	OccurredAt       time.Time `json:"occurred_at"`
	CreatedAt        time.Time `json:"created_at"`
	UpdatedAt        time.Time `json:"updated_at"`
}
