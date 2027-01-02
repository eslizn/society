# Capability Model & 13 Optional Domain Ports

Society v2 integrates cross-platform instant messaging (IM) and social/content platform protocols (official APIs, native protocols, and private web/guest adapters) through **minimal `AccountDriver` lifecycles + 13 orthogonal optional ports (48 methods) + 84 target-dimensional flat capabilities + dual-layer runtime resolution**.

---

## 1. Core Contracts: `ProviderFactory` & `AccountDriver`

Every provider directory exposes one `NewFactory()` constructor implementing `core/seam/provider.ProviderFactory`:

```go
type ProviderFactory interface {
    Descriptor() ProviderDescriptor
    NewDriver(ctx context.Context, cfg AccountConfig, host HostServices) (AccountDriver, error)
}

type AccountDriver interface {
    Descriptor() ProviderDescriptor
    Start(ctx context.Context) error
    Stop(ctx context.Context) error
    Health(ctx context.Context) HealthReport
    ResolveCapabilities(ctx context.Context) capability.Report
    Events() <-chan domain.EventEnvelope
}
```

Every `ProviderDescriptor` declares:
- `Type`: `<platform>.<runtime>` or `<platform>.<account>_<channel>` (15 providers).
- `AccessChannel`: `official` | `private` | `mock`.
- `AccountKind`: `personal` | `creator` | `official_account` | `bot` | `enterprise` | `merchant` | `open_authorized` | `guest` | `mock`.
- `StaticCaps`: Theoretical flat capability set backed by real protocol endpoints.
- `AuthMethods`: Structured `[]AuthMethodSpec` describing each supported authentication method (`qr`, `code`, `oauth`, `ticket`), default choice (`Default: true`), localized labels, and stage-scoped input fields (`start` / `submit`). Verified 1:1 against `StaticCaps` by `CapabilityParitySuite`.
- `MediaPolicy`: `AutoPreUpload`, `FetchRemoteURL`, `ReusableMediaTTL`, `MaxUploadBytes`.
- `ConfigSchema` and `ExtraSchemas` using canonical scopes: `account`, `entity`, `relation`, `room`, `message`, `publication`, `draft`, `comment`, `interaction`, `collection`, `tag`, `media`, `event`.

---

## 2. The 13 Optional Segregated Ports (48 Methods)

| # | Port Interface | Methods | Canonical Capabilities |
|---:|---|---|---|
| 1 | `AuthPort` | `StartAuth`, `GetAuth`, `SubmitAuth`, `WatchAuth`, `CancelAuth`, `Logout`, `SessionState` (7) | `auth.qr`, `auth.code`, `auth.oauth`, `auth.ticket` |
| 2 | `EntityPort` | `GetEntity`, `ListEntities`, `UpdateEntity`, `SyncEntities` (4) | `entity.read.{self,user,conversation,room,official_account,shop,symbol,work}`, `entity.qr.{self,room}`, `entity.sync`, `entity.write.{self,user,conversation,room}` |
| 3 | `RelationPort` | `ListRelations`, `ActRelation` (2) | `relation.read.{follow,friend,block}`, `relation.act.{user,official_account,shop,symbol,friend}` |
| 4 | `RoomPort` | `CreateRoom`, `LeaveRoom`, `ListRoomMembers`, `MutateRoomMembers`, `RestrictRoomMember` (5) | `room.{members_read,create,leave,members_add,members_remove,moderate}` |
| 5 | `MessagingPort` | `SendMessage`, `ListMessages`, `EditMessage`, `ForwardMessage`, `SetConversationState` (5) | `messaging.{history,search,mark_read,typing,send,edit,forward}` |
| 6 | `ContentPort` | `GetContent`, `ListContent`, `PublishContent`, `ListComments`, `PostComment` (5) | `content.{read,search}`, `comment.{read,write}`, `publish.{text,image,gallery,video,article_html,review_shop,remote_schedule}` |
| 7 | `RemoteDraftPort` | `SaveRemoteDraft`, `DeleteRemoteDraft` (2) | `publish.remote_draft` |
| 8 | `InteractionPort` | `SetReaction`, `SetPinned`, `DeleteSubject` (3) | `react.{message,publication,comment}`, `pin.{conversation,message,publication,comment}`, `delete.{message,publication,comment,collection}` |
| 9 | `CollectionPort` | `ListCollections`, `GetCollection`, `SaveCollection`, `UpdateCollection` (4) | `collection.{read,bookmark,note}` |
| 10 | `TaxonomyPort` | `ListTags`, `CreateTag`, `DeleteTag`, `AssignTags` (4) | `tag.{read,manage,assign}` |
| 11 | `MediaPort` | `UploadMedia`, `DownloadMedia`, `ResolveMediaRef` (3) | `media.{upload,download}` |
| 12 | `InsightPort` | `GetMetrics`, `ExtractArticle` (2) | `insight.metrics.{account,content,entity}`, `insight.article_extract` |
| 13 | `WebhookInboundPort` | `WebhookSpec`, `HandleWebhook` (2) | `webhook.inbound` |

