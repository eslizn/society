package models

import (
	"encoding/base64"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"go.laravel.com/crypt"
)

const (
	// Supported and planned platform keys.
	PlatformTelegram       = "telegram"
	PlatformWeChatOA       = "wechat_oa"
	PlatformWeChatChannels = "wechat_channels"
	PlatformInstagram      = "instagram"
	PlatformX              = "x"
	PlatformDouyin         = "douyin"
	PlatformXiaohongshu    = "xiaohongshu"

	// Account types (Kind aliases retained for Telegram backwards compatibility).
	AccountKindBot          = "bot"
	AccountKindPersonal     = "personal"
	AccountTypeService      = "service_account"
	AccountTypeSubscription = "subscription"
	AccountTypeBusiness     = "business"
	AccountTypeCreator      = "creator"
	AccountTypeStandard     = "standard"

	// Authentication / transport modes.
	AuthTypeToken     = "token"
	AuthTypeOAuth2    = "oauth2"
	AuthTypeQRSession = "qr_session"
	AuthTypeCookieRPA = "cookie_rpa"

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
	AccountStatusCooldown     = "cooldown"
)

// AccountMeta holds non-sensitive runtime metadata serialized in Account.MetaJSON.
type AccountMeta struct {
	WebhookUpdatesVersion   int      `json:"webhook_updates_version,omitempty"`
	CanJoinGroups           bool     `json:"can_join_groups,omitempty"`
	CanReadAllGroupMessages bool     `json:"can_read_all_group_messages,omitempty"`
	PhoneHint               string   `json:"phone_hint,omitempty"`
	LastDialogsSyncAt       string   `json:"last_dialogs_sync_at,omitempty"`
	SyncRequestedAt         string   `json:"sync_requested_at,omitempty"`
	APITier                 string   `json:"api_tier,omitempty"`
	Verified                bool     `json:"verified,omitempty"`
	OAuthScopes             []string `json:"oauth_scopes,omitempty"`
	InstagramPageID         string   `json:"instagram_page_id,omitempty"`
	InstagramPageName       string   `json:"instagram_page_name,omitempty"`
	PollCursor              string   `json:"poll_cursor,omitempty"`
	LastPolledAt            string   `json:"last_polled_at,omitempty"`
	MetricsSyncedAt         string   `json:"metrics_synced_at,omitempty"`
}

// Account is an IM or social account identity hosted under a web operator.
type Account struct {
	ID                int64                    `json:"id"`
	OwnerUserID       int64                    `json:"owner_user_id"`
	Platform          string                   `json:"platform" db:",default"`
	Kind              string                   `json:"kind"`
	AccountType       string                   `json:"account_type" db:",default"`
	AuthType          string                   `json:"auth_type" db:",default"`
	ExternalID        string                   `json:"external_id" db:",default"`
	TelegramID        int64                    `json:"telegram_id"`
	Username          string                   `json:"username"`
	DisplayName       string                   `json:"display_name"`
	PublicID          *string                  `json:"public_id"`
	Token             *crypt.Encrypted[string] `json:"-" db:"token_encrypted"`
	WebhookSecret     *crypt.Encrypted[string] `json:"-" db:"webhook_secret_encrypted"`
	Session           *crypt.Encrypted[string] `json:"-" db:"session_encrypted"`
	Credentials       *crypt.Encrypted[string] `json:"-" db:"credentials_encrypted"`
	TokenExpiresAt    *time.Time               `json:"token_expires_at"`
	ExecutorNodeID    *int64                   `json:"executor_node_id"`
	RiskCooldownUntil *time.Time               `json:"risk_cooldown_until"`
	Enabled           bool                     `json:"enabled" db:",default"`
	WriteEnabled      bool                     `json:"write_enabled" db:",default"`
	Status            string                   `json:"status" db:",default"`
	StatusError       *string                  `json:"status_error"`
	MetaJSON          string                   `json:"meta_json" db:"meta_json,default"`
	CreatedAt         time.Time                `json:"created_at"`
	UpdatedAt         time.Time                `json:"updated_at"`
}

// EffectivePlatform returns the canonical platform key, defaulting legacy rows to Telegram.
func (a *Account) EffectivePlatform() string {
	if p := strings.TrimSpace(a.Platform); p != "" {
		return p
	}

	return PlatformTelegram
}

