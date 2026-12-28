# Changelog

All notable changes to Society are documented in this file.

The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added

- **Pure-Go native Linux PC WeChat protocol in `provider/wechat_personal`** (no external daemon or CGO required by default)
  - Adapted from `wechaty/go-wechaty-puppet-linux` (`Apache-2.0`; attributions in `provider/wechat_personal/NOTICE` and `THIRD_PARTY_NOTICES.md`).
  - Supports 22 native capabilities (`auth.qr` with auto-refresh and QR URL decoding, encrypted session recovery, text with `@mentions`, images, videos, SILK voice and pluggable `VoiceTranscoder`, file/large-file uploads, link cards, contact cards, location pins, recall, zero-reupload app-message forwarding, contact/room inventory sync, friend request handling with private tickets, room management and QR codes, contact label CRUD and merging, CDN media downloads with image quality selection, and avatars).
  - Preserves backward-compatible `agent-wechat` HTTP+SSE daemon mode (`transport_mode: "daemon"` or `daemon_url`, 50 static capabilities) and simulator mode (`transport_mode: "memory"` or `use_in_memory_transport: true`).
  - Moved `provider/wechat_personal` to the isolated `go.mod` tier in `tools/dev/doctor.go`.
- **`ConversationPort` extensions (10 -> 13 methods; SDK sub-client total 31 -> 34)**
  - Added `domain.RoomQRCode`, `GetRoomQRCode` (read-only), `CreateContactLabel` (write-guarded, idempotent), and `DeleteContactLabel` (write-guarded) across `core/domain`, `core/seam/provider`, `core/engine`, `sdk`, `provider/mock`, `testing/societytest`, and `provider/wechat_personal`.
- **New `provider/x_personal` (`x.personal_web`) module (18 workspace modules, 14 built-in providers)**
  - Zero-external-dependency X Web GraphQL, DM, bookmark, chunked media upload, profile, analytics, and publishing adapter supporting user tickets (`cookie` or `auth_token` + `ct0`, optional `twid`), `query_ids` overrides, opt-in `query_id_manifest_url`, pluggable `TransactionIDGenerator`, and `watch_users` polling.
  - Exposes 32 static capabilities across 10 optional ports and gracefully degrades to 11 guest read-only capabilities when unauthenticated, hot-upgrading via `AuthPort.SubmitAuth`.
- **Expanded private-protocol Web providers**
  - `x.guest_web`: expanded from 7 -> 10 static caps across 5 ports (no `AuthPort`), adding `DirectoryTargets`, `EngageCommentsRead`, `FeedArticleRead`, `query_ids` overrides, and `GetUserByRestID`.
  - `xueqiu.personal_web`: expanded from 22 -> 27 static caps (10 -> 12 anonymous read-only caps), adding `PublishArticleHTML`, `AnalyticsAccount`, `AnalyticsContent`, `ProfileWrite`, `FeedPin`, and `ListHomeTimeline`.
  - `dianping.personal_web`: expanded from 14 -> 20 static caps with 15-cap `gateway_read_only` fallback, fixing `SearchMembers` and adding review reply/delete/flower, `UpdateOwnProfile`, `ReadArticle`, remote follow, collection CRUD, and `watch_shops` polling.
  - `douyin.personal_web`: expanded from 28 -> 33 static caps, adding `AuthCode` cookie/ticket hot-auth, `PublishDraft`, `EngageCommentsPin`, `FeedPin`, `ProfileWrite`, and `watch_users` polling.
  - `xiaohongshu.personal_web`: expanded from 26 -> 29 static caps with 10-cap `gateway_read_only` fallback, adding cookie hot-auth, `EngageCommentsPin`, `FeedPin`, `ProfileWrite`, and `watch_users` polling.

## [0.1.0] - 2026-12-28

### Added

