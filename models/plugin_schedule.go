package models

import "time"

// PluginSchedule stores one validated recurring announcement rule derived from
// a PluginBinding's configuration.
type PluginSchedule struct {
	ID        int64      `json:"id"`
	BindingID int64      `json:"binding_id"`
	RuleID    string     `json:"rule_id"`
	CronExpr  string     `json:"cron_expr"`
	Timezone  string     `json:"timezone" db:",default"`
	NextRunAt time.Time  `json:"next_run_at"`
	LastRunAt *time.Time `json:"last_run_at"`
	Enabled   bool       `json:"enabled" db:",default"`
	CreatedAt time.Time  `json:"created_at"`
	UpdatedAt time.Time  `json:"updated_at"`

	Binding *PluginBinding `json:"binding,omitzero" model:"belongs_to"`
}

// RelayFingerprint marks a message produced by message_relay so multi-hop or
// bidirectional routing rules cannot loop infinitely.
type RelayFingerprint struct {
	ID        int64     `json:"id"`
	AccountID int64     `json:"account_id"`
	ChatID    int64     `json:"chat_id"`
	MessageID int64     `json:"message_id"`
	ExpiresAt time.Time `json:"expires_at"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}
