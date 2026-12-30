package tiktokapi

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

const maxTikTokUploadBytes = 64 << 20

var configSchema = json.RawMessage(`{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "type": "object",
  "properties": {
    "client_key": {"type": "string", "title": "Client Key", "description": "TikTok Developer Portal Client Key (required for OAuth2 login and refresh)"},
    "client_secret": {"type": "string", "title": "Client Secret", "description": "TikTok OAuth 2.0 Client Secret", "secret": true},
    "access_token": {"type": "string", "title": "Access Token", "description": "OAuth 2.0 Bearer access token (populated automatically after PKCE login)", "secret": true},
    "refresh_token": {"type": "string", "title": "Refresh Token", "description": "Optional OAuth 2.0 refresh token", "secret": true},
    "open_id": {"type": "string", "title": "Open ID", "description": "Optional TikTok user open_id"},
    "redirect_uri": {"type": "string", "title": "Redirect URI", "description": "OAuth 2.0 redirect URI registered in the TikTok Developer Portal"},
    "api_base_url": {"type": "string", "title": "API Base URL", "default": "https://open.tiktokapis.com"},
    "authorize_url": {"type": "string", "title": "Authorize URL", "default": "https://www.tiktok.com/v2/auth/authorize/"},
    "webhook_secret": {"type": "string", "title": "Webhook Secret", "description": "Shared secret used to verify TikTok-Signature HMAC-SHA256 webhook headers", "secret": true},
    "audited": {"type": "boolean", "title": "App Audited for Direct Post", "description": "When false, direct public posting is restricted to SELF_ONLY / inbox drafts per TikTok policy", "default": true}
  }
}`)

var authMethods = []provider.AuthMethodSpec{
	{
		Method:  domain.AuthMethodOAuth,
		Default: true,
		Title:   i18n.Text{Key: "tiktok_api.auth.oauth.title", Literal: "TikTok OAuth 2.0 PKCE"},
		Fields: []provider.AuthFieldSpec{
			{Key: "redirect_uri", Stage: provider.AuthFieldStageStart, Title: i18n.Text{Key: "tiktok_api.auth.redirect_uri", Literal: "Redirect URI"}},
			{Key: "code", Stage: provider.AuthFieldStageSubmit, Secret: true, Title: i18n.Text{Key: "tiktok_api.auth.code", Literal: "Authorization Code"}},
			{Key: "callback_url", Stage: provider.AuthFieldStageSubmit, Secret: true, Title: i18n.Text{Key: "tiktok_api.auth.callback_url", Literal: "Full Callback URL"}},
			{Key: "state", Stage: provider.AuthFieldStageSubmit, Title: i18n.Text{Key: "tiktok_api.auth.state", Literal: "OAuth State"}},
		},
	},
	{
		Method: domain.AuthMethodTicket,
		Title:  i18n.Text{Key: "tiktok_api.auth.ticket.title", Literal: "Pre-Obtained OAuth Token"},
		Fields: []provider.AuthFieldSpec{
			{Key: "access_token", Stage: provider.AuthFieldStageSubmit, Required: true, Secret: true, Title: i18n.Text{Key: "tiktok_api.auth.access_token", Literal: "Access Token"}},
			{Key: "refresh_token", Stage: provider.AuthFieldStageSubmit, Secret: true, Title: i18n.Text{Key: "tiktok_api.auth.refresh_token", Literal: "Refresh Token"}},
			{Key: "open_id", Stage: provider.AuthFieldStageSubmit, Title: i18n.Text{Key: "tiktok_api.auth.open_id", Literal: "Open ID"}},
		},
	},
}

