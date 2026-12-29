// Package xueqiupersonal provides a pure-Go, zero-third-party-dependency
// Society v2 adapter for Xueqiu community & user accounts via the
// private Web/App protocol (xueqiu.personal_web):
//
//   - AccessChannel: private
//   - AccountKind: personal
//   - Runtime tier: runtime.private_web
//
// When a logged-in session Cookie (containing xq_id_token, xq_is_login=1, or u)
// is provided, all 27 canonical capabilities across 9 optional ports are active.
// When unauthenticated and allow_anonymous_fallback is true (default), Start()
// enters Online immediately without blocking I/O and degrades cleanly to 12
// read-only and local-watch capabilities (15 write/personal disabled) using a lazily refreshed
// anonymous xq_a_token.
//
// Reads zero environment variables and never attempts to solve or bypass
// Aliyun WAF challenges or CAPTCHAs; WAF pages, rate limits (HTTP 429), and
// missing sessions are surfaced as structured core/domain sentinel errors.
package xueqiupersonal

const (
	// Platform is the canonical Society v2 platform identifier.
	Platform = "xueqiu"
	// ProviderType is the canonical <platform>.<account>_<channel> identifier
	// for the personal Xueqiu private Web/App protocol adapter.
	ProviderType = "xueqiu.personal_web"
)
