package wechatpersonal

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/i18n"
	"github.com/eslizn/society/core/seam/provider"
)

const (
	// ProviderType is the canonical Society v2 provider identifier.
	ProviderType = "wechat.personal"
	// Platform is the canonical platform name shared with wechat.oa.
	Platform = "wechat"
)

var configSchema = json.RawMessage(`{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "type": "object",
  "properties": {
    "daemon_url": {
      "type": "string",
      "title": "agent-wechat Daemon URL",
      "description": "Base HTTP URL of the agent-wechat daemon (required unless use_in_memory_transport is enabled)"
    },
    "api_token": {
      "type": "string",
      "title": "API Token",
      "description": "Bearer token for authenticating against the agent-wechat daemon",
      "secret": true
    },
    "daemon_account_id": {
      "type": "string",
      "title": "Daemon Account ID",
      "description": "Optional account ID inside agent-wechat (defaults to Society account_id)"
    },
    "use_in_memory_transport": {
      "type": "boolean",
      "title": "Use In-Memory Simulator",
      "description": "Explicitly opt into the deterministic pure-Go in-memory WeChat simulator for local development or testing",
      "default": false
    }
  }
}`)

var extraSchemas = []provider.ExtraSchema{
	{
		Key:         "wechat.pat_target",
		Scope:       "message",
		Type:        "string",
		Title:       i18n.Text{Key: "wechat.extra.pat_target", Literal: "Pat Target User ID"},
		Description: i18n.Text{Key: "wechat.extra.pat_target_desc", Literal: "Target user ID for a WeChat pat (tickle) message"},
	},
	{
		Key:         "wechat.group_note",
		Scope:       "message",
		Type:        "boolean",
		Title:       i18n.Text{Key: "wechat.extra.group_note", Literal: "Group Note (Solitaire)"},
		Description: i18n.Text{Key: "wechat.extra.group_note_desc", Literal: "Format outgoing message as a WeChat group note"},
	},
	{
		Key:         "wechat.note_outcome",
		Scope:       "collection",
		Type:        "string",
		Enum:        []any{"applied", "conflict_copy", "refused", "unconfirmed"},
		Title:       i18n.Text{Key: "wechat.extra.note_outcome", Literal: "Favorite Note Edit Outcome"},
		Description: i18n.Text{Key: "wechat.extra.note_outcome_desc", Literal: "Outcome returned by PUT /favorites/{id}/note"},
	},
	{
		Key:         "wechat.conflict_copy_id",
		Scope:       "collection",
		Type:        "integer",
		Title:       i18n.Text{Key: "wechat.extra.conflict_copy_id", Literal: "Favorite Conflict Copy ID"},
		Description: i18n.Text{Key: "wechat.extra.conflict_copy_id_desc", Literal: "Server ID of the conflict copy note when outcome is conflict_copy"},
	},
	{
		Key:         "wechat.red_packet_greeting",
		Scope:       "payment",
		Type:        "string",
		Title:       i18n.Text{Key: "wechat.extra.red_packet_greeting", Literal: "Red Packet Greeting"},
		Description: i18n.Text{Key: "wechat.extra.red_packet_greeting_desc", Literal: "Greeting message attached to a WeChat red packet"},
	},
}

// StaticCaps returns the canonical static capability set for wechat.personal
// covering runtime.native_protocol and all 12 implemented optional ports
// (excluding AnalyticsPort and WebhookInboundPort).
func StaticCaps() capability.Set {
	return capability.NewSet(
		capability.RuntimeNativeProtocol,
		// AuthPort
		capability.AuthQR,
		// MessagingPort
		capability.MessagingSend,
		capability.MessagingReply,
		capability.MessagingRecall,
		capability.MessagingForward,
		capability.MessagingHistory,
		capability.MessagingMarkRead,
		// DirectoryPort
		capability.DirectoryTargets,
		capability.DirectoryContacts,
		capability.DirectoryAlias,
		capability.DirectorySync,
		// RoomModerationPort
		capability.RoomRead,
		capability.RoomMembers,
		capability.RoomTopic,
		capability.RoomAnnounce,
		capability.RoomPin,
		capability.RoomFriendship,
		// PublishingPort (Moments)
		capability.PublishText,
		capability.PublishImage,
		capability.PublishGallery,
		capability.PublishVideo,
		capability.PublishDelete,
		// EngagementPort (Moments)
		capability.EngageCommentsRead,
		capability.EngageCommentsReply,
		capability.EngageCommentsDelete,
		capability.EngageReaction,
		// MediaPort
		capability.MediaUpload,
		capability.MediaDownload,
		// ProfilePort
		capability.ProfileRead,
		capability.ProfileWrite,
		capability.ProfileStatus,
		capability.PresenceTyping,
		// ConversationPort
		capability.MessagingSearch,
		capability.MessagingTranslate,
		capability.MessagingTranscribe,
		capability.DirectoryTargetSettings,
		capability.DirectoryContactManage,
		capability.RoomCreate,
		capability.RoomLeave,
		capability.RoomSettings,
		// FeedPort
		capability.FeedRead,
		capability.FeedPin,
		capability.FeedArticleRead,
		capability.SubscriptionRead,
		capability.SubscriptionWrite,
		// CollectionPort
		capability.CollectionRead,
		capability.CollectionWrite,
		// PaymentPort
		capability.PaymentRead,
		capability.PaymentAct,
	)
}

