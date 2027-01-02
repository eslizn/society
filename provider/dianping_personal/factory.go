package dianpingpersonal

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
		Title:       i18n.Text{Key: "dianping.auth.ticket.title", Literal: "Browser Cookie / Ticket"},
		Description: i18n.Text{Key: "dianping.auth.ticket.desc", Literal: "Submit a Dianping Cookie header (dper, ll, uamo, ctu) and optional member_id"},
		Fields: []provider.AuthFieldSpec{
			{Key: "cookie", Stage: provider.AuthFieldStageSubmit, Required: true, Secret: true, Title: i18n.Text{Key: "dianping.auth.cookie", Literal: "Cookie Header"}},
			{Key: "member_id", Stage: provider.AuthFieldStageSubmit, Title: i18n.Text{Key: "dianping.auth.member_id", Literal: "Member ID"}},
		},
	},
}

var configSchema = json.RawMessage(`{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "type": "object",
  "properties": {
    "cookie": {"type": "string", "title": "Cookie", "secret": true, "description": "Dianping browser Cookie header (dper, ll, uamo, ctu)"},
    "member_id": {"type": "string", "title": "Member ID", "description": "Optional Dianping member ID for profile and account metrics"},
    "city_id": {"type": "integer", "title": "City ID", "default": 2},
    "user_agent": {"type": "string", "title": "User-Agent"},
    "web_base_url": {"type": "string", "title": "Web Base URL", "default": "https://www.dianping.com"},
    "mobile_base_url": {"type": "string", "title": "Mobile Base URL", "default": "https://m.dianping.com"},
    "data_gateway_url": {"type": "string", "title": "Data Gateway URL", "description": "Optional authorized gateway fallback when direct requests hit login/yoda challenges"},
    "data_gateway_api_key": {"type": "string", "title": "Data Gateway API Key", "secret": true}
  }
}`)

var extraSchemas = []provider.ExtraSchema{
	{Key: "dianping.feed_type", Scope: "publication", Type: "integer", Title: i18n.Text{Key: "dianping.extra.feed_type.title", Literal: "Feed Type"}},
	{Key: "dianping.shop_id", Scope: "publication", Type: "string", Title: i18n.Text{Key: "dianping.extra.shop_id.title", Literal: "Shop ID"}},
	{Key: "dianping.shop_id", Scope: "collection", Type: "string", Title: i18n.Text{Key: "dianping.extra.collection_shop_id.title", Literal: "Shop ID"}},
	{Key: "dianping.shop_name", Scope: "publication", Type: "string", Title: i18n.Text{Key: "dianping.extra.shop_name.title", Literal: "Shop Name"}},
	{Key: "dianping.star", Scope: "publication", Type: "number", Title: i18n.Text{Key: "dianping.extra.star.title", Literal: "Star Rating (0-5)"}},
	{Key: "dianping.avg_price", Scope: "publication", Type: "number", Title: i18n.Text{Key: "dianping.extra.avg_price.title", Literal: "Average Price"}},
	{Key: "dianping.text_obfuscated", Scope: "publication", Type: "boolean", Title: i18n.Text{Key: "dianping.extra.text_obfuscated.title", Literal: "Unicode PUA Obfuscated"}},
	{Key: "dianping.vip_level", Scope: "entity", Type: "integer", Title: i18n.Text{Key: "dianping.extra.vip_level.title", Literal: "VIP Level"}},
	{Key: "dianping.review_count", Scope: "entity", Type: "integer", Title: i18n.Text{Key: "dianping.extra.review_count.title", Literal: "Review Count"}},
	{Key: "dianping.checkin_count", Scope: "entity", Type: "integer", Title: i18n.Text{Key: "dianping.extra.checkin_count.title", Literal: "Check-in Count"}},
	{Key: "dianping.followers", Scope: "entity", Type: "integer", Title: i18n.Text{Key: "dianping.extra.followers.title", Literal: "Followers Count"}},
}

// StaticCaps returns the 23 canonical capabilities declared by dianping.personal_web
// across runtime.private_web and 9 real-protocol-backed domain ports.
func StaticCaps() capability.Set {
	return capability.NewSet(
		capability.RuntimePrivateWeb,
		// AuthPort
		capability.AuthTicket,
		// EntityPort
		capability.EntityReadSelf,
		capability.EntityReadUser,
		capability.EntityReadShop,
		capability.EntityWriteSelf,
		// RelationPort
		capability.RelationActUser,
		capability.RelationActShop,
		// ContentPort
		capability.ContentRead,
		capability.CommentRead,
		capability.CommentWrite,
		// InteractionPort
		capability.ReactPublication,
		capability.ReactComment,
		capability.DeleteComment,
		capability.DeleteCollection,
		// CollectionPort
		capability.CollectionRead,
		capability.CollectionBookmark,
		capability.CollectionNote,
		// TaxonomyPort
		capability.TagRead,
		// MediaPort
		capability.MediaDownload,
		// InsightPort
		capability.InsightMetricsAccount,
		capability.InsightMetricsEntity,
		capability.InsightArticleExtract,
	)
}

func gatewayReadOnlyCaps(hasMemberID bool) capability.Set {
	caps := []capability.Cap{
		capability.RuntimePrivateWeb,
		capability.AuthTicket,
		capability.EntityReadUser,
		capability.EntityReadShop,
		capability.ContentRead,
		capability.CommentRead,
		capability.TagRead,
		capability.MediaDownload,
		capability.InsightMetricsEntity,
		capability.InsightArticleExtract,
	}
	if hasMemberID {
		caps = append(caps,
			capability.EntityReadSelf,
			capability.InsightMetricsAccount,
			capability.CollectionRead,
		)
	}
	return capability.NewSet(caps...)
}

// FactoryOption customizes a dianping.personal_web Factory.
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

// Factory implements provider.ProviderFactory for dianping.personal_web.
type Factory struct {
	httpClient *http.Client
	customHTTP bool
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

// Descriptor returns static metadata, capabilities, MediaPolicy, ConfigSchema, and ExtraSchemas.
func (f *Factory) Descriptor() provider.ProviderDescriptor {
	return provider.ProviderDescriptor{
		Type:          ProviderType,
		Platform:      Platform,
		AccessChannel: provider.AccessChannelPrivate,
		AccountKind:   provider.AccountKindPersonal,
		DisplayName:   "Dianping Personal Web (Private Protocol)",
		Description:   "Pure-Go Dianping C-side Web/H5 adapter with redirect/yoda detection, PUA font obfuscation flagging, and optional data_gateway_url fallback",
		Version:       "2.0.0",
		StaticCaps:    StaticCaps(),
		AuthMethods:   slices.Clone(authMethods),
		MediaPolicy: provider.MediaPolicy{
			AutoPreUpload:  false,
			MaxUploadBytes: maxMediaBytes,
		},
		ConfigSchema: slices.Clone(configSchema),
		ExtraSchemas: slices.Clone(extraSchemas),
	}
}

// NewDriver constructs a dianping.personal_web AccountDriver.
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
	return newDriver(f.Descriptor(), cfg, parsed, host, tr), nil
}
