// Package wechatpersonal implements the Society v2 personal WeChat provider
// ("wechat.personal", platform "wechat", runtime.native_protocol) backed by
// the agent-wechat HTTP + SSE daemon API (/v1/accounts/{account}/...).
//
// This module has zero external dependencies (only Go stdlib and society/core)
// and never reads process environment variables implicitly; custom HTTP
// transports explicitly set Proxy: nil.
package wechatpersonal
