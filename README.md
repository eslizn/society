# Society

**Society** is a unified pure-Go capability SDK for instant messaging (IM) and social/content platforms. It normalizes **official open APIs**, **native client protocols**, and **guest/fallback web sessions** behind one `SubjectRef`-addressed capability model so you can manage accounts, send and edit messages, administer rooms, publish media and articles, moderate comments, monitor users/shops/stock tickers, manage collections and tags, and read analytics through pluggable providers.

---

## What You Can Do

| Scenario | Capabilities & Actions | Supported Providers |
|---|---|---|
| **Instant Messaging & Direct Messages** | Send, edit, forward, recall, pin, search, and read message history; mark conversations read | `wechat.personal`, `wechat.oa`, `telegram.mtproto`, `telegram.bot`, `douyin.personal_web`, `x.api_v2`, `x.web` |
| **Contacts, Entities, Shops & Tickers** | Read self/user/conversation/room/shop/symbol profiles, fetch QR codes, update metadata, sync directories | `wechat.personal`, `wechat.oa`, `telegram.mtproto`, `telegram.bot`, `douyin.personal_web`, `xiaohongshu.personal_web`, `xueqiu.personal_web`, `dianping.personal_web`, `x.api_v2`, `x.web`, `tiktok.api` |
| **Social Graph & Relationships** | List followers/friends and follow, unfollow, accept, or follow shops | `wechat.personal`, `douyin.personal_web`, `xiaohongshu.personal_web`, `xueqiu.personal_web`, `dianping.personal_web` (users & shops), `x.api_v2`, `x.web` |
| **Group Room Lifecycle & Moderation** | Create and leave rooms, list/add/remove members, restrict/moderate participants | `wechat.personal`, `telegram.mtproto`, `telegram.bot` |
| **Multi-Platform Content Publishing** | Publish text, image, gallery, video, and HTML articles; sync remote drafts and remote schedules; schedule locally | `wechat.oa`, `telegram.mtproto`, `telegram.bot`, `douyin.personal_web`, `douyin.open_api`, `xiaohongshu.personal_web`, `xueqiu.personal_web`, `tiktok.api`, `x.api_v2`, `x.web` |
| **Comments, Reactions, Pinning & Deletion** | Read and post comments or shop reviews; react, pin, recall, and delete publications, messages, comments, or collections | `wechat.personal`, `wechat.oa`, `telegram.mtproto`, `telegram.bot`, `douyin.personal_web`, `douyin.open_api`, `xiaohongshu.personal_web`, `xueqiu.personal_web`, `dianping.personal_web`, `x.api_v2`, `x.web` |
| **Watch Rules & Local Scheduling** | Persist engine-managed watch rules (`watch.local`) for users, shops, or tickers and durable local drafts/schedules (`draft.local`, `schedule.local`) | Available automatically whenever a provider supports the underlying read/publish capability |
| **Collections & Taxonomy Tags** | Bookmark/save items, attach notes, and list/create/delete/assign contact labels, subscriber tags, and collection folders | `wechat.personal`, `wechat.oa`, `douyin.personal_web`, `xiaohongshu.personal_web`, `xueqiu.personal_web`, `dianping.personal_web`, `x.api_v2`, `x.web` |
| **Media, Analytics & Article Extraction** | Stream media upload/download, fetch account/content/shop metrics, extract full-text articles, and handle inbound webhooks | All providers (scoped to each platform's real protocol) |

---

## Supported Providers (13 Flat Single-`NewFactory()` Providers)

| Platform | Provider ID | Package | Access Channel | Account Kind | Static Caps | Ports | Auth / Fallback Tier |
|---|---|---|---|---|---:|---:|---|
| **WeChat** | `wechat.personal` | `provider/wechat_personal` (isolated `go.mod`) | `private` | `personal` | 27 | 8 | QR login; pure-Go native Linux PC MMTLS protocol (no daemon, no CGO) |
| **WeChat** | `wechat.oa` | `provider/wechat_oa` | `official` | `official_account` | 21 | 8 | AppID/Secret token config + XML/AES webhook |
| **Telegram** | `telegram.mtproto` | `provider/telegram_mtproto` | `official` | `personal` | 30 | 8 | Auth code + `bridge_url` |
| **Telegram** | `telegram.bot` | `provider/telegram_bot` | `official` | `bot` | 21 | 7 | Bot token + Secret Header webhook |
| **Douyin** | `douyin.personal_web` | `provider/douyin_personal` | `private` | `personal` | 36 | 11 | QR / Cookie hot-auth (`SM3`, `a_bogus`, `X-Bogus`, Volcengine SigV4) |
| **Douyin** | `douyin.open_api` | `provider/douyin_open` | `official` | `open_authorized` | 15 | 6 | OAuth2 + `X-Douyin-Signature` webhook |
| **Xiaohongshu** | `xiaohongshu.personal_web` | `provider/xiaohongshu_personal` | `private` | `personal` | 32 | 9 | QR / SMS / Cookie; optional `data_gateway_url` read-only fallback (10 caps) |
| **Xueqiu** | `xueqiu.personal_web` | `provider/xueqiu_personal` | `private` | `personal` | 29 | 8 | Cookie; automatic anonymous read-only fallback (10 caps) |
| **Dianping** | `dianping.personal_web` | `provider/dianping_personal` | `private` | `personal` | 23 | 9 | Cookie; optional `data_gateway_url` read-only fallback (10–13 caps by `member_id`) |
| **X (Twitter)** | `x.api_v2` | `provider/x_api` | `official` | `open_authorized` | 27 | 9 | OAuth2 (plan-tier capability gating) |
| **X (Twitter)** | `x.web` | `provider/x_web` | `private` | `personal` | 33 | 10 | Cookie/ticket; guest fallback default & `guest_only: true` lock-down |
| **TikTok** | `tiktok.api` | `provider/tiktok_api` | `official` | `creator` | 9 | 6 | OAuth2 + HMAC webhook |
| **Mock** | `mock.memory` | `provider/mock` | `mock` | `mock` | 83 | 13 | In-memory TCK reference provider (full 83 canonical caps) |

---

## Orthogonal Domain Port Matrix (13 Providers × 13 Ports)

Legend: `●` Supported | `◐` Partial / fallback-gated | `○` Not supported

| Provider ID | Auth | Entity | Relation | Room | Messaging | Content | RemoteDraft | Interaction | Collection | Taxonomy | Media | Insight | Webhook |
|---|---|---|---|---|---|---|---|---|---|---|---|---|---|
| `wechat.personal` | ◐ | ● | ◐ | ● | ● | ○ | ○ | ◐ | ○ | ● | ● | ○ | ○ |
| `wechat.oa` | ○ | ◐ | ○ | ○ | ◐ | ◐ | ● | ◐ | ○ | ● | ● | ◐ | ● |
| `telegram.mtproto` | ◐ | ◐ | ○ | ● | ● | ● | ○ | ◐ | ○ | ○ | ● | ◐ | ○ |
| `telegram.bot` | ○ | ◐ | ○ | ◐ | ◐ | ◐ | ○ | ◐ | ○ | ○ | ● | ○ | ● |
| `douyin.personal_web` | ◐ | ● | ● | ○ | ◐ | ● | ● | ● | ◐ | ◐ | ● | ◐ | ○ |
| `douyin.open_api` | ◐ | ○ | ○ | ○ | ○ | ◐ | ○ | ◐ | ○ | ○ | ● | ◐ | ● |
| `xiaohongshu.personal_web` | ● | ◐ | ● | ○ | ○ | ● | ● | ● | ◐ | ○ | ● | ◐ | ○ |
| `xueqiu.personal_web` | ◐ | ● | ● | ○ | ○ | ● | ○ | ◐ | ◐ | ○ | ● | ● | ○ |
| `dianping.personal_web` | ◐ | ◐ | ◐ | ○ | ○ | ◐ | ○ | ◐ | ● | ◐ | ◐ | ● | ○ |
| `x.api_v2` | ◐ | ◐ | ● | ○ | ◐ | ● | ○ | ◐ | ◐ | ○ | ● | ◐ | ○ |
| `x.web` | ◐ | ◐ | ● | ○ | ◐ | ● | ○ | ◐ | ◐ | ◐ | ● | ● | ○ |
| `tiktok.api` | ◐ | ◐ | ○ | ○ | ○ | ◐ | ● | ○ | ○ | ○ | ○ | ◐ | ● |
| `mock.memory` | ● | ● | ● | ● | ● | ● | ● | ● | ● | ● | ● | ● | ● |

> Every provider listed above is backed strictly by real upstream protocol endpoints—zero production memory simulators and zero hardcoded background polling loops. See [docs/capability-model.md](docs/capability-model.md) for the complete 83-capability reference.

---

## Installation

```bash
go get github.com/eslizn/society@v0.1.0
go get github.com/eslizn/society/provider@v0.1.0
```

Add the isolated native WeChat module only when needed:

```bash
go get github.com/eslizn/society/provider/wechat_personal@v0.1.0
```

> While consuming from a private repository or mirror, set `GOPRIVATE=github.com/eslizn/society*`.

---

## Quick Start

### Scenario 1: Send a Message and Publish Content (Single-Value SDK Sub-Clients)

```go
client, err := society.New(society.WithProvider(mock.NewFactory()))
if err != nil {
	log.Fatal(err)
}
defer client.Close(ctx)

_, _ = client.Accounts().Create(ctx, engine.CreateAccountRequest{
	AccountID:    "demo",
	ProviderID:   "mock.memory",
	WriteEnabled: true,
})
acc, _ := client.Account(ctx, "demo")
_ = acc.Start(ctx)

_, _ = acc.Messaging().SendText(ctx, domain.ConversationSubject("room-1"), "Hello from Society")
_, _ = acc.Content().Publish(ctx, provider.PublishContentRequest{
	Kind: domain.ContentKindPost,
	Body: "Publish once across platforms through a unified API",
})
```

### Scenario 2: Monitor an X User Without an Account (`x.web` Guest-Only Mode + `WatchScheduler`)

```go
client, err := society.New(society.WithProvider(xweb.NewFactory()))
if err != nil {
	log.Fatal(err)
}
defer client.Close(ctx)

stop, _ := client.OnPublication(storage.EventFilter{Platforms: []string{"x"}}, func(_ context.Context, p domain.Publication, _ domain.EventEnvelope) {
	fmt.Printf("[%s] %s\n", p.AuthorHandle, p.Body)
})
defer stop()

_, _ = client.Accounts().Create(ctx, engine.CreateAccountRequest{
	AccountID:  "watch-nasa",
	ProviderID: "x.web",
	Config:     map[string]any{"guest_only": true},
})
acc, _ := client.Account(ctx, "watch-nasa")
_ = acc.Start(ctx)

_, _ = acc.Watches().Put(ctx, domain.WatchRule{
	RuleID:   "nasa-posts",
	Target:   domain.UserSubject("NASA"),
	Interval: time.Minute,
	Enabled:  true,
})
```

---

## Event Delivery, Watch Rules & Local Scheduling

- **Ordered Event Streaming**: `SubscribeEvents` replays retained history and live events in monotonic store `cursor` order. Persist the cursor of the last successfully processed event; `cursor_expired` signals retention gaps.
- **Engine-Managed Watch Rules**: `WatchScheduler` polls enabled `domain.WatchRule` entries persisted in `WatchStore`, deduplicates via persisted cursors, and auto-resumes on restart without provider-specific `poller.go` loops.
- **Local Drafts & Schedules**: `DraftScheduleRunner` manages durable `DraftModeLocal` drafts and scheduled sends/publications persisted in `DraftStore`, enforcing account guardrails when due.

---

## Built-in Safety & Shutdown

- **Controlled Writes & Bucketed Cooldowns**: Accounts can run in read-only mode (`WriteEnabled: false`). Writes are classified into cooldown buckets (`interactive`, `public`, `none`), protected by 24-hour atomic `CompareAndSwapIdempotency` records. Unknown outcomes block retries until manually reconciled via `ResolveIdempotency`.
- **Encrypted Credentials**: `core/security.SecretBox` (AES-256-GCM + HKDF-SHA256) encrypts sensitive config fields at rest and masks them as `***` on read. Default HTTP transports set `Proxy: nil` and read zero environment variables.
- **Graceful Drain**: Listener stop functions cancel without blocking callbacks. `client.Close(ctx)` drains admitted work, stops drivers with bounded cleanup contexts, disposes `core/scope` hooks in LIFO order, and closes owned stores.

---

## Legal & Compliance Disclaimer

Private-protocol and guest adapters (`wechat.personal`, `douyin.personal_web`, `xiaohongshu.personal_web`, `xueqiu.personal_web`, `dianping.personal_web`, and `x.web`) are provided for authorized personal accounts, integration testing, and compliant research only. You are solely responsible for complying with each platform's Terms of Service, applicable laws, and privacy regulations. Society does not bypass CAPTCHAs, WAFs, or platform access controls.

---

## Further Reading

- End-to-end runnable demo: [examples/sdk-demo/main.go](examples/sdk-demo/main.go)
- Capability model and 13-port catalog: [docs/capability-model.md](docs/capability-model.md)
- System architecture and 7-module topology: [docs/architecture.md](docs/architecture.md)
- Engineering specification and contributor rules: [AGENTS.md](AGENTS.md)
- Contributing & release workflow: [CONTRIBUTING.md](CONTRIBUTING.md)
- Changelog: [CHANGELOG.md](CHANGELOG.md)
- Security policy: [SECURITY.md](SECURITY.md)
- License (MIT): [LICENSE](LICENSE)
