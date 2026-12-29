package xiaohongshupersonal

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
    "cookie": {"type": "string", "title": "Cookie", "secret": true, "description": "Full Xiaohongshu Web Cookie header"},
    "a1": {"type": "string", "title": "a1 Cookie", "description": "Device identifier cookie (52 chars)"},
    "web_session": {"type": "string", "title": "web_session", "secret": true, "description": "Authenticated web_session cookie"},
    "b1": {"type": "string", "title": "b1 Fingerprint", "description": "Optional browser-captured b1 fingerprint for x-s-common"},
    "sign_format": {"type": "string", "title": "Signature Format", "enum": ["auto", "xys", "xyw"], "default": "auto"},
    "user_agent": {"type": "string", "title": "User-Agent"},
    "watch_users": {"type": "array", "items": {"type": "string"}, "title": "Watched Users", "description": "Author user_id values polled for new notes"},
    "poll_interval_seconds": {"type": "integer", "title": "Poll Interval (seconds)", "default": 0, "minimum": 0},
    "api_base_url": {"type": "string", "title": "Edith API Base URL", "default": "https://edith.xiaohongshu.com"},
    "creator_base_url": {"type": "string", "title": "Creator API Base URL", "default": "https://creator.xiaohongshu.com"},
    "upload_base_url": {"type": "string", "title": "Upload Base URL", "default": "https://ros-upload.xiaohongshu.com"},
    "data_gateway_url": {"type": "string", "title": "Data Gateway URL", "description": "Optional rnote.dev-compatible API base URL fallback (e.g. https://rnote.dev/api/v2)"},
    "data_gateway_api_key": {"type": "string", "title": "Data Gateway API Key", "secret": true},
    "use_in_memory_transport": {"type": "boolean", "title": "Use In-Memory Transport", "default": false}
  }
}`)

var extraSchemas = []provider.ExtraSchema{
	{Key: "xiaohongshu.xsec_token", Scope: "publication", Type: "string", Title: i18n.Text{Key: "xhs.extra.xsec_token.title", Literal: "xsec_token"}},
	{Key: "xiaohongshu.xsec_source", Scope: "publication", Type: "string", Default: "pc_feed", Title: i18n.Text{Key: "xhs.extra.xsec_source.title", Literal: "xsec_source"}},
	{Key: "xiaohongshu.note_type", Scope: "publication", Type: "string", Default: "normal", Enum: []any{"normal", "video"}, Title: i18n.Text{Key: "xhs.extra.note_type.title", Literal: "Note Type"}},
	{Key: "xiaohongshu.is_private", Scope: "publication", Type: "boolean", Default: false, Title: i18n.Text{Key: "xhs.extra.is_private.title", Literal: "Private / Draft Note"}},
	{Key: "xiaohongshu.draft_mode", Scope: "draft", Type: "string", Default: "private_note", Title: i18n.Text{Key: "xhs.extra.draft_mode.title", Literal: "Draft Storage Mode"}},
	{Key: "xiaohongshu.topics", Scope: "publication", Type: "array", Title: i18n.Text{Key: "xhs.extra.topics.title", Literal: "Topics"}},
	{Key: "xiaohongshu.search_sort", Scope: "event", Type: "string", Default: "general", Enum: []any{"general", "time_descending", "popularity_descending"}, Title: i18n.Text{Key: "xhs.extra.search_sort.title", Literal: "Search Sort"}},
	{Key: "xiaohongshu.search_note_type", Scope: "event", Type: "string", Default: "all", Enum: []any{"all", "video", "normal"}, Title: i18n.Text{Key: "xhs.extra.search_note_type.title", Literal: "Search Note Type"}},
	{Key: "xiaohongshu.feed_category", Scope: "event", Type: "string", Default: "homefeed_recommend", Title: i18n.Text{Key: "xhs.extra.feed_category.title", Literal: "Home Feed Category"}},
	{Key: "xiaohongshu.use_data_gateway", Scope: "event", Type: "boolean", Default: false, Title: i18n.Text{Key: "xhs.extra.use_data_gateway.title", Literal: "Use Data Gateway"}},
}

// StaticCaps returns the 29 canonical capabilities declared by xiaohongshu.personal_web
// across runtime.private_web and 9 optional ports.
func StaticCaps() capability.Set {
	return capability.NewSet(
		capability.RuntimePrivateWeb,
		// AuthPort (#1)
		capability.AuthQR,
		capability.AuthCode,
		// DirectoryPort (#3)
		capability.DirectoryTargets,
		capability.DirectoryContacts,
		capability.DirectorySync,
		// PublishingPort (#5)
		capability.PublishImage,
		capability.PublishGallery,
		capability.PublishVideo,
		capability.PublishDraft,
		capability.PublishSchedule,
		capability.PublishDelete,
		// EngagementPort (#6)
		capability.EngageCommentsRead,
		capability.EngageCommentsReply,
		capability.EngageCommentsDelete,
		capability.EngageCommentsPin,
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
		capability.AuthQR,
		capability.AuthCode,
		capability.DirectoryContacts,
		capability.EngageCommentsRead,
		capability.MediaDownload,
		capability.AnalyticsContent,
		capability.FeedRead,
		capability.SubscriptionRead,
		capability.SubscriptionWrite,
	)
}

// FactoryOption customizes a xiaohongshu.personal_web Factory.
type FactoryOption func(*Factory)

// WithHTTPClient injects a custom *http.Client for live HTTP calls.
func WithHTTPClient(client *http.Client) FactoryOption {
	return func(f *Factory) {
		if client != nil {
			f.httpClient = client
		}
	}
}

// WithTransport injects a custom Transport (useful for tests).
func WithTransport(tr Transport) FactoryOption {
	return func(f *Factory) {
		f.transport = tr
	}
}

// WithSigner injects a custom RequestSigner (xhshow implementation).
func WithSigner(signer RequestSigner) FactoryOption {
	return func(f *Factory) {
		f.signer = signer
	}
}

// Factory implements provider.ProviderFactory for xiaohongshu.personal_web.
type Factory struct {
	httpClient *http.Client
	transport  Transport
	signer     RequestSigner
}

var _ provider.ProviderFactory = (*Factory)(nil)

// NewFactory creates a ProviderFactory for xiaohongshu.personal_web.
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
		DisplayName:   "Xiaohongshu Personal Web (Private Protocol)",
		Description:   "Pure-Go Xiaohongshu Web & Creator Center adapter with xhshow XYS_/XYW_/x-s-common/x-rap-param signing and optional rnote.dev data gateway fallback",
		Version:       "1.0.0",
		StaticCaps:    StaticCaps(),
		ConfigSchema:  slices.Clone(configSchema),
		ExtraSchemas:  slices.Clone(extraSchemas),
	}
}

// NewDriver constructs a xiaohongshu.personal_web AccountDriver.
func (f *Factory) NewDriver(ctx context.Context, cfg provider.AccountConfig, host provider.HostServices) (provider.AccountDriver, error) {
	if ctx != nil && ctx.Err() != nil {
		return nil, wrapTransportError("new driver", ctx.Err())
	}
	parsed := parseConfig(cfg.Config)
	tr := f.transport
	if tr == nil {
		if parsed.UseInMemoryTransport {
			tr = NewMemoryTransport(host.Now)
		} else {
			tr = NewHTTPTransport(parsed, f.httpClient, f.signer, host.Now)
		}
	}
	return newDriver(f.Descriptor(), cfg, parsed, host, tr), nil
}
