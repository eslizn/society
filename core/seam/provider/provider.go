// Package provider defines the minimal hexagonal contracts for pluggable
// platform providers across official APIs and private protocols
// (ProviderFactory and AccountDriver), plus 13 real-protocol-backed domain ports.
package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"time"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/i18n"
	"github.com/eslizn/society/core/scope"
)

// ValidateProviderType verifies that providerType follows the canonical
// "<platform>.<runtime>" naming convention (for example "mock.memory",
// "telegram.bot", "x.web", "douyin.open_api", "xiaohongshu.personal_web").
func ValidateProviderType(providerType string) error {
	platform, runtime, ok := strings.Cut(providerType, ".")
	if !ok || platform == "" || runtime == "" {
		return domain.WrapError(
			domain.ErrInvalidArgument,
			fmt.Sprintf("provider type %q must follow <platform>.<runtime> format", providerType),
		)
	}
	if !isValidIdent(platform) || !isValidIdent(runtime) {
		return domain.WrapError(
			domain.ErrInvalidArgument,
			fmt.Sprintf("provider type %q contains invalid characters; use lowercase [a-z0-9_-]", providerType),
		)
	}
	return nil
}

func isValidIdent(s string) bool {
	if len(s) == 0 || s[0] < 'a' || s[0] > 'z' {
		return false
	}
	for i := 1; i < len(s); i++ {
		c := s[i]
		if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

// AccessChannel classifies whether a provider integrates via an official platform
// pathway, an unofficial/private protocol pathway, or an in-memory mock.
type AccessChannel string

const (
	AccessChannelOfficial AccessChannel = "official"
	AccessChannelPrivate  AccessChannel = "private"
	AccessChannelMock     AccessChannel = "mock"
)

// Valid reports whether c is a canonical AccessChannel value.
func (c AccessChannel) Valid() bool {
	switch c {
	case AccessChannelOfficial, AccessChannelPrivate, AccessChannelMock:
		return true
	default:
		return false
	}
}

// AccountKind classifies the platform account type targeted by a provider.
type AccountKind string

const (
	AccountKindPersonal        AccountKind = "personal"
	AccountKindCreator         AccountKind = "creator"
	AccountKindOfficialAccount AccountKind = "official_account"
	AccountKindBot             AccountKind = "bot"
	AccountKindEnterprise      AccountKind = "enterprise"
	AccountKindMerchant        AccountKind = "merchant"
	AccountKindOpenAuthorized  AccountKind = "open_authorized"
	AccountKindGuest           AccountKind = "guest"
	AccountKindMock            AccountKind = "mock"
)

// Valid reports whether k is a canonical AccountKind value.
func (k AccountKind) Valid() bool {
	switch k {
	case AccountKindPersonal,
		AccountKindCreator,
		AccountKindOfficialAccount,
		AccountKindBot,
		AccountKindEnterprise,
		AccountKindMerchant,
		AccountKindOpenAuthorized,
		AccountKindGuest,
		AccountKindMock:
		return true
	default:
		return false
	}
}

// MediaPolicy declaratively specifies how core/engine handles media attachments
// before invoking a driver port.
type MediaPolicy struct {
	// AutoPreUpload instructs core/engine to pre-upload local Blob/Inline MediaRefs
	// via MediaPort.UploadMedia prior to dispatching outbound commands. Set false for
	// coupled init+upload APIs such as tiktok.api and telegram.bot.
	AutoPreUpload bool `json:"auto_pre_upload,omitempty"`
	// FetchRemoteURL instructs core/engine to fetch external RemoteURLs safely when
	// the upstream API cannot ingest remote URLs directly.
	FetchRemoteURL bool `json:"fetch_remote_url,omitempty"`
	// ReusableMediaTTL controls MediaCacheStore reuse for uploaded ProviderMediaIDs.
	// Zero disables cross-command reuse (required for single-use upload tickets).
	ReusableMediaTTL time.Duration `json:"reusable_media_ttl,omitempty"`
	// MaxUploadBytes bounds stream size enforced during pre-upload / OpenMedia.
	MaxUploadBytes int64 `json:"max_upload_bytes,omitempty"`
}

// Canonical ExtraSchema.Scope values across all 13 domain ports.
var CanonicalExtraScopes = []string{
	"account", "entity", "relation", "room", "message", "publication",
	"draft", "comment", "interaction", "collection", "tag", "media", "event",
}

// ExtraSchema describes one platform-specific Extras field accepted or emitted
// by a Provider for schema-driven validation and default injection.
type ExtraSchema struct {
	Key         string    `json:"key"`
	Scope       string    `json:"scope"` // One of CanonicalExtraScopes
	Type        string    `json:"type"`  // "string"|"boolean"|"integer"|"number"|"array"|"object"
	Required    bool      `json:"required,omitempty"`
	Default     any       `json:"default,omitempty"`
	Enum        []any     `json:"enum,omitempty"`
	Title       i18n.Text `json:"title,omitempty"`
	Description i18n.Text `json:"description,omitempty"`
}

// AuthFieldStageStart and AuthFieldStageSubmit classify when an AuthFieldSpec is consumed.
const (
	AuthFieldStageStart  = "start"
	AuthFieldStageSubmit = "submit"
)

// AuthFieldSpec describes one input parameter accepted during StartAuth or SubmitAuth.
type AuthFieldSpec struct {
	Key         string    `json:"key"`
	Stage       string    `json:"stage,omitempty"` // "start" | "submit"
	Required    bool      `json:"required,omitempty"`
	Secret      bool      `json:"secret,omitempty"`
	Title       i18n.Text `json:"title,omitempty"`
	Description i18n.Text `json:"description,omitempty"`
}

// AuthMethodSpec describes one authentication method declared by a provider.
type AuthMethodSpec struct {
	Method      domain.AuthMethod `json:"method"`
	Default     bool              `json:"default,omitempty"`
	Title       i18n.Text         `json:"title,omitempty"`
	Description i18n.Text         `json:"description,omitempty"`
	Fields      []AuthFieldSpec   `json:"fields,omitempty"`
}

// CapForAuthMethod maps a domain.AuthMethod to its canonical capability.Cap.
func CapForAuthMethod(m domain.AuthMethod) (capability.Cap, bool) {
	c := m.Capability()
	return c, c != ""
}

// ResolveAuthMethod resolves requested (where AuthMethodAuto selects the default
// or first spec) and returns ErrUnsupportedCapability when not declared in specs.
func ResolveAuthMethod(specs []AuthMethodSpec, requested domain.AuthMethod) (domain.AuthMethod, error) {
	if len(specs) == 0 {
		return "", domain.WrapError(domain.ErrUnsupportedCapability, "provider declares no interactive authentication methods")
	}
	if requested == domain.AuthMethodAuto {
		for _, s := range specs {
			if s.Default {
				return s.Method, nil
			}
		}
		return specs[0].Method, nil
	}
	for _, s := range specs {
		if s.Method == requested {
			return s.Method, nil
		}
	}
	return "", domain.WrapError(
		domain.ErrUnsupportedCapability,
		fmt.Sprintf("authentication method %q is not supported by this provider", requested),
	)
}

// ProviderDescriptor publishes static metadata, capabilities, media policy, and
// JSON Schemas for a registered provider implementation.
type ProviderDescriptor struct {
	Type          string           `json:"type"`
	Platform      string           `json:"platform"`
	AccessChannel AccessChannel    `json:"access_channel,omitempty"`
	AccountKind   AccountKind      `json:"account_kind,omitempty"`
	DisplayName   string           `json:"display_name"`
	Description   string           `json:"description,omitempty"`
	Version       string           `json:"version,omitempty"`
	StaticCaps    capability.Set   `json:"static_caps"`
	AuthMethods   []AuthMethodSpec `json:"auth_methods,omitempty"`
	MediaPolicy   MediaPolicy      `json:"media_policy,omitempty"`
	ConfigSchema  json.RawMessage  `json:"config_schema,omitempty"`
	ExtraSchemas  []ExtraSchema    `json:"extra_schemas,omitempty"`
	Extras        domain.Extras    `json:"extras,omitempty"`
}

// HealthReport summarizes the live runtime health and SessionTier of an AccountDriver.
type HealthReport struct {
	Status      domain.AccountStatus `json:"status"`
	SessionTier domain.SessionTier   `json:"session_tier,omitempty"`
	Message     string               `json:"message,omitempty"`
	CheckedAt   time.Time            `json:"checked_at,omitempty"`
	Latency     time.Duration        `json:"latency,omitempty"`
	Details     map[string]any       `json:"details,omitempty"`
}

// AccountConfig carries decrypted account settings passed to ProviderFactory.NewDriver.
type AccountConfig struct {
	AccountID       string                                      `json:"account_id"`
	ProviderType    string                                      `json:"provider_type"`
	Platform        string                                      `json:"platform"`
	DisplayName     string                                      `json:"display_name,omitempty"`
	Handle          string                                      `json:"handle,omitempty"`
	WriteEnabled    bool                                        `json:"write_enabled"`
	Cooldown        time.Duration                               `json:"cooldown,omitempty"`
	BucketCooldowns map[capability.CooldownBucket]time.Duration `json:"bucket_cooldowns,omitempty"`
	Labels          map[string]string                           `json:"labels,omitempty"`
	Config          map[string]any                              `json:"config,omitempty"`
	Extras          domain.Extras                               `json:"extras,omitempty"`
}

// HostServices provides runtime callbacks and scoped resources injected by
// core/engine into each constructed AccountDriver.
type HostServices struct {
	Scope                     *scope.Scope
	Logger                    *slog.Logger
	Now                       func() time.Time
	WebhookBase               string
	EmitEvent                 func(ctx context.Context, ev domain.EventEnvelope) error
	OpenMedia                 func(ctx context.Context, ref domain.MediaRef) (domain.ReadSeekCloser, domain.BlobMeta, error)
	StoreBlobStream           func(ctx context.Context, meta domain.BlobMeta, r io.Reader) (domain.BlobMeta, error)
	CreateSignURL             func(ctx context.Context, sha256 string, ttl time.Duration) (string, time.Time, error)
	PersistSessionConfig      func(ctx context.Context, patch map[string]any, clearKeys []string) error
	NotifyCapabilitiesChanged func()
	NotifyStateChanged        func()
}

// ProviderFactory describes a platform provider and constructs AccountDriver instances.
type ProviderFactory interface {
	Descriptor() ProviderDescriptor
	NewDriver(ctx context.Context, cfg AccountConfig, host HostServices) (AccountDriver, error)
}

// AccountDriver is the minimal lifecycle contract implemented by every platform
// driver. Feature-specific operations live in the 13 domain ports.
type AccountDriver interface {
	Descriptor() ProviderDescriptor
	Start(ctx context.Context) error
	Stop(ctx context.Context) error
	Health(ctx context.Context) HealthReport
	ResolveCapabilities(ctx context.Context) capability.Report
	Events() <-chan domain.EventEnvelope
}

// Unwrapper may be implemented by decorator/proxy drivers so provider.As[Port]
// can inspect wrapped inner drivers.
type Unwrapper interface {
	UnwrapDriver() AccountDriver
}

// As performs a type assertion for an optional domain port T on driver,
// walking any Unwrapper chain safely.
func As[T any](driver AccountDriver) (T, bool) {
	var zero T
	for cur := driver; cur != nil; {
		if port, ok := any(cur).(T); ok {
			return port, true
		}
		u, ok := cur.(Unwrapper)
		if !ok {
			break
		}
		next := u.UnwrapDriver()
		if next == nil || next == cur {
			break
		}
		cur = next
	}
	return zero, false
}

type configSchemaObj struct {
	Properties map[string]configSchemaProp `json:"properties"`
}

type configSchemaProp struct {
	Secret    bool `json:"secret"`
	XSecret   bool `json:"x-secret"`
	WriteOnly bool `json:"writeOnly"`
	Sensitive bool `json:"x-sensitive"`
}

var sensitiveNameTokens = []string{
	"secret",
	"token",
	"password",
	"passwd",
	"credential",
	"cookie",
	"private_key",
	"privatekey",
	"api_key",
	"apikey",
	"access_key",
	"accesskey",
	"signing_key",
	"signingkey",
	"encryption_key",
	"encryptionkey",
	"auth_key",
	"authkey",
	"bearer",
	"aes_key",
	"aeskey",
}

func isSensitiveName(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	if lower == "" {
		return false
	}
	for _, tok := range sensitiveNameTokens {
		if strings.Contains(lower, tok) {
			return true
		}
	}
	return false
}

// SecretFieldNames extracts all field names explicitly marked secret/sensitive
// in a Draft 2020-12 ConfigSchema JSON document.
func SecretFieldNames(rawSchema json.RawMessage) map[string]bool {
	if len(rawSchema) == 0 {
		return nil
	}
	var obj configSchemaObj
	if err := json.Unmarshal(rawSchema, &obj); err != nil {
		return nil
	}
	out := make(map[string]bool)
	for name, prop := range obj.Properties {
		if prop.Secret || prop.XSecret || prop.WriteOnly || prop.Sensitive || isSensitiveName(name) {
			out[name] = true
		}
	}
	return out
}

// IsSecretField reports whether fieldName should be encrypted by SecretBox and
// masked as "***" when returned externally, checking both ConfigSchema and
// heuristic sensitivity naming rules.
func IsSecretField(schemaSecrets map[string]bool, fieldName string) bool {
	if schemaSecrets != nil && schemaSecrets[fieldName] {
		return true
	}
	return isSensitiveName(fieldName)
}
