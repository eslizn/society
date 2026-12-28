package douyinpersonal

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

var webConfigSchema = json.RawMessage(`{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "type": "object",
  "properties": {
    "cookie": {"type": "string", "title": "Cookie", "secret": true, "description": "Full www.douyin.com Cookie header string"},
    "ms_token": {"type": "string", "title": "msToken", "secret": true, "description": "Douyin msToken parameter"},
    "ttwid": {"type": "string", "title": "ttwid", "description": "Douyin ttwid cookie value"},
    "web_id": {"type": "string", "title": "Web ID", "description": "Douyin user_unique_id / webid"},
    "user_agent": {"type": "string", "title": "User-Agent", "description": "Browser User-Agent used in headers and a_bogus signing"},
    "sec_uid": {"type": "string", "title": "Self SecUID", "description": "Authenticated user sec_uid for favorites and following queries"},
    "bd_ticket_guard_client_data": {"type": "string", "title": "bd-ticket-guard-client-data", "secret": true, "description": "Optional bd-ticket-guard-client-data header for high-risk write endpoints"},
    "bd_ticket_guard_ree_public_key": {"type": "string", "title": "bd-ticket-guard-ree-public-key", "description": "Optional bd-ticket-guard REE public key header"},
    "session_dtrait": {"type": "string", "title": "x-tt-session-dtrait", "secret": true, "description": "Optional x-tt-session-dtrait header for write endpoints"},
    "watch_users": {"type": "array", "items": {"type": "string"}, "title": "Watched Users", "description": "Creator sec_uid values polled for new aweme publications"},
    "poll_interval_seconds": {"type": "integer", "title": "Poll Interval (seconds)", "default": 0, "minimum": 0},
    "api_base_url": {"type": "string", "title": "Web API Base URL", "default": "https://www.douyin.com"},
    "creator_base_url": {"type": "string", "title": "Creator API Base URL", "default": "https://creator.douyin.com"},
    "passport_base_url": {"type": "string", "title": "Passport Base URL", "default": "https://sso.douyin.com"},
    "im_base_url": {"type": "string", "title": "IM API Base URL", "default": "https://imapi.snssdk.com"},
    "imagex_base_url": {"type": "string", "title": "ImageX Base URL", "default": "https://imagex.bytedanceapi.com"},
    "vod_base_url": {"type": "string", "title": "VOD Base URL", "default": "https://vod.bytedanceapi.com"},
    "use_in_memory_transport": {"type": "boolean", "title": "Use In-Memory Transport", "default": false}
  }
}`)

var webExtraSchemas = []provider.ExtraSchema{
	{
		Key:     "douyin.visibility",
		Scope:   "publication",
		Type:    "string",
		Default: "public",
		Enum:    []any{"public", "friends", "private"},
		Title:   i18n.Text{Key: "douyin.extra.visibility.title", Literal: "Visibility"},
	},
	{
		Key:     "douyin.feed_source",
		Scope:   "event",
		Type:    "string",
		Default: "recommend",
		Enum:    []any{"recommend", "user_post", "search"},
		Title:   i18n.Text{Key: "douyin.extra.feed_source.title", Literal: "Feed Source"},
	},
	{
		Key:     "douyin.search_sort",
		Scope:   "event",
		Type:    "string",
		Default: "0",
		Enum:    []any{"0", "1", "2"},
		Title:   i18n.Text{Key: "douyin.extra.search_sort.title", Literal: "Search Sort Type"},
	},
	{
		Key:     "douyin.publish_time",
		Scope:   "event",
		Type:    "string",
		Default: "0",
		Enum:    []any{"0", "1", "7", "182"},
		Title:   i18n.Text{Key: "douyin.extra.publish_time.title", Literal: "Search Publish Time Window (days)"},
	},
	{
		Key:   "douyin.collect_folder_id",
		Scope: "event",
		Type:  "string",
		Title: i18n.Text{Key: "douyin.extra.collect_folder_id.title", Literal: "Collection Folder ID"},
	},
	{
		Key:   "douyin.share_aweme_id",
		Scope: "message",
		Type:  "string",
		Title: i18n.Text{Key: "douyin.extra.share_aweme_id.title", Literal: "Shared Aweme ID"},
	},
}

// StaticCaps returns the 33 canonical capabilities statically declared by douyin.personal_web
// across runtime.private_web and 10 optional ports.
func StaticCaps() capability.Set {
	return capability.NewSet(
		capability.RuntimePrivateWeb,
		// AuthPort (#1)
		capability.AuthQR,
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

// FactoryOption configures a douyin.personal_web Factory.
type FactoryOption func(*Factory)

// WithHTTPClient injects a custom *http.Client for douyin.personal_web HTTP calls.
func WithHTTPClient(client *http.Client) FactoryOption {
	return func(f *Factory) {
		if client != nil {
			f.httpClient = client
		}
	}
}

// WithTransport injects a custom WebTransport (useful for tests).
func WithTransport(tr WebTransport) FactoryOption {
	return func(f *Factory) {
		f.transport = tr
	}
}

// WithSigner injects a custom RequestSigner (a_bogus / X-Bogus).
func WithSigner(signer RequestSigner) FactoryOption {
	return func(f *Factory) {
		f.signer = signer
	}
}

// Factory implements provider.ProviderFactory for douyin.personal_web.
type Factory struct {
	httpClient *http.Client
	transport  WebTransport
	signer     RequestSigner
}

var _ provider.ProviderFactory = (*Factory)(nil)

// NewFactory creates a ProviderFactory for douyin.personal_web.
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
		DisplayName:   "Douyin Personal Web (Private Protocol)",
		Description:   "Pure-Go Douyin Web & Creator Center adapter with SM3, a_bogus, X-Bogus, and Volcengine ImageX/VOD SigV4 signing",
		Version:       "1.0.0",
		StaticCaps:    StaticCaps(),
		ConfigSchema:  slices.Clone(webConfigSchema),
		ExtraSchemas:  slices.Clone(webExtraSchemas),
	}
}

// NewDriver constructs a douyin.personal_web AccountDriver.
func (f *Factory) NewDriver(ctx context.Context, cfg provider.AccountConfig, host provider.HostServices) (provider.AccountDriver, error) {
	if ctx != nil && ctx.Err() != nil {
		return nil, domain.WrapError(domain.ErrUpstreamTemporary, ctx.Err().Error(), domain.WithRetryable(true, 0))
	}
	parsed := parseWebConfig(cfg.Config)
	tr := f.transport
	if tr == nil {
		if parsed.UseInMemoryTransport {
			tr = NewMemoryWebTransport(host.Now)
		} else {
			tr = NewHTTPWebTransport(parsed, f.httpClient, f.signer, host.Now)
		}
	}
	return newDriver(f.Descriptor(), cfg, parsed, host, tr), nil
}
