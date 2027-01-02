package xueqiupersonal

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
		Title:       i18n.Text{Key: "xueqiu.auth.ticket.title", Literal: "Browser Cookie / Ticket"},
		Description: i18n.Text{Key: "xueqiu.auth.ticket.desc", Literal: "Submit a logged-in Xueqiu Cookie header containing xq_a_token and xq_is_login=1 (or xq_id_token)"},
		Fields: []provider.AuthFieldSpec{
			{Key: "cookie", Stage: provider.AuthFieldStageSubmit, Required: true, Secret: true, Title: i18n.Text{Key: "xueqiu.auth.cookie", Literal: "Cookie Header"}},
		},
	},
}

var configSchema = json.RawMessage(`{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "type": "object",
  "properties": {
    "cookie": {"type": "string", "title": "Cookie", "secret": true, "description": "Full Xueqiu Web Cookie header (xq_a_token, xq_id_token, u for full read/write; optional when allow_anonymous_fallback is true)"},
    "user_id": {"type": "string", "title": "User ID", "description": "Optional numeric Xueqiu user ID (auto-extracted from cookie u when omitted)"},
    "allow_anonymous_fallback": {"type": "boolean", "title": "Allow Anonymous Fallback", "default": true, "description": "Degrade cleanly to 10 read-only capabilities when unauthenticated"},
    "user_agent": {"type": "string", "title": "User-Agent"},
    "api_base_url": {"type": "string", "title": "API Base URL", "default": "https://api.xueqiu.com"},
    "stock_base_url": {"type": "string", "title": "Stock Base URL", "default": "https://stock.xueqiu.com"},
    "web_base_url": {"type": "string", "title": "Web Base URL", "default": "https://xueqiu.com"}
  }
}`)

var extraSchemas = []provider.ExtraSchema{
	{Key: "xueqiu.symbol", Scope: "publication", Type: "string", Title: i18n.Text{Key: "xueqiu.extra.symbol.title", Literal: "Stock Symbol"}},
	{Key: "xueqiu.like_count", Scope: "publication", Type: "integer", Title: i18n.Text{Key: "xueqiu.extra.like_count.title", Literal: "Like Count"}},
	{Key: "xueqiu.reply_count", Scope: "publication", Type: "integer", Title: i18n.Text{Key: "xueqiu.extra.reply_count.title", Literal: "Reply Count"}},
	{Key: "xueqiu.retweet_count", Scope: "publication", Type: "integer", Title: i18n.Text{Key: "xueqiu.extra.retweet_count.title", Literal: "Retweet Count"}},
	{Key: "xueqiu.is_original", Scope: "publication", Type: "boolean", Title: i18n.Text{Key: "xueqiu.extra.is_original.title", Literal: "Original Post"}},
	{Key: "xueqiu.is_long_article", Scope: "publication", Type: "boolean", Title: i18n.Text{Key: "xueqiu.extra.is_long_article.title", Literal: "Long Article"}},
	{Key: "xueqiu.user_id", Scope: "entity", Type: "string", Title: i18n.Text{Key: "xueqiu.extra.user_id.title", Literal: "User ID"}},
	{Key: "xueqiu.followers_count", Scope: "entity", Type: "integer", Title: i18n.Text{Key: "xueqiu.extra.followers_count.title", Literal: "Followers Count"}},
	{Key: "xueqiu.friends_count", Scope: "entity", Type: "integer", Title: i18n.Text{Key: "xueqiu.extra.friends_count.title", Literal: "Following Count"}},
	{Key: "xueqiu.verified", Scope: "entity", Type: "boolean", Title: i18n.Text{Key: "xueqiu.extra.verified.title", Literal: "Verified User"}},
	{Key: "xueqiu.cube_symbol", Scope: "publication", Type: "string", Title: i18n.Text{Key: "xueqiu.extra.cube_symbol.title", Literal: "Cube Symbol"}},
	{Key: "xueqiu.rebalancing_id", Scope: "publication", Type: "string", Title: i18n.Text{Key: "xueqiu.extra.rebalancing_id.title", Literal: "Rebalancing ID"}},
	{Key: "xueqiu.rebalancing_status", Scope: "publication", Type: "string", Title: i18n.Text{Key: "xueqiu.extra.rebalancing_status.title", Literal: "Rebalancing Status"}},
	{Key: "xueqiu.cash_value", Scope: "publication", Type: "number", Title: i18n.Text{Key: "xueqiu.extra.cash_value.title", Literal: "Cash Weight"}},
	{Key: "xueqiu.rebalancing_items", Scope: "publication", Type: "array", Title: i18n.Text{Key: "xueqiu.extra.rebalancing_items.title", Literal: "Rebalancing Items"}},
	{Key: "xueqiu.is_cube", Scope: "entity", Type: "boolean", Title: i18n.Text{Key: "xueqiu.extra.is_cube.title", Literal: "Is Portfolio Cube"}},
	{Key: "xueqiu.total_gain", Scope: "entity", Type: "number", Title: i18n.Text{Key: "xueqiu.extra.total_gain.title", Literal: "Total Gain (%)"}},
	{Key: "xueqiu.follower_count", Scope: "entity", Type: "integer", Title: i18n.Text{Key: "xueqiu.extra.follower_count.title", Literal: "Cube Followers"}},
}

