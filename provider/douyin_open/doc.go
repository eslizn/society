// Package douyinopen provides a pure-Go, zero-third-party-dependency Society v2
// adapter for the official Douyin Open Platform API (douyin.open_api):
//
//   - AccessChannel: official
//   - AccountKind: open_authorized
//   - Runtime tier: runtime.official_api
//
// Covers OAuth 2.0 authorization, video/image upload and publishing, comment
// listing/reply/pinning, account/content analytics, and X-Douyin-Signature
// (SHA-1) verified webhooks. Reads zero environment variables and contains no
// private web-protocol or reverse-engineering code.
package douyinopen

const (
	// Platform is the canonical Society v2 platform identifier.
	Platform = "douyin"
	// ProviderType is the canonical <platform>.<account>_<channel> identifier
	// for the official Douyin Open Platform adapter.
	ProviderType = "douyin.open_api"
)
