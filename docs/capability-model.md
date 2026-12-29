# Capability Model & 14 Segregated Ports

Society v2 integrates cross-platform instant messaging (IM) and social/content platform protocols (both **official open APIs and private protocols**). Its core goal is to unify authentication, messaging, group moderation, publishing, engagement, media, analytics, subscriptions, collections, and payments under one consistent contract. Through a **minimal core driver + 14 orthogonal optional segregated ports + dual-layer capability resolution + namespaced `Extras`**, host applications depend only on abstract ports while each platform (Telegram, WeChat Personal / Official Account, X Official API / Personal Web / zero-account Guest feed subscription, TikTok, Douyin, Xiaohongshu, Xueqiu, Dianping, and custom platforms) plugs in as an independent `Provider` module.

---

## 1. Minimal Core Contract: `ProviderFactory` & `AccountDriver`

Every platform adapter implements two minimal interfaces defined in `core/seam/provider`:

```go
// ProviderFactory describes provider metadata and credential schema, and constructs account drivers.
type ProviderFactory interface {
    // Descriptor returns static metadata including Type ("<platform>.<runtime>"),
    // StaticCaps, ConfigSchema, and ExtraSchemas.
    Descriptor() ProviderDescriptor

    // NewDriver constructs an AccountDriver using decrypted account config and host runtime services.
    NewDriver(ctx context.Context, cfg AccountConfig, host HostServices) (AccountDriver, error)
}

// AccountDriver is the minimal lifecycle interface for one account instance, containing no write business methods.
type AccountDriver interface {
    Descriptor() ProviderDescriptor
    Start(ctx context.Context) error
    Stop(ctx context.Context) error
    Health(ctx context.Context) HealthReport
    ResolveCapabilities(ctx context.Context) capability.Report
    Events() <-chan domain.EventEnvelope
}
```

### Core Design Constraints

1. **No overloaded getters/setters**: All methods follow explicit symmetrical verb conventions (`Get*` / `Set*` / `List*` / `Send*` / `Reply*` / `Add*` / `Remove*` / `Publish*` / `Delete*`). Methods overloaded by argument count (read with zero args, write with one arg) are forbidden.
2. **Composable optional ports**: An `AccountDriver` implements any subset of the 14 optional port interfaces below. Before dispatching a call, `core/engine` checks both interface implementation and runtime capability activation, returning `domain.ErrUnsupportedCapability` when unavailable.
3. **Provider naming & structured metadata**: Provider types follow `<platform>.<runtime>`, or `<platform>.<account>_<channel>` when distinguishing access channels and account kinds (for example `mock.memory`, `telegram.bot`, `telegram.mtproto`, `wechat.oa`, `wechat.personal`, `x.api_v2`, `x.personal_web`, `x.guest_web`, `tiktok.api`, `douyin.open_api`, `douyin.personal_web`, `xiaohongshu.personal_web`, `xueqiu.personal_web`, `dianping.personal_web`). Every `ProviderDescriptor` explicitly sets typed `AccessChannel` (`official` / `private` / `mock`) and `AccountKind` (`personal` / `creator` / `official_account` / `bot` / `enterprise` / `merchant` / `open_authorized` / `guest` / `mock`) so callers can filter without parsing strings.
4. **Runtime tier capabilities**: 5 canonical runtime tier keys exist: `runtime.official_api` (`RuntimeOfficialAPI`), `runtime.bot_api` (`RuntimeBotAPI`), `runtime.mtproto` (`RuntimeMTProto`), `runtime.native_protocol` (`RuntimeNativeProtocol`), and `runtime.private_web` (`RuntimePrivateWeb`).

---

## 2. The 14 Optional Segregated Ports

