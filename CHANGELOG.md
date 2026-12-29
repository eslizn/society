# Changelog

All notable changes to Society are documented in this file.

The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Changed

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
