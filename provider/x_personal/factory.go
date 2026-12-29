package xpersonal

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/i18n"
	"github.com/eslizn/society/core/seam/provider"
)

var configSchema = json.RawMessage(`{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "type": "object",
  "properties": {
    "cookie": {"type": "string", "title": "Session Cookie", "secret": true, "description": "Full x.com browser Cookie header (containing auth_token and ct0, optionally twid)"},
    "auth_token": {"type": "string", "title": "auth_token", "secret": true, "description": "X session auth_token cookie value"},
    "ct0": {"type": "string", "title": "ct0 (CSRF Token)", "secret": true, "description": "X CSRF ct0 cookie value echoed as x-csrf-token"},
    "twid": {"type": "string", "title": "twid / User ID", "description": "Optional numeric user ID or twid cookie value (u=<id>)"},
    "user_id": {"type": "string", "title": "User ID", "description": "Optional alias for numeric self user ID"},
    "allow_guest_fallback": {"type": "boolean", "title": "Allow Guest Fallback", "default": true, "description": "Degrade cleanly to 11 guest read-only and local-watch capabilities when no auth ticket is configured"},
    "watch_users": {"type": "array", "items": {"type": "string"}, "title": "Watched Users", "description": "X screen_names (with or without @) or numeric rest_ids to watch and poll"},
    "poll_interval_seconds": {"type": "integer", "title": "Poll Interval (seconds)", "default": 0, "minimum": 0, "description": "Set > 0 to poll watch_users and emit event.inbound.publication"},
    "feed_mode": {"type": "string", "title": "Feed Mode", "enum": ["originals", "all", "highlights"], "default": "originals"},
    "api_base_url": {"type": "string", "title": "Authenticated API Base URL", "default": "https://x.com/i/api"},
    "guest_api_base_url": {"type": "string", "title": "Guest API Base URL", "default": "https://api.x.com"},
    "upload_base_url": {"type": "string", "title": "Media Upload Base URL", "default": "https://upload.x.com"},
    "web_base_url": {"type": "string", "title": "Web Base URL", "default": "https://x.com"},
    "bearer_token": {"type": "string", "title": "Public Web Bearer Token", "secret": true, "description": "Optional override for X's public web bearer token"},
    "user_agent": {"type": "string", "title": "User-Agent"},
    "query_ids": {"type": "object", "additionalProperties": {"type": "string"}, "title": "GraphQL Query ID Overrides", "description": "Optional per-operation GraphQL queryId map overrides"},
    "query_id_manifest_url": {"type": "string", "title": "Query ID Manifest URL", "description": "Strictly opt-in URL for dynamic GraphQL queryId overrides; empty makes zero third-party calls"},
    "use_in_memory_transport": {"type": "boolean", "title": "Use In-Memory Transport", "default": false}
  }
}`)

