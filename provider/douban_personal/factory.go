package doubanpersonal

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

const maxDoubanMediaBytes = 20 << 20

var configSchema = json.RawMessage(`{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "type": "object",
  "properties": {
    "cookie": {"type": "string", "title": "Cookie", "secret": true, "description": "Full Douban Web Cookie header (bid, dbcl2, ck)"},
    "dbcl2": {"type": "string", "title": "dbcl2 Cookie", "secret": true, "description": "Authenticated Douban dbcl2 session token (<user_id>:<token>)"},
    "ck": {"type": "string", "title": "ck CSRF Token", "secret": true, "description": "Optional 4-char Douban CSRF token (auto-fetched from /mine/ if omitted)"},
    "bid": {"type": "string", "title": "bid Device Cookie", "description": "Optional 11-char device identifier cookie (auto-generated if empty)"},
    "uid": {"type": "string", "title": "User ID / Handle", "description": "Optional numeric user ID or profile slug"},
    "allow_anonymous_fallback": {"type": "boolean", "title": "Allow Anonymous Read-Only Fallback", "default": true},
    "user_agent": {"type": "string", "title": "Desktop User-Agent"},
    "mobile_user_agent": {"type": "string", "title": "Mobile User-Agent"},
    "frodo_user_agent": {"type": "string", "title": "Frodo Client User-Agent"},
    "frodo_api_key": {"type": "string", "title": "Frodo API Key"},
    "frodo_api_secret": {"type": "string", "title": "Frodo API Secret", "secret": true},
    "auth_poll_interval_ms": {"type": "integer", "title": "QR Poll Interval (ms)", "default": 2000},
    "max_qr_refreshes": {"type": "integer", "title": "Max QR Auto-Refreshes", "default": 3},
    "web_base_url": {"type": "string", "title": "Web Base URL", "default": "https://www.douban.com"},
    "mobile_base_url": {"type": "string", "title": "Mobile/Rexxar Base URL", "default": "https://m.douban.com"},
    "accounts_base_url": {"type": "string", "title": "Accounts SSO Base URL", "default": "https://accounts.douban.com"},
    "frodo_base_url": {"type": "string", "title": "Frodo API Base URL", "default": "https://frodo.douban.com"},
    "movie_base_url": {"type": "string", "title": "Movie Base URL", "default": "https://movie.douban.com"},
    "book_base_url": {"type": "string", "title": "Book Base URL", "default": "https://book.douban.com"},
    "music_base_url": {"type": "string", "title": "Music Base URL", "default": "https://music.douban.com"}
  }
}`)

var authMethods = []provider.AuthMethodSpec{
	{
		Method:      domain.AuthMethodQR,
		Default:     true,
		Title:       i18n.Text{Key: "douban.auth.qr.title", Literal: "Douban App QR Login"},
		Description: i18n.Text{Key: "douban.auth.qr.desc", Literal: "Scan QR code in the Douban mobile app with automatic background polling and renewal"},
		Fields: []provider.AuthFieldSpec{
			{Key: "auth_poll_interval_ms", Stage: provider.AuthFieldStageStart, Title: i18n.Text{Key: "douban.auth.poll_ms", Literal: "Poll Interval (ms)"}},
			{Key: "max_qr_refreshes", Stage: provider.AuthFieldStageStart, Title: i18n.Text{Key: "douban.auth.max_refresh", Literal: "Max Auto-Refreshes"}},
		},
	},
	{
		Method:      domain.AuthMethodTicket,
		Title:       i18n.Text{Key: "douban.auth.ticket.title", Literal: "Browser Cookie / db1_ Ticket"},
		Description: i18n.Text{Key: "douban.auth.ticket.desc", Literal: "Submit a logged-in Cookie header, db1_ compact ticket, or explicit dbcl2/ck/bid values"},
		Fields: []provider.AuthFieldSpec{
			{Key: "cookie", Stage: provider.AuthFieldStageSubmit, Secret: true, Title: i18n.Text{Key: "douban.auth.cookie", Literal: "Cookie Header"}},
			{Key: "dbcl2", Stage: provider.AuthFieldStageSubmit, Secret: true, Title: i18n.Text{Key: "douban.auth.dbcl2", Literal: "dbcl2 Token"}},
			{Key: "ck", Stage: provider.AuthFieldStageSubmit, Secret: true, Title: i18n.Text{Key: "douban.auth.ck", Literal: "ck CSRF Token"}},
			{Key: "bid", Stage: provider.AuthFieldStageSubmit, Title: i18n.Text{Key: "douban.auth.bid", Literal: "bid Device Cookie"}},
			{Key: "uid", Stage: provider.AuthFieldStageSubmit, Title: i18n.Text{Key: "douban.auth.uid", Literal: "User ID / Handle"}},
		},
	},
}

