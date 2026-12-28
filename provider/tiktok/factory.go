package tiktok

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

var configSchema = json.RawMessage(`{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "type": "object",
  "required": ["client_key"],
  "properties": {
    "client_key": {
      "type": "string",
      "title": "Client Key",
      "description": "TikTok Developer Portal Client Key"
    },
    "client_secret": {
      "type": "string",
      "title": "Client Secret",
      "description": "TikTok OAuth 2.0 Client Secret",
      "secret": true
    },
    "access_token": {
      "type": "string",
      "title": "Access Token",
      "description": "OAuth 2.0 Bearer access token (populated automatically after PKCE login)",
      "secret": true
    },
    "refresh_token": {
      "type": "string",
      "title": "Refresh Token",
      "description": "Optional OAuth 2.0 refresh token",
      "secret": true
    },
    "redirect_uri": {
      "type": "string",
      "title": "Redirect URI",
      "description": "OAuth 2.0 redirect URI registered in the TikTok Developer Portal"
    },
    "api_base_url": {
      "type": "string",
      "title": "API Base URL",
      "description": "Optional TikTok Open API base URL override (defaults to https://open.tiktokapis.com)",
      "default": "https://open.tiktokapis.com"
    },
    "authorize_url": {
      "type": "string",
      "title": "Authorize URL",
      "description": "Optional TikTok OAuth 2.0 authorize URL override",
      "default": "https://www.tiktok.com/v2/auth/authorize/"
    },
    "webhook_secret": {
      "type": "string",
      "title": "Webhook Secret",
      "description": "Shared secret used to verify TikTok-Signature HMAC-SHA256 webhook headers",
      "secret": true
    },
    "audited": {
      "type": "boolean",
      "title": "App Audited for Direct Post",
      "description": "When false, direct public posting is restricted to SELF_ONLY / inbox drafts per TikTok policy",
      "default": true
    }
  }
}`)

var extraSchemas = []provider.ExtraSchema{
	{
		Key:     "tiktok.privacy_level",
		Scope:   "publication",
		Type:    "string",
		Default: "PUBLIC_TO_EVERYONE",
		Enum:    []any{"PUBLIC_TO_EVERYONE", "MUTUAL_FOLLOW_FRIENDS", "FOLLOWER_OF_CREATOR", "SELF_ONLY"},
		Title: i18n.Text{
			Key:     "tiktok.extra.privacy_level.title",
			Literal: "Privacy Level",
		},
		Description: i18n.Text{
			Key:     "tiktok.extra.privacy_level.desc",
			Literal: "Controls visibility of the published TikTok video (unaudited apps must use SELF_ONLY)",
		},
	},
	{
		Key:     "tiktok.disable_duet",
		Scope:   "publication",
		Type:    "boolean",
		Default: false,
		Title: i18n.Text{
			Key:     "tiktok.extra.disable_duet.title",
			Literal: "Disable Duet",
		},
	},
	{
		Key:     "tiktok.disable_comment",
		Scope:   "publication",
		Type:    "boolean",
		Default: false,
		Title: i18n.Text{
			Key:     "tiktok.extra.disable_comment.title",
			Literal: "Disable Comment",
		},
	},
	{
		Key:     "tiktok.disable_stitch",
		Scope:   "publication",
		Type:    "boolean",
		Default: false,
		Title: i18n.Text{
			Key:     "tiktok.extra.disable_stitch.title",
			Literal: "Disable Stitch",
		},
	},
	{
		Key:     "tiktok.brand_content_toggle",
		Scope:   "publication",
		Type:    "boolean",
		Default: false,
		Title: i18n.Text{
			Key:     "tiktok.extra.brand_content_toggle.title",
			Literal: "Paid Partnership Disclosure",
		},
	},
}

func staticCaps() capability.Set {
	return capability.NewSet(
		capability.RuntimeOfficialAPI,
		capability.AuthOAuth,
		capability.PublishVideo,
		capability.PublishDraft,
		capability.MediaUpload,
		capability.MediaDownload,
		capability.AnalyticsAccount,
		capability.AnalyticsContent,
		capability.WebhookInbound,
	)
}

// FactoryOption customizes a tiktok.api Factory.
type FactoryOption func(*Factory)

// WithHTTPClient injects a custom *http.Client for Driver HTTP calls.
func WithHTTPClient(client *http.Client) FactoryOption {
	return func(f *Factory) {
		if client != nil {
			f.httpClient = client
		}
	}
}

// Factory implements provider.ProviderFactory for tiktok.api.
type Factory struct {
	httpClient *http.Client
}

var _ provider.ProviderFactory = (*Factory)(nil)

// NewFactory creates a ProviderFactory for the TikTok Content Posting API v2.
func NewFactory(opts ...FactoryOption) *Factory {
	f := &Factory{}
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
		Type:          ProviderType,
		Platform:      Platform,
		AccessChannel: provider.AccessChannelOfficial,
		AccountKind:   provider.AccountKindCreator,
		DisplayName:   "TikTok Content Posting API v2",
		Description:   "Pure-Go TikTok API v2 adapter supporting OAuth 2.0 PKCE S256, video publishing/drafts, analytics, and HMAC-SHA256 webhooks",
		Version:       "1.0.0",
		StaticCaps:    staticCaps(),
		ConfigSchema:  slices.Clone(configSchema),
		ExtraSchemas:  slices.Clone(extraSchemas),
	}
}

// NewDriver constructs a tiktok.api Driver for cfg and host services.
func (f *Factory) NewDriver(ctx context.Context, cfg provider.AccountConfig, host provider.HostServices) (provider.AccountDriver, error) {
	if ctx != nil && ctx.Err() != nil {
		return nil, domain.WrapError(domain.ErrUpstreamTemporary, ctx.Err().Error(), domain.WithRetryable(true, 0))
	}
	client := f.httpClient
	if client == nil {
		client = newDefaultHTTPClient()
	}
	return newDriver(f.Descriptor(), cfg, host, client), nil
}
