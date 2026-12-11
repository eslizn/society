package models

import "time"

// BotModule is a module's per-bot configuration.
type BotModule struct {
	ID            int64     `json:"id"`
	BotID         int64     `json:"bot_id"`
	ModuleKey     string    `json:"module_key"`
	SchemaVersion int       `json:"schema_version" db:",default"`
	Enabled       bool      `json:"enabled" db:",default"`
	ConfigJSON    string    `json:"config_json" db:"config_json"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`

	Bot *Bot `json:"bot,omitzero" model:"belongs_to"`
}
