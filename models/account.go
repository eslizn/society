package models

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"time"

	"go.laravel.com/crypt"
)

const (
	AccountKindBot      = "bot"
	AccountKindPersonal = "personal"

	AccountStatusPending      = "pending"
	AccountStatusOK           = "ok"
	AccountStatusFailed       = "failed"
	AccountStatusRemoved      = "removed"
	AccountStatusAuthRequired = "auth_required"
	AccountStatusReady        = "ready"
	AccountStatusConnecting   = "connecting"
	AccountStatusConnected    = "connected"
	AccountStatusDisconnected = "disconnected"
	AccountStatusRevoked      = "revoked"
)

// AccountMeta holds non-sensitive runtime metadata serialized in Account.MetaJSON.
type AccountMeta struct {
	WebhookUpdatesVersion   int    `json:"webhook_updates_version,omitempty"`
	CanJoinGroups           bool   `json:"can_join_groups,omitempty"`
	CanReadAllGroupMessages bool   `json:"can_read_all_group_messages,omitempty"`
	PhoneHint               string `json:"phone_hint,omitempty"`
	LastDialogsSyncAt       string `json:"last_dialogs_sync_at,omitempty"`
	SyncRequestedAt         string `json:"sync_requested_at,omitempty"`
}

// Account is a Telegram identity (Bot or Personal) owned by a web user.
type Account struct {
	ID            int64                    `json:"id"`
	OwnerUserID   int64                    `json:"owner_user_id"`
	Kind          string                   `json:"kind"`
	TelegramID    int64                    `json:"telegram_id"`
	Username      string                   `json:"username"`
	DisplayName   string                   `json:"display_name"`
	PublicID      *string                  `json:"public_id"`
	Token         *crypt.Encrypted[string] `json:"-" db:"token_encrypted"`
	WebhookSecret *crypt.Encrypted[string] `json:"-" db:"webhook_secret_encrypted"`
	Session       *crypt.Encrypted[string] `json:"-" db:"session_encrypted"`
	Enabled       bool                     `json:"enabled" db:",default"`
	WriteEnabled  bool                     `json:"write_enabled" db:",default"`
	Status        string                   `json:"status" db:",default"`
	StatusError   *string                  `json:"status_error"`
	MetaJSON      string                   `json:"meta_json" db:"meta_json,default"`
	CreatedAt     time.Time                `json:"created_at"`
	UpdatedAt     time.Time                `json:"updated_at"`
}

func (a *Account) IsBot() bool {
	return a.Kind == AccountKindBot
}

func (a *Account) IsPersonal() bool {
	return a.Kind == AccountKindPersonal
}

func (a *Account) PublicIDValue() string {
	if a.PublicID == nil {
		return ""
	}

	return *a.PublicID
}

func (a *Account) TokenValue() string {
	if a.Token == nil {
		return ""
	}

	return a.Token.Value
}

func (a *Account) WebhookSecretValue() string {
	if a.WebhookSecret == nil {
		return ""
	}

	return a.WebhookSecret.Value
}

func (a *Account) SessionValue() string {
	if a.Session == nil {
		return ""
	}

	return a.Session.Value
}

func (a *Account) SessionBytes() ([]byte, error) {
	encoded := strings.TrimSpace(a.SessionValue())
	if encoded == "" {
		return nil, nil
	}

	return base64.StdEncoding.DecodeString(encoded)
}

func (a *Account) SetSessionBytes(data []byte) {
	if len(data) == 0 {
		a.Session = nil
		return
	}
	enc := crypt.NewEncrypted(base64.StdEncoding.EncodeToString(data))
	a.Session = &enc
}

func (a *Account) Label() string {
	if strings.TrimSpace(a.Username) != "" {
		return "@" + a.Username
	}
	if strings.TrimSpace(a.DisplayName) != "" {
		return a.DisplayName
	}

	return a.Kind
}

func (a *Account) Meta() AccountMeta {
	if strings.TrimSpace(a.MetaJSON) == "" {
		return AccountMeta{}
	}
	var meta AccountMeta
	if err := json.Unmarshal([]byte(a.MetaJSON), &meta); err != nil {
		return AccountMeta{}
	}

	return meta
}

func (a *Account) SetMeta(meta AccountMeta) {
	raw, err := json.Marshal(meta)
	if err != nil {
		return
	}
	a.MetaJSON = string(raw)
}
