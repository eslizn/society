package telegram

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/i18n"
	"github.com/eslizn/society/core/seam/provider"
)

var botConfigSchema = json.RawMessage(`{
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
      "description": "Optional default Telegram channel or chat ID used by PublishingPort when telegram.chat_id is omitted"
    }
  }
}`)

var botExtraSchemas = []provider.ExtraSchema{
	{
		Key:   "telegram.parse_mode",
		Scope: "message",
		Type:  "string",
		Enum:  []any{"HTML", "Markdown", "MarkdownV2"},
		Title: i18n.Text{
			Key:     "telegram.extra.parse_mode.title",
			Literal: "Parse Mode",
		},
		Description: i18n.Text{
			Key:     "telegram.extra.parse_mode.desc",
			Literal: "Telegram formatting mode for message text or captions (HTML, Markdown, MarkdownV2)",
		},
	},
	{
		Key:   "telegram.reply_markup",
		Scope: "message",
		Type:  "object",
		Title: i18n.Text{
			Key:     "telegram.extra.reply_markup.title",
			Literal: "Reply Markup",
		},
		Description: i18n.Text{
			Key:     "telegram.extra.reply_markup.desc",
			Literal: "InlineKeyboardMarkup, ReplyKeyboardMarkup, or ReplyKeyboardRemove JSON object",
		},
	},
	{
		Key:     "telegram.disable_notification",
		Scope:   "message",
		Type:    "boolean",
		Default: false,
		Title: i18n.Text{
			Key:     "telegram.extra.disable_notification.title",
			Literal: "Disable Notification",
		},
		Description: i18n.Text{
			Key:     "telegram.extra.disable_notification.desc",
			Literal: "Send the message silently without triggering a user notification",
		},
	},
	{
		Key:   "telegram.chat_id",
		Scope: "publication",
		Type:  "string",
		Title: i18n.Text{
			Key:     "telegram.extra.chat_id.title",
			Literal: "Target Channel / Chat ID",
		},
		Description: i18n.Text{
			Key:     "telegram.extra.chat_id.desc",
			Literal: "Target Telegram channel (@channel or numeric ID) for publishing or media upload",
		},
	},
}

func botStaticCaps() capability.Set {
	return capability.NewSet(
		capability.RuntimeBotAPI,
		capability.MessagingSend,
		capability.MessagingReply,
		capability.MessagingRecall,
		capability.MessagingEdit,
		capability.MessagingForward,
		capability.DirectoryTargets,
		capability.DirectoryContacts,
		capability.RoomRead,
		capability.RoomTopic,
		capability.RoomAnnounce,
		capability.RoomModerate,
		capability.RoomPin,
		capability.PublishText,
		capability.PublishImage,
		capability.PublishVideo,
		capability.PublishDelete,
		capability.EngageReaction,
		capability.MediaUpload,
		capability.MediaDownload,
		capability.WebhookInbound,
	)
}

// BotFactoryOption customizes a telegram.bot BotFactory.
type BotFactoryOption func(*BotFactory)

// WithBotHTTPClient injects a custom *http.Client used by BotDriver instances.
func WithBotHTTPClient(client *http.Client) BotFactoryOption {
	return func(f *BotFactory) {
		if client != nil {
			f.httpClient = client
		}
	}
}

// BotFactory implements provider.ProviderFactory for telegram.bot.
type BotFactory struct {
	httpClient *http.Client
}

var _ provider.ProviderFactory = (*BotFactory)(nil)

// NewBotFactory creates a ProviderFactory for the official Telegram Bot API.
func NewBotFactory(opts ...BotFactoryOption) *BotFactory {
	f := &BotFactory{}
	for _, opt := range opts {
		if opt != nil {
			opt(f)
		}
	}
	return f
}

// Descriptor returns static metadata, capabilities, ConfigSchema, and ExtraSchemas
// for telegram.bot.
func (f *BotFactory) Descriptor() provider.ProviderDescriptor {
	return provider.ProviderDescriptor{
		Type:          BotProviderType,
		Platform:      Platform,
		AccessChannel: provider.AccessChannelOfficial,
		AccountKind:   provider.AccountKindBot,
		DisplayName:   "Telegram Bot API",
		Description:   "Pure-Go Telegram Bot API adapter supporting messaging, channel publishing, group moderation, media, webhooks, and optional long-polling",
		Version:       "1.0.0",
		StaticCaps:    botStaticCaps(),
		ConfigSchema:  slices.Clone(botConfigSchema),
		ExtraSchemas:  slices.Clone(botExtraSchemas),
	}
}

// NewDriver constructs a BotDriver bound to cfg and host services.
func (f *BotFactory) NewDriver(ctx context.Context, cfg provider.AccountConfig, host provider.HostServices) (provider.AccountDriver, error) {
	if ctx != nil && ctx.Err() != nil {
		return nil, domain.WrapError(domain.ErrUpstreamTemporary, ctx.Err().Error(), domain.WithRetryable(true, 0))
	}
	client := f.httpClient
	if client == nil {
		client = newDefaultHTTPClient()
	}
	return newBotDriver(f.Descriptor(), cfg, host, client), nil
}
