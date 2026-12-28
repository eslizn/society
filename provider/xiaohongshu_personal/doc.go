// Package xiaohongshupersonal provides a pure-Go, zero-third-party-dependency
// Society v2 adapter for personal Xiaohongshu / RedNote accounts via the
// private Web & Creator Center protocol (xiaohongshu.personal_web):
//
//   - AccessChannel: private
//   - AccountKind: personal
//   - Runtime tier: runtime.private_web
//
// Features a pure-Go port of Cloxl/xhshow request signing (XYS_, XYW_,
// x-s-common, x-rap-param, trace/search IDs) and an optional rnote.dev-compatible
// data gateway fallback inspired by mihang123/mom-index. Reads zero environment
// variables and never attempts to solve or bypass CAPTCHAs or anti-bot
// challenges; upstream risk-control responses (such as HTTP 461/471 or codes
// 300011/300012/300015) are surfaced as structured core/domain sentinel errors.
package xiaohongshupersonal

const (
	// Platform is the canonical Society v2 platform identifier.
	Platform = "xiaohongshu"
	// ProviderType is the canonical <platform>.<account>_<channel> identifier
	// for the personal Xiaohongshu private Web protocol adapter.
	ProviderType = "xiaohongshu.personal_web"
)
