package xiaohongshupersonal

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

const maxXiaohongshuMediaBytes = 64 << 20

var configSchema = json.RawMessage(`{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "type": "object",
  "properties": {
    "cookie": {"type": "string", "title": "Cookie", "secret": true, "description": "Full Xiaohongshu Web Cookie header"},
    "a1": {"type": "string", "title": "a1 Cookie", "description": "Device identifier cookie (52 chars)"},
    "web_session": {"type": "string", "title": "web_session", "secret": true, "description": "Authenticated web_session cookie"},
    "b1": {"type": "string", "title": "b1 Fingerprint", "description": "Optional browser-captured b1 fingerprint for x-s-common"},
    "web_ssk": {"type": "string", "title": "webSsk Session Key", "secret": true, "description": "Optional decrypted X25519 session signing key (base64)"},
    "user_id": {"type": "string", "title": "User ID", "description": "Optional Xiaohongshu user_id (auto-populated after login)"},
    "sign_format": {"type": "string", "title": "Signature Format", "enum": ["auto", "xys", "xyw"], "default": "auto"},
    "user_agent": {"type": "string", "title": "User-Agent"},
    "sdk_version": {"type": "string", "title": "XHS Sign SDK Version", "default": "4.4.3"},
    "web_build": {"type": "string", "title": "XHS Web Build Version", "default": "6.57.6"},
    "auth_poll_interval_ms": {"type": "integer", "title": "QR Poll Interval (ms)", "default": 2000},
    "max_qr_refreshes": {"type": "integer", "title": "Max QR Auto-Refreshes", "default": 3},
    "api_base_url": {"type": "string", "title": "Edith API Base URL", "default": "https://edith.xiaohongshu.com"},
    "web_base_url": {"type": "string", "title": "Web Base URL", "default": "https://www.xiaohongshu.com"},
    "sec_base_url": {"type": "string", "title": "Security Base URL", "default": "https://as.xiaohongshu.com"},
    "creator_base_url": {"type": "string", "title": "Creator API Base URL", "default": "https://creator.xiaohongshu.com"},
    "upload_base_url": {"type": "string", "title": "Upload Base URL", "default": "https://ros-upload.xiaohongshu.com"},
    "data_gateway_url": {"type": "string", "title": "Data Gateway URL", "description": "Optional rnote.dev-compatible API base URL fallback (e.g. https://rnote.dev/api/v2)"},
    "data_gateway_api_key": {"type": "string", "title": "Data Gateway API Key", "secret": true}
  }
}`)

var authMethods = []provider.AuthMethodSpec{
	{
		Method:      domain.AuthMethodQR,
		Default:     true,
		Title:       i18n.Text{Key: "xhs.auth.qr.title", Literal: "Xiaohongshu Web QR Login"},
		Description: i18n.Text{Key: "xhs.auth.qr.desc", Literal: "Scan QR code in the Xiaohongshu mobile app with automatic background polling and renewal"},
		Fields: []provider.AuthFieldSpec{
			{Key: "auth_poll_interval_ms", Stage: provider.AuthFieldStageStart, Title: i18n.Text{Key: "xhs.auth.poll_ms", Literal: "Poll Interval (ms)"}},
			{Key: "max_qr_refreshes", Stage: provider.AuthFieldStageStart, Title: i18n.Text{Key: "xhs.auth.max_refresh", Literal: "Max Auto-Refreshes"}},
		},
	},
	{
		Method:      domain.AuthMethodCode,
		Title:       i18n.Text{Key: "xhs.auth.code.title", Literal: "SMS Verification Code"},
		Description: i18n.Text{Key: "xhs.auth.code.desc", Literal: "Request an SMS OTP code for a mainland China phone number"},
		Fields: []provider.AuthFieldSpec{
			{Key: "phone", Stage: provider.AuthFieldStageStart, Required: true, Title: i18n.Text{Key: "xhs.auth.phone", Literal: "Phone Number"}},
			{Key: "code", Stage: provider.AuthFieldStageSubmit, Required: true, Secret: true, Title: i18n.Text{Key: "xhs.auth.sms_code", Literal: "SMS Code"}},
		},
	},
	{
		Method:      domain.AuthMethodTicket,
		Title:       i18n.Text{Key: "xhs.auth.ticket.title", Literal: "Browser Cookie / Ticket"},
		Description: i18n.Text{Key: "xhs.auth.ticket.desc", Literal: "Directly inject a logged-in Cookie header or web_session with optional a1/b1/web_ssk values"},
		Fields: []provider.AuthFieldSpec{
			{Key: "cookie", Stage: provider.AuthFieldStageSubmit, Secret: true, Title: i18n.Text{Key: "xhs.auth.cookie", Literal: "Cookie Header"}},
			{Key: "web_session", Stage: provider.AuthFieldStageSubmit, Secret: true, Title: i18n.Text{Key: "xhs.auth.web_session", Literal: "web_session"}},
			{Key: "a1", Stage: provider.AuthFieldStageSubmit, Title: i18n.Text{Key: "xhs.auth.a1", Literal: "a1 Device Cookie"}},
			{Key: "b1", Stage: provider.AuthFieldStageSubmit, Title: i18n.Text{Key: "xhs.auth.b1", Literal: "b1 Fingerprint"}},
			{Key: "web_ssk", Stage: provider.AuthFieldStageSubmit, Secret: true, Title: i18n.Text{Key: "xhs.auth.web_ssk", Literal: "webSsk Session Key"}},
		},
	},
}

