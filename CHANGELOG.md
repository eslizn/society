# Changelog

All notable changes to Society are documented in this file.

The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added

- **First-class cultural work domain contract (`core/domain`, `core/capability`, `core/engine`, `sdk`, `testing/societytest`)**
  - Added `domain.SubjectWork` (`"work"`), `domain.WorkSubject`, and `domain.WorkFacet` on `domain.Entity` for movies, TV shows, books, music, and games.
  - Added `capability.EntityReadWork` (`"entity.read.work"`), expanding canonical capabilities from 83 to **84**, with `core/engine` work review dispatch routed to `capability.PublishArticleHTML`, `(*sdk.ContentClient).PublishWorkReview`, and `TCKOptions.WorkSubject` verified in `provider/mock` and `testing/societytest`.
- **Douban Personal Web & Frodo provider (`provider/douban_personal`, `douban.personal_web`)**
  - Added pure-Go stdlib-only `douban.personal_web` provider (38 caps across 11 ports, expanding total providers from 14 to **15**) combining Rexxar mobile JSON, HMAC-SHA1 signed Frodo JSON fallback, and PC Web `/j/*` AJAX.
  - Implemented mobile App QR login (`AuthQR` with `AuthSessionManager` + `EncodeQRPNG`), Cookie / `db1_` compact Ticket auth (`AuthTicket`), default `SessionTierGuestReadOnly` anonymous fallback (13 caps), work marks (`wish`/`do`/`collect` + 1–5 star ratings) & Doulists (`CollectionPort` + `TaxonomyPort`), Doumail (`MessagingPort`), group topics (Draft.js blocks) & `LeaveRoom`, personal notes & long-form work reviews (`PublishArticleHTML`), `ExtractArticle`, and strict `sec.douban.com` anti-bot error mapping (no PoW/CAPTCHA solving).
- **Weibo Personal Web & WebIM provider (`provider/weibo_personal`, `weibo.personal_web`)**
  - Added pure-Go `weibo.personal_web` provider (31 caps, 9 ports) with Sina SSO QR login (`AuthQR`), background polling, auto-renewal, cross-domain cookie exchange, `XSRF-TOKEN` capture, and `AuthTicket` Cookie fallback.
  - Added WebIM 1-on-1 direct-message and group-chat (`group:<gid>`) support (`MessagingPort` + non-destructive inbound polling without calling `clear_unread`) plus rolling-session keepalive to prevent 24-hour WebIM session expiry.
  - Added Weibo PC Web AJAX support for profiles, user search, relations, feeds, publishing (text/image/gallery), comments, reactions, collections, media upload/download, and metrics.

### Changed

- **Weibo Passport V2 QR login & domain-prioritized SSO cookie capture (`provider/weibo_personal`)**
  - Upgraded default `sso_base_url` to `https://passport.weibo.com` with `/sso/signin` CSRF warmup and `/sso/v2/qrcode/*` endpoints, retaining automatic fallback to legacy `https://login.sina.com.cn/sso/qrcode/*` JSONP.
  - Added `data.url` direct callback and `data.alt` exchange handling, JS redirect (`location.replace`/`location.href`) following, `50114003`/`50114004`/`50114015`/keyword expiry mapping, domain-prioritized hop-by-hop `302` `Set-Cookie` capture (`.weibo.com` over subdomains and `.krcom.cn`/`.sina.com.cn`), `XSRF-TOKEN` warmup, and self UID hydration.
- **Xiaohongshu 2026 cold-start PC QR login chain (`provider/xiaohongshu_personal`)**
  - Added `web_base_url`, `sec_base_url`, encrypted `web_ssk`, `web_build` default `6.57.6`, and `WithWebSecTigaFunc` option; permitted pure-Go `github.com/dop251/goja` exclusively inside `github.com/eslizn/society/provider` via `tools/dev/doctor.go` (other modules remain zero-external-dependency).
  - Implemented 3-tier MNS signing (`0101` Base58, `0201` XXTEA, `0301` 256-byte XOR), `x-s-common` v4.4.3 (`x8: null` cold start, 19-field SDK `3.5.6` `b1`, monotonic `x10`, `x12` `_dsl`), X25519 + AES-256-GCM `webSsk` exchange (`x6`/`x7`), sandboxed `goja` `websectiga` evaluation (5s hard timeout, zero host I/O globals), DES-ECB ZeroPadding `shield/webprofile` (`gid`), anonymous `visitorSession` isolation, and split polling (`POST /api/qrcode/userinfo` -> single-shot `GET /api/sns/web/v1/login/qrcode/status` with `x-login-mode: ""`).
