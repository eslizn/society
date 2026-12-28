package xguest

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
  "properties": {
    "watch_users": {"type": "array", "items": {"type": "string"}, "title": "Watched Users", "description": "X screen_names (with or without @) or numeric rest_ids to subscribe to"},
    "poll_interval_seconds": {"type": "integer", "title": "Poll Interval (seconds)", "default": 0, "minimum": 0, "description": "Set > 0 to poll watch_users and emit event.inbound.publication"},
    "feed_mode": {"type": "string", "title": "Feed Mode", "enum": ["originals", "all", "highlights"], "default": "originals", "description": "originals uses chronological UserTweets with client-side retweet filtering and cursor pagination (falling back to UserOriginalsTimeline on 429); all keeps retweets; highlights uses UserOriginalsTimeline directly"},
    "api_base_url": {"type": "string", "title": "API Base URL", "default": "https://api.x.com"},
    "web_base_url": {"type": "string", "title": "Web Base URL", "default": "https://x.com"},
    "bearer_token": {"type": "string", "title": "Public Web Bearer Token", "secret": true, "description": "Optional override for X's public web bearer token"},
    "user_agent": {"type": "string", "title": "User-Agent"},
    "query_ids": {"type": "object", "additionalProperties": {"type": "string"}, "title": "GraphQL Query ID Overrides", "description": "Optional per-operation GraphQL queryId map overrides"},
    "query_id_manifest_url": {"type": "string", "title": "Query ID Manifest URL", "description": "Strictly opt-in URL for dynamic GraphQL queryId overrides; empty makes zero third-party calls"},
    "use_in_memory_transport": {"type": "boolean", "title": "Use In-Memory Transport", "default": false}
  }
}`)

var extraSchemas = []provider.ExtraSchema{
	{Key: "x.rest_id", Scope: "publication", Type: "string", Title: i18n.Text{Key: "x_guest.extra.rest_id.title", Literal: "X Numeric Rest ID"}},
	{Key: "x.favorite_count", Scope: "publication", Type: "integer", Title: i18n.Text{Key: "x_guest.extra.favorite_count.title", Literal: "Like Count"}},
	{Key: "x.retweet_count", Scope: "publication", Type: "integer", Title: i18n.Text{Key: "x_guest.extra.retweet_count.title", Literal: "Retweet Count"}},
	{Key: "x.reply_count", Scope: "publication", Type: "integer", Title: i18n.Text{Key: "x_guest.extra.reply_count.title", Literal: "Reply Count"}},
	{Key: "x.view_count", Scope: "publication", Type: "integer", Title: i18n.Text{Key: "x_guest.extra.view_count.title", Literal: "View Count"}},
	{Key: "x.is_retweet", Scope: "publication", Type: "boolean", Title: i18n.Text{Key: "x_guest.extra.is_retweet.title", Literal: "Is Retweet"}},
	{Key: "x.followers_count", Scope: "event", Type: "integer", Title: i18n.Text{Key: "x_guest.extra.followers_count.title", Literal: "Followers Count"}},
	{Key: "x.verified", Scope: "event", Type: "boolean", Title: i18n.Text{Key: "x_guest.extra.verified.title", Literal: "Verified"}},
}

// StaticCaps returns the 10 canonical capabilities declared by x.guest_web
// across runtime.private_web and 5 optional ports (no AuthPort).
func StaticCaps() capability.Set {
	return capability.NewSet(
		capability.RuntimePrivateWeb,
		// DirectoryPort (#3)
		capability.DirectoryTargets,
		capability.DirectoryContacts,
		// EngagementPort (#6, read-only)
		capability.EngageCommentsRead,
		// MediaPort (#7)
		capability.MediaDownload,
		// AnalyticsPort (#8)
		capability.AnalyticsContent,
		// FeedPort (#12)
		capability.FeedRead,
		capability.FeedArticleRead,
		capability.SubscriptionRead,
		capability.SubscriptionWrite,
	)
}

// FactoryOption customizes an x.guest_web Factory.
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

// Factory implements provider.ProviderFactory for x.guest_web.
type Factory struct {
	httpClient *http.Client
	transport  Transport
}

var _ provider.ProviderFactory = (*Factory)(nil)

// NewFactory creates a ProviderFactory for x.guest_web.
func NewFactory(opts ...FactoryOption) *Factory {
	f := &Factory{}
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
		AccountKind:   provider.AccountKindGuest,
		DisplayName:   "X Guest Web (Zero-Account Feed Subscription)",
		Description:   "Zero-account, zero-cookie X (Twitter) public user feed, replies, article reader, metrics & incremental subscription poller via guest GraphQL endpoints (10 caps across 5 ports)",
		Version:       "1.0.0",
		StaticCaps:    StaticCaps(),
		ConfigSchema:  slices.Clone(configSchema),
		ExtraSchemas:  slices.Clone(extraSchemas),
	}
}

// NewDriver constructs an x.guest_web AccountDriver.
func (f *Factory) NewDriver(ctx context.Context, cfg provider.AccountConfig, host provider.HostServices) (provider.AccountDriver, error) {
	if ctx != nil && ctx.Err() != nil {
		return nil, domain.WrapError(domain.ErrUpstreamTemporary, ctx.Err().Error(), domain.WithRetryable(true, 0))
	}
	parsed := parseConfig(cfg.Config)
	tr := f.transport
	if tr == nil {
		if parsed.UseInMemoryTransport {
			tr = NewMemoryTransport(host.Now)
		} else {
			tr = NewHTTPTransport(parsed, f.httpClient, host.Now)
		}
	}
	return newDriver(f.Descriptor(), cfg, parsed, host, tr), nil
}