// FactoryOption customizes a Factory.
type FactoryOption func(*Factory)

// WithTransportFactory injects a custom Transport constructor per driver.
func WithTransportFactory(fn func(cfg provider.AccountConfig) Transport) FactoryOption {
	return func(f *Factory) {
		f.transportFactory = fn
	}
}

// WithHTTPClient sets the HTTP client used for standard REST requests.
func WithHTTPClient(client *http.Client) FactoryOption {
	return func(f *Factory) {
		f.httpClient = client
	}
}

// WithStreamHTTPClient sets the HTTP client used for SSE streams and media downloads.
func WithStreamHTTPClient(client *http.Client) FactoryOption {
	return func(f *Factory) {
		f.streamClient = client
	}
}

// WithAllowInMemoryFallback permits NewDriver to fall back to InMemoryTransport
// when neither a transport factory nor config.daemon_url is supplied.
// Disabled by default to prevent accidental production simulation.
func WithAllowInMemoryFallback(allow bool) FactoryOption {
	return func(f *Factory) {
		f.allowInMemory = allow
	}
}

// WithPollInterval configures async 202 operation polling cadence.
func WithPollInterval(interval time.Duration) FactoryOption {
	return func(f *Factory) {
		f.pollInterval = interval
	}
}

// Factory implements provider.ProviderFactory for wechat.personal.
type Factory struct {
	transportFactory func(cfg provider.AccountConfig) Transport
	httpClient       *http.Client
	streamClient     *http.Client
	allowInMemory    bool
	pollInterval     time.Duration
}

var _ provider.ProviderFactory = (*Factory)(nil)

// NewFactory constructs a ProviderFactory for wechat.personal.
func NewFactory(opts ...FactoryOption) *Factory {
	f := &Factory{}
	for _, opt := range opts {
		if opt != nil {
			opt(f)
		}
	}
	return f
}

// Descriptor publishes static metadata, ConfigSchema, and capabilities for wechat.personal.
func (f *Factory) Descriptor() provider.ProviderDescriptor {
	return provider.ProviderDescriptor{
		Type:          ProviderType,
		Platform:      Platform,
		AccessChannel: provider.AccessChannelPrivate,
		AccountKind:   provider.AccountKindPersonal,
		DisplayName:   "WeChat Personal (agent-wechat)",
		Description:   "Personal WeChat native protocol adapter backed by the agent-wechat HTTP + SSE daemon API",
		Version:       "1.0.0",
		StaticCaps:    StaticCaps(),
		ConfigSchema:  slices.Clone(configSchema),
		ExtraSchemas:  slices.Clone(extraSchemas),
	}
}

func configString(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	if v, ok := m[key].(string); ok {
		return strings.TrimSpace(v)
	}
	return ""
}

func configBool(m map[string]any, key string) bool {
	if m == nil {
		return false
	}
	if v, ok := m[key].(bool); ok {
		return v
	}
	return false
}

// NewDriver constructs an AccountDriver implementing all 12 personal WeChat ports.
func (f *Factory) NewDriver(_ context.Context, cfg provider.AccountConfig, host provider.HostServices) (provider.AccountDriver, error) {
	if cfg.AccountID == "" {
		return nil, domain.WrapError(domain.ErrInvalidArgument, "account_id is required")
	}
	nowFn := host.Now
	if nowFn == nil {
		nowFn = time.Now
	}

	var tr Transport
	switch {
	case f.transportFactory != nil:
		tr = f.transportFactory(cfg)
	case configBool(cfg.Config, "use_in_memory_transport"):
		tr = NewInMemoryTransport(cfg.AccountID, nowFn)
	case configString(cfg.Config, "daemon_url") != "":
		daemonAcct := configString(cfg.Config, "daemon_account_id")
		if daemonAcct == "" {
			daemonAcct = cfg.AccountID
		}
		var err error
		tr, err = NewHTTPTransport(HTTPTransportConfig{
			BaseURL:      configString(cfg.Config, "daemon_url"),
			AccountID:    daemonAcct,
			APIToken:     configString(cfg.Config, "api_token"),
			HTTPClient:   f.httpClient,
			StreamClient: f.streamClient,
			PollInterval: f.pollInterval,
		})
		if err != nil {
			return nil, err
		}
	case f.allowInMemory:
		tr = NewInMemoryTransport(cfg.AccountID, nowFn)
	default:
		return nil, domain.WrapError(
			domain.ErrInvalidArgument,
			"wechat.personal requires config.daemon_url (or explicit use_in_memory_transport=true)",
			domain.WithRemediation("Set daemon_url to the agent-wechat HTTP daemon endpoint, or enable use_in_memory_transport=true for local simulation."),
		)
	}

	return newDriver(cfg, host, tr, f.Descriptor(), nowFn), nil
}