| # | Port Interface | Canonical Capabilities (`core/capability`) | Core Methods (Symmetrical Verbs) |
|---|---|---|---|
| 1 | `AuthPort` | `auth.qr`, `auth.code`, `auth.oauth` | `StartAuth`, `SubmitAuth`, `WatchAuth`, `Logout` |
| 2 | `MessagingPort` | `messaging.send`, `messaging.reply`, `messaging.recall`, `messaging.edit`, `messaging.forward`, `messaging.history`, `messaging.mark_read` | `SendMessage`, `ReplyMessage`, `RecallMessage`, `EditMessage`, `ForwardMessage`, `ListMessages`, `MarkRead` |
| 3 | `DirectoryPort` | `directory.targets`, `directory.contacts`, `directory.alias`, `directory.sync`, `room.friendship` | `ListTargets`, `GetContact`, `SearchContacts`, `SetContactAlias`, `SyncDirectory`, `HandleFriendship` |
| 4 | `RoomModerationPort` | `room.read`, `room.members`, `room.topic`, `room.announce`, `room.moderate`, `room.pin` | `GetRoom`, `ListRoomMembers`, `AddRoomMembers`, `RemoveRoomMembers`, `SetRoomTopic`, `SetRoomAnnounce`, `RestrictMember`, `PinMessage` |
| 5 | `PublishingPort` | `publish.text`, `publish.image`, `publish.gallery`, `publish.video`, `publish.article_html`, `publish.draft`, `publish.schedule`, `publish.delete` | `PublishContent`, `SaveDraft`, `SchedulePublish`, `GetPublishStatus`, `DeletePublication` |
| 6 | `EngagementPort` | `engage.comments_read`, `engage.comments_reply`, `engage.comments_delete`, `engage.comments_pin`, `engage.reaction` | `ListComments`, `ReplyComment`, `DeleteComment`, `PinComment`, `SetReaction` |
| 7 | `MediaPort` | `media.upload`, `media.download` | `UploadMedia`, `DownloadMedia`, `ResolveMediaRef` |
| 8 | `AnalyticsPort` | `analytics.account`, `analytics.content` | `GetAccountMetrics`, `GetContentMetrics` |
| 9 | `WebhookInboundPort` | `webhook.inbound` | `WebhookSpec`, `HandleWebhook` (dynamically mounted by `core/engine` via `core/scope` under `/webhooks/{provider}/{account}`) |
| 10 | `ProfilePort` | `profile.read`, `profile.write`, `profile.status`, `presence.typing` | `GetOwnProfile`, `UpdateOwnProfile`, `GetTextStatus`, `SetTextStatus`, `ClearTextStatus`, `SetTyping` (6 methods) |
| 11 | `ConversationPort` | `messaging.search`, `messaging.translate`, `messaging.transcribe`, `directory.target_settings`, `directory.contact_manage`, `directory.labels_read`, `room.create`, `room.leave`, `room.settings`, `room.qr_code`, `room.friendship_read` | `SearchMessages`, `TranslateMessage`, `TranscribeMessage`, `SetTargetSettings`, `CreateRoom`, `LeaveRoom`, `UpdateRoomSettings`, `GetRoomQRCode`, `UpdateContact`, `ListContactLabels`, `CreateContactLabel`, `DeleteContactLabel`, `ListFriendRequests` (13 methods) |
| 12 | `FeedPort` | `feed.read`, `feed.pin`, `feed.article_read`, `subscription.read`, `subscription.write` | `ListFeed`, `GetFeedItem`, `PinFeedItem`, `ReadArticle`, `ListSubscriptions`, `HandleSubscription` (6 methods) |
| 13 | `CollectionPort` | `collection.read`, `collection.write` | `ListCollections`, `GetCollection`, `SaveCollection`, `UpdateCollection`, `DeleteCollection`, `ListCollectionTags` (6 methods) |
| 14 | `PaymentPort` | `payment.read`, `payment.act` | `ListPayments`, `GetPayment`, `HandlePayment` (3 methods; requires `Confirm: true`, guarded by write toggle, cooldown, and idempotency) |

### Aggregate feed failures

`ListFeedResult.Failures` reports the target ID, stable domain code, canonical message, retryability and retry delay. Use `Failure.Sentinel()` to map codes to domain errors. A successful empty page counts as success. If every target fails, the error carries sanitized failures in its details; mixed categories use `ErrUpstreamTemporary`. Results use deterministic target order for deduplication and newest-first publication order.

