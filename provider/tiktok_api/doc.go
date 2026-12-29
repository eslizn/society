// Package tiktokapi implements the zero-third-party-dependency tiktok.api
// ProviderFactory and AccountDriver for the TikTok Content Posting API v2.
//
// It supports OAuth 2.0 PKCE S256 authentication, token refresh/revoke,
// self profile lookup, video listing and status fetching, coupled video direct
// publishing and inbox drafts, account/video metrics, and TikTok-Signature
// HMAC-SHA256 inbound webhooks.
package tiktokapi

// ProviderType is the canonical provider identifier for TikTok Content Posting API v2.
const ProviderType = "tiktok.api"

// Platform is the canonical platform prefix used in domain.Extras keys.
const Platform = "tiktok"

const (
	// DefaultAPIBaseURL is the production TikTok Open API base URL.
	DefaultAPIBaseURL = "https://open.tiktokapis.com"
	// DefaultAuthorizeURL is the production TikTok OAuth 2.0 authorize URL.
	DefaultAuthorizeURL = "https://www.tiktok.com/v2/auth/authorize/"
	// DefaultScopes are the default OAuth 2.0 scopes requested during PKCE StartAuth.
	DefaultScopes = "user.info.basic,video.list,video.publish,video.upload"
)