// EffectiveAccountType returns the canonical account subtype, falling back to legacy Kind.
func (a *Account) EffectiveAccountType() string {
	if t := strings.TrimSpace(a.AccountType); t != "" {
		return t
	}

	return a.Kind
}

// EffectiveAuthType returns the canonical authentication mode for this account.
func (a *Account) EffectiveAuthType() string {
	if t := strings.TrimSpace(a.AuthType); t != "" {
		return t
	}
	if a.EffectivePlatform() == PlatformTelegram && a.EffectiveAccountType() == AccountKindPersonal {
		return AuthTypeQRSession
	}

	return AuthTypeToken
}

// EffectiveExternalID returns the platform-native string identifier for this account.
func (a *Account) EffectiveExternalID() string {
	if id := strings.TrimSpace(a.ExternalID); id != "" {
		return id
	}
	if a.TelegramID != 0 {
		return strconv.FormatInt(a.TelegramID, 10)
	}

	return ""
}

func (a *Account) IsTelegram() bool {
	return a.EffectivePlatform() == PlatformTelegram
}

func (a *Account) IsBot() bool {
	return a.IsTelegram() && a.EffectiveAccountType() == AccountKindBot
}

func (a *Account) IsPersonal() bool {
	return a.IsTelegram() && a.EffectiveAccountType() == AccountKindPersonal
}

func (a *Account) IsWeChatOA() bool {
	return a.EffectivePlatform() == PlatformWeChatOA
}

func (a *Account) IsX() bool {
	return a.EffectivePlatform() == PlatformX
}

func (a *Account) IsInstagram() bool {
	return a.EffectivePlatform() == PlatformInstagram
}

func (a *Account) IsXiaohongshu() bool {
	return a.EffectivePlatform() == PlatformXiaohongshu
}

func (a *Account) IsDouyin() bool {
	return a.EffectivePlatform() == PlatformDouyin
}

func (a *Account) IsWeChatChannels() bool {
	return a.EffectivePlatform() == PlatformWeChatChannels
}

// IsRemotePlatform reports whether platform executes via an external RPA node.
func IsRemotePlatform(platform string) bool {
	switch strings.TrimSpace(strings.ToLower(platform)) {
	case PlatformXiaohongshu, PlatformDouyin, PlatformWeChatChannels:
		return true
	default:
		return false
	}
}

func (a *Account) IsRemoteRPA() bool {
	return IsRemotePlatform(a.EffectivePlatform()) ||
		a.EffectiveAuthType() == AuthTypeCookieRPA ||
		a.ExecutorNodeID != nil
}

func (a *Account) EffectiveAPITier() string {
	tier := strings.ToLower(strings.TrimSpace(a.Meta().APITier))
	switch tier {
	case "basic", "pro":
		return tier
	default:
		return "free"
	}
}

func (a *Account) TokenExpiringSoon(now time.Time, within time.Duration) bool {
	return a.TokenExpiresAt != nil && !a.TokenExpiresAt.After(now.Add(within))
}

func (a *Account) IsCoolingDown(now time.Time) bool {
	return a.RiskCooldownUntil != nil && a.RiskCooldownUntil.After(now)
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

// CredentialsMap decodes the unified encrypted credential JSON payload, returning
// an empty map when unset or malformed.
func (a *Account) CredentialsMap() map[string]any {
	if a.Credentials == nil || strings.TrimSpace(a.Credentials.Value) == "" {
		return map[string]any{}
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(a.Credentials.Value), &out); err != nil || out == nil {
		return map[string]any{}
	}

	return out
}

// SetCredentialsMap encrypts and stores a structured credential payload.
func (a *Account) SetCredentialsMap(creds map[string]any) {
	if len(creds) == 0 {
		a.Credentials = nil
		return
	}
	raw, err := json.Marshal(creds)
	if err != nil {
		return
	}
	enc := crypt.NewEncrypted(string(raw))
	a.Credentials = &enc
}

func (a *Account) Label() string {
	if strings.TrimSpace(a.Username) != "" {
		return "@" + a.Username
	}
	if strings.TrimSpace(a.DisplayName) != "" {
		return a.DisplayName
	}

	return a.EffectiveAccountType()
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