Engine-derived local capabilities (3): `draft.local`, `schedule.local`, `watch.local` (`watch.local` is read-only under `IsWriteCap`).
Runtime tier capabilities (5): `runtime.official_api`, `runtime.bot_api`, `runtime.mtproto`, `runtime.native_protocol`, `runtime.private_web`.

Total canonical constants in `core/capability.AllCaps()`: **84**.

---

## 3. Dual-Layer Capability Resolution & Bucketed Guardrails

`capability.Report` merges:
1. Provider `StaticCaps` declared in `ProviderDescriptor`.
2. Live driver runtime state (`AccountStatus` and `SessionTier`: `authenticated`, `guest_readonly`, `auth_required`).
3. Engine policy overlays (`WriteEnabled=false`, cooldown buckets `interactive` / `public` / `none`, and shutdown draining).

All 12 live single-value SDK sub-clients on `*sdk.AccountHandle` (`Auth()`, `Entities()`, `Relations()`, `Rooms()`, `Messaging()`, `Content()`, `Interactions()`, `Collections()`, `Tags()`, `Watches()`, `Media()`, `Insights()`) enforce these checks uniformly in `core/engine`. `Auth()` additionally exposes `Methods(ctx)` (live capability-filtered `[]AuthMethodSpec`), `Get(ctx, sessionID)`, `SetTicket(ctx, secret, fields)` (one-shot ticket injection validating before preempting any active challenge), and `Cancel(ctx, sessionID)`.

---

## 4. Provider Implementation Details (15 Providers)