var extraSchemas = []provider.ExtraSchema{
	{Key: "x.rest_id", Scope: "publication", Type: "string", Title: i18n.Text{Key: "x_personal.extra.rest_id.title", Literal: "X Numeric Rest ID"}},
	{Key: "x.favorite_count", Scope: "publication", Type: "integer", Title: i18n.Text{Key: "x_personal.extra.favorite_count.title", Literal: "Like Count"}},
	{Key: "x.retweet_count", Scope: "publication", Type: "integer", Title: i18n.Text{Key: "x_personal.extra.retweet_count.title", Literal: "Retweet Count"}},
	{Key: "x.reply_count", Scope: "publication", Type: "integer", Title: i18n.Text{Key: "x_personal.extra.reply_count.title", Literal: "Reply Count"}},
	{Key: "x.view_count", Scope: "publication", Type: "integer", Title: i18n.Text{Key: "x_personal.extra.view_count.title", Literal: "View Count"}},
	{Key: "x.bookmark_count", Scope: "publication", Type: "integer", Title: i18n.Text{Key: "x_personal.extra.bookmark_count.title", Literal: "Bookmark Count"}},
	{Key: "x.quote_count", Scope: "publication", Type: "integer", Title: i18n.Text{Key: "x_personal.extra.quote_count.title", Literal: "Quote Count"}},
	{Key: "x.is_retweet", Scope: "publication", Type: "boolean", Title: i18n.Text{Key: "x_personal.extra.is_retweet.title", Literal: "Is Retweet"}},
	{Key: "x.followers_count", Scope: "event", Type: "integer", Title: i18n.Text{Key: "x_personal.extra.followers_count.title", Literal: "Followers Count"}},
	{Key: "x.verified", Scope: "event", Type: "boolean", Title: i18n.Text{Key: "x_personal.extra.verified.title", Literal: "Verified"}},
	{Key: "x.reply_settings", Scope: "publication", Type: "string", Default: "everyone", Enum: []any{"everyone", "mentionedUsers", "following", "subscribers"}, Title: i18n.Text{Key: "x_personal.extra.reply_settings.title", Literal: "Reply Settings"}},
	{Key: "x.quote_tweet_id", Scope: "publication", Type: "string", Title: i18n.Text{Key: "x_personal.extra.quote_tweet_id.title", Literal: "Quote Tweet ID"}},
	{Key: "x.thread_posts", Scope: "publication", Type: "array", Title: i18n.Text{Key: "x_personal.extra.thread_posts.title", Literal: "Thread Posts"}},
	{Key: "x.media_alt_texts", Scope: "publication", Type: "array", Title: i18n.Text{Key: "x_personal.extra.media_alt_texts.title", Literal: "Media Alt Texts"}},
	{Key: "x.search_product", Scope: "event", Type: "string", Default: "Latest", Enum: []any{"Top", "Latest", "Photos", "Videos", "People"}, Title: i18n.Text{Key: "x_personal.extra.search_product.title", Literal: "Search Product Tab"}},
	{Key: "x.list_id", Scope: "event", Type: "string", Title: i18n.Text{Key: "x_personal.extra.list_id.title", Literal: "X List ID"}},
	{Key: "x.tweet_id", Scope: "event", Type: "string", Title: i18n.Text{Key: "x_personal.extra.tweet_id.title", Literal: "X Tweet ID"}},
	{Key: "x.bookmark_folder_id", Scope: "event", Type: "string", Title: i18n.Text{Key: "x_personal.extra.bookmark_folder_id.title", Literal: "Bookmark Folder ID"}},
	{Key: "x.scheduled", Scope: "publication", Type: "boolean", Title: i18n.Text{Key: "x_personal.extra.scheduled.title", Literal: "Scheduled Tweet Flag"}},
	{Key: "x.media_id", Scope: "event", Type: "string", Title: i18n.Text{Key: "x_personal.extra.media_id.title", Literal: "X Media ID"}},
}

// StaticCaps returns the 32 canonical capabilities declared by x.personal_web
// across runtime.private_web and 10 optional ports.
func StaticCaps() capability.Set {
	return capability.NewSet(
		capability.RuntimePrivateWeb,
		// AuthPort (#1)
		capability.AuthCode,
		// MessagingPort (#2)
		capability.MessagingSend,
		capability.MessagingReply,
		capability.MessagingHistory,
		capability.MessagingMarkRead,
		// DirectoryPort (#3)
		capability.DirectoryTargets,
		capability.DirectoryContacts,
		capability.DirectorySync,
		// PublishingPort (#5)
		capability.PublishText,
		capability.PublishImage,
		capability.PublishGallery,
		capability.PublishVideo,
		capability.PublishSchedule,
		capability.PublishDelete,
		// EngagementPort (#6)
		capability.EngageCommentsRead,
		capability.EngageCommentsReply,
		capability.EngageCommentsDelete,
		capability.EngageReaction,
		// MediaPort (#7)
		capability.MediaUpload,
		capability.MediaDownload,
		// AnalyticsPort (#8)
		capability.AnalyticsAccount,
		capability.AnalyticsContent,
		// ProfilePort (#10)
		capability.ProfileRead,
		capability.ProfileWrite,
		// FeedPort (#12)
		capability.FeedRead,
		capability.FeedPin,
		capability.FeedArticleRead,
		capability.SubscriptionRead,
		capability.SubscriptionWrite,
		// CollectionPort (#13)
		capability.CollectionRead,
		capability.CollectionWrite,
	)
}