// StaticCaps returns the 29 canonical capabilities declared by xueqiu.personal_web
// across runtime.private_web and 8 real-protocol-backed domain ports.
func StaticCaps() capability.Set {
	return capability.NewSet(
		capability.RuntimePrivateWeb,
		// AuthPort
		capability.AuthTicket,
		// EntityPort
		capability.EntityReadSelf,
		capability.EntityReadUser,
		capability.EntityReadSymbol,
		capability.EntitySync,
		capability.EntityWriteSelf,
		// RelationPort
		capability.RelationReadFollow,
		capability.RelationActUser,
		// ContentPort
		capability.ContentRead,
		capability.ContentSearch,
		capability.CommentRead,
		capability.PublishText,
		capability.PublishImage,
		capability.PublishGallery,
		capability.PublishArticleHTML,
		capability.CommentWrite,
		// InteractionPort
		capability.ReactPublication,
		capability.PinPublication,
		capability.DeletePublication,
		capability.DeleteComment,
		capability.DeleteCollection,
		// CollectionPort
		capability.CollectionRead,
		capability.CollectionBookmark,
		// MediaPort
		capability.MediaUpload,
		capability.MediaDownload,
		// InsightPort
		capability.InsightMetricsAccount,
		capability.InsightMetricsContent,
		capability.InsightArticleExtract,
	)
}

func anonymousActiveCaps() capability.Set {
	return capability.NewSet(
		capability.RuntimePrivateWeb,
		capability.AuthTicket,
		capability.EntityReadUser,
		capability.EntityReadSymbol,
		capability.ContentRead,
		capability.ContentSearch,
		capability.CommentRead,
		capability.MediaDownload,
		capability.InsightMetricsContent,
		capability.InsightArticleExtract,
	)
}

// FactoryOption customizes a xueqiu.personal_web Factory.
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

// Factory implements provider.ProviderFactory for xueqiu.personal_web.
type Factory struct {
	httpClient *http.Client
	customHTTP bool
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

// Descriptor returns static metadata, capabilities, MediaPolicy, ConfigSchema, and ExtraSchemas.
func (f *Factory) Descriptor() provider.ProviderDescriptor {
	return provider.ProviderDescriptor{
		Type:          ProviderType,
		Platform:      Platform,
		AccessChannel: provider.AccessChannelPrivate,
		AccountKind:   provider.AccountKindPersonal,
		DisplayName:   "Xueqiu Personal Web (Private Protocol)",
		Description:   "Pure-Go Xueqiu community, user, and ticker adapter with anonymous read-only fallback and full cookie session upgrade",
		Version:       "2.0.0",
		StaticCaps:    StaticCaps(),
		AuthMethods:   slices.Clone(authMethods),
		MediaPolicy: provider.MediaPolicy{
			AutoPreUpload:  true,
			FetchRemoteURL: true,
			MaxUploadBytes: maxMediaBytes,
		},
		ConfigSchema: slices.Clone(configSchema),
		ExtraSchemas: slices.Clone(extraSchemas),
	}
}

// NewDriver constructs a xueqiu.personal_web AccountDriver.
func (f *Factory) NewDriver(ctx context.Context, cfg provider.AccountConfig, host provider.HostServices) (provider.AccountDriver, error) {
	if ctx != nil && ctx.Err() != nil {
		return nil, wrapTransportError("new driver", ctx.Err())
	}
	parsed := parseConfig(cfg.Config)
	client := f.httpClient
	if client == nil {
		client = providerkit.NewHTTPClient(30 * time.Second)
	}
	tr := NewHTTPTransport(parsed, client, host.Now)
	tr.customHTTP = f.customHTTP
	drv := newDriver(f.Descriptor(), cfg, parsed, host, tr)
	drv.httpClient = f.httpClient
	drv.customHTTP = f.customHTTP
	return drv, nil
}
