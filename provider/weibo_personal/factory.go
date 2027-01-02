package weibopersonal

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
		Method:      domain.AuthMethodQR,
		Default:     true,
		Title:       i18n.Text{Key: "weibo.auth.qr.title", Literal: "Weibo Web QR Login"},
		Description: i18n.Text{Key: "weibo.auth.qr.desc", Literal: "Scan QR code with the Weibo app via Sina SSO with auto-renewal, cross-domain cookie exchange, and XSRF-TOKEN capture"},
		Fields: []provider.AuthFieldSpec{
			{Key: "auth_poll_interval_ms", Stage: provider.AuthFieldStageStart, Title: i18n.Text{Key: "weibo.auth.poll_ms", Literal: "Poll Interval (ms)"}},
			{Key: "max_qr_refreshes", Stage: provider.AuthFieldStageStart, Title: i18n.Text{Key: "weibo.auth.max_refresh", Literal: "Max Auto-Refreshes"}},
		},
	},
	{
		Method:      domain.AuthMethodTicket,
		Title:       i18n.Text{Key: "weibo.auth.ticket.title", Literal: "Browser Cookie / Ticket"},
		Description: i18n.Text{Key: "weibo.auth.ticket.desc", Literal: "Submit a logged-in weibo.com Cookie header containing SUB (and recommended SUBP, XSRF-TOKEN)"},
		Fields: []provider.AuthFieldSpec{
			{Key: "cookie", Stage: provider.AuthFieldStageSubmit, Required: true, Secret: true, Title: i18n.Text{Key: "weibo.auth.cookie", Literal: "Cookie Header"}},
			{Key: "uid", Stage: provider.AuthFieldStageSubmit, Title: i18n.Text{Key: "weibo.auth.uid", Literal: "Weibo UID"}},
			{Key: "xsrf_token", Stage: provider.AuthFieldStageSubmit, Secret: true, Title: i18n.Text{Key: "weibo.auth.xsrf_token", Literal: "XSRF-TOKEN"}},
		},
	},
}

var configSchema = json.RawMessage(`{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "type": "object",
  "properties": {
    "cookie": {"type": "string", "title": "Cookie", "secret": true, "description": "Full logged-in weibo.com Cookie header (must include SUB; SUBP and XSRF-TOKEN recommended). Optional when using QR login."},
    "uid": {"type": "string", "title": "Weibo UID", "description": "Optional numeric Weibo user ID (auto-detected after login)"},
    "xsrf_token": {"type": "string", "title": "XSRF-TOKEN", "secret": true, "description": "Optional X-XSRF-TOKEN value (auto-extracted from Cookie or SSO login)"},
    "dm_poll_interval_seconds": {"type": "integer", "title": "WebIM Poll Interval (seconds)", "default": 15, "description": "Inbound WebIM direct-message and group-chat polling interval in seconds (0 disables polling)"},
    "keepalive_interval_seconds": {"type": "integer", "title": "Session Keepalive Interval (seconds)", "default": 1800, "description": "Rolling-session keepalive interval in seconds to prevent 24h WebIM expiry (0 disables keepalive)"},
    "auth_poll_interval_ms": {"type": "integer", "title": "QR Poll Interval (ms)", "default": 2000},
    "max_qr_refreshes": {"type": "integer", "title": "Max QR Auto-Refreshes", "default": 3},
    "user_agent": {"type": "string", "title": "User-Agent"},
    "api_base_url": {"type": "string", "title": "API Base URL", "default": "https://weibo.com"},
    "sso_base_url": {"type": "string", "title": "SSO Base URL", "default": "https://passport.weibo.com"},
    "im_base_url": {"type": "string", "title": "WebIM Base URL", "default": "https://api.weibo.com"},
    "upload_base_url": {"type": "string", "title": "Upload Base URL", "default": "https://picupload.weibo.com"}
  }
}`)