func guestActiveCaps() capability.Set {
	return capability.NewSet(
		capability.RuntimePrivateWeb,
		capability.AuthCode,
		capability.DirectoryTargets,
		capability.DirectoryContacts,
		capability.EngageCommentsRead,
		capability.MediaDownload,
		capability.AnalyticsContent,
		capability.FeedRead,
		capability.FeedArticleRead,
		capability.SubscriptionRead,
		capability.SubscriptionWrite,
	)
}

// FactoryOption customizes an x.personal_web Factory.
type FactoryOption func(*Factory)

// WithHTTPClient injects a custom *http.Client for live HTTP calls.
func WithHTTPClient(client *http.Client) FactoryOption {
	return func(f *Factory) {
		if client != nil {
			f.httpClient = client
		}
	}
}

// WithTransport injects a custom Transport (useful for deterministic tests).
func WithTransport(tr Transport) FactoryOption {
	return func(f *Factory) {
		f.transport = tr
	}
}

// WithTransactionIDGenerator injects an optional x-client-transaction-id generator.
func WithTransactionIDGenerator(gen TransactionIDGenerator) FactoryOption {
	return func(f *Factory) {
		f.txGen = gen
	}
}

// WithUploadChunkSize overrides the byte size per APPEND chunk during chunked media uploads.
func WithUploadChunkSize(bytes int) FactoryOption {
	return func(f *Factory) {
		if bytes > 0 {
			f.uploadChunkBytes = bytes
		}
	}
}

// Factory implements provider.ProviderFactory for x.personal_web.
type Factory struct {
	httpClient       *http.Client
	transport        Transport
	txGen            TransactionIDGenerator
	uploadChunkBytes int
}

var _ provider.ProviderFactory = (*Factory)(nil)

// NewFactory creates a ProviderFactory for x.personal_web.
func NewFactory(opts ...FactoryOption) *Factory {
	f := &Factory{
		uploadChunkBytes: defaultUploadChunkBytes,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(f)
		}
	}
	return f
}

// Descriptor returns static metadata, capabilities, ConfigSchema, and ExtraSchemas.
func (f *Factory) Descriptor() provider.ProviderDescriptor {
	return provider.ProviderDescriptor{
		Type:          ProviderType,
		Platform:      Platform,
		AccessChannel: provider.AccessChannelPrivate,
		AccountKind:   provider.AccountKindPersonal,
		DisplayName:   "X Personal Web (Private Protocol)",
		Description:   "Pure-Go X (Twitter) Web GraphQL & REST adapter supporting user ticket auth (auth_token + ct0) for 32 capabilities across 10 ports, with graceful 11-capability guest read-only fallback",
		Version:       "1.0.0",
		StaticCaps:    StaticCaps(),
		ConfigSchema:  slices.Clone(configSchema),
		ExtraSchemas:  slices.Clone(extraSchemas),
	}
}

// NewDriver constructs an x.personal_web AccountDriver.
func (f *Factory) NewDriver(ctx context.Context, cfg provider.AccountConfig, host provider.HostServices) (provider.AccountDriver, error) {
	if ctx != nil && ctx.Err() != nil {
		return nil, wrapTransportError("new driver", ctx.Err())
	}
	parsed := parseConfig(cfg.Config)
	tr := f.transport
	if tr == nil {
		if parsed.UseInMemoryTransport {
			tr = NewMemoryTransport(host.Now)
			if hasAuthTicket(parsed.credentials()) {
				_ = tr.SetCredentials(ctx, parsed.credentials())
			}
		} else {
			tr = NewHTTPTransport(parsed, f.httpClient, host.Now, f.txGen, f.uploadChunkBytes)
		}
	} else if hasAuthTicket(parsed.credentials()) {
		_ = tr.SetCredentials(ctx, parsed.credentials())
	}
	return newDriver(f.Descriptor(), cfg, parsed, host, tr), nil
}