### Engine Guardrail Pipeline for Port Dispatch

Every write operation dispatched through `core/engine` (such as `SendMessage`, `PublishContent`, `ReplyComment`, or `RemoveRoomMembers`) passes through a uniform guardrail pipeline:

1. **Capability check**: Verifies the `AccountDriver` implements the target port and that the capability is currently `Active` in `ResolveCapabilities()`.
2. **Write toggle check**: Verifies `WriteEnabled` is `true` on the account (otherwise returns `domain.ErrWriteDisabled`).
3. **Idempotency check**: When `idempotency_key` is provided, replays the cached result within the 24-hour window or returns `domain.ErrIdempotencyConflict` on payload mismatch.
4. **Cooldown check**: Enforces per-account `Cooldown` on non-staging write operations (`IsCooldownWriteCap`) to prevent burst risk-control triggers (returns `domain.ErrCooldownActive` with `RetryAfter`). Staging writes (`UploadMedia` and `SaveDraft`) still require `WriteEnabled=true` but are exempt from cooldown enforcement.
5. **Waterfall interception**: Runs synchronous `core/event` Waterfall hooks so host middleware can inspect, mutate, or reject the operation. Modified media, extras and publication capabilities are validated again before dispatch.
6. **Execution & event logging**: Invokes the driver method and appends the ordered `EventEnvelope`.

### 2.1 Extended Ports (Ports #10–#14): Capabilities, Domain Models & SDK Sub-Clients

`core/capability` defines **68 canonical capability keys** (5 runtime tiers including `RuntimePrivateWeb` + 63 port capabilities; 38 write capabilities gated by `IsWriteCap` and 30 read/runtime capabilities). Ports #10–#14 introduced `RuntimeNativeProtocol` and **24 capability keys** (12 write + 12 read):

- **Write capabilities (12)**: `profile.write`, `profile.status`, `presence.typing`, `directory.target_settings`, `directory.contact_manage`, `room.create`, `room.leave`, `room.settings`, `feed.pin`, `subscription.write`, `collection.write`, `payment.act`
- **Read capabilities (12)**: `profile.read`, `messaging.search`, `messaging.translate`, `messaging.transcribe`, `directory.labels_read`, `room.qr_code`, `room.friendship_read`, `feed.read`, `feed.article_read`, `subscription.read`, `collection.read`, `payment.read`

**Added domain types (`core/domain`)**:

- **5 `MessageKind` values**: `MessageKindPat` (`"pat"`), `MessageKindGroupNote` (`"group_note"`), `MessageKindMiniProgram` (`"mini_program"`), `MessageKindChatHistory` (`"chat_history"`), `MessageKindPayment` (`"payment"`)
- **3 enums**:
  - `TypingMode`: `TypingModeTyping` (`"typing"`), `TypingModeRecording` (`"recording"`)
  - `SubscriptionAction`: `SubscriptionActionFollow` (`"follow"`), `SubscriptionActionUnfollow` (`"unfollow"`), `SubscriptionActionStar` (`"star"`), `SubscriptionActionUnstar` (`"unstar"`), `SubscriptionActionMenuClick` (`"menu_click"`)
  - `PaymentAction`: `PaymentActionAcceptTransfer` (`"accept_transfer"`), `PaymentActionRefuseTransfer` (`"refuse_transfer"`), `PaymentActionOpenRedPacket` (`"open_red_packet"`)
- **13 models**: `OwnProfile`, `TextStatus`, `RoomQRCode`, `ContactLabel`, `FriendRequest`, `MessageTranslation`, `MessageTranscript`, `ArticleContent`, `Subscription`, `CollectionItem`, `CollectionTag`, `PaymentItem`, `PaymentActionResult`

**Typed SDK sub-clients (`sdk/social.go`, 34 methods total)**:

