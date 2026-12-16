package models

import (
	"encoding/json"
	"strconv"
	"strings"
	"time"
)

const (
	ChatTypePrivate    = "private"
	ChatTypeGroup      = "group"
	ChatTypeSupergroup = "supergroup"
	ChatTypeChannel    = "channel"

	TargetKindChatPrivate      = "chat_private"
	TargetKindChatGroup        = "chat_group"
	TargetKindChatSupergroup   = "chat_supergroup"
	TargetKindChatChannel      = "chat_channel"
	TargetKindSocialFeed       = "social_feed"
	TargetKindSocialDraftBox   = "social_draft_box"
	TargetKindSocialCollection = "social_collection"
	TargetKindPostComments     = "post_comments"

	RoleMember        = "member"
	RoleAdministrator = "administrator"
	RoleCreator       = "creator"
	RoleRestricted    = "restricted"
	RoleLeft          = "left"
	RoleKicked        = "kicked"
	RoleOwner         = "owner"
)

// TargetPermissions caches the owning account's effective permissions in a target.
type TargetPermissions struct {
	CanPostMessages     bool `json:"can_post_messages"`
	CanSendMessages     bool `json:"can_send_messages"`
	CanSendMedia        bool `json:"can_send_media"`
	CanDeleteMessages   bool `json:"can_delete_messages"`
	CanRestrictMembers  bool `json:"can_restrict_members"`
	CanPinMessages      bool `json:"can_pin_messages"`
	HasProtectedContent bool `json:"has_protected_content"`
}

// AccountTarget is an IM chat/group/channel or social publishing container
// (feed, draft box, collection) observed or managed under one Account.
type AccountTarget struct {
	ID              int64      `json:"id"`
	AccountID       int64      `json:"account_id"`
	Platform        string     `json:"platform" db:",default"`
	ExternalID      string     `json:"external_id" db:",default"`
	TargetKind      string     `json:"target_kind" db:",default"`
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

func TargetKindForChatType(chatType string) string {
	switch chatType {
	case ChatTypePrivate:
		return TargetKindChatPrivate
	case ChatTypeGroup:
		return TargetKindChatGroup
	case ChatTypeSupergroup:
		return TargetKindChatSupergroup
	case ChatTypeChannel:
		return TargetKindChatChannel
	default:
		return chatType
	}
}

func (t *AccountTarget) EffectivePlatform() string {
	if p := strings.TrimSpace(t.Platform); p != "" {
		return p
	}

	return PlatformTelegram
}

func (t *AccountTarget) EffectiveExternalID() string {
	if id := strings.TrimSpace(t.ExternalID); id != "" {
		return id
	}
	if t.TelegramChatID != 0 {
		return strconv.FormatInt(t.TelegramChatID, 10)
	}

	return ""
}

func (t *AccountTarget) EffectiveTargetKind() string {
	if k := strings.TrimSpace(t.TargetKind); k != "" {
		return k
	}

	return TargetKindForChatType(t.ChatType)
}

func (t *AccountTarget) IsGroup() bool {
	kind := t.EffectiveTargetKind()
	return kind == TargetKindChatGroup || kind == TargetKindChatSupergroup
}

func (t *AccountTarget) IsChannel() bool {
	return t.EffectiveTargetKind() == TargetKindChatChannel
}

func (t *AccountTarget) IsPrivate() bool {
	return t.EffectiveTargetKind() == TargetKindChatPrivate
}

func (t *AccountTarget) IsSocialContainer() bool {
	switch t.EffectiveTargetKind() {
	case TargetKindSocialFeed, TargetKindSocialDraftBox, TargetKindSocialCollection, TargetKindPostComments:
		return true
	default:
		return false
	}
}

func (t *AccountTarget) IsSocialDraftBox() bool {
	return t.EffectiveTargetKind() == TargetKindSocialDraftBox
}

func (t *AccountTarget) IsSocialFeed() bool {
	return t.EffectiveTargetKind() == TargetKindSocialFeed
}

func (t *AccountTarget) IsAdmin() bool {
	return t.Role == RoleAdministrator || t.Role == RoleCreator || t.Role == RoleOwner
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

	return t.EffectiveTargetKind()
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
