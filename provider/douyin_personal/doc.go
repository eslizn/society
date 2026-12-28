// Package douyinpersonal provides a pure-Go, zero-third-party-dependency
// Society v2 adapter for personal Douyin accounts via the private Web & Creator
// Center protocol (douyin.personal_web):
//
//   - AccessChannel: private
//   - AccountKind: personal
//   - Runtime tier: runtime.private_web
//
// Aligned with cv-cat/DouYin_Spider, including pure-Go SM3, a_bogus, X-Bogus,
// and Volcengine ImageX/VOD AWS4-HMAC-SHA256 signing. Reads zero environment
// variables and never attempts to solve or bypass CAPTCHAs or anti-bot
// challenges; upstream risk-control and verification responses are surfaced as
// structured core/domain sentinel errors.
package douyinpersonal

const (
	// Platform is the canonical Society v2 platform identifier.
	Platform = "douyin"
	// ProviderType is the canonical <platform>.<account>_<channel> identifier
	// for the personal Douyin private Web protocol adapter.
	ProviderType = "douyin.personal_web"
)
