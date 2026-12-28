// Package xguest provides a pure-Go, zero-third-party-dependency Society v2
// adapter for subscribing to specific X (Twitter) users' public posts with ZERO
// account, cookie, or API key required (x.guest_web):
//
//   - AccessChannel: private
//   - AccountKind: guest
//   - Runtime tier: runtime.private_web
//
// Implements 10 canonical capabilities across 5 optional ports (DirectoryPort,
// EngagementPort, MediaPort, AnalyticsPort, FeedPort) with no AuthPort, using
// X's public guest token activation and GraphQL endpoints with built-in queryIds
// verified 2026-12-28 (overridable via config["query_ids"]). Default "originals"
// mode queries chronological UserTweets with client-side retweet filtering and
// cursor pagination (falling back to UserOriginalsTimeline on first-page 429);
// "highlights" queries UserOriginalsTimeline directly. External queryId manifest
// fetching is strictly opt-in via query_id_manifest_url (zero third-party CDN
// calls by default).
//
// Keeps provider/x (x.api_v2) untouched, reads zero environment variables, and
// uses Proxy: nil on its default HTTP transport.
package xguest

const (
	// Platform is the canonical Society v2 platform identifier.
	Platform = "x"
	// ProviderType is the canonical <platform>.<account>_<channel> identifier.
	ProviderType = "x.guest_web"
)
