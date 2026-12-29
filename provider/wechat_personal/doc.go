// Package wechatpersonal implements the pure-Go native personal WeChat provider
// ("wechat.personal", platform "wechat", runtime.native_protocol) using the
// Linux PC WeChat MMTLS protocol stack with 27 active capabilities across 8
// domain ports (Auth, Entity, Relation, Room, Messaging, Interaction, Taxonomy,
// and Media).
//
// This module never reads process environment variables implicitly; custom HTTP
// transports explicitly set Proxy: nil.
package wechatpersonal