var extraSchemas = []provider.ExtraSchema{
	{Key: "xiaohongshu.xsec_token", Scope: "publication", Type: "string", Title: i18n.Text{Key: "xhs.extra.xsec_token.title", Literal: "xsec_token"}},
	{Key: "xiaohongshu.xsec_token", Scope: "comment", Type: "string", Title: i18n.Text{Key: "xhs.extra.xsec_token.title", Literal: "xsec_token"}},
	{Key: "xiaohongshu.xsec_token", Scope: "entity", Type: "string", Title: i18n.Text{Key: "xhs.extra.xsec_token.title", Literal: "xsec_token"}},
	{Key: "xiaohongshu.xsec_source", Scope: "publication", Type: "string", Default: "pc_feed", Title: i18n.Text{Key: "xhs.extra.xsec_source.title", Literal: "xsec_source"}},
	{Key: "xiaohongshu.note_type", Scope: "publication", Type: "string", Default: "normal", Enum: []any{"normal", "video"}, Title: i18n.Text{Key: "xhs.extra.note_type.title", Literal: "Note Type"}},
	{Key: "xiaohongshu.is_private", Scope: "publication", Type: "boolean", Default: false, Title: i18n.Text{Key: "xhs.extra.is_private.title", Literal: "Private / Draft Note"}},
	{Key: "xiaohongshu.draft_mode", Scope: "draft", Type: "string", Default: "private_note", Title: i18n.Text{Key: "xhs.extra.draft_mode.title", Literal: "Draft Storage Mode"}},
	{Key: "xiaohongshu.note_id", Scope: "interaction", Type: "string", Title: i18n.Text{Key: "xhs.extra.note_id.title", Literal: "Parent Note ID"}},
	{Key: "xiaohongshu.note_id", Scope: "collection", Type: "string", Title: i18n.Text{Key: "xhs.extra.note_id.title", Literal: "Parent Note ID"}},
	{Key: "xiaohongshu.search_sort", Scope: "publication", Type: "string", Default: "general", Enum: []any{"general", "time_descending", "popularity_descending"}, Title: i18n.Text{Key: "xhs.extra.search_sort.title", Literal: "Search Sort"}},
	{Key: "xiaohongshu.search_note_type", Scope: "publication", Type: "string", Default: "all", Enum: []any{"all", "video", "normal"}, Title: i18n.Text{Key: "xhs.extra.search_note_type.title", Literal: "Search Note Type"}},
	{Key: "xiaohongshu.feed_category", Scope: "publication", Type: "string", Default: "homefeed_recommend", Title: i18n.Text{Key: "xhs.extra.feed_category.title", Literal: "Home Feed Category"}},
	{Key: "xiaohongshu.use_data_gateway", Scope: "publication", Type: "boolean", Default: false, Title: i18n.Text{Key: "xhs.extra.use_data_gateway.title", Literal: "Use Data Gateway"}},
	{Key: "xiaohongshu.media_url", Scope: "media", Type: "string", Title: i18n.Text{Key: "xhs.extra.media_url.title", Literal: "Xiaohongshu Media URL"}},
}

