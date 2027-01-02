package telegrammtproto

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"time"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/providerkit"
	"github.com/eslizn/society/core/seam/provider"
	"github.com/eslizn/society/provider/internal/telegramcommon"
)

const (
	// ProviderType is the canonical provider ID for telegram.mtproto.
	ProviderType = "telegram.mtproto"
	// Platform is the canonical platform name.
	Platform = telegramcommon.Platform

	maxBridgeResponseBytes = 64 << 20
)

var configSchema = json.RawMessage(`{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "type": "object",
  "required": ["api_id", "api_hash", "bridge_url"],
  "properties": {
    "api_id": {
      "type": "integer",
      "title": "API ID",
      "description": "Telegram API ID from https://my.telegram.org"
    },
    "api_hash": {
      "type": "string",
      "title": "API Hash",
      "description": "Telegram API hash from https://my.telegram.org",
      "secret": true
    },
    "phone_number": {
      "type": "string",
      "title": "Phone Number",
      "description": "International phone number for interactive login (e.g. +15551234567)"
    },
    "session_data": {
      "type": "string",
      "title": "Session Data",
      "description": "Previously exported encrypted MTProto session string",
      "secret": true
    },
    "bridge_url": {
      "type": "string",
      "title": "MTProto JSON-RPC Bridge URL",
      "description": "HTTP JSON-RPC MTProto gateway endpoint"
    },
    "default_channel_id": {
      "type": "string",
      "title": "Default Channel ID",
      "description": "Default Telegram channel ID used by ContentPort.PublishContent when Destination or telegram.chat_id is omitted"
    }
  }
}`)

// StaticCaps returns the canonical capability set for telegram.mtproto.
func StaticCaps() capability.Set {
	return capability.NewSet(
		capability.RuntimeMTProto,
		capability.AuthCode,
		capability.AuthTicket,
		capability.EntityReadSelf,
		capability.EntityReadUser,
		capability.EntityReadConversation,
		capability.EntityReadRoom,
		capability.EntitySync,
		capability.EntityWriteRoom,
		capability.RoomMembersRead,
		capability.RoomMembersAdd,
		capability.RoomMembersRemove,
		capability.RoomModerate,
		capability.MessagingHistory,
		capability.MessagingMarkRead,
		capability.MessagingSend,
		capability.MessagingEdit,
		capability.MessagingForward,
		capability.PublishText,
		capability.PublishImage,
		capability.PublishVideo,
		capability.CommentRead,
		capability.CommentWrite,
		capability.ReactMessage,
		capability.PinMessage,
		capability.DeleteMessage,
		capability.DeletePublication,
		capability.DeleteComment,
		capability.MediaUpload,
		capability.MediaDownload,
		capability.InsightMetricsAccount,
		capability.InsightMetricsContent,
	)
}

// FactoryOption customizes a Factory.
type FactoryOption func(*Factory)

// WithHTTPClient injects a custom *http.Client for the JSON-RPC bridge transport.
func WithHTTPClient(client *http.Client) FactoryOption {
	return func(f *Factory) {
		if client != nil {
			f.httpClient = client
		}
	}
}

// Factory implements provider.ProviderFactory for telegram.mtproto.
type Factory struct {
	httpClient *http.Client
}

var _ provider.ProviderFactory = (*Factory)(nil)

// NewFactory constructs a ProviderFactory for telegram.mtproto.
func NewFactory(opts ...FactoryOption) *Factory {
	f := &Factory{}
	for _, opt := range opts {
		if opt != nil {
			opt(f)
		}
	}
	return f
}

// Descriptor publishes static metadata, ConfigSchema, and capabilities for telegram.mtproto.
func (f *Factory) Descriptor() provider.ProviderDescriptor {
	return provider.ProviderDescriptor{
		Type:          ProviderType,
		Platform:      Platform,
		AccessChannel: provider.AccessChannelPrivate,
		AccountKind:   provider.AccountKindPersonal,
		DisplayName:   "Telegram User Account (MTProto)",
		Description:   "Telegram MTProto user-account adapter over HTTP JSON-RPC bridge supporting Phone/Code/2FA auth, history, dialogs, moderation, publishing, comments, media, and metrics",
		Version:       "2.0.0",
		StaticCaps:    StaticCaps(),
		AuthMethods: []provider.AuthMethodSpec{
			{
				Method:  domain.AuthMethodCode,
				Default: true,
				Fields: []provider.AuthFieldSpec{
					{Key: "phone_number", Stage: provider.AuthFieldStageStart, Required: true},
					{Key: "code", Stage: provider.AuthFieldStageSubmit, Required: true, Secret: true},
					{Key: "password", Stage: provider.AuthFieldStageSubmit, Secret: true},
				},
			},
			{
				Method: domain.AuthMethodTicket,
				Fields: []provider.AuthFieldSpec{
					{Key: "session_data", Stage: provider.AuthFieldStageSubmit, Required: true, Secret: true},
				},
			},
		},
		MediaPolicy: provider.MediaPolicy{
			AutoPreUpload:  true,
			MaxUploadBytes: maxBridgeResponseBytes,
		},
		ConfigSchema: slices.Clone(configSchema),
		ExtraSchemas: telegramcommon.ExtraSchemas(),
	}
}

// NewDriver constructs a Driver bound to cfg.bridge_url and host services.
func (f *Factory) NewDriver(ctx context.Context, cfg provider.AccountConfig, host provider.HostServices) (provider.AccountDriver, error) {
	if ctx != nil && ctx.Err() != nil {
		return nil, providerkit.MapTransportError(ctx.Err())
	}
	bridgeURL := telegramcommon.ConfigString(cfg.Config, "bridge_url")
	if bridgeURL == "" {
		return nil, domain.WrapError(
			domain.ErrInvalidArgument,
			"telegram.mtproto requires config.bridge_url",
			domain.WithRemediation("Set config.bridge_url to an HTTP JSON-RPC MTProto bridge endpoint."),
		)
	}
	client := f.httpClient
	if client == nil {
		client = providerkit.NewHTTPClient(30 * time.Second)
	}
	tr := NewJSONBridgeMTProtoTransport(bridgeURL, client)
	return newDriver(f.Descriptor(), cfg, host, tr), nil
}
