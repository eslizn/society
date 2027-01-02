// Package dianpingpersonal provides a pure-Go, zero-third-party-dependency
// Society v2 adapter for Dianping C-side personal Web/H5 accounts
// (dianping.personal_web):
//
//   - AccessChannel: private
//   - AccountKind: personal
//   - Runtime tier: runtime.private_web
//
// Implements 23 canonical capabilities across 9 optional ports (10-13 in gateway
// read-only mode: EntityReadSelf, InsightMetricsAccount, and CollectionRead require
// member_id), reusing Publication author fields,
// EventTopicInboundPublication, and an optional data_gateway_url fallback.
//
// Reads zero environment variables and never attempts to bypass Meituan yoda
// verification, CAPTCHAs, or WOFF custom-font obfuscation. Unicode PUA
// characters (U+E000..U+F8FF) are flagged transparently via
// Extras["dianping.text_obfuscated"] = true.
package dianpingpersonal

const (
	// Platform is the canonical Society v2 platform identifier.
	Platform = "dianping"
	// ProviderType is the canonical <platform>.<account>_<channel> identifier.
	ProviderType = "dianping.personal_web"
)
