package models

import (
	"encoding/json"
	"strings"
	"time"
)

const (
	ChatTypePrivate    = "private"
	ChatTypeGroup      = "group"
	ChatTypeSupergroup = "supergroup"
	ChatTypeChannel    = "channel"

	RoleMember        = "member"
	RoleAdministrator = "administrator"
	RoleCreator       = "creator"
	RoleRestricted    = "restricted"
	RoleLeft          = "left"
	RoleKicked        = "kicked"
)

// TargetPermissions caches the owning account's effective permissions in a chat.
type TargetPermissions struct {
	CanPostMessages     bool `json:"can_post_messages"`
	CanSendMessages     bool `json:"can_send_messages"`
	CanSendMedia        bool `json:"can_send_media"`
	CanDeleteMessages   bool `json:"can_delete_messages"`
	CanRestrictMembers  bool `json:"can_restrict_members"`
	CanPinMessages      bool `json:"can_pin_messages"`
	HasProtectedContent bool `json:"has_protected_content"`
}

// AccountTarget is a Telegram chat (private, group, supergroup, or channel)
// observed or managed under one Account.
type AccountTarget struct {
	ID              int64      `json:"id"`
	AccountID       int64      `json:"account_id"`
	TelegramChatID  int64      `json:"telegram_chat_id"`
	ChatType        string     `json:"chat_type"`
	Title           string     `json:"title"`
	Username        string     `json:"username"`
	Managed         bool       `json:"managed" db:",default"`
	Role            string     `json:"role" db:",default"`
	PermissionsJSON string     `json:"permissions_json" db:"permissions_json,default"`
	AccessHash      *int64     `json:"-"`
	LastSyncedAt    *time.Time `json:"last_synced_at"`
	CreatedAt       time.Time  `json:"created_at"`
	UpdatedAt       time.Time  `json:"updated_at"`

	Account *Account `json:"account,omitzero" model:"belongs_to"`
}

func (t *AccountTarget) IsGroup() bool {
	return t.ChatType == ChatTypeGroup || t.ChatType == ChatTypeSupergroup
}

func (t *AccountTarget) IsChannel() bool {
	return t.ChatType == ChatTypeChannel
}

func (t *AccountTarget) IsPrivate() bool {
	return t.ChatType == ChatTypePrivate
}

func (t *AccountTarget) IsAdmin() bool {
	return t.Role == RoleAdministrator || t.Role == RoleCreator
}

func (t *AccountTarget) IsActiveMembership() bool {
	return t.Role != RoleLeft && t.Role != RoleKicked
}

func (t *AccountTarget) Label() string {
	if strings.TrimSpace(t.Title) != "" {
		return t.Title
	}
	if strings.TrimSpace(t.Username) != "" {
		return "@" + t.Username
	}

	return t.ChatType
}

func (t *AccountTarget) Permissions() TargetPermissions {
	if strings.TrimSpace(t.PermissionsJSON) == "" {
		return TargetPermissions{}
	}
	var perms TargetPermissions
	if err := json.Unmarshal([]byte(t.PermissionsJSON), &perms); err != nil {
		return TargetPermissions{}
	}

	return perms
}

func (t *AccountTarget) SetPermissions(perms TargetPermissions) {
	raw, err := json.Marshal(perms)
	if err != nil {
		return
	}
	t.PermissionsJSON = string(raw)
}
