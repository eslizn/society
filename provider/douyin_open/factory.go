package douyinopen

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

const maxOpenAPIMediaBytes = 32 << 20

var openAPIConfigSchema = json.RawMessage(`{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "type": "object",
  "properties": {
    "client_key": {"type": "string", "title": "Client Key", "description": "Douyin Open Platform Client Key (required for OAuth2 login and refresh)"},
    "client_secret": {"type": "string", "title": "Client Secret", "secret": true},
    "access_token": {"type": "string", "title": "Access Token", "secret": true},
    "refresh_token": {"type": "string", "title": "Refresh Token", "secret": true},
    "open_id": {"type": "string", "title": "Open ID"},
    "redirect_uri": {"type": "string", "title": "Redirect URI"},
    "webhook_secret": {"type": "string", "title": "Webhook Secret", "secret": true},
    "api_base_url": {"type": "string", "title": "Open API Base URL", "default": "https://open.douyin.com"},
    "authorize_url": {"type": "string", "title": "OAuth Authorize URL", "default": "https://open.douyin.com/platform/oauth/connect/"}
  }
}`)

var openAPIAuthMethods = []provider.AuthMethodSpec{
	{
		Method:  domain.AuthMethodOAuth,
		Default: true,
		Title:   i18n.Text{Key: "douyin_open.auth.oauth.title", Literal: "Douyin Open Platform OAuth 2.0"},
		Fields: []provider.AuthFieldSpec{
			{Key: "redirect_uri", Stage: provider.AuthFieldStageStart, Title: i18n.Text{Key: "douyin_open.auth.redirect_uri", Literal: "Redirect URI"}},
			{Key: "code", Stage: provider.AuthFieldStageSubmit, Secret: true, Title: i18n.Text{Key: "douyin_open.auth.code", Literal: "Authorization Code"}},
			{Key: "callback_url", Stage: provider.AuthFieldStageSubmit, Secret: true, Title: i18n.Text{Key: "douyin_open.auth.callback_url", Literal: "Full Callback URL"}},
			{Key: "state", Stage: provider.AuthFieldStageSubmit, Title: i18n.Text{Key: "douyin_open.auth.state", Literal: "OAuth State"}},
		},
	},
	{
		Method: domain.AuthMethodTicket,
		Title:  i18n.Text{Key: "douyin_open.auth.ticket.title", Literal: "Pre-Obtained OAuth Token"},
		Fields: []provider.AuthFieldSpec{
			{Key: "access_token", Stage: provider.AuthFieldStageSubmit, Required: true, Secret: true, Title: i18n.Text{Key: "douyin_open.auth.access_token", Literal: "Access Token"}},
			{Key: "refresh_token", Stage: provider.AuthFieldStageSubmit, Secret: true, Title: i18n.Text{Key: "douyin_open.auth.refresh_token", Literal: "Refresh Token"}},
			{Key: "open_id", Stage: provider.AuthFieldStageSubmit, Title: i18n.Text{Key: "douyin_open.auth.open_id", Literal: "Open ID"}},
		},
	},
}

// StaticCaps returns the canonical capability set for douyin.open_api.
func StaticCaps() capability.Set {
	return capability.NewSet(
		capability.RuntimeOfficialAPI,
		capability.AuthOAuth,
		capability.AuthTicket,
		capability.ContentRead,
		capability.PublishImage,
		capability.PublishGallery,
		capability.PublishVideo,
		capability.CommentRead,
		capability.CommentWrite,
		capability.PinComment,
		capability.DeletePublication,
		capability.MediaUpload,
		capability.MediaDownload,
		capability.InsightMetricsAccount,
		capability.InsightMetricsContent,
		capability.WebhookInbound,
	)
}

// FactoryOption configures a douyin.open_api Factory.
type FactoryOption func(*Factory)

// WithHTTPClient injects a custom *http.Client for douyin.open_api HTTP calls.
func WithHTTPClient(client *http.Client) FactoryOption {
	return func(f *Factory) {
		if client != nil {
			f.httpClient = client
			f.customHTTP = true
		}
	}
}

// Factory implements provider.ProviderFactory for douyin.open_api.
type Factory struct {
	httpClient *http.Client
	customHTTP bool
}

var _ provider.ProviderFactory = (*Factory)(nil)

// NewFactory creates a ProviderFactory for the Douyin Open Platform API.
func NewFactory(opts ...FactoryOption) *Factory {
	f := &Factory{}
	for _, opt := range opts {
		if opt != nil {
			opt(f)
		}
	}
	return f
}

// Descriptor returns static metadata, capabilities, MediaPolicy, and ConfigSchema.
func (f *Factory) Descriptor() provider.ProviderDescriptor {
	return provider.ProviderDescriptor{
		Type:          ProviderType,
		Platform:      Platform,
		AccessChannel: provider.AccessChannelOfficial,
		AccountKind:   provider.AccountKindOpenAuthorized,
		DisplayName:   "Douyin Open Platform API",
		Description:   "Pure-Go Douyin Open Platform adapter supporting OAuth 2.0, video/image publishing, comment moderation, analytics, and SHA-1 verified webhooks",
		Version:       "2.0.0",
		StaticCaps:    StaticCaps(),
		AuthMethods:   slices.Clone(openAPIAuthMethods),
		MediaPolicy: provider.MediaPolicy{
			AutoPreUpload:    true,
			FetchRemoteURL:   true,
			ReusableMediaTTL: 0,
			MaxUploadBytes:   maxOpenAPIMediaBytes,
		},
		ConfigSchema: slices.Clone(openAPIConfigSchema),
	}
}

// NewDriver constructs a douyin.open_api AccountDriver.
func (f *Factory) NewDriver(ctx context.Context, cfg provider.AccountConfig, host provider.HostServices) (provider.AccountDriver, error) {
	if ctx != nil && ctx.Err() != nil {
		return nil, wrapTransportError("new driver", ctx.Err())
	}
	client := f.httpClient
	if client == nil {
		client = providerkit.NewHTTPClient(30 * time.Second)
	}
	d := newDriver(f.Descriptor(), cfg, host, client)
	d.customHTTP = f.customHTTP
	return d, nil
}