var extraSchemas = []provider.ExtraSchema{
	{
		Key:         "tiktok.privacy_level",
		Scope:       "publication",
		Type:        "string",
		Default:     "PUBLIC_TO_EVERYONE",
		Enum:        []any{"PUBLIC_TO_EVERYONE", "MUTUAL_FOLLOW_FRIENDS", "FOLLOWER_OF_CREATOR", "SELF_ONLY"},
		Title:       i18n.Text{Key: "tiktok.extra.privacy_level.title", Literal: "Privacy Level"},
		Description: i18n.Text{Key: "tiktok.extra.privacy_level.desc", Literal: "Controls visibility of the published TikTok video (unaudited apps must use SELF_ONLY)"},
	},
	{
		Key:     "tiktok.disable_duet",
		Scope:   "publication",
		Type:    "boolean",
		Default: false,
		Title:   i18n.Text{Key: "tiktok.extra.disable_duet.title", Literal: "Disable Duet"},
	},
	{
		Key:     "tiktok.disable_comment",
		Scope:   "publication",
		Type:    "boolean",
		Default: false,
		Title:   i18n.Text{Key: "tiktok.extra.disable_comment.title", Literal: "Disable Comment"},
	},
	{
		Key:     "tiktok.disable_stitch",
		Scope:   "publication",
		Type:    "boolean",
		Default: false,
		Title:   i18n.Text{Key: "tiktok.extra.disable_stitch.title", Literal: "Disable Stitch"},
	},
	{
		Key:     "tiktok.brand_content_toggle",
		Scope:   "publication",
		Type:    "boolean",
		Default: false,
		Title:   i18n.Text{Key: "tiktok.extra.brand_content_toggle.title", Literal: "Paid Partnership Disclosure"},
	},
}

// StaticCaps returns the canonical capability set for tiktok.api.
func StaticCaps() capability.Set {
	return capability.NewSet(
		capability.RuntimeOfficialAPI,
		capability.AuthOAuth,
		capability.AuthTicket,
		capability.EntityReadSelf,
		capability.ContentRead,
		capability.PublishVideo,
		capability.PublishRemoteDraft,
		capability.InsightMetricsAccount,
		capability.InsightMetricsContent,
		capability.WebhookInbound,
	)
}

// FactoryOption customizes a tiktok.api Factory.
type FactoryOption func(*Factory)

// WithHTTPClient injects a custom *http.Client for Driver HTTP calls.
func WithHTTPClient(client *http.Client) FactoryOption {
	return func(f *Factory) {
		if client != nil {
			f.httpClient = client
		}
	}
}

// Factory implements provider.ProviderFactory for tiktok.api.
type Factory struct {
	httpClient *http.Client
}

var _ provider.ProviderFactory = (*Factory)(nil)

// NewFactory creates a ProviderFactory for the TikTok Content Posting API v2.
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
		AccountKind:   provider.AccountKindCreator,
		DisplayName:   "TikTok Content Posting API v2",
		Description:   "Pure-Go TikTok API v2 adapter supporting OAuth 2.0 PKCE S256, self profile, video publishing/inbox drafts, metrics, and HMAC-SHA256 webhooks",
		Version:       "2.0.0",
		StaticCaps:    StaticCaps(),
		AuthMethods:   slices.Clone(authMethods),
		MediaPolicy: provider.MediaPolicy{
			AutoPreUpload:    false,
			FetchRemoteURL:   false,
			ReusableMediaTTL: 0,
			MaxUploadBytes:   maxTikTokUploadBytes,
		},
		ConfigSchema: slices.Clone(configSchema),
		ExtraSchemas: slices.Clone(extraSchemas),
	}
}

// NewDriver constructs a tiktok.api Driver for cfg and host services.
func (f *Factory) NewDriver(ctx context.Context, cfg provider.AccountConfig, host provider.HostServices) (provider.AccountDriver, error) {
	if ctx != nil && ctx.Err() != nil {
		return nil, wrapTransportError(ctx.Err())
	}
	client := f.httpClient
	if client == nil {
		client = providerkit.NewHTTPClient(30 * time.Second)
	}
	return newDriver(f.Descriptor(), cfg, host, client), nil
}
