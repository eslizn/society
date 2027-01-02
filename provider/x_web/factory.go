package xweb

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

var authMethods = []provider.AuthMethodSpec{
	{
		Method:      domain.AuthMethodTicket,
		Default:     true,
		Title:       i18n.Text{Key: "x.auth.ticket.title", Literal: "Browser Cookie / Ticket"},
		Description: i18n.Text{Key: "x.auth.ticket.desc", Literal: "Submit an x.com browser Cookie header or auth_token and ct0 fields to hot-upgrade from guest read-only mode"},
		Fields: []provider.AuthFieldSpec{
			{Key: "cookie", Stage: provider.AuthFieldStageSubmit, Secret: true, Title: i18n.Text{Key: "x.auth.cookie", Literal: "Cookie Header"}},
			{Key: "auth_token", Stage: provider.AuthFieldStageSubmit, Secret: true, Title: i18n.Text{Key: "x.auth.auth_token", Literal: "auth_token"}},
			{Key: "ct0", Stage: provider.AuthFieldStageSubmit, Secret: true, Title: i18n.Text{Key: "x.auth.ct0", Literal: "ct0 (CSRF Token)"}},
			{Key: "twid", Stage: provider.AuthFieldStageSubmit, Title: i18n.Text{Key: "x.auth.twid", Literal: "twid / User ID"}},
		},
	},
}

var configSchema = json.RawMessage(`{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "type": "object",
  "properties": {
    "cookie": {"type": "string", "title": "Session Cookie", "secret": true, "description": "Full x.com browser Cookie header (containing auth_token and ct0, optionally twid)"},
    "auth_token": {"type": "string", "title": "auth_token", "secret": true, "description": "X session auth_token cookie value"},
    "ct0": {"type": "string", "title": "ct0 (CSRF Token)", "secret": true, "description": "X CSRF ct0 cookie value echoed as x-csrf-token"},
    "twid": {"type": "string", "title": "twid / User ID", "description": "Optional numeric user ID or twid cookie value (u=<id>)"},
    "user_id": {"type": "string", "title": "User ID", "description": "Optional alias for numeric self user ID"},
    "guest_only": {"type": "boolean", "title": "Guest-Only Mode", "default": false, "description": "When true, ignores credentials, locks SessionTierGuestReadOnly, and disables auth and writes"},
    "allow_guest_fallback": {"type": "boolean", "title": "Allow Guest Fallback", "default": true, "description": "Start online in SessionTierGuestReadOnly when no auth ticket is configured"},
    "feed_mode": {"type": "string", "title": "Feed Mode", "enum": ["originals", "all", "highlights"], "default": "originals"},
    "api_base_url": {"type": "string", "title": "Authenticated API Base URL", "default": "https://x.com/i/api"},
    "guest_api_base_url": {"type": "string", "title": "Guest API Base URL", "default": "https://api.x.com"},
    "upload_base_url": {"type": "string", "title": "Media Upload Base URL", "default": "https://upload.x.com"},
    "web_base_url": {"type": "string", "title": "Web Base URL", "default": "https://x.com"},
    "bearer_token": {"type": "string", "title": "Public Web Bearer Token", "secret": true},
    "user_agent": {"type": "string", "title": "User-Agent"},
    "query_ids": {"type": "object", "additionalProperties": {"type": "string"}, "title": "GraphQL Query ID Overrides"},
    "query_id_manifest_url": {"type": "string", "title": "Query ID Manifest URL", "description": "Strictly opt-in URL for dynamic GraphQL queryId overrides"}
  }
}`)

