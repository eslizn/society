// Package weibopersonal provides a pure-Go, zero-third-party-dependency
// Society v2 adapter for Sina Weibo personal accounts via the PC Web AJAX
// and WebIM protocols (weibo.personal_web):
//
//   - AccessChannel: private
//   - AccountKind: personal
//   - Runtime tier: runtime.private_web
//
// Authentication defaults to Sina SSO QR code login (AuthQR) with background
// polling, auto-renewal, cross-domain cookie exchange, and XSRF-TOKEN capture,
// while also supporting direct browser Cookie injection (AuthTicket) as a
// fallback.
//
// Messaging covers both WebIM 1-on-1 direct messages and group chats
// (addressed as "group:<gid>" under SubjectRoom or SubjectConversation), with
// optional inbound polling and rolling-session keepalive to prevent the
// 24-hour Weibo WebIM session from expiring. Inbound polling never calls
// clear_unread so unread badges on the native Weibo app are preserved.
//
// Reads zero environment variables and never attempts to solve or bypass
// CAPTCHAs or Sina Visitor System challenges; visitor redirects, rate limits
// (HTTP 429), and expired sessions are surfaced as structured core/domain
// sentinel errors.
package weibopersonal

const (
	// Platform is the canonical Society v2 platform identifier.
	Platform = "weibo"
	// ProviderType is the canonical <platform>.<account>_<channel> identifier
	// for the personal Sina Weibo private Web/WebIM protocol adapter.
	ProviderType = "weibo.personal_web"
)
