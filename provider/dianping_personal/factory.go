package dianpingpersonal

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
    "cookie": {"type": "string", "title": "Cookie", "secret": true, "description": "Dianping browser Cookie header (dper, ll, uamo, ctu)"},
    "member_id": {"type": "string", "title": "Member ID", "description": "Optional Dianping member ID for profile and account metrics"},
    "city_id": {"type": "integer", "title": "City ID", "default": 2},
    "watch_users": {"type": "array", "items": {"type": "string"}, "title": "Watched Users", "description": "Member IDs polled via NobleUserFeeds"},
    "watch_shops": {"type": "array", "items": {"type": "string"}, "title": "Watched Shops", "description": "Shop IDs watched in directory/subscriptions"},
    "poll_interval_seconds": {"type": "integer", "title": "Poll Interval (seconds)", "default": 0, "minimum": 0},
    "user_agent": {"type": "string", "title": "User-Agent"},
    "web_base_url": {"type": "string", "title": "Web Base URL", "default": "https://www.dianping.com"},
    "mobile_base_url": {"type": "string", "title": "Mobile Base URL", "default": "https://m.dianping.com"},
    "data_gateway_url": {"type": "string", "title": "Data Gateway URL", "description": "Optional authorized gateway fallback when direct requests hit login/yoda challenges"},
    "data_gateway_api_key": {"type": "string", "title": "Data Gateway API Key", "secret": true},
    "use_in_memory_transport": {"type": "boolean", "title": "Use In-Memory Transport", "default": false}
  }
}`)

var extraSchemas = []provider.ExtraSchema{
	{Key: "dianping.feed_type", Scope: "publication", Type: "integer", Title: i18n.Text{Key: "dianping.extra.feed_type.title", Literal: "Feed Type"}},
	{Key: "dianping.shop_id", Scope: "publication", Type: "string", Title: i18n.Text{Key: "dianping.extra.shop_id.title", Literal: "Shop ID"}},
	{Key: "dianping.shop_name", Scope: "publication", Type: "string", Title: i18n.Text{Key: "dianping.extra.shop_name.title", Literal: "Shop Name"}},
	{Key: "dianping.star", Scope: "publication", Type: "number", Title: i18n.Text{Key: "dianping.extra.star.title", Literal: "Star Rating (0-5)"}},
	{Key: "dianping.avg_price", Scope: "publication", Type: "number", Title: i18n.Text{Key: "dianping.extra.avg_price.title", Literal: "Average Price"}},
	{Key: "dianping.text_obfuscated", Scope: "publication", Type: "boolean", Title: i18n.Text{Key: "dianping.extra.text_obfuscated.title", Literal: "Unicode PUA Obfuscated"}},
	{Key: "dianping.vip_level", Scope: "event", Type: "integer", Title: i18n.Text{Key: "dianping.extra.vip_level.title", Literal: "VIP Level"}},
	{Key: "dianping.review_count", Scope: "event", Type: "integer", Title: i18n.Text{Key: "dianping.extra.review_count.title", Literal: "Review Count"}},
	{Key: "dianping.checkin_count", Scope: "event", Type: "integer", Title: i18n.Text{Key: "dianping.extra.checkin_count.title", Literal: "Check-in Count"}},
	{Key: "dianping.followers", Scope: "event", Type: "integer", Title: i18n.Text{Key: "dianping.extra.followers.title", Literal: "Followers Count"}},
}

// StaticCaps returns the 20 canonical capabilities declared by dianping.personal_web
// across runtime.private_web and 8 optional ports.
func StaticCaps() capability.Set {
	return capability.NewSet(
		capability.RuntimePrivateWeb,
		// AuthPort (#1)
		capability.AuthCode,
		// DirectoryPort (#3)
		capability.DirectoryTargets,
		capability.DirectoryContacts,
		capability.DirectorySync,
		// EngagementPort (#6)
		capability.EngageCommentsRead,
		capability.EngageCommentsReply,
		capability.EngageCommentsDelete,
		capability.EngageReaction,
		// MediaPort (#7)
		capability.MediaDownload,
		// AnalyticsPort (#8)
		capability.AnalyticsAccount,
		capability.AnalyticsContent,
		// ProfilePort (#10)
		capability.ProfileRead,
		capability.ProfileWrite,
		// FeedPort (#12)
		capability.FeedRead,
		capability.FeedArticleRead,
		capability.SubscriptionRead,
		capability.SubscriptionWrite,
		// CollectionPort (#13)
		capability.CollectionRead,
		capability.CollectionWrite,
	)
}

func gatewayReadOnlyCaps() capability.Set {
	return capability.NewSet(
		capability.RuntimePrivateWeb,
		capability.AuthCode,
		capability.DirectoryTargets,
		capability.DirectoryContacts,
		capability.DirectorySync,
		capability.EngageCommentsRead,
		capability.MediaDownload,
		capability.AnalyticsAccount,
		capability.AnalyticsContent,
		capability.ProfileRead,
		capability.FeedRead,
		capability.FeedArticleRead,
		capability.SubscriptionRead,
		capability.SubscriptionWrite,
		capability.CollectionRead,
	)
}

// FactoryOption customizes a dianping.personal_web Factory.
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

// Factory implements provider.ProviderFactory for dianping.personal_web.
type Factory struct {
	httpClient *http.Client
	transport  Transport
}

var _ provider.ProviderFactory = (*Factory)(nil)

// NewFactory creates a ProviderFactory for dianping.personal_web.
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
		DisplayName:   "Dianping Personal Web (Private Protocol)",
		Description:   "Pure-Go Dianping C-side Web/H5 adapter with redirect/yoda detection, PUA font obfuscation flagging, and optional data_gateway_url fallback",
		Version:       "1.0.0",
		StaticCaps:    StaticCaps(),
		ConfigSchema:  slices.Clone(configSchema),
		ExtraSchemas:  slices.Clone(extraSchemas),
	}
}

// NewDriver constructs a dianping.personal_web AccountDriver.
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
			if parsed.MemberID != "" {
				mem.setSelfID(parsed.MemberID)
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
