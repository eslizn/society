package douyinpersonal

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

const maxDouyinMediaBytes = 64 << 20

var webConfigSchema = json.RawMessage(`{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "type": "object",
  "properties": {
    "cookie": {"type": "string", "title": "Cookie", "secret": true, "description": "Full www.douyin.com Cookie header string"},
    "ms_token": {"type": "string", "title": "msToken", "secret": true},
    "ttwid": {"type": "string", "title": "ttwid"},
    "web_id": {"type": "string", "title": "Web ID"},
    "user_agent": {"type": "string", "title": "User-Agent"},
    "sec_uid": {"type": "string", "title": "Self SecUID"},
    "auth_poll_interval_ms": {"type": "integer", "title": "QR Poll Interval (ms)", "default": 2000},
    "max_qr_refreshes": {"type": "integer", "title": "Max QR Auto-Refreshes", "default": 3},
    "bd_ticket_guard_client_data": {"type": "string", "title": "bd-ticket-guard-client-data", "secret": true},
    "bd_ticket_guard_ree_public_key": {"type": "string", "title": "bd-ticket-guard-ree-public-key"},
    "session_dtrait": {"type": "string", "title": "x-tt-session-dtrait", "secret": true},
    "api_base_url": {"type": "string", "title": "Web API Base URL", "default": "https://www.douyin.com"},
    "creator_base_url": {"type": "string", "title": "Creator API Base URL", "default": "https://creator.douyin.com"},
    "passport_base_url": {"type": "string", "title": "Passport Base URL", "default": "https://sso.douyin.com"},
    "im_base_url": {"type": "string", "title": "IM API Base URL", "default": "https://imapi.snssdk.com"},
    "imagex_base_url": {"type": "string", "title": "ImageX Base URL", "default": "https://imagex.bytedanceapi.com"},
    "vod_base_url": {"type": "string", "title": "VOD Base URL", "default": "https://vod.bytedanceapi.com"}
  }
}`)

var webAuthMethods = []provider.AuthMethodSpec{
	{
		Method:      domain.AuthMethodQR,
		Default:     true,
		Title:       i18n.Text{Key: "douyin.auth.qr.title", Literal: "Douyin Web QR Login"},
		Description: i18n.Text{Key: "douyin.auth.qr.desc", Literal: "Scan QR code in the Douyin app with background polling, auto-renewal, and safe SSO cookie capture"},
		Fields: []provider.AuthFieldSpec{
			{Key: "auth_poll_interval_ms", Stage: provider.AuthFieldStageStart, Title: i18n.Text{Key: "douyin.auth.poll_ms", Literal: "Poll Interval (ms)"}},
			{Key: "max_qr_refreshes", Stage: provider.AuthFieldStageStart, Title: i18n.Text{Key: "douyin.auth.max_refresh", Literal: "Max Auto-Refreshes"}},
		},
	},
	{
		Method:      domain.AuthMethodTicket,
		Title:       i18n.Text{Key: "douyin.auth.ticket.title", Literal: "Browser Cookie / Ticket"},
		Description: i18n.Text{Key: "douyin.auth.ticket.desc", Literal: "Directly inject a logged-in www.douyin.com Cookie header and optional anti-forgery ticket fields"},
		Fields: []provider.AuthFieldSpec{
			{Key: "cookie", Stage: provider.AuthFieldStageSubmit, Required: true, Secret: true, Title: i18n.Text{Key: "douyin.auth.cookie", Literal: "Cookie Header"}},
			{Key: "ms_token", Stage: provider.AuthFieldStageSubmit, Secret: true, Title: i18n.Text{Key: "douyin.auth.ms_token", Literal: "msToken"}},
			{Key: "ttwid", Stage: provider.AuthFieldStageSubmit, Title: i18n.Text{Key: "douyin.auth.ttwid", Literal: "ttwid"}},
			{Key: "web_id", Stage: provider.AuthFieldStageSubmit, Title: i18n.Text{Key: "douyin.auth.web_id", Literal: "Web ID"}},
			{Key: "sec_uid", Stage: provider.AuthFieldStageSubmit, Title: i18n.Text{Key: "douyin.auth.sec_uid", Literal: "SecUID"}},
		},
	},
}

