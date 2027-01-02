package xapi

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"time"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/i18n"
	"github.com/eslizn/society/core/providerkit"
	"github.com/eslizn/society/core/seam/provider"
)

const maxXUploadMediaBytes = 50 << 20

var configSchema = json.RawMessage(`{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "type": "object",
  "properties": {
    "client_id": {"type": "string", "title": "OAuth 2.0 Client ID", "description": "X Developer Portal OAuth 2.0 Client ID (required for PKCE login and refresh)"},
    "client_secret": {"type": "string", "title": "OAuth 2.0 Client Secret", "secret": true},
    "access_token": {"type": "string", "title": "OAuth 2.0 Access Token", "secret": true},
    "refresh_token": {"type": "string", "title": "OAuth 2.0 Refresh Token", "secret": true},
    "redirect_uri": {"type": "string", "title": "Redirect URI"},
    "api_base_url": {"type": "string", "title": "API Base URL", "default": "https://api.x.com"},
    "upload_base_url": {"type": "string", "title": "Media Upload Base URL", "default": "https://upload.twitter.com"},
    "authorize_url": {"type": "string", "title": "OAuth Authorize URL", "default": "https://x.com/i/oauth2/authorize"},
    "scopes": {"type": "string", "title": "OAuth 2.0 Scopes", "default": "tweet.read tweet.write users.read follows.read follows.write block.read block.write dm.read dm.write like.write bookmark.read bookmark.write offline.access"},
    "plan_tier": {"type": "string", "title": "X API Plan Tier", "enum": ["free", "basic", "pro", "enterprise"], "default": "pro"}
  }
}`)

var authMethods = []provider.AuthMethodSpec{
	{
		Method:  domain.AuthMethodOAuth,
		Default: true,
		Title:   i18n.Text{Key: "x_api.auth.oauth.title", Literal: "X OAuth 2.0 PKCE"},
		Fields: []provider.AuthFieldSpec{
			{Key: "redirect_uri", Stage: provider.AuthFieldStageStart, Title: i18n.Text{Key: "x_api.auth.redirect_uri", Literal: "Redirect URI"}},
			{Key: "code", Stage: provider.AuthFieldStageSubmit, Secret: true, Title: i18n.Text{Key: "x_api.auth.code", Literal: "Authorization Code"}},
			{Key: "callback_url", Stage: provider.AuthFieldStageSubmit, Secret: true, Title: i18n.Text{Key: "x_api.auth.callback_url", Literal: "Full Callback URL"}},
			{Key: "state", Stage: provider.AuthFieldStageSubmit, Title: i18n.Text{Key: "x_api.auth.state", Literal: "OAuth State"}},
		},
	},
	{
		Method: domain.AuthMethodTicket,
		Title:  i18n.Text{Key: "x_api.auth.ticket.title", Literal: "Pre-Obtained OAuth Token"},
		Fields: []provider.AuthFieldSpec{
			{Key: "access_token", Stage: provider.AuthFieldStageSubmit, Required: true, Secret: true, Title: i18n.Text{Key: "x_api.auth.access_token", Literal: "Access Token"}},
			{Key: "refresh_token", Stage: provider.AuthFieldStageSubmit, Secret: true, Title: i18n.Text{Key: "x_api.auth.refresh_token", Literal: "Refresh Token"}},
		},
	},
}

var extraSchemas = []provider.ExtraSchema{
	{Key: "x.reply_settings", Scope: "publication", Type: "string", Default: "everyone", Enum: []any{"everyone", "mentionedUsers", "following", "subscribers"}, Title: i18n.Text{Key: "x.extra.reply_settings.title", Literal: "Reply Settings"}},
	{Key: "x.quote_tweet_id", Scope: "publication", Type: "string", Title: i18n.Text{Key: "x.extra.quote_tweet_id.title", Literal: "Quote Tweet ID"}},
	{Key: "x.thread_posts", Scope: "publication", Type: "array", Title: i18n.Text{Key: "x.extra.thread_posts.title", Literal: "Thread Posts"}},
	{Key: "x.poll_options", Scope: "publication", Type: "array", Title: i18n.Text{Key: "x.extra.poll_options.title", Literal: "Poll Options"}},
	{Key: "x.poll_duration_minutes", Scope: "publication", Type: "integer", Default: 1440, Title: i18n.Text{Key: "x.extra.poll_duration_minutes.title", Literal: "Poll Duration (Minutes)"}},
	{Key: "x.media_id", Scope: "media", Type: "string", Title: i18n.Text{Key: "x.extra.media_id.title", Literal: "X Media ID"}},
}

