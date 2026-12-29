package xueqiupersonal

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
    "cookie": {"type": "string", "title": "Cookie", "secret": true, "description": "Full Xueqiu Web Cookie header (xq_a_token, xq_id_token, u for full read/write; optional when allow_anonymous_fallback is true)"},
    "user_id": {"type": "string", "title": "User ID", "description": "Optional numeric Xueqiu user ID (auto-extracted from cookie u when omitted)"},
    "allow_anonymous_fallback": {"type": "boolean", "title": "Allow Anonymous Fallback", "default": true, "description": "Degrade cleanly to 12 read-only and local-watch capabilities when unauthenticated"},
    "watch_users": {"type": "array", "items": {"type": "string"}, "title": "Watched Users", "description": "User IDs polled for new posts/articles"},
    "watch_symbols": {"type": "array", "items": {"type": "string"}, "title": "Watched Symbols", "description": "Stock symbols (e.g. SH600519, HK00700) polled for new posts"},
    "poll_interval_seconds": {"type": "integer", "title": "Poll Interval (seconds)", "default": 0, "minimum": 0, "description": "Set > 0 to poll watch_users/watch_symbols and emit event.inbound.publication"},
    "user_agent": {"type": "string", "title": "User-Agent"},
    "api_base_url": {"type": "string", "title": "API Base URL", "default": "https://api.xueqiu.com"},
    "web_base_url": {"type": "string", "title": "Web Base URL", "default": "https://xueqiu.com"},
    "use_in_memory_transport": {"type": "boolean", "title": "Use In-Memory Transport", "default": false}
  }
}`)

var extraSchemas = []provider.ExtraSchema{
	{Key: "xueqiu.symbol", Scope: "publication", Type: "string", Title: i18n.Text{Key: "xueqiu.extra.symbol.title", Literal: "Stock Symbol"}},
	{Key: "xueqiu.like_count", Scope: "publication", Type: "integer", Title: i18n.Text{Key: "xueqiu.extra.like_count.title", Literal: "Like Count"}},
	{Key: "xueqiu.reply_count", Scope: "publication", Type: "integer", Title: i18n.Text{Key: "xueqiu.extra.reply_count.title", Literal: "Reply Count"}},
	{Key: "xueqiu.retweet_count", Scope: "publication", Type: "integer", Title: i18n.Text{Key: "xueqiu.extra.retweet_count.title", Literal: "Retweet Count"}},
	{Key: "xueqiu.is_original", Scope: "publication", Type: "boolean", Title: i18n.Text{Key: "xueqiu.extra.is_original.title", Literal: "Original Post"}},
	{Key: "xueqiu.is_long_article", Scope: "publication", Type: "boolean", Title: i18n.Text{Key: "xueqiu.extra.is_long_article.title", Literal: "Long Article"}},
	{Key: "xueqiu.followers_count", Scope: "event", Type: "integer", Title: i18n.Text{Key: "xueqiu.extra.followers_count.title", Literal: "Followers Count"}},
	{Key: "xueqiu.friends_count", Scope: "event", Type: "integer", Title: i18n.Text{Key: "xueqiu.extra.friends_count.title", Literal: "Following Count"}},
	{Key: "xueqiu.verified", Scope: "event", Type: "boolean", Title: i18n.Text{Key: "xueqiu.extra.verified.title", Literal: "Verified User"}},
}

// StaticCaps returns the 27 canonical capabilities declared by xueqiu.personal_web
// across runtime.private_web and 9 optional ports.
func StaticCaps() capability.Set {
	return capability.NewSet(
		capability.RuntimePrivateWeb,
		// AuthPort (#1)
		capability.AuthCode,
		// DirectoryPort (#3)
		capability.DirectoryTargets,
		capability.DirectoryContacts,
		capability.DirectorySync,
		// PublishingPort (#5)
		capability.PublishText,
		capability.PublishImage,
		capability.PublishGallery,
		capability.PublishArticleHTML,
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

func anonymousActiveCaps() capability.Set {
	return capability.NewSet(
		capability.RuntimePrivateWeb,
		capability.AuthCode,
		capability.DirectoryTargets,
		capability.DirectoryContacts,
		capability.DirectorySync,
		capability.EngageCommentsRead,
		capability.MediaDownload,
		capability.AnalyticsContent,
		capability.FeedRead,
		capability.FeedArticleRead,
		capability.SubscriptionRead,
		capability.SubscriptionWrite,
	)
}

// FactoryOption customizes a xueqiu.personal_web Factory.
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

// Factory implements provider.ProviderFactory for xueqiu.personal_web.
type Factory struct {
	httpClient *http.Client
	transport  Transport
}

var _ provider.ProviderFactory = (*Factory)(nil)

// NewFactory creates a ProviderFactory for xueqiu.personal_web.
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
		AccountKind:   provider.AccountKindPersonal,
		DisplayName:   "Xueqiu Personal Web (Private Protocol)",
		Description:   "Pure-Go Xueqiu community & user adapter with 27 capabilities across 9 ports when logged in and automatic 12-capability read-only/local-watch anonymous fallback",
		Version:       "1.0.0",
		StaticCaps:    StaticCaps(),
		ConfigSchema:  slices.Clone(configSchema),
		ExtraSchemas:  slices.Clone(extraSchemas),
	}
}

// NewDriver constructs a xueqiu.personal_web AccountDriver.
func (f *Factory) NewDriver(ctx context.Context, cfg provider.AccountConfig, host provider.HostServices) (provider.AccountDriver, error) {
	if ctx != nil && ctx.Err() != nil {
		return nil, wrapTransportError("new driver", ctx.Err())
	}
	parsed := parseConfig(cfg.Config)
	tr := f.transport
	if tr == nil {
		if parsed.UseInMemoryTransport {
			mem := NewMemoryTransport(host.Now)
			if parsed.Cookie != "" {
				_ = mem.SetCookie(ctx, parsed.Cookie)
			}
			if parsed.UserID != "" {
				mem.setSelfID(parsed.UserID)
			}
			tr = mem
		} else {
			tr = NewHTTPTransport(parsed, f.httpClient, host.Now)
		}
	} else if parsed.Cookie != "" {
		_ = tr.SetCookie(ctx, parsed.Cookie)
	}
	return newDriver(f.Descriptor(), cfg, parsed, host, tr), nil
}
