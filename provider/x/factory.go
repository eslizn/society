package x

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
  "required": ["client_id"],
  "properties": {
    "client_id": {
      "type": "string",
      "title": "OAuth 2.0 Client ID",
      "description": "X Developer Portal OAuth 2.0 Client ID"
    },
    "client_secret": {
      "type": "string",
      "title": "OAuth 2.0 Client Secret",
      "description": "Optional OAuth 2.0 Client Secret for confidential clients",
      "secret": true
    },
    "access_token": {
      "type": "string",
      "title": "OAuth 2.0 Access Token",
      "description": "Bearer access token (populated automatically after PKCE login)",
      "secret": true
    },
    "refresh_token": {
      "type": "string",
      "title": "OAuth 2.0 Refresh Token",
      "description": "Optional offline.access refresh token",
      "secret": true
    },
    "redirect_uri": {
      "type": "string",
      "title": "Redirect URI",
      "description": "OAuth 2.0 callback URI registered in the X Developer Portal"
    },
    "api_base_url": {
      "type": "string",
      "title": "API Base URL",
      "description": "Optional X API v2 base URL override (defaults to https://api.x.com)",
      "default": "https://api.x.com"
    },
    "upload_base_url": {
      "type": "string",
      "title": "Media Upload Base URL",
      "description": "Optional X chunked media upload endpoint override (defaults to https://upload.twitter.com)",
      "default": "https://upload.twitter.com"
    },
    "authorize_url": {
      "type": "string",
      "title": "OAuth Authorize URL",
      "description": "Optional OAuth 2.0 authorize URL override (defaults to https://x.com/i/oauth2/authorize)",
      "default": "https://x.com/i/oauth2/authorize"
    },
    "scopes": {
      "type": "string",
      "title": "OAuth 2.0 Scopes",
      "description": "Space-delimited OAuth 2.0 scopes requested during PKCE StartAuth",
      "default": "tweet.read tweet.write users.read dm.read dm.write like.write offline.access"
    },
    "plan_tier": {
      "type": "string",
      "title": "X API Plan Tier",
      "description": "Determines which API v2 endpoints are active in capability reporting (free, basic, pro, enterprise)",
      "enum": ["free", "basic", "pro", "enterprise"],
      "default": "pro"
    }
  }
}`)

var extraSchemas = []provider.ExtraSchema{
	{
		Key:     "x.reply_settings",
		Scope:   "publication",
		Type:    "string",
		Default: "everyone",
		Enum:    []any{"everyone", "mentionedUsers", "following", "subscribers"},
		Title: i18n.Text{
			Key:     "x.extra.reply_settings.title",
			Literal: "Reply Settings",
		},
		Description: i18n.Text{
			Key:     "x.extra.reply_settings.desc",
			Literal: "Controls who is allowed to reply to the published post",
		},
	},
	{
		Key:   "x.quote_tweet_id",
		Scope: "publication",
		Type:  "string",
		Title: i18n.Text{
			Key:     "x.extra.quote_tweet_id.title",
			Literal: "Quote Tweet ID",
		},
		Description: i18n.Text{
			Key:     "x.extra.quote_tweet_id.desc",
			Literal: "Optional post ID quoted by the newly published tweet",
		},
	},
	{
		Key:   "x.thread_posts",
		Scope: "publication",
		Type:  "array",
		Title: i18n.Text{
			Key:     "x.extra.thread_posts.title",
			Literal: "Thread Posts",
		},
		Description: i18n.Text{
			Key:     "x.extra.thread_posts.desc",
			Literal: "Ordered array of post texts to publish as a linked X thread",
		},
	},
	{
		Key:   "x.poll_options",
		Scope: "publication",
		Type:  "array",
		Title: i18n.Text{
			Key:     "x.extra.poll_options.title",
			Literal: "Poll Options",
		},
		Description: i18n.Text{
			Key:     "x.extra.poll_options.desc",
			Literal: "2 to 4 poll choice labels attached to the tweet",
		},
	},
	{
		Key:     "x.poll_duration_minutes",
		Scope:   "publication",
		Type:    "integer",
		Default: 1440,
		Title: i18n.Text{
			Key:     "x.extra.poll_duration_minutes.title",
			Literal: "Poll Duration (Minutes)",
		},
		Description: i18n.Text{
			Key:     "x.extra.poll_duration_minutes.desc",
			Literal: "Duration of the attached poll in minutes (5 to 10080)",
		},
	},
}

func staticCaps() capability.Set {
	return capability.NewSet(
		capability.RuntimeOfficialAPI,
		capability.AuthOAuth,
		capability.MessagingSend,
		capability.MessagingReply,
		capability.MessagingHistory,
		capability.DirectoryTargets,
		capability.DirectoryContacts,
		capability.PublishText,
		capability.PublishImage,
		capability.PublishGallery,
		capability.PublishVideo,
		capability.PublishDelete,
		capability.EngageCommentsRead,
		capability.EngageCommentsReply,
		capability.EngageCommentsDelete,
		capability.EngageReaction,
		capability.MediaUpload,
		capability.MediaDownload,
		capability.AnalyticsAccount,
		capability.AnalyticsContent,
	)
}

// FactoryOption customizes an x.api_v2 Factory.
type FactoryOption func(*Factory)

// WithHTTPClient injects a custom *http.Client used by Driver instances.
func WithHTTPClient(client *http.Client) FactoryOption {
	return func(f *Factory) {
		if client != nil {
			f.httpClient = client
		}
	}
}

// WithUploadChunkSize overrides the byte size per APPEND chunk during MediaPort.UploadMedia.
func WithUploadChunkSize(bytes int) FactoryOption {
	return func(f *Factory) {
		if bytes > 0 {
			f.uploadChunkBytes = bytes
		}
	}
}

// Factory implements provider.ProviderFactory for x.api_v2.
type Factory struct {
	httpClient       *http.Client
	uploadChunkBytes int
}

var _ provider.ProviderFactory = (*Factory)(nil)

// NewFactory creates a ProviderFactory for X (Twitter) API v2.
func NewFactory(opts ...FactoryOption) *Factory {
	f := &Factory{
		uploadChunkBytes: DefaultUploadChunkBytes,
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
		Type:          ProviderType,
		Platform:      Platform,
		AccessChannel: provider.AccessChannelOfficial,
		AccountKind:   provider.AccountKindOpenAuthorized,
		DisplayName:   "X (Twitter) API v2",
		Description:   "Pure-Go X API v2 adapter supporting OAuth 2.0 PKCE S256, tweets/threads, DMs, engagement, chunked media upload, and public metrics",
		Version:       "1.0.0",
		StaticCaps:    staticCaps(),
		ConfigSchema:  slices.Clone(configSchema),
		ExtraSchemas:  slices.Clone(extraSchemas),
	}
}

// NewDriver constructs an x.api_v2 Driver for cfg and host services.
func (f *Factory) NewDriver(ctx context.Context, cfg provider.AccountConfig, host provider.HostServices) (provider.AccountDriver, error) {
	if ctx != nil && ctx.Err() != nil {
		return nil, domain.WrapError(domain.ErrUpstreamTemporary, ctx.Err().Error(), domain.WithRetryable(true, 0))
	}
	client := f.httpClient
	if client == nil {
		client = newDefaultHTTPClient()
	}
	return newDriver(f.Descriptor(), cfg, host, client, f.uploadChunkBytes), nil
}
