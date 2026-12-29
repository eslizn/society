// Package wechatpersonal implements the Society v2 personal WeChat provider
// ("wechat.personal", platform "wechat", runtime.native_protocol), defaulting
// to pure-Go native Linux PC WeChat protocol mode (25 active caps) with an
// optional agent-wechat HTTP + SSE daemon mode (53 active caps).
//
// This module never reads process environment variables implicitly; custom HTTP
// transports explicitly set Proxy: nil.
package wechatpersonal