- **Pure Go in-process capability SDK (17 workspace modules, zero third-party dependencies)**
  - Root facade `github.com/eslizn/society` (`society.New`, `NewFromEngine`, `NewMemoryStore`, functional options).
  - Zero-dependency kernel `github.com/eslizn/society/core` (`scope`, `event`, `i18n`, `capability`, `domain`, `security`, `engine`, `seam/{provider,storage,webhook}`, `storage/memory`).
  - Typed, capability-gated client `github.com/eslizn/society/sdk` with 13 account sub-clients (including `AccountMediaClient` `UploadMedia`, `DownloadMedia`, and `ResolveMediaRef`) and live listeners (`OnMessage`, `OnPublication`).
  - Automated conformance suite `github.com/eslizn/society/testing/societytest` (`CoreSuite` + auto-discovered `PortSuites` TCK).
  - Zero-dependency cross-platform toolchain `github.com/eslizn/society/tools/dev` (`fmt`, `vet`, `test`, `doctor`, `demo`, `smoke-consumer`, `release-prepare`, `release-tags`).
- **Capability model & 14 optional segregated ports**
  - 65 canonical capabilities (5 runtime tiers + 60 business capabilities) with dual-layer static and runtime resolution.
  - Namespaced `Extras` with `ExtraSchemas`, three-state `MediaRef` (`blob_sha256`, `remote_url`, `inline_bytes <= 2 MiB`), optional `Publication` author metadata, and isolated `event.inbound.publication` vs `event.publication` topics.
  - Structured `AccessChannel` and `AccountKind` (including `AccountKindGuest`) metadata on every `ProviderDescriptor`.
- **12 provider submodules (13 built-in providers)**
  - `mock.memory` (`provider/mock`) — full 14-port in-memory reference provider.
  - `wechat.personal` (`provider/wechat_personal`) — `agent-wechat` HTTP+SSE personal adapter.
  - `wechat.oa` (`provider/wechat_oa`) — WeChat Official & Service Account official API adapter.
  - `telegram.bot` & `telegram.mtproto` (`provider/telegram`) — Telegram Bot API and MTProto adapters.
  - `douyin.open_api` (`provider/douyin_open`) — Douyin Open Platform official OAuth2/Webhook adapter.
  - `douyin.personal_web` (`provider/douyin_personal`) — Douyin personal Web/creator adapter.
  - `xiaohongshu.personal_web` (`provider/xiaohongshu_personal`) — Xiaohongshu personal Web/creator adapter with optional gateway fallback.
  - `xueqiu.personal_web` (`provider/xueqiu_personal`) — Xueqiu user and stock ticker adapter (22 logged-in caps; 10 anonymous read-only caps).
  - `dianping.personal_web` (`provider/dianping_personal`) — Dianping C-side feed, review, and metrics adapter with PUA obfuscation flag and optional gateway fallback.
  - `x.api_v2` (`provider/x`) — X (Twitter) API v2 official adapter.
  - `x.guest_web` (`provider/x_guest`) — Zero-account, zero-cookie X Guest GraphQL user post subscription adapter with chronological `UserTweets` filtering and cursor pagination.
  - `tiktok.api` (`provider/tiktok`) — TikTok Content Posting API v2 adapter.
- **Built-in safety & reliability guardrails**
  - Account-level `WriteEnabled`, send `Cooldown`, 24-hour idempotency deduplication, `SecretBox` (AES-256-GCM + HKDF) secret encryption with `***` masking, `MediaSigner` HMAC-SHA256 signed URLs, `ReentrancyGuard`, LIFO `Scope` cleanup, and graceful shutdown drain.
  - Explicit `core/domain` sentinel error boundaries and zero `os.Getenv`/`os.LookupEnv` reads in non-test code.
- **Documentation & release readiness**
  - Full-English documentation across `README.md`, `docs/architecture.md`, `docs/capability-model.md`, and `AGENTS.md`.
  - MIT `LICENSE`, `SECURITY.md`, `CONTRIBUTING.md`, runnable GoDoc `Example*` tests, and `GOWORK=off` external consumer smoke verification in CI.
