// Package xapi provides the zero-third-party-dependency x.api_v2
// (X / Twitter API v2) adapter for Society v2.
package xapi

const (
	// ProviderType is the canonical provider identifier for X API v2.
	ProviderType = "x.api_v2"
	// Platform is the canonical platform name for X.
	Platform = "x"

	// DefaultAPIBaseURL is the default X API v2 base URL.
	DefaultAPIBaseURL = "https://api.x.com"
	// DefaultUploadBaseURL is the default X chunked media upload endpoint base URL.
	DefaultUploadBaseURL = "https://upload.twitter.com"
	// DefaultAuthorizeURL is the default X OAuth 2.0 PKCE authorize URL.
	DefaultAuthorizeURL = "https://x.com/i/oauth2/authorize"
	// DefaultScopes is the default OAuth 2.0 scope list for Society v2.
	DefaultScopes = "tweet.read tweet.write users.read follows.read follows.write block.read block.write dm.read dm.write like.write bookmark.read bookmark.write offline.access"
	// DefaultUploadChunkBytes is the default 1 MiB chunk size for media APPEND segments.
	DefaultUploadChunkBytes = 1 << 20
)