var extraSchemas = []provider.ExtraSchema{
	{Key: "weibo.uid", Scope: "entity", Type: "string", Title: i18n.Text{Key: "weibo.extra.uid.title", Literal: "Weibo UID"}},
	{Key: "weibo.followers_count", Scope: "entity", Type: "integer", Title: i18n.Text{Key: "weibo.extra.followers_count.title", Literal: "Followers Count"}},
	{Key: "weibo.friends_count", Scope: "entity", Type: "integer", Title: i18n.Text{Key: "weibo.extra.friends_count.title", Literal: "Following Count"}},
	{Key: "weibo.statuses_count", Scope: "entity", Type: "integer", Title: i18n.Text{Key: "weibo.extra.statuses_count.title", Literal: "Statuses Count"}},
	{Key: "weibo.verified", Scope: "entity", Type: "boolean", Title: i18n.Text{Key: "weibo.extra.verified.title", Literal: "Verified User"}},
	{Key: "weibo.like_count", Scope: "publication", Type: "integer", Title: i18n.Text{Key: "weibo.extra.like_count.title", Literal: "Like Count"}},
	{Key: "weibo.comment_count", Scope: "publication", Type: "integer", Title: i18n.Text{Key: "weibo.extra.comment_count.title", Literal: "Comment Count"}},
	{Key: "weibo.repost_count", Scope: "publication", Type: "integer", Title: i18n.Text{Key: "weibo.extra.repost_count.title", Literal: "Repost Count"}},
	{Key: "weibo.mblogid", Scope: "publication", Type: "string", Title: i18n.Text{Key: "weibo.extra.mblogid.title", Literal: "Mblog ID"}},
	{Key: "weibo.visibility", Scope: "publication", Type: "integer", Default: 0, Title: i18n.Text{Key: "weibo.extra.visibility.title", Literal: "Post Visibility"}},
	{Key: "weibo.group_name", Scope: "event", Type: "string", Title: i18n.Text{Key: "weibo.extra.group_name.title", Literal: "Group Chat Name"}},
}

// StaticCaps returns the 32 canonical capabilities declared by weibo.personal_web
// across runtime.private_web and 9 real-protocol-backed domain ports.
func StaticCaps() capability.Set {
	return capability.NewSet(
		capability.RuntimePrivateWeb,
		// AuthPort
		capability.AuthQR,
		capability.AuthTicket,
		// EntityPort
		capability.EntityReadSelf,
		capability.EntityReadUser,
		capability.EntityReadConversation,
		capability.EntityReadRoom,
		capability.EntitySync,
		// RelationPort
		capability.RelationReadFollow,
		capability.RelationReadFriend,
		capability.RelationActUser,
		// MessagingPort (WebIM 1-on-1 DMs & group chats)
		capability.MessagingHistory,
		capability.MessagingMarkRead,
		capability.MessagingSend,
		// ContentPort
		capability.ContentRead,
		capability.ContentSearch,
		capability.CommentRead,
		capability.PublishText,
		capability.PublishImage,
		capability.PublishGallery,
		capability.CommentWrite,
		// InteractionPort
		capability.ReactPublication,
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
		capability.InsightMetricsEntity,
		capability.InsightMetricsContent,
	)
}

// FactoryOption customizes a weibo.personal_web Factory.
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

// Factory implements provider.ProviderFactory for weibo.personal_web.
type Factory struct {
	httpClient *http.Client
	customHTTP bool
}

var _ provider.ProviderFactory = (*Factory)(nil)

// NewFactory creates a ProviderFactory for weibo.personal_web.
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
		DisplayName:   "Weibo Personal Web (Private Protocol)",
		Description:   "Pure-Go Sina Weibo Web & WebIM adapter with SSO QR login, 1-on-1 DM and group chat messaging, inbound polling, and rolling-session keepalive",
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

// NewDriver constructs a weibo.personal_web AccountDriver.
func (f *Factory) NewDriver(ctx context.Context, cfg provider.AccountConfig, host provider.HostServices) (provider.AccountDriver, error) {
	if ctx != nil && ctx.Err() != nil {
		return nil, providerkit.MapTransportError(ctx.Err())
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