var extraSchemas = []provider.ExtraSchema{
	{Key: "douban.work_category", Scope: "entity", Type: "string", Default: "movie", Enum: []any{"movie", "tv", "book", "music", "game"}, Title: i18n.Text{Key: "douban.extra.work_category.title", Literal: "Work Category"}},
	{Key: "douban.work_category", Scope: "collection", Type: "string", Default: "movie", Enum: []any{"movie", "tv", "book", "music", "game"}, Title: i18n.Text{Key: "douban.extra.collection.work_category.title", Literal: "Work Category"}},
	{Key: "douban.work_id", Scope: "collection", Type: "string", Title: i18n.Text{Key: "douban.extra.work_id.title", Literal: "Work ID"}},
	{Key: "douban.mark_status", Scope: "collection", Type: "string", Default: "collect", Enum: []any{"wish", "do", "collect"}, Title: i18n.Text{Key: "douban.extra.mark_status.title", Literal: "Mark Status"}},
	{Key: "douban.rating", Scope: "collection", Type: "integer", Title: i18n.Text{Key: "douban.extra.rating.title", Literal: "Star Rating (1-5)"}},
	{Key: "douban.rating", Scope: "publication", Type: "integer", Title: i18n.Text{Key: "douban.extra.publication.rating.title", Literal: "Star Rating (1-5)"}},
	{Key: "douban.work_category", Scope: "publication", Type: "string", Default: "movie", Enum: []any{"movie", "tv", "book", "music", "game"}, Title: i18n.Text{Key: "douban.extra.publication.work_category.title", Literal: "Work Category"}},
	{Key: "douban.doulist_id", Scope: "collection", Type: "string", Title: i18n.Text{Key: "douban.extra.doulist_id.title", Literal: "Doulist ID"}},
	{Key: "douban.is_private", Scope: "collection", Type: "boolean", Default: false, Title: i18n.Text{Key: "douban.extra.is_private.title", Literal: "Private Mark"}},
	{Key: "douban.also_broadcast", Scope: "publication", Type: "boolean", Default: false, Title: i18n.Text{Key: "douban.extra.also_broadcast.title", Literal: "Also Broadcast"}},
	{Key: "douban.topic_tag_id", Scope: "publication", Type: "string", Title: i18n.Text{Key: "douban.extra.topic_tag_id.title", Literal: "Group Topic Category ID"}},
	{Key: "douban.like_count", Scope: "publication", Type: "integer", Title: i18n.Text{Key: "douban.extra.like_count.title", Literal: "Like Count"}},
	{Key: "douban.comment_count", Scope: "publication", Type: "integer", Title: i18n.Text{Key: "douban.extra.comment_count.title", Literal: "Comment Count"}},
	{Key: "douban.reshare_count", Scope: "publication", Type: "integer", Title: i18n.Text{Key: "douban.extra.reshare_count.title", Literal: "Reshare Count"}},
	{Key: "douban.work_category", Scope: "event", Type: "string", Default: "movie", Enum: []any{"movie", "tv", "book", "music", "game"}, Title: i18n.Text{Key: "douban.extra.event.work_category.title", Literal: "Work Category Filter"}},
}

// StaticCaps returns the 38 canonical capabilities declared by douban.personal_web
// across runtime.private_web and 11 real-protocol-backed domain ports.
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
		capability.EntityReadWork,
		capability.EntityWriteSelf,
		// RelationPort
		capability.RelationReadFollow,
		capability.RelationReadBlock,
		capability.RelationActUser,
		// RoomPort
		capability.RoomLeave,
		// MessagingPort
		capability.MessagingHistory,
		capability.MessagingSend,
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
		capability.ReactComment,
		capability.DeletePublication,
		capability.DeleteComment,
		capability.DeleteCollection,
		// CollectionPort
		capability.CollectionRead,
		capability.CollectionBookmark,
		capability.CollectionNote,
		// TaxonomyPort
		capability.TagRead,
		// MediaPort
		capability.MediaUpload,
		capability.MediaDownload,
		// InsightPort
		capability.InsightMetricsAccount,
		capability.InsightMetricsContent,
		capability.InsightMetricsEntity,
		capability.InsightArticleExtract,
	)
}

func anonymousActiveCaps() capability.Set {
	return capability.NewSet(
		capability.RuntimePrivateWeb,
		capability.AuthQR,
		capability.AuthTicket,
		capability.EntityReadUser,
		capability.EntityReadRoom,
		capability.EntityReadWork,
		capability.ContentRead,
		capability.ContentSearch,
		capability.CommentRead,
		capability.MediaDownload,
		capability.InsightMetricsContent,
		capability.InsightMetricsEntity,
		capability.InsightArticleExtract,
	)
}

// FactoryOption customizes a douban.personal_web Factory.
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

// Factory implements provider.ProviderFactory for douban.personal_web.
type Factory struct {
	httpClient *http.Client
	customHTTP bool
}

var _ provider.ProviderFactory = (*Factory)(nil)

// NewFactory creates a ProviderFactory for douban.personal_web.
func NewFactory(opts ...FactoryOption) *Factory {
	f := &Factory{}
	for _, opt := range opts {
		if opt != nil {
			opt(f)
		}
	}
	return f
}

// Descriptor returns static metadata, capabilities, AuthMethods, MediaPolicy, ConfigSchema, and ExtraSchemas.
func (f *Factory) Descriptor() provider.ProviderDescriptor {
	return provider.ProviderDescriptor{
		Type:          ProviderType,
		Platform:      Platform,
		AccessChannel: provider.AccessChannelPrivate,
		AccountKind:   provider.AccountKindPersonal,
		DisplayName:   "Douban Personal Web & Frodo (Private Protocol)",
		Description:   "Pure-Go Douban adapter combining Rexxar mobile JSON, HMAC-SHA1 signed Frodo JSON, and PC Web /j/* AJAX with QR login, ticket auth, and anonymous read-only fallback",
		Version:       "2.0.0",
		StaticCaps:    StaticCaps(),
		AuthMethods:   slices.Clone(authMethods),
		MediaPolicy: provider.MediaPolicy{
			AutoPreUpload:  true,
			FetchRemoteURL: true,
			MaxUploadBytes: maxDoubanMediaBytes,
		},
		ConfigSchema: slices.Clone(configSchema),
		ExtraSchemas: slices.Clone(extraSchemas),
	}
}

// NewDriver constructs a douban.personal_web AccountDriver.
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