// StaticCaps returns the canonical capability set for x.api_v2.
func StaticCaps() capability.Set {
	return capability.NewSet(
		capability.RuntimeOfficialAPI,
		capability.AuthOAuth,
		capability.AuthTicket,
		capability.EntityReadSelf,
		capability.EntityReadUser,
		capability.EntityReadConversation,
		capability.RelationReadFollow,
		capability.RelationActUser,
		capability.MessagingSend,
		capability.MessagingHistory,
		capability.ContentRead,
		capability.ContentSearch,
		capability.PublishText,
		capability.PublishImage,
		capability.PublishGallery,
		capability.PublishVideo,
		capability.CommentRead,
		capability.CommentWrite,
		capability.ReactPublication,
		capability.DeletePublication,
		capability.DeleteComment,
		capability.DeleteCollection,
		capability.CollectionRead,
		capability.CollectionBookmark,
		capability.MediaUpload,
		capability.MediaDownload,
		capability.InsightMetricsAccount,
		capability.InsightMetricsContent,
	)
}

// FactoryOption customizes an x.api_v2 Factory.
type FactoryOption func(*Factory)

// WithHTTPClient injects a custom *http.Client used by Driver instances.
func WithHTTPClient(client *http.Client) FactoryOption {
	return func(f *Factory) {
		if client != nil {
			f.httpClient = client
			f.customHTTP = true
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
	customHTTP       bool
	uploadChunkBytes int
}

var _ provider.ProviderFactory = (*Factory)(nil)

// NewFactory creates a ProviderFactory for X (Twitter) API v2.
func NewFactory(opts ...FactoryOption) *Factory {
	f := &Factory{uploadChunkBytes: DefaultUploadChunkBytes}
	for _, opt := range opts {
		if opt != nil {
			opt(f)
		}
	}
	return f
}

// Descriptor publishes static metadata, capabilities, MediaPolicy, ConfigSchema, and ExtraSchemas.
func (f *Factory) Descriptor() provider.ProviderDescriptor {
	return provider.ProviderDescriptor{
		Type:          ProviderType,
		Platform:      Platform,
		AccessChannel: provider.AccessChannelOfficial,
		AccountKind:   provider.AccountKindOpenAuthorized,
		DisplayName:   "X (Twitter) API v2",
		Description:   "Pure-Go X API v2 adapter supporting OAuth 2.0 PKCE S256, tweets/threads, DMs, follows/blocks, bookmarks, likes/retweets, chunked media upload, and public metrics",
		Version:       "2.0.0",
		StaticCaps:    StaticCaps(),
		AuthMethods:   slices.Clone(authMethods),
		MediaPolicy: provider.MediaPolicy{
			AutoPreUpload:    true,
			FetchRemoteURL:   true,
			ReusableMediaTTL: 0,
			MaxUploadBytes:   maxXUploadMediaBytes,
		},
		ConfigSchema: slices.Clone(configSchema),
		ExtraSchemas: slices.Clone(extraSchemas),
	}
}

// NewDriver constructs an x.api_v2 Driver for cfg and host services.
func (f *Factory) NewDriver(ctx context.Context, cfg provider.AccountConfig, host provider.HostServices) (provider.AccountDriver, error) {
	if ctx != nil && ctx.Err() != nil {
		return nil, wrapTransportError(ctx.Err())
	}
	client := f.httpClient
	if client == nil {
		client = providerkit.NewHTTPClient(30 * time.Second)
	}
	return newDriver(f.Descriptor(), cfg, host, client, f.customHTTP, f.uploadChunkBytes), nil
}
