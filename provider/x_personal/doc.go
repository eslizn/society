// Package xpersonal provides a pure-Go, zero-third-party-dependency Society v2
// adapter for X (Twitter) Web private protocols (x.personal_web):
//
//   - AccessChannel: private
//   - AccountKind: personal
//   - Runtime tier: runtime.private_web
//
// Supports 32 canonical capabilities across 10 optional ports (AuthPort,
// MessagingPort, DirectoryPort, PublishingPort, EngagementPort, MediaPort,
// AnalyticsPort, ProfilePort, FeedPort, CollectionPort) when configured with
// user session credentials (cookie, or auth_token + ct0, with optional twid),
// and gracefully degrades to 11 guest read-only / local-watch capabilities
// when unauthenticated and allow_guest_fallback is true (default).
//
// Hot-upgrading via AuthPort.SubmitAuth activates authenticated capabilities
// immediately without recreating the driver. Keeps provider/x (x.api_v2) and
// provider/x_guest (x.guest_web) independent, reads zero environment variables,
// uses Proxy: nil on its default HTTP transport, and never bypasses anti-bot
// challenges or CAPTCHAs.
package xpersonal

const (
	// Platform is the canonical Society v2 platform identifier.
	Platform = "x"
	// ProviderType is the canonical <platform>.<account>_<channel> identifier.
	ProviderType = "x.personal_web"
)