- **Universal multi-method authentication, QR session lifecycle & pure-Go QR PNG encoding**
  - Renamed `capability.AuthCookie` (`"auth.cookie"`) to `capability.AuthTicket` (`"auth.ticket"`) and `domain.AuthStepKindCookie` to `domain.AuthStepKindTicket`; added `domain.AuthMethod` (`""`, `"qr"`, `"code"`, `"oauth"`, `"ticket"`), `domain.AuthStepKindCanceled`, `IsTerminal()`, and `AuthChallenge` metadata (`Method`, `RefreshCount`, `PollInterval`, `FallbackMethods`).
  - Expanded `AuthPort` from 5 to **7 methods** (13 ports total **48 methods**): added `GetAuth` and `CancelAuth`. Extended `sdk.AuthClient` with `Methods`, `Get`, `SetTicket`, and `Cancel`.
  - Added structured `AuthMethods []AuthMethodSpec` (with stage-scoped `AuthFieldSpec`s and localized metadata) to `ProviderDescriptor`, enforced 1:1 against `StaticCaps` by `CapabilityParitySuite`.
  - Replaced `providerkit.AuthWatcherHub` with `providerkit.AuthSessionManager` (single-flight background polling, automatic QR renewal preserving `SessionID`, preemption/cancel/reset, and deduplicated watcher fan-out) and added pure-Go stdlib `providerkit.EncodeQRPNG` (ISO/IEC 18004 Byte mode, ECC Level M, Versions 1–20) so all `auth.qr` providers emit valid `QRCodePNG` bytes.
  - Enabled `auth.ticket` across all 5 web providers, `telegram.mtproto` (`session_data`), and the 3 OAuth2 providers (`x.api_v2`, `tiktok.api`, `douyin.open_api` with callback URL parsing via `ParseOAuthCallbackInput` and validated rollback on token failure); added `FallbackMethods: [ticket]` risk-control guidance and allowlisted non-redirecting SSO cookie capture on `douyin.personal_web` and `xiaohongshu.personal_web`; added `HostServices.NotifyStateChanged` and detached session persistence contexts.
  - Fixed `OAuth2Manager.AccessToken` single-flight refresh to persist tokens before releasing waiters, and fixed swapped `WatchAuth` arguments on `xueqiu.personal_web` and `dianping.personal_web`.
- **Unified clean-slate architecture (7-module workspace, 13 flat single-`NewFactory()` providers)**
  - Consolidated `go.work` from 18 modules to 7 modules: `.`, `./core` (includes `core/providerkit`), `./provider` (zero external deps, 12 providers + `internal/{telegramcommon,xcommon}`), `./provider/wechat_personal` (isolated nested `go.mod`), `./sdk`, `./testing/societytest`, and `./tools/dev`.
  - Split `provider/telegram` into `provider/telegram_bot` and `provider/telegram_mtproto`; renamed `provider/tiktok` to `provider/tiktok_api` and `provider/x` to `provider/x_api`; merged `provider/x_guest` and `provider/x_personal` into unified `provider/x_web` (`x.web`) supporting `guest_only: true`, default `allow_guest_fallback: true`, and live `SubmitAuth` hot-upgrade.
  - Migrated `provider/wechat_personal` to pure-Go native Linux PC WeChat MMTLS only (27 caps, 8 ports), removing the external `agent-wechat` HTTP+SSE daemon bridge and memory simulator.
  - Replaced legacy 14-port model with 13 real-protocol-backed orthogonal domain ports (46 methods) and 83 canonical target-dimensional flat capabilities in `core/capability` with bucketed cooldowns (`none`, `interactive`, `public`).
  - Replaced boolean-gated SDK sub-client accessors with 12 live single-value sub-clients on `*sdk.AccountHandle` (`Auth`, `Entities`, `Relations`, `Rooms`, `Messaging`, `Content`, `Interactions`, `Collections`, `Tags`, `Watches`, `Media`, `Insights`) backed by universal Waterfall hooks (`TopicHookOutboundCommand`, `TopicHookInboundEvent`).
  - Removed all production `transport_memory.go` simulators, `poller.go` loops, and `use_in_memory_transport` flags across real providers; replaced per-provider polling with persisted `WatchScheduler` (`WatchStore`) and `DraftScheduleRunner` (`DraftStore`) in `core/engine`.
  - Standardized `SubjectRef` addressing (`self`, `user`, `conversation`, `room`, `official_account`, `shop`, `symbol`, `feed`, `message`, `publication`, `draft`, `comment`, `collection`), typed `Entity` facets (`ShopFacet`, `SymbolFacet`), `MediaPolicy`, and 13 canonical `ExtraSchema.Scope` values.
  - Verified all real providers against `httptest.Server` wire-contract TCK suites (`CoreSuite`, `CapabilityParitySuite`, and `PortSuites`).
  - Updated `provider/xiaohongshu_personal` (32 caps, 9 ports; dropped unbacked static `ListBoards`/`TaxonomyPort`, added `SubjectRef.Token` `xsec_token` round-trip and `SessionTierGuestReadOnly` gateway fallback).
  - Updated `provider/xueqiu_personal` (29 caps, 8 ports; first-class `SubjectSymbol` entity & stock timeline, anonymous read-only fallback with live cookie upgrade; omitted unbacked `RelationActSymbol`).
  - Updated `provider/dianping_personal` (23 caps, 9 ports; first-class `SubjectShop` entity, `RelationActShop`, PUA obfuscation flag on `ShopFacet.Obfuscated`, and `member_id`-gated gateway fallback; omitted unbacked `PublishReviewShop` and `ListRelations`).
  - Updated `tools/dev` (`doctor`, `release`, `smoke-consumer`, tests) and `examples/sdk-demo/main.go` for the 7-module workspace and single-value SDK.

## [0.1.0] - 2026-12-28

### Added

- Initial pure Go in-process capability SDK release (root facade, zero-dependency `core/`, typed `sdk/`, `testing/societytest` TCK, `tools/dev` runner, encrypted `SecretBox`, `MediaSigner`, `ReentrancyGuard`, LIFO `Scope` teardown, and graceful drain).
- Initial multi-platform provider implementations across WeChat, Telegram, X (Twitter), TikTok, Douyin, Xiaohongshu, Xueqiu, Dianping, and `mock.memory`.
