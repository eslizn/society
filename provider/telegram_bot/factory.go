package telegrambot

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"time"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/providerkit"
	"github.com/eslizn/society/core/seam/provider"
	"github.com/eslizn/society/provider/internal/telegramcommon"
)

const (
	// ProviderType is the canonical provider ID for the Telegram Bot API.
	ProviderType = "telegram.bot"
	// Platform is the canonical platform name.
	Platform = telegramcommon.Platform
	// DefaultBotAPIBaseURL is the default Telegram Bot API server URL.
	DefaultBotAPIBaseURL = "https://api.telegram.org"

	maxBotMediaBytes = 50 << 20
)

var configSchema = json.RawMessage(`{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "type": "object",
  "required": ["bot_token"],
  "properties": {
    "bot_token": {
      "type": "string",
      "title": "Bot Token",
      "description": "Telegram Bot API token obtained from @BotFather",
      "secret": true
    },
    "api_base_url": {
      "type": "string",
      "title": "API Base URL",
      "description": "Optional Telegram Bot API server override (defaults to https://api.telegram.org)",
      "default": "https://api.telegram.org"
    },
    "webhook_secret": {
      "type": "string",
      "title": "Webhook Secret Token",
      "description": "Optional secret verified against X-Telegram-Bot-Api-Secret-Token header on inbound webhooks",
      "secret": true
    },
    "poll_interval_ms": {
      "type": "integer",
      "title": "Long-Poll Interval (ms)",
      "description": "When > 0 and no webhook_secret is configured, polls getUpdates at this interval in milliseconds",
      "default": 0,
      "minimum": 0
    },
    "default_channel_id": {
      "type": "string",
      "title": "Default Channel / Chat ID",
      "description": "Optional default Telegram channel or chat ID used by ContentPort.PublishContent when Destination or telegram.chat_id is omitted"
    }
  }
}`)

// StaticCaps returns the canonical capability set for telegram.bot.
func StaticCaps() capability.Set {
	return capability.NewSet(
		capability.RuntimeBotAPI,
		capability.EntityReadSelf,
		capability.EntityReadUser,
		capability.EntityReadConversation,
		capability.EntityReadRoom,
		capability.EntityWriteRoom,
		capability.RoomMembersRead,
		capability.RoomMembersRemove,
		capability.RoomModerate,
		capability.MessagingSend,
		capability.MessagingEdit,
		capability.MessagingForward,
		capability.PublishText,
		capability.PublishImage,
		capability.PublishVideo,
		capability.ReactMessage,
		capability.PinMessage,
		capability.DeleteMessage,
		capability.DeletePublication,
		capability.MediaUpload,
		capability.MediaDownload,
		capability.WebhookInbound,
	)
}

// FactoryOption customizes a telegram.bot Factory.
type FactoryOption func(*Factory)

// WithHTTPClient injects a custom *http.Client used by constructed drivers.
func WithHTTPClient(client *http.Client) FactoryOption {
	return func(f *Factory) {
		if client != nil {
			f.httpClient = client
			f.customHTTP = true
		}
	}
}

// Factory implements provider.ProviderFactory for telegram.bot.
type Factory struct {
	httpClient *http.Client
	customHTTP bool
}

var _ provider.ProviderFactory = (*Factory)(nil)

// NewFactory creates a ProviderFactory for the official Telegram Bot API.
func NewFactory(opts ...FactoryOption) *Factory {
	f := &Factory{}
	for _, opt := range opts {
		if opt != nil {
			opt(f)
		}
	}
	return f
}

// Descriptor publishes static metadata, ConfigSchema, and capabilities for telegram.bot.
func (f *Factory) Descriptor() provider.ProviderDescriptor {
	return provider.ProviderDescriptor{
		Type:          ProviderType,
		Platform:      Platform,
		AccessChannel: provider.AccessChannelOfficial,
		AccountKind:   provider.AccountKindBot,
		DisplayName:   "Telegram Bot API",
		Description:   "Pure-Go Telegram Bot API adapter supporting messaging, channel publishing, group moderation, media, webhooks, and optional long-polling",
		Version:       "2.0.0",
		StaticCaps:    StaticCaps(),
		MediaPolicy: provider.MediaPolicy{
			AutoPreUpload:  false,
			MaxUploadBytes: maxBotMediaBytes,
		},
		ConfigSchema: slices.Clone(configSchema),
		ExtraSchemas: telegramcommon.ExtraSchemas(),
	}
}

// NewDriver constructs a Driver bound to cfg and host services.
func (f *Factory) NewDriver(ctx context.Context, cfg provider.AccountConfig, host provider.HostServices) (provider.AccountDriver, error) {
	if ctx != nil && ctx.Err() != nil {
		return nil, providerkit.MapTransportError(ctx.Err())
	}
	client := f.httpClient
	if client == nil {
		client = providerkit.NewHTTPClient(30 * time.Second)
	}
	return newDriver(f.Descriptor(), cfg, host, client, f.customHTTP), nil
}
