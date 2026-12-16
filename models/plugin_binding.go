package models

import "time"

const (
	BindingModeInherit  = "inherit"
	BindingModeOverride = "override"
	BindingModeDisabled = "disabled"
)

// PluginBinding stores an account-level default (TargetID == nil, TargetKey == 0)
// or target-level override/disable configuration for one plugin.
type PluginBinding struct {
	ID            int64     `json:"id"`
	AccountID     int64     `json:"account_id"`
	TargetID      *int64    `json:"target_id"`
	TargetKey     int64     `json:"target_key" db:",default"`
	PluginKey     string    `json:"plugin_key"`
	Mode          string    `json:"mode" db:",default"`
	Enabled       bool      `json:"enabled" db:",default"`
	SchemaVersion int       `json:"schema_version" db:",default"`
	ConfigJSON    string    `json:"config_json" db:"config_json,default"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`

	Account *Account       `json:"account,omitzero" model:"belongs_to"`
	Target  *AccountTarget `json:"target,omitzero" model:"belongs_to"`
}