var webExtraSchemas = []provider.ExtraSchema{
	{Key: "douyin.visibility", Scope: "publication", Type: "string", Default: "public", Enum: []any{"public", "friends", "private"}, Title: i18n.Text{Key: "douyin.extra.visibility.title", Literal: "Visibility"}},
	{Key: "douyin.visibility", Scope: "draft", Type: "string", Default: "public", Enum: []any{"public", "friends", "private"}, Title: i18n.Text{Key: "douyin.extra.visibility.title", Literal: "Visibility"}},
	{Key: "douyin.feed_source", Scope: "publication", Type: "string", Default: "recommend", Enum: []any{"recommend", "user_post", "search"}, Title: i18n.Text{Key: "douyin.extra.feed_source.title", Literal: "Feed Source"}},
	{Key: "douyin.search_sort", Scope: "publication", Type: "string", Default: "0", Enum: []any{"0", "1", "2"}, Title: i18n.Text{Key: "douyin.extra.search_sort.title", Literal: "Search Sort Type"}},
	{Key: "douyin.publish_time", Scope: "publication", Type: "string", Default: "0", Enum: []any{"0", "1", "7", "182"}, Title: i18n.Text{Key: "douyin.extra.publish_time.title", Literal: "Search Publish Time Window (days)"}},
	{Key: "douyin.collect_folder_id", Scope: "collection", Type: "string", Title: i18n.Text{Key: "douyin.extra.collect_folder_id.title", Literal: "Collection Folder ID"}},
	{Key: "douyin.share_aweme_id", Scope: "message", Type: "string", Title: i18n.Text{Key: "douyin.extra.share_aweme_id.title", Literal: "Shared Aweme ID"}},
	{Key: "douyin.media_uri", Scope: "media", Type: "string", Title: i18n.Text{Key: "douyin.extra.media_uri.title", Literal: "Douyin Media URI"}},
	{Key: "douyin.media_url", Scope: "media", Type: "string", Title: i18n.Text{Key: "douyin.extra.media_url.title", Literal: "Douyin Media URL"}},
}

// StaticCaps returns the canonical capability set for douyin.personal_web across 11 ports.
func StaticCaps() capability.Set {
	return capability.NewSet(
		capability.RuntimePrivateWeb,
		capability.AuthQR,
		capability.AuthTicket,
		capability.EntityReadSelf,
		capability.EntityReadUser,
		capability.EntityReadConversation,
		capability.EntitySync,
		capability.EntityWriteSelf,
		capability.RelationReadFollow,
		capability.RelationActUser,
		capability.MessagingHistory,
		capability.MessagingMarkRead,
		capability.MessagingSend,
		capability.ContentRead,
		capability.ContentSearch,
		capability.CommentRead,
		capability.PublishImage,
		capability.PublishGallery,
		capability.PublishVideo,
		capability.PublishRemoteSchedule,
		capability.PublishRemoteDraft,
		capability.CommentWrite,
		capability.ReactPublication,
		capability.ReactComment,
		capability.PinPublication,
		capability.PinComment,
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
	)
}

// FactoryOption configures a douyin.personal_web Factory.
type FactoryOption func(*Factory)

// WithHTTPClient injects a custom *http.Client for douyin.personal_web HTTP calls.
func WithHTTPClient(client *http.Client) FactoryOption {
	return func(f *Factory) {
		if client != nil {
			f.httpClient = client
			f.customHTTP = true
		}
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
	customHTTP bool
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

// Descriptor returns static metadata, capabilities, MediaPolicy, ConfigSchema, and ExtraSchemas.
func (f *Factory) Descriptor() provider.ProviderDescriptor {
	return provider.ProviderDescriptor{
		Type:          ProviderType,
		Platform:      Platform,
		AccessChannel: provider.AccessChannelPrivate,
		AccountKind:   provider.AccountKindPersonal,
		DisplayName:   "Douyin Personal Web (Private Protocol)",
		Description:   "Pure-Go Douyin Web & Creator Center adapter with SM3, a_bogus, X-Bogus, and Volcengine ImageX/VOD SigV4 signing",
		Version:       "2.0.0",
		StaticCaps:    StaticCaps(),
		AuthMethods:   slices.Clone(webAuthMethods),
		MediaPolicy: provider.MediaPolicy{
			AutoPreUpload:    true,
			FetchRemoteURL:   true,
			ReusableMediaTTL: 0,
			MaxUploadBytes:   maxDouyinMediaBytes,
		},
		ConfigSchema: slices.Clone(webConfigSchema),
		ExtraSchemas: slices.Clone(webExtraSchemas),
	}
}

// NewDriver constructs a douyin.personal_web AccountDriver.
func (f *Factory) NewDriver(ctx context.Context, cfg provider.AccountConfig, host provider.HostServices) (provider.AccountDriver, error) {
	if ctx != nil && ctx.Err() != nil {
		return nil, providerkit.MapTransportError(ctx.Err())
	}
	parsed := parseWebConfig(cfg.Config)
	client := f.httpClient
	if client == nil {
		client = providerkit.NewHTTPClient(30 * time.Second)
	}
	tr := NewHTTPWebTransport(parsed, client, f.signer, host.Now)
	tr.customHTTP = f.customHTTP
	return newDriver(f.Descriptor(), cfg, parsed, host, tr), nil
}
