package mock

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/i18n"
	"github.com/eslizn/society/core/seam/provider"
)

const (
	// ProviderType is the canonical <platform>.<runtime> identifier for mock.memory.
	ProviderType = "mock.memory"
	// Platform is the canonical platform name for mock.memory.
	Platform = "mock"
)

// Port identifies one of the 14 optional segregated provider ports.
type Port string

const (
	PortAuth           Port = "auth"
	PortMessaging      Port = "messaging"
	PortDirectory      Port = "directory"
	PortRoomModeration Port = "room_moderation"
	PortPublishing     Port = "publishing"
	PortEngagement     Port = "engagement"
	PortMedia          Port = "media"
	PortAnalytics      Port = "analytics"
	PortWebhookInbound Port = "webhook_inbound"
	PortProfile        Port = "profile"
	PortConversation   Port = "conversation"
	PortFeed           Port = "feed"
	PortCollection     Port = "collection"
	PortPayment        Port = "payment"
)

var allPorts = []Port{
	PortAuth,
	PortMessaging,
	PortDirectory,
	PortRoomModeration,
	PortPublishing,
	PortEngagement,
	PortMedia,
	PortAnalytics,
	PortWebhookInbound,
	PortProfile,
	PortConversation,
	PortFeed,
	PortCollection,
	PortPayment,
}

// AllPorts returns a copy of all 14 optional port identifiers.
func AllPorts() []Port {
	return slices.Clone(allPorts)
}

var defaultConfigSchema = json.RawMessage(`{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "type": "object",
  "properties": {
    "api_token": {
      "type": "string",
      "title": "API Token",
      "description": "Sample secret credential encrypted at rest via SecretBox and masked as ***",
      "secret": true
    },
    "webhook_secret": {
      "type": "string",
      "title": "Webhook Secret",
      "description": "Optional secret verified against X-Mock-Signature on inbound webhooks",
      "secret": true
    },
    "require_auth": {
      "type": "boolean",
      "title": "Require Interactive Auth",
      "description": "When true, Start() enters auth_required until SubmitAuth completes",
      "default": false
    },
    "default_handle": {
      "type": "string",
      "title": "Default Handle",
      "description": "Display handle used when account handle is omitted",
      "default": "@mock_bot"
    }
  }
}`)

var defaultExtraSchemas = []provider.ExtraSchema{
	{
		Key:     "mock.priority",
		Scope:   "message",
		Type:    "string",
		Default: "normal",
		Enum:    []any{"low", "normal", "high"},
		Title: i18n.Text{
			Key:     "mock.extra.priority.title",
			Literal: "Message Priority",
		},
		Description: i18n.Text{
			Key:     "mock.extra.priority.desc",
			Literal: "Simulated delivery priority attached to mock messages",
		},
	},
	{
		Key:     "mock.channel_tag",
		Scope:   "publication",
		Type:    "string",
		Default: "general",
		Title: i18n.Text{
			Key:     "mock.extra.channel_tag.title",
			Literal: "Channel Tag",
		},
		Description: i18n.Text{
			Key:     "mock.extra.channel_tag.desc",
			Literal: "Target mock feed channel for published content",
		},
	},
	{
		Key:   "mock.trace_id",
		Scope: "event",
		Type:  "string",
		Title: i18n.Text{
			Key:     "mock.extra.trace_id.title",
			Literal: "Trace ID",
		},
		Description: i18n.Text{
			Key:     "mock.extra.trace_id.desc",
			Literal: "Optional correlation identifier propagated on mock events",
		},
	},
	{
		Key:     "mock.auto_approve",
		Scope:   "comment",
		Type:    "boolean",
		Default: true,
		Title: i18n.Text{
			Key:     "mock.extra.auto_approve.title",
			Literal: "Auto Approve Comment",
		},
		Description: i18n.Text{
			Key:     "mock.extra.auto_approve.desc",
			Literal: "Marks simulated comments as immediately visible",
		},
	},
}

// FactoryOption customizes a mock.memory ProviderFactory.
type FactoryOption func(*Factory)

// WithProviderType overrides the provider type (must follow <platform>.<runtime>).
func WithProviderType(providerType string) FactoryOption {
	return func(f *Factory) {
		if providerType != "" {
			f.providerType = providerType
			if plat, _, ok := strings.Cut(providerType, "."); ok && plat != "" {
				f.platform = plat
			}
		}
	}
}

// WithDisplayName overrides the provider display name in ProviderDescriptor.
func WithDisplayName(name string) FactoryOption {
	return func(f *Factory) {
		if name != "" {
			f.displayName = name
		}
	}
}

// WithPorts restricts the factory to expose ONLY the specified optional ports.
// Passing zero arguments creates a minimal core-only driver with no optional ports.
func WithPorts(ports ...Port) FactoryOption {
	return func(f *Factory) {
		f.ports = make(map[Port]bool, len(ports))
		for _, p := range ports {
			f.ports[p] = true
		}
	}
}

// WithRequireAuth makes newly constructed drivers enter AccountStatusAuthRequired
// on Start() until interactive SubmitAuth completes.
func WithRequireAuth(req bool) FactoryOption {
	return func(f *Factory) {
		f.requireAuth = req
	}
}

// WithSeedData controls whether drivers seed default contacts, targets, and a room
// on construction (default true).
func WithSeedData(seed bool) FactoryOption {
	return func(f *Factory) {
		f.seedData = seed
	}
}