| Provider ID | Module | Static Caps | Ports | Runtime Notes & Fallback Behavior |
|---|---|---:|---:|---|
| `mock.memory` | `provider/mock` | 76 | 13 | Full in-memory TCK reference provider (all 76 domain port caps; 79 active with engine-derived `*.local`). |
| `wechat.personal` | `provider/wechat_personal` | 27 | 8 | Pure-Go native Linux PC WeChat MMTLS protocol only (no daemon, no CGO). Supports QR login (`AuthSessionManager` polled wrapper over native MMTLS ECDH refresh), encrypted session recovery, text/media/forward/delete, room lifecycle & QR, contact labels, friend requests. |
| `wechat.oa` | `provider/wechat_oa` | 21 | 9 | Official API with `ListContent` via `freepublish/batchget`, HTML articles, remote drafts, subscriber tags, CS messaging, metrics, XML/AES webhooks. |
| `telegram.mtproto` | `provider/telegram_mtproto` | 32 | 8 | Personal MTProto client via `bridge_url` with phone code + one-shot `session_data` ticket auth, full history, room moderation, channel publishing, comments, media, and metrics. |
| `telegram.bot` | `provider/telegram_bot` | 22 | 7 | Bot API with token auth, room member removal/moderation, messaging, channel publishing, reactions/pins/deletes, media, and Secret Header webhooks. |
| `douyin.personal_web` | `provider/douyin_personal` | 36 | 11 | Pure-Go `SM3`/`a_bogus`/`X-Bogus`/Volcengine SigV4; polled QR (`AuthSessionManager` + `EncodeQRPNG` + allowlisted non-redirecting SSO cookie capture) & Ticket auth, IM, publishing, `RemoteDraftPort` (`SaveDraft`/`DeleteAweme`), `TaxonomyPort` (`ListCollectionFolders`), comments, collections, media, metrics. |
| `douyin.open_api` | `provider/douyin_open` | 16 | 6 | Official OAuth2 API (callback URL parsing + one-shot `access_token` ticket injection) with image/gallery/video publish, comments & pin, media, metrics, and `X-Douyin-Signature` webhooks. |
| `xiaohongshu.personal_web` | `provider/xiaohongshu_personal` | 32 | 9 | Pure-Go 3-tier MNS (`0101`/`0201`/`0301`) + `x-s-common` v4.4.3 (`x8: null` cold start, SDK `3.5.6` `b1`, monotonic `x10`, `x12` `_dsl`), X25519 + AES-256-GCM `webSsk` handshake (`x6`/`x7`, persisted as encrypted `web_ssk`), sandboxed pure-Go `goja` `websectiga` evaluation (`WithWebSecTigaFunc`), DES-ECB ZeroPadding `shield/webprofile` (`gid`), and split polling (`POST /api/qrcode/userinfo` -> single-shot `GET /api/sns/web/v1/login/qrcode/status` with `x-login-mode: ""`); polled QR (`AuthSessionManager` + `EncodeQRPNG` + risk-control `FallbackMethods: [ticket]`), SMS code, and validated Ticket auth; `xsec_token` round-trips via `SubjectRef.Token` & `Extras`; `RemoteDraftPort` stores private notes (`draft_mode="private_note"`); optional `data_gateway_url` fallback exposes 10 read-only caps under `SessionTierGuestReadOnly`. |
| `xueqiu.personal_web` | `provider/xueqiu_personal` | 29 | 8 | First-class `SubjectSymbol` entity & stock timeline reads; HTML article publish & `ExtractArticle`; anonymous fallback (`allow_anonymous_fallback: true`) exposes 10 read-only caps under `SessionTierGuestReadOnly` with live ticket upgrade. |
| `dianping.personal_web` | `provider/dianping_personal` | 23 | 9 | First-class `SubjectShop` entity, shop reviews, `RelationActUser` & `RelationActShop`, `CollectionNote`, `TagRead` (`TagScopeCollection`), `ExtractArticle`, PUA obfuscation flag (`ShopFacet.Obfuscated`, `dianping.text_obfuscated`); `data_gateway_url` fallback exposes 10 caps (13 when `member_id` is configured). |
| `weibo.personal_web` | `provider/weibo_personal` | 32 | 9 | Passport V2 QR login (`passport.weibo.com/sso/v2/qrcode/*` with `/sso/signin` CSRF warmup) plus legacy `login.sina.com.cn` JSONP fallback, `data.url` callback & `data.alt` exchange, `50114003`/`50114004`/`50114015` expiry mapping, domain-prioritized hop-by-hop `302` & JS redirect `Set-Cookie` capture, `XSRF-TOKEN` + self UID hydration, and `AuthTicket` fallback; WebIM 1-on-1 DM & group chat (`group:<gid>`), inbound polling (without clearing native unread state), and rolling-session keepalive; Weibo AJAX feeds, publishing, comments, reactions, collections, media upload/download, and metrics. |
| `douban.personal_web` | `provider/douban_personal` | 38 | 11 | Pure-Go hybrid Rexxar mobile JSON + HMAC-SHA1 signed Frodo JSON + PC Web `/j/*` AJAX; first-class `SubjectWork` (`movie`/`tv`/`book`/`music`/`game`) entities, work marks (`wish`/`do`/`collect` + 1–5 star ratings) & Doulists (`CollectionPort` + `TaxonomyPort`), Doumail (`MessagingPort`), group topics (Draft.js blocks) & `LeaveRoom`, personal notes & long-form work reviews (`PublishArticleHTML`), `ExtractArticle`, polled mobile QR login (`AuthSessionManager` + `EncodeQRPNG`) & `db1_`/Cookie Ticket auth, and default `allow_anonymous_fallback: true` exposing 13 read-only caps under `SessionTierGuestReadOnly`; strict `sec.douban.com` anti-bot guard (never computes PoW or solves CAPTCHAs). |
| `x.api_v2` | `provider/x_api` | 28 | 9 | Official X API v2 with OAuth2 (callback URL parsing) & verified one-shot `access_token` ticket injection, `plan_tier` gating, DMs, search, threads, media chunked upload, bookmarks, and metrics. |
| `x.web` | `provider/x_web` | 33 | 10 | Unified X Web GraphQL/REST adapter merging former `x_guest` + `x_personal`: `guest_only: true` lock-down, `allow_guest_fallback: true` default (`SessionTierGuestReadOnly`), live `SubmitAuth` ticket hot-upgrade, bookmark folders (`TaxonomyPort`), scheduled posts, chunked media upload, and `ExtractArticle`. |
| `tiktok.api` | `provider/tiktok_api` | 10 | 6 | Official Content Posting API v2 with OAuth2 (callback URL parsing) & verified one-shot `access_token` ticket injection, video publishing, remote drafts (`SkipDeleteRemoteDraft`), metrics, and HMAC webhooks. |