// StaticCaps returns the 32 canonical capabilities declared by xiaohongshu.personal_web
// across runtime.private_web and 9 real-protocol-backed domain ports.
func StaticCaps() capability.Set {
	return capability.NewSet(
		capability.RuntimePrivateWeb,
		// AuthPort
		capability.AuthQR,
		capability.AuthCode,
		capability.AuthTicket,
		// EntityPort
		capability.EntityReadSelf,
		capability.EntityReadUser,
		capability.EntitySync,
		capability.EntityWriteSelf,
		// RelationPort
		capability.RelationReadFollow,
		capability.RelationActUser,
		// ContentPort
		capability.ContentRead,
		capability.ContentSearch,
		capability.CommentRead,
		capability.PublishImage,
		capability.PublishGallery,
		capability.PublishVideo,
		capability.PublishRemoteSchedule,
		capability.CommentWrite,
		// RemoteDraftPort
		capability.PublishRemoteDraft,
		// InteractionPort
		capability.ReactPublication,
		capability.ReactComment,
		capability.PinPublication,
		capability.PinComment,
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
	)
}

func gatewayReadOnlyCaps() capability.Set {
	return capability.NewSet(
		capability.RuntimePrivateWeb,
		capability.AuthQR,
		capability.AuthCode,
		capability.AuthTicket,
		capability.EntityReadUser,
		capability.ContentRead,
		capability.ContentSearch,
		capability.CommentRead,
		capability.MediaDownload,
		capability.InsightMetricsContent,
	)
}

// FactoryOption customizes a xiaohongshu.personal_web Factory.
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

// WithSigner injects a custom RequestSigner (xhshow implementation).
func WithSigner(signer RequestSigner) FactoryOption {
	return func(f *Factory) {
		f.signer = signer
	}
}

// WithWebSecTigaFunc overrides the default sandboxed goja evaluator used to
// solve /api/sec/v1/scripting websectiga challenges during cold-start QR login.
func WithWebSecTigaFunc(fn WebSecTigaFunc) FactoryOption {
	return func(f *Factory) {
		f.webSecTigaFn = fn
	}
}

// Factory implements provider.ProviderFactory for xiaohongshu.personal_web.
type Factory struct {
	httpClient   *http.Client
	customHTTP   bool
	signer       RequestSigner
	webSecTigaFn WebSecTigaFunc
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

// Descriptor returns static metadata, capabilities, MediaPolicy, ConfigSchema, and ExtraSchemas.
func (f *Factory) Descriptor() provider.ProviderDescriptor {
	return provider.ProviderDescriptor{
		Type:          ProviderType,
		Platform:      Platform,
		AccessChannel: provider.AccessChannelPrivate,
		AccountKind:   provider.AccountKindPersonal,
		DisplayName:   "Xiaohongshu Personal Web (Private Protocol)",
		Description:   "Pure-Go Xiaohongshu Web & Creator Center adapter with 3-tier MNS signing, X25519 webSsk handshake, sandboxed goja websectiga, DES-ECB webprofile, and optional rnote.dev data gateway fallback",
		Version:       "2.0.0",
		StaticCaps:    StaticCaps(),
		AuthMethods:   slices.Clone(authMethods),
		MediaPolicy: provider.MediaPolicy{
			AutoPreUpload:  true,
			FetchRemoteURL: true,
			MaxUploadBytes: maxXiaohongshuMediaBytes,
		},
		ConfigSchema: slices.Clone(configSchema),
		ExtraSchemas: slices.Clone(extraSchemas),
	}
}

// NewDriver constructs a xiaohongshu.personal_web AccountDriver.
func (f *Factory) NewDriver(ctx context.Context, cfg provider.AccountConfig, host provider.HostServices) (provider.AccountDriver, error) {
	if ctx != nil && ctx.Err() != nil {
		return nil, wrapTransportError("new driver", ctx.Err())
	}
	parsed := parseConfig(cfg.Config)
	client := f.httpClient
	if client == nil {
		client = providerkit.NewHTTPClient(30 * time.Second)
	}
	tr := NewHTTPTransport(parsed, client, f.signer, host.Now)
	tr.customHTTP = f.customHTTP
	if f.webSecTigaFn != nil {
		tr.SetWebSecTigaFunc(f.webSecTigaFn)
	}
	return newDriver(f.Descriptor(), cfg, parsed, host, tr), nil
}