| `AccountHandle` Accessor | Returned Sub-Client | Port | Gating Capabilities | Methods |
|---|---|---|---|---|
| `Profile()` | `*ProfileClient` | `ProfilePort` | `profile.read`, `profile.write`, `profile.status`, `presence.typing` | 6 |
| `Conversation()` | `*ConversationClient` | `ConversationPort` | `messaging.search`, `messaging.translate`, `messaging.transcribe`, `directory.target_settings`, `directory.contact_manage`, `directory.labels_read`, `room.create`, `room.leave`, `room.settings`, `room.qr_code`, `room.friendship_read` | 13 |
| `Feed()` | `*FeedClient` | `FeedPort` | `feed.read`, `feed.pin`, `feed.article_read`, `subscription.read`, `subscription.write` | 6 |
| `Collections()` | `*CollectionClient` | `CollectionPort` | `collection.read`, `collection.write` | 6 |
| `Payments()` | `*PaymentClient` | `PaymentPort` | `payment.read`, `payment.act` | 3 |

> **Notes**:
> - `PaymentPort.HandlePayment` double-checks `Confirm: true` in both `core/engine` and `provider/wechat_personal`, and is guarded by `WriteEnabled`, `Cooldown`, and 24-hour `idempotency_key`.
> - To unify public feeds and user subscriptions across platforms, `core/domain.Publication` includes optional author metadata (`AuthorID`, `AuthorName`, `AuthorHandle`, `AuthorAvatarURL`), and the canonical inbound topic `domain.EventTopicInboundPublication` (`"event.inbound.publication"`, matching `engine.TopicInboundPublication` and `sdk.Client.OnPublication`) is strictly isolated from outbound `PublishingPort` events (`event.publication`).

---

## 3. Dual-Layer Capability Resolution (Static + Runtime)

What a platform theoretically supports and what a specific account can execute right now are often different. Society v2 models both via `capability.Report`:

```go
type Report struct {
    // StaticCaps is the theoretical capability set declared by ProviderDescriptor.
    StaticCaps Set

    // ActiveCaps is the live usable capability set after runtime and policy checks.
    ActiveCaps Set

    // DisabledReasons explains why each disabled static capability is unavailable (structured i18n text).
    DisabledReasons map[Cap]i18n.Text

    // Notes carries supplementary hints (quota windows, 48h messaging limits, etc.).
    Notes []i18n.Text

    // SummaryChips provides compact capability and guardrail badges for introspection.
    SummaryChips []SummaryChip
}
```

### Resolution Flow

```mermaid
flowchart LR
    S["1. Provider StaticCaps<br/>(ProviderDescriptor)"] --> M["Dual-Layer Merger<br/>(core/capability)"]
    D["2. Driver Runtime Check<br/>(auth state / tier / API quota)"] --> M
    E["3. Engine Policy Overlay<br/>(WriteEnabled=false / Cooldown / Draining)"] --> M
    M --> R["CapabilityReport<br/>ActiveCaps + DisabledReasons + SummaryChips"]
    R --> SDK["sdk.AccountHandle gates<br/>typed sub-clients"]
```

---

## 4. Namespaced `Extras` & `ExtraSchemas`

To keep platform-specific fields out of core domain structs, Society v2 provides **`Extras`** maps and declarative **`ExtraSchemas`** on `Message`, `ContentDraft`, `Publication`, `Account`, `EventEnvelope`, and related types:

- **Naming rule**: Every extension key must use a `<platform>.<field>` prefix (e.g., `telegram.parse_mode`, `wechat.need_open_comment`, `x.reply_settings`, `x.rest_id`, `tiktok.privacy_level`, `douyin.visibility`, `xiaohongshu.xsec_token`, `xueqiu.symbol`, `xueqiu.is_long_article`, `dianping.feed_type`, `dianping.text_obfuscated`). Unnamespaced keys are rejected during validation.
- **Self-describing schemas**: Each `ProviderDescriptor` declares accepted and emitted field types, enum values, defaults, and multilingual descriptions via `ExtraSchemas`.

---

