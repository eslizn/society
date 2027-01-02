package wechatoa

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"time"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/i18n"
	"github.com/eslizn/society/core/providerkit"
	"github.com/eslizn/society/core/seam/provider"
)

var configSchema = json.RawMessage(`{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "type": "object",
  "required": ["app_id", "app_secret"],
  "properties": {
    "app_id": {
      "type": "string",
      "title": "AppID",
      "description": "WeChat Official Account AppID"
    },
    "app_secret": {
      "type": "string",
      "title": "AppSecret",
      "description": "WeChat Official Account AppSecret for client_credential token exchange",
      "secret": true
    },
    "webhook_token": {
      "type": "string",
      "title": "Webhook Token",
      "description": "Token configured in WeChat MP console for SHA-1 signature verification",
      "secret": true
    },
    "encoding_aes_key": {
      "type": "string",
      "title": "EncodingAESKey",
      "description": "Optional 43-character AES-256 key for Safe Mode encrypted webhook XML",
      "secret": true
    },
    "api_base_url": {
      "type": "string",
      "title": "API Base URL",
      "description": "Optional WeChat API base URL override (defaults to https://api.weixin.qq.com)",
      "default": "https://api.weixin.qq.com"
    }
  }
}`)

var extraSchemas = []provider.ExtraSchema{
	{
		Key:         "wechat.thumb_media_id",
		Scope:       "publication",
		Type:        "string",
		Title:       i18n.Text{Key: "wechat.extra.thumb_media_id.title", Literal: "Cover Thumb Media ID"},
		Description: i18n.Text{Key: "wechat.extra.thumb_media_id.desc", Literal: "Permanent image material media_id used as the article cover thumbnail"},
	},
	{
		Key:         "wechat.author",
		Scope:       "publication",
		Type:        "string",
		Title:       i18n.Text{Key: "wechat.extra.author.title", Literal: "Article Author"},
		Description: i18n.Text{Key: "wechat.extra.author.desc", Literal: "Author name displayed in the WeChat Official Account article header"},
	},
	{
		Key:         "wechat.digest",
		Scope:       "publication",
		Type:        "string",
		Title:       i18n.Text{Key: "wechat.extra.digest.title", Literal: "Article Digest"},
		Description: i18n.Text{Key: "wechat.extra.digest.desc", Literal: "Summary snippet displayed on WeChat article share cards"},
	},
	{
		Key:         "wechat.content_source_url",
		Scope:       "publication",
		Type:        "string",
		Title:       i18n.Text{Key: "wechat.extra.content_source_url.title", Literal: "Original Source URL"},
		Description: i18n.Text{Key: "wechat.extra.content_source_url.desc", Literal: "Read-original link at the bottom of the WeChat article"},
	},
	{
		Key:         "wechat.need_open_comment",
		Scope:       "publication",
		Type:        "boolean",
		Default:     true,
		Title:       i18n.Text{Key: "wechat.extra.need_open_comment.title", Literal: "Enable Comments"},
		Description: i18n.Text{Key: "wechat.extra.need_open_comment.desc", Literal: "Whether reader comments are enabled for the published article"},
	},
	{
		Key:         "wechat.article_index",
		Scope:       "comment",
		Type:        "integer",
		Default:     0,
		Title:       i18n.Text{Key: "wechat.extra.article_index.title", Literal: "Article Index"},
		Description: i18n.Text{Key: "wechat.extra.article_index.desc", Literal: "Zero-based index of the article in a multi-article broadcast"},
	},
	{
		Key:         "wechat.article_index",
		Scope:       "interaction",
		Type:        "integer",
		Default:     0,
		Title:       i18n.Text{Key: "wechat.extra.article_index.title", Literal: "Article Index"},
		Description: i18n.Text{Key: "wechat.extra.article_index.desc", Literal: "Zero-based index of the article in a multi-article broadcast"},
	},
}

// StaticCaps returns the canonical capability set for wechat.oa.
func StaticCaps() capability.Set {
	return capability.NewSet(
		capability.RuntimeOfficialAPI,
		capability.EntityReadUser,
		capability.EntityWriteUser,
		capability.EntitySync,
		capability.MessagingSend,
		capability.ContentRead,
		capability.PublishArticleHTML,
		capability.PublishRemoteDraft,
		capability.CommentRead,
		capability.CommentWrite,
		capability.PinComment,
		capability.DeletePublication,
		capability.DeleteComment,
		capability.TagRead,
		capability.TagManage,
		capability.TagAssign,
		capability.MediaUpload,
		capability.MediaDownload,
		capability.InsightMetricsAccount,
		capability.InsightMetricsContent,
		capability.WebhookInbound,
	)
}

// FactoryOption customizes a wechat.oa Factory.
type FactoryOption func(*Factory)

// WithHTTPClient injects a custom *http.Client used by Driver instances.
func WithHTTPClient(client *http.Client) FactoryOption {
	return func(f *Factory) {
		if client != nil {
			f.httpClient = client
			f.customHTTP = true
		}
	}
}

// Factory implements provider.ProviderFactory for wechat.oa.
type Factory struct {
	httpClient *http.Client
	customHTTP bool
}

var _ provider.ProviderFactory = (*Factory)(nil)

// NewFactory creates a ProviderFactory for WeChat Official Accounts.
func NewFactory(opts ...FactoryOption) *Factory {
	f := &Factory{}
	for _, opt := range opts {
		if opt != nil {
			opt(f)
		}
	}
	return f
}

// Descriptor publishes static metadata, capabilities, MediaPolicy, ConfigSchema, and ExtraSchemas.
func (f *Factory) Descriptor() provider.ProviderDescriptor {
	return provider.ProviderDescriptor{
		Type:          ProviderType,
		Platform:      Platform,
		AccessChannel: provider.AccessChannelOfficial,
		AccountKind:   provider.AccountKindOfficialAccount,
		DisplayName:   "WeChat Official Account",
		Description:   "Pure-Go WeChat Official Account API adapter supporting customer service messaging, drafts, publishing, comments, subscriber tags, media, datacube metrics, and XML webhooks",
		Version:       "2.0.0",
		StaticCaps:    StaticCaps(),
		MediaPolicy: provider.MediaPolicy{
			AutoPreUpload:    true,
			FetchRemoteURL:   true,
			ReusableMediaTTL: 24 * time.Hour,
			MaxUploadBytes:   20 << 20,
		},
		ConfigSchema: slices.Clone(configSchema),
		ExtraSchemas: slices.Clone(extraSchemas),
	}
}

// NewDriver creates a wechat.oa Driver for cfg and host services.
func (f *Factory) NewDriver(ctx context.Context, cfg provider.AccountConfig, host provider.HostServices) (provider.AccountDriver, error) {
	if ctx != nil && ctx.Err() != nil {
		return nil, providerkit.MapTransportError(ctx.Err())
	}
	client := f.httpClient
	if client == nil {
		client = providerkit.NewHTTPClient(30 * time.Second)
	}
	return newDriver(f.Descriptor(), cfg, host, client, f.customHTTP), nil
}
