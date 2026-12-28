package douyinopen

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/seam/provider"
)

var openAPIConfigSchema = json.RawMessage(`{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "type": "object",
  "required": ["client_key"],
  "properties": {
    "client_key": {"type": "string", "title": "Client Key"},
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

// StaticCaps returns the 14 canonical capabilities statically declared by douyin.open_api
// across runtime.official_api and 6 optional ports.
func StaticCaps() capability.Set {
	return capability.NewSet(
		capability.RuntimeOfficialAPI,
		// AuthPort (#1)
		capability.AuthOAuth,
		// PublishingPort (#5)
		capability.PublishImage,
		capability.PublishGallery,
		capability.PublishVideo,
		capability.PublishDelete,
		// EngagementPort (#6)
		capability.EngageCommentsRead,
		capability.EngageCommentsReply,
		capability.EngageCommentsPin,
		// MediaPort (#7)
		capability.MediaUpload,
		capability.MediaDownload,
		// AnalyticsPort (#8)
		capability.AnalyticsAccount,
		capability.AnalyticsContent,
		// WebhookInboundPort (#9)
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
		}
	}
}

// Factory implements provider.ProviderFactory for douyin.open_api.
type Factory struct {
	httpClient *http.Client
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

// Descriptor returns static metadata, capabilities, ConfigSchema, and ExtraSchemas.
func (f *Factory) Descriptor() provider.ProviderDescriptor {
	return provider.ProviderDescriptor{
		Type:          ProviderType,
		Platform:      Platform,
		AccessChannel: provider.AccessChannelOfficial,
		AccountKind:   provider.AccountKindOpenAuthorized,
		DisplayName:   "Douyin Open Platform API",
		Description:   "Pure-Go Douyin Open Platform adapter supporting OAuth 2.0, video/image publishing, comment moderation, analytics, and SHA-1 verified webhooks",
		Version:       "1.0.0",
		StaticCaps:    StaticCaps(),
		ConfigSchema:  slices.Clone(openAPIConfigSchema),
	}
}

// NewDriver constructs a douyin.open_api AccountDriver.
func (f *Factory) NewDriver(ctx context.Context, cfg provider.AccountConfig, host provider.HostServices) (provider.AccountDriver, error) {
	if ctx != nil && ctx.Err() != nil {
		return nil, domain.WrapError(domain.ErrUpstreamTemporary, ctx.Err().Error(), domain.WithRetryable(true, 0))
	}
	client := f.httpClient
	if client == nil {
		client = newDefaultHTTPClient()
	}
	return newDriver(f.Descriptor(), cfg, host, client), nil
}