var extraSchemas = []provider.ExtraSchema{
	{Key: "x.rest_id", Scope: "publication", Type: "string", Title: i18n.Text{Key: "x.extra.rest_id.title", Literal: "X Numeric Rest ID"}},
	{Key: "x.favorite_count", Scope: "publication", Type: "integer", Title: i18n.Text{Key: "x.extra.favorite_count.title", Literal: "Like Count"}},
	{Key: "x.retweet_count", Scope: "publication", Type: "integer", Title: i18n.Text{Key: "x.extra.retweet_count.title", Literal: "Retweet Count"}},
	{Key: "x.reply_count", Scope: "publication", Type: "integer", Title: i18n.Text{Key: "x.extra.reply_count.title", Literal: "Reply Count"}},
	{Key: "x.view_count", Scope: "publication", Type: "integer", Title: i18n.Text{Key: "x.extra.view_count.title", Literal: "View Count"}},
	{Key: "x.bookmark_count", Scope: "publication", Type: "integer", Title: i18n.Text{Key: "x.extra.bookmark_count.title", Literal: "Bookmark Count"}},
	{Key: "x.quote_count", Scope: "publication", Type: "integer", Title: i18n.Text{Key: "x.extra.quote_count.title", Literal: "Quote Count"}},
	{Key: "x.is_retweet", Scope: "publication", Type: "boolean", Title: i18n.Text{Key: "x.extra.is_retweet.title", Literal: "Is Retweet"}},
	{Key: "x.reply_settings", Scope: "publication", Type: "string", Default: "everyone", Enum: []any{"everyone", "mentionedUsers", "following", "subscribers"}, Title: i18n.Text{Key: "x.extra.reply_settings.title", Literal: "Reply Settings"}},
	{Key: "x.quote_tweet_id", Scope: "publication", Type: "string", Title: i18n.Text{Key: "x.extra.quote_tweet_id.title", Literal: "Quote Tweet ID"}},
	{Key: "x.thread_posts", Scope: "publication", Type: "array", Title: i18n.Text{Key: "x.extra.thread_posts.title", Literal: "Thread Posts"}},
	{Key: "x.media_alt_texts", Scope: "publication", Type: "array", Title: i18n.Text{Key: "x.extra.media_alt_texts.title", Literal: "Media Alt Texts"}},
	{Key: "x.scheduled", Scope: "publication", Type: "boolean", Title: i18n.Text{Key: "x.extra.scheduled.title", Literal: "Scheduled Tweet Flag"}},
	{Key: "x.search_product", Scope: "publication", Type: "string", Default: "Latest", Enum: []any{"Top", "Latest", "Photos", "Videos", "People"}, Title: i18n.Text{Key: "x.extra.search_product.title", Literal: "Search Product Tab"}},
	{Key: "x.list_id", Scope: "publication", Type: "string", Title: i18n.Text{Key: "x.extra.list_id.title", Literal: "X List ID"}},
	{Key: "x.followers_count", Scope: "entity", Type: "integer", Title: i18n.Text{Key: "x.extra.followers_count.title", Literal: "Followers Count"}},
	{Key: "x.verified", Scope: "entity", Type: "boolean", Title: i18n.Text{Key: "x.extra.verified.title", Literal: "Verified"}},
	{Key: "x.bookmark_folder_id", Scope: "collection", Type: "string", Title: i18n.Text{Key: "x.extra.bookmark_folder_id.title", Literal: "Bookmark Folder ID"}},
	{Key: "x.tweet_id", Scope: "collection", Type: "string", Title: i18n.Text{Key: "x.extra.tweet_id.title", Literal: "X Tweet ID"}},
	{Key: "x.media_id", Scope: "media", Type: "string", Title: i18n.Text{Key: "x.extra.media_id.title", Literal: "X Media ID"}},
	{Key: "x.alt_text", Scope: "media", Type: "string", Title: i18n.Text{Key: "x.extra.alt_text.title", Literal: "Media Alt Text"}},
}

