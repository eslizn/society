// Package doubanpersonal implements the pure-Go Douban personal hybrid adapter
// ("douban.personal_web") combining the Rexxar mobile web JSON API, HMAC-SHA1
// signed Frodo JSON API, and legacy PC Web /j/* AJAX endpoints.
package doubanpersonal

const (
	// ProviderType is the canonical provider identifier for Douban personal accounts.
	ProviderType = "douban.personal_web"
	// Platform is the canonical platform name for Douban.
	Platform = "douban"
)