## 5. Built-in Native Go Provider Capability Matrix

Legend: `●` Full native support | `◐` Partial support or subject to platform permissions/tier/risk controls | `○` Not supported

| Platform & Provider Type | Channel / Account Kind | Module & Deps | Auth | Messaging | Directory | RoomMod | Publishing | Engagement | Media | Analytics | Webhook | Notable `Extras` & Runtime Constraints |
|---|---|---|---|---|---|---|---|---|---|---|---|---|
| **Mock** (`mock.memory`) | `mock` / `mock` | `provider/mock` (0 external deps) | `●` | `●` | `●` | `●` | `●` | `●` | `●` | `●` | `●` | Full 14-port TCK reference driver with fault/latency injection |
| **WeChat Personal** (`wechat.personal`) | `private` / `personal` | `provider/wechat_personal` (isolated `go.mod`) | `◐` (QR) | `◐` (no edit) | `●` | `◐` (no mute/ban) | `◐` (Moments, daemon) | `◐` (no pin, daemon) | `●` | `○` | `○` | `runtime.native_protocol`; pure-Go native Linux PC protocol default (25 caps, no daemon or CGO required, encrypted state recovery, QR auto-refresh, SILK/`VoiceTranscoder`, link/contact/location cards, room QR, label CRUD; under `RoomFriendship`, add/accept work natively while delete/reject require daemon mode; under `DirectoryContactManage`, remark/labels work natively while privacy/star/block require daemon mode) + optional `agent-wechat` HTTP+SSE daemon mode (53 caps, `Proxy: nil`) + `use_in_memory_transport`; `needs_review` never auto-retries |
| **WeChat Official Account** (`wechat.oa`) | `official` / `official_account` | `provider/wechat_oa` (isolated `go.mod`) | `○` (static config) | `◐` (48h CS window) | `◐` (OpenID/tags) | `○` | `◐` (articles/drafts) | `◐` (featured/reply) | `●` (temp/perm) | `●` | `●` (XML/AES) | `wechat.author`, `wechat.digest`, `wechat.need_open_comment`; unverified subscription accounts disable select caps at runtime |
| **Telegram Bot** (`telegram.bot`) | `official` / `bot` | `provider/telegram` (isolated `go.mod`) | `○` (static token) | `◐` (no history/read) | `◐` (known chats) | `◐` (remove members only; no add) | `◐` (channels) | `◐` (reactions) | `●` (<=50MB; `ResolveMediaRef` omits token URL) | `○` | `●` (Secret Header) | `telegram.parse_mode`, `telegram.reply_markup`; `RoomMembers` exposes `RemoveRoomMembers` (`banChatMember`); moderation requires admin privileges |
| **Telegram User** (`telegram.mtproto`) | `official` / `personal` | `provider/telegram` (isolated `go.mod`) | `◐` (Phone/2FA) | `●` | `◐` (no friendship) | `●` | `◐` (channels) | `◐` (reply/delete/react) | `●` (large files) | `●` | `○` | Full history and contacts sync; protected by dynamic FloodWait cooldown |
| **X (Twitter)** (`x.api_v2`) | `official` / `open_authorized` | `provider/x` (isolated `go.mod`) | `◐` (OAuth2 PKCE) | `◐` (DM send/history; no quote reply) | `◐` | `○` | `◐` (Tweet/Thread) | `◐` (reply/like/RT) | `●` (chunked upload) | `●` (tier-based) | `○` | `x.reply_settings`, `x.poll_options`; `MessagingReply` omitted (`ReplyMessage` returns `ErrUnsupportedCapability`); Free/Basic/Pro tiers trim `ActiveCaps` dynamically |
| **X Personal Web** (`x.personal_web`) | `private` / `personal` | `provider/x_personal` (0 external deps) | `◐` (Cookie/Ticket) | `◐` (DM send/reply/history/read) | `◐` | `○` | `◐` (text/image/gallery/video/schedule/delete) | `◐` (no pin) | `●` | `●` | `○` | `runtime.private_web`; `auth_token`+`ct0` (or `cookie`) with optional `twid`, `query_ids` overrides, opt-in `query_id_manifest_url`, pluggable `TransactionIDGenerator`; **32 static caps**, degrades cleanly to **11 guest read-only caps** when unauthenticated; authenticated `ListFeed` defaults to home feed (`FeedKind="watch"` aggregates `watch_users`); HTTP `UpdateCollection` returns `ErrUnsupportedCapability` |
| **X Guest Feed** (`x.guest_web`) | `private` / `guest` | `provider/x_guest` (0 external deps) | `○` (no login) | `○` | `◐` (targets & user lookup) | `○` | `○` | `◐` (read replies) | `◐` (download only) | `◐` (post metrics) | `○` | `runtime.private_web`; zero account/cookie/API key; **10 static caps across 5 ports** (no `AuthPort`); `query_ids` override, `GetUserByRestID`, `ListReplies`, `ReadArticle`, `ListTargets`; `feed_mode`: `originals` / `all` / `highlights` |
| **TikTok Official** (`tiktok.api`) | `official` / `creator` | `provider/tiktok` (0 external deps) | `◐` (OAuth2) | `○` | `○` | `○` | `◐` (video/drafts) | `○` | `●` | `●` | `●` (HMAC; 401 + `ErrPermissionDenied`) | `tiktok.privacy_level`, `tiktok.disable_duet`; unaudited apps restricted to drafts/private |
| **Douyin Open Platform** (`douyin.open_api`) | `official` / `open_authorized` | `provider/douyin_open` (0 external deps) | `◐` (OAuth2) | `○` | `○` | `○` | `◐` (image/video/delete) | `◐` (list/reply/pin) | `●` | `●` | `●` (SHA-1) | `runtime.official_api`; 14 static caps, `X-Douyin-Signature` verification, zero private protocol code |
| **Douyin Personal Web** (`douyin.personal_web`) | `private` / `personal` | `provider/douyin_personal` (0 external deps) | `◐` (QR/Cookie) | `◐` | `◐` | `○` | `◐` (image/video/draft/schedule/delete) | `●` | `●` | `●` | `○` | `runtime.private_web`; pure-Go `SM3`/`a_bogus`/`X-Bogus`/Volcengine `ImageX`/`VOD` SigV4; **33 static caps**, cookie/ticket hot-auth (`AuthCode`), `SaveDraft`, `PinComment`, `PinFeedItem`, `UpdateOwnProfile`, `FeedKind="watch"` & `watch_users` polling |
| **Xiaohongshu Personal Web** (`xiaohongshu.personal_web`) | `private` / `personal` | `provider/xiaohongshu_personal` (0 external deps) | `◐` (QR/Code/Cookie) | `○` | `◐` | `○` | `◐` (image/video/draft/schedule/delete) | `●` | `●` | `●` | `○` | `runtime.private_web`; pure-Go `xhshow` signing + `rnote.dev` gateway fallback across profile/user notes/note detail/comments/search; **29 static caps**, degrades to **10 gateway read-only caps** when logged out with `data_gateway_url`; `SaveDraft` stores self-only private notes (`xiaohongshu.draft_mode="private_note"`); unpin uses `/note/untop` & `/comment/untop`; HTTP `UpdateCollection` returns `ErrUnsupportedCapability` |
| **Xueqiu Personal Web** (`xueqiu.personal_web`) | `private` / `personal` | `provider/xueqiu_personal` (0 external deps) | `◐` (Cookie) | `○` | `◐` | `○` | `◐` (text/image/article/delete) | `◐` (no pin) | `●` | `●` | `○` | `runtime.private_web`; default `api_base_url=https://xueqiu.com`; login detection requires `xq_a_token` plus `xq_is_login=1` or `xq_id_token`; **27 static caps**, degrades to **12 anonymous read-only caps**; article publish (`type=1`), `PinPost`, `UpdateOwnProfile`, `FeedKind="watch"`/`"home"`, HTTP `UpdateCollection` returns `ErrUnsupportedCapability` |
| **Dianping Personal Web** (`dianping.personal_web`) | `private` / `personal` | `provider/dianping_personal` (0 external deps) | `◐` (Cookie) | `○` | `◐` | `○` | `○` | `◐` (no pin) | `◐` (download only) | `●` | `○` | `runtime.private_web`; `dianping.feed_type`, `dianping.shop_id`, `dianping.star`, `dianping.text_obfuscated`; **20 static caps**, degrades to **12-15 gateway read-only caps** without cookie (`ProfileRead`, `AnalyticsAccount`, and `CollectionRead` require `member_id`); `SearchMembers`, review reply/delete/flower, `UpdateOwnProfile`, `ReadArticle`, collection CRUD, `FeedKind="watch"`, `watch_users` + `watch_shops` polling |