// StaticCaps returns the canonical capability set for x.web across 10 ports.
func StaticCaps() capability.Set {
	return capability.NewSet(
		capability.RuntimePrivateWeb,
		capability.AuthTicket,
		capability.EntityReadSelf,
		capability.EntityReadUser,
		capability.EntityReadConversation,
		capability.EntityWriteSelf,
		capability.RelationReadFollow,
		capability.RelationActUser,
		capability.MessagingHistory,
		capability.MessagingMarkRead,
		capability.MessagingSend,
		capability.ContentRead,
		capability.ContentSearch,
		capability.CommentRead,
		capability.PublishText,
		capability.PublishImage,
		capability.PublishGallery,
		capability.PublishVideo,
		capability.PublishRemoteSchedule,
		capability.CommentWrite,
		capability.ReactPublication,
		capability.PinPublication,
		capability.DeletePublication,
		capability.DeleteComment,
		capability.DeleteCollection,
		capability.CollectionRead,
		capability.CollectionBookmark,
		capability.TagRead,
		capability.MediaUpload,
		capability.MediaDownload,
		capability.InsightMetricsAccount,
		capability.InsightMetricsContent,
		capability.InsightArticleExtract,
	)
}

func guestReadOnlyCaps(includeAuth bool) capability.Set {
	s := capability.NewSet(
		capability.RuntimePrivateWeb,
		capability.EntityReadUser,
		capability.ContentRead,
		capability.ContentSearch,
		capability.CommentRead,
		capability.MediaDownload,
		capability.InsightMetricsContent,
		capability.InsightArticleExtract,
	)
	if includeAuth {
		s.Add(capability.AuthTicket)
	}
	return s
}

// FactoryOption customizes an x.web Factory.
type FactoryOption func(*Factory)

// WithHTTPClient injects a custom *http.Client for live HTTP calls.
func WithHTTPClient(client *http.Client) FactoryOption {
	return func(f *Factory) {
		if client != nil {
			f.httpClient = client
			f.customHTTP = true
		}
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

// Factory implements provider.ProviderFactory for x.web.
type Factory struct {
	httpClient       *http.Client
	customHTTP       bool
	txGen            TransactionIDGenerator
	uploadChunkBytes int
}

var _ provider.ProviderFactory = (*Factory)(nil)

// NewFactory creates a unified ProviderFactory for X Web (Guest + Personal).
func NewFactory(opts ...FactoryOption) *Factory {
	f := &Factory{uploadChunkBytes: defaultUploadChunkBytes}
	for _, opt := range opts {
		if opt != nil {
			opt(f)
		}
	}
	return f
}

// Descriptor returns static metadata, capabilities, MediaPolicy, ConfigSchema, and ExtraSchemas.
func (f *Factory) Descriptor() provider.ProviderDescriptor {
	return provider.ProviderDescriptor{
		Type:          ProviderType,
		Platform:      Platform,
		AccessChannel: provider.AccessChannelPrivate,
		AccountKind:   provider.AccountKindPersonal,
		DisplayName:   "X Web (Unified Guest & Personal)",
		Description:   "Pure-Go X (Twitter) Web GraphQL & REST adapter with Guest read-only default, guest_only lock-down, and live cookie hot-upgrade",
		Version:       "2.0.0",
		StaticCaps:    StaticCaps(),
		AuthMethods:   slices.Clone(authMethods),
		MediaPolicy: provider.MediaPolicy{
			AutoPreUpload:    true,
			FetchRemoteURL:   true,
			ReusableMediaTTL: 0,
			MaxUploadBytes:   maxMediaBytes,
		},
		ConfigSchema: slices.Clone(configSchema),
		ExtraSchemas: slices.Clone(extraSchemas),
	}
}

// NewDriver constructs an x.web AccountDriver.
func (f *Factory) NewDriver(ctx context.Context, cfg provider.AccountConfig, host provider.HostServices) (provider.AccountDriver, error) {
	if ctx != nil && ctx.Err() != nil {
		return nil, wrapTransportError(ctx.Err())
	}
	parsed := parseConfig(cfg.Config)
	client := f.httpClient
	if client == nil {
		client = providerkit.NewHTTPClient(30 * time.Second)
	}
	tr := newHTTPTransport(parsed, client, host.Now, f.txGen, f.uploadChunkBytes)
	return newDriver(f.Descriptor(), cfg, parsed, host, tr, f.customHTTP), nil
}