// Factory implements provider.ProviderFactory for mock.memory.
type Factory struct {
	providerType string
	platform     string
	displayName  string
	ports        map[Port]bool
	requireAuth  bool
	seedData     bool
}

var _ provider.ProviderFactory = (*Factory)(nil)

// NewFactory creates a mock.memory ProviderFactory. By default all 14 optional
// ports are enabled and realistic demo fixtures are seeded.
func NewFactory(opts ...FactoryOption) *Factory {
	ports := make(map[Port]bool, len(allPorts))
	for _, p := range allPorts {
		ports[p] = true
	}
	f := &Factory{
		providerType: ProviderType,
		platform:     Platform,
		displayName:  "Mock Memory Provider",
		ports:        ports,
		seedData:     true,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(f)
		}
	}
	return f
}

// Descriptor publishes static metadata, capabilities, ConfigSchema, and ExtraSchemas.
func (f *Factory) Descriptor() provider.ProviderDescriptor {
	return provider.ProviderDescriptor{
		Type:          f.providerType,
		Platform:      f.platform,
		AccessChannel: provider.AccessChannelMock,
		AccountKind:   provider.AccountKindMock,
		DisplayName:   f.displayName,
		Description:   "Zero-dependency in-memory reference provider for local development and TCK validation",
		Version:       "1.0.0",
		StaticCaps:    staticCapsForPorts(f.ports),
		ConfigSchema:  slices.Clone(defaultConfigSchema),
		ExtraSchemas:  slices.Clone(defaultExtraSchemas),
	}
}

// NewDriver instantiates a stateful in-memory AccountDriver exposing strictly
// the configured optional port subset.
func (f *Factory) NewDriver(ctx context.Context, cfg provider.AccountConfig, host provider.HostServices) (provider.AccountDriver, error) {
	if ctx != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err := provider.ValidateProviderType(f.providerType); err != nil {
		return nil, err
	}

	drv := newDriver(f.Descriptor(), f.ports, f.requireAuth, f.seedData, cfg, host)
	if hasAllPorts(f.ports) {
		return drv, nil
	}
	return wrapSubsetDriver(drv, f.ports), nil
}

func hasAllPorts(ports map[Port]bool) bool {
	for _, p := range allPorts {
		if !ports[p] {
			return false
		}
	}
	return true
}

func staticCapsForPorts(ports map[Port]bool) capability.Set {
	caps := capability.NewSet(capability.RuntimeOfficialAPI)
	if ports[PortAuth] {
		caps.Add(capability.AuthQR, capability.AuthCode, capability.AuthOAuth)
	}
	if ports[PortMessaging] {
		caps.Add(
			capability.MessagingSend,
			capability.MessagingReply,
			capability.MessagingRecall,
			capability.MessagingEdit,
			capability.MessagingForward,
			capability.MessagingHistory,
			capability.MessagingMarkRead,
		)
	}
	if ports[PortDirectory] {
		caps.Add(
			capability.DirectoryTargets,
			capability.DirectoryContacts,
			capability.DirectoryAlias,
			capability.DirectorySync,
			capability.RoomFriendship,
		)
	}
	if ports[PortRoomModeration] {
		caps.Add(
			capability.RoomRead,
			capability.RoomMembers,
			capability.RoomTopic,
			capability.RoomAnnounce,
			capability.RoomModerate,
			capability.RoomPin,
		)
	}
	if ports[PortPublishing] {
		caps.Add(
			capability.PublishText,
			capability.PublishImage,
			capability.PublishGallery,
			capability.PublishVideo,
			capability.PublishArticleHTML,
			capability.PublishDraft,
			capability.PublishSchedule,
			capability.PublishDelete,
		)
	}
	if ports[PortEngagement] {
		caps.Add(
			capability.EngageCommentsRead,
			capability.EngageCommentsReply,
			capability.EngageCommentsDelete,
			capability.EngageCommentsPin,
			capability.EngageReaction,
		)
	}
	if ports[PortMedia] {
		caps.Add(capability.MediaUpload, capability.MediaDownload)
	}
	if ports[PortAnalytics] {
		caps.Add(capability.AnalyticsAccount, capability.AnalyticsContent)
	}
	if ports[PortWebhookInbound] {
		caps.Add(capability.WebhookInbound)
	}
	if ports[PortProfile] {
		caps.Add(
			capability.ProfileRead,
			capability.ProfileWrite,
			capability.ProfileStatus,
			capability.PresenceTyping,
		)
	}
	if ports[PortConversation] {
		caps.Add(
			capability.MessagingSearch,
			capability.MessagingTranslate,
			capability.MessagingTranscribe,
			capability.DirectoryTargetSettings,
			capability.DirectoryContactManage,
			capability.DirectoryLabelsRead,
			capability.RoomCreate,
			capability.RoomLeave,
			capability.RoomSettings,
			capability.RoomQRCode,
			capability.RoomFriendshipRead,
		)
	}
	if ports[PortFeed] {
		caps.Add(
			capability.FeedRead,
			capability.FeedPin,
			capability.FeedArticleRead,
			capability.SubscriptionRead,
			capability.SubscriptionWrite,
		)
	}
	if ports[PortCollection] {
		caps.Add(
			capability.CollectionRead,
			capability.CollectionWrite,
		)
	}
	if ports[PortPayment] {
		caps.Add(
			capability.PaymentRead,
			capability.PaymentAct,
		)
	}
	return caps
}