### Extended Port Capability Matrix (Ports #10–#14)

| Platform & Provider Type | Profile (#10) | Conversation (#11) | Feed (#12) | Collection (#13) | Payment (#14) | Notes |
|---|---|---|---|---|---|---|
| **Mock** (`mock.memory`) | `●` | `●` | `●` | `●` | `●` | Full-port reference implementation passing all `testing/societytest` suites |
| **WeChat Personal** (`wechat.personal`) | `●` | `●` | `●` | `●` | `●` | Implements 12 optional ports (excluding `AnalyticsPort` and `WebhookInboundPort`): **25 active caps in pure-Go native mode** (default), **53 static caps in daemon mode** (`agent-wechat`); `HandlePayment` requires `Confirm: true` |
| **Douyin Personal Web** (`douyin.personal_web`) | `◐` | `○` | `◐` | `●` | `○` | 10 optional ports, **33 static caps**: `ProfileRead`/`ProfileWrite`, `FeedRead`/`FeedPin`/`Subscription*`, `CollectionRead`/`CollectionWrite`; `watch_users` polling |
| **Xiaohongshu Personal Web** (`xiaohongshu.personal_web`) | `◐` | `○` | `◐` | `●` | `○` | 9 optional ports, **29 static caps** (**10 gateway read-only caps**): `ProfileRead`/`ProfileWrite`, `FeedRead`/`FeedPin`/`Subscription*`, `CollectionRead`/`CollectionWrite`; `watch_users` polling |
| **Xueqiu Personal Web** (`xueqiu.personal_web`) | `◐` | `○` | `●` | `●` | `○` | 9 optional ports, **27 static caps** (**12 anonymous read-only caps**); hot-upgrades via `SubmitAuth` and polls `watch_users`/`watch_symbols` |
| **Dianping Personal Web** (`dianping.personal_web`) | `◐` | `○` | `◐` | `●` | `○` | 8 optional ports, **20 static caps** (**12-15 gateway read-only caps** depending on `member_id`); `ProfileRead`/`ProfileWrite`, `FeedRead`/`FeedArticleRead`/`Subscription*`, `CollectionRead`/`CollectionWrite`; polls `watch_users` & `watch_shops` |
| **X Personal Web** (`x.personal_web`) | `◐` | `○` | `●` | `●` | `○` | 10 optional ports, **32 static caps** (**11 guest read-only caps**); `ProfileRead`/`ProfileWrite`, `FeedRead`/`FeedPin`/`FeedArticleRead`/`Subscription*`, `CollectionRead`/`CollectionWrite`; hot-upgrades via `SubmitAuth` and polls `watch_users` |
| **X Guest Feed** (`x.guest_web`) | `○` | `○` | `◐` | `○` | `○` | 5 optional ports (no `AuthPort`), **10 static caps**; `FeedRead`/`FeedArticleRead`/`SubscriptionRead`/`SubscriptionWrite` drive `watch_users` incremental polling (works with `WriteEnabled: false`) |
| Other built-in providers (`wechat.oa`, `telegram.*`, `x.api_v2`, `tiktok.api`, `douyin.open_api`) | `○` | `○` | `○` | `○` | `○` | Extensible as needed |
