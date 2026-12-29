# Society

**Society** is a unified capability Go SDK for instant messaging (IM) and social/content platforms. It brings **official open APIs**, **personal client protocols**, and **zero-account guest channels** behind one consistent capability model, so you can manage accounts, send and receive messages, publish posts and media, moderate comments, subscribe to user or ticker feeds, manage collections, and inspect analytics through pluggable platform providers.

---

## What You Can Do

| Scenario | Capabilities & Actions | Supported Platforms |
|---|---|---|
| **Instant Messaging & Direct Messages** | Send, reply, recall, edit, and forward messages; fetch message history; mark conversations as read | WeChat (Personal / Official Account), Telegram (User / Bot), Douyin Personal, X (Personal / Official) |
| **Conversation Intelligence & Controls** | Search chat history, translate messages, transcribe voice notes, mute or pin conversations, create and leave groups, fetch room QR codes, manage friend requests and create/delete contact labels | WeChat Personal |
| **Contacts & Community Moderation** | Browse conversations and contacts, search users, set aliases, sync directories; inspect/add/remove members, update group titles and announcements, restrict members, pin messages | WeChat (Personal / Official Account), Telegram, Douyin, Xiaohongshu, Xueqiu, Dianping, X |
| **Multi-Platform Content Publishing** | Publish text posts, single images, multi-image galleries, short/long videos, and rich HTML articles; save drafts, schedule posts, check status, and delete publications | WeChat (Moments / Official Account), Telegram, Douyin (Personal / Open Platform), Xiaohongshu, Xueqiu, TikTok, X (Personal / Official) |
| **Comments & Reactions** | List comments or shop reviews; post and reply to comments, delete comments, pin featured comments; like or react | WeChat (Moments / Official Account), Telegram, Douyin (Personal / Open Platform), Xiaohongshu, Xueqiu, Dianping, X (Personal / Guest / Official) |
| **User & Ticker Feed Subscriptions** | Browse user timelines and community feeds, read full-length articles, pin feed items; follow/unfollow targets; continuously receive new posts from specific users, shops, or stock tickers | WeChat Personal, Douyin Personal, Xiaohongshu, Xueqiu (users & tickers), Dianping (users & shops), X (Personal / Guest) |
| **Collections & Personal Presence** | List, create, update, and delete saved items or notes; view and edit your profile, set text status, and emit typing indicators | WeChat Personal, Douyin Personal, Xiaohongshu, Xueqiu, Dianping, X Personal |
| **Analytics & Payments** | Fetch account-level follower/engagement metrics and per-post or per-shop metrics; inspect and accept transfers or open red packets | WeChat Official Account, Telegram User, Douyin, Xiaohongshu, Xueqiu, Dianping, TikTok, X, WeChat Personal (payments) |

---

## Supported Platforms & Channels

| Platform | Channel ID | Access Channel | Account Kind | Login / Credentials | Primary Use Cases |
|---|---|---|---|---|---|
| **WeChat** | `wechat.personal` | Private protocol | Personal | QR code login (**no daemon required by default**; optional daemon mode) | Native direct/group chat, media & voice notes, room QR codes, friend requests & label management; optional daemon adds Moments, translate/transcribe, favorites & payments |
| **WeChat** | `wechat.oa` | Official API | Official / Service Account | App credentials | Customer service replies, rich-text articles & drafts, comment curation, analytics, callbacks |
| **Telegram** | `telegram.mtproto` | Official API | Personal | Verification code login | Full message history, directory sync, group moderation, channel publishing, comments, metrics |
| **Telegram** | `telegram.bot` | Official API | Bot | Bot token | Group automation, messaging & editing, channel publishing, real-time callbacks |
| **Douyin** | `douyin.personal_web` | Private protocol | Personal | QR code or Cookie / ticket login | Direct messages, drafts & scheduled image/video publishing, comments & pinning, feeds & watch polling, profile edits, collections, analytics |
| **Douyin** | `douyin.open_api` | Official API | Open-authorized | OAuth | Image/video publishing & deletion, comment replies & pinning, analytics, callbacks |
| **Xiaohongshu** | `xiaohongshu.personal_web` | Private protocol | Personal | QR, SMS code, or Cookie login (**gateway read-only mode supported**) | Image/video notes, drafts & scheduling, comments & pinning, feeds & watch polling, profile edits, collections, analytics |
| **Xueqiu** | `xueqiu.personal_web` | Private protocol | Personal | Code / Cookie login (**anonymous read-only supported**) | Follow users & stock tickers (e.g. `SH600519`), read & publish articles, pin posts, profile edits, metrics; anonymous read-only browsing supported |
| **Dianping** | `dianping.personal_web` | Private protocol | Personal | Code / Cookie login (**gateway read-only mode supported**) | Subscribe to user feeds & shop reviews, read guides, reply/delete/like reviews, profile edits, read/write collections, metrics |
| **X (Twitter)** | `x.api_v2` | Official API | Open-authorized | OAuth | Posts, media, direct messages, engagement, official analytics |
| **X (Twitter)** | `x.personal_web` | Private protocol | Personal | Cookie / session ticket (**guest read-only fallback supported**) | Direct messages, tweets/threads/media/scheduled publishing, replies & reactions, bookmarks & folders, profile edits, feed pinning, watch polling, metrics |
| **X (Twitter)** | `x.guest_web` | Private protocol | Guest (no login) | **No account / no cookie required** | Look up public profiles, replies, articles, and post metrics; subscribe chronologically to new posts (retweets filtered by default) |
| **TikTok** | `tiktok.api` | Official API | Creator | OAuth | Video publishing & drafts, media upload/download, account & video analytics, callbacks |
| **Local Mock** | `mock.memory` | Mock | Mock | None | Local development, demos, and testing across all 63 business capabilities |

> Dual- and multi-channel platforms (WeChat, Douyin, Telegram, and X) are completely independent—choose any channel or run them side by side based on your compliance and product requirements.

---

## Capability Domain Matrix (14 Channels × 14 Domains)

Legend: `●` Full support | `◐` Partial support (or subject to guest/gateway/platform limits) | `○` Not supported

| Channel ID | Auth | Messaging | Directory | Room Admin | Publishing | Engagement | Media | Analytics | Webhooks | Profile & Status | Conv. Ext. | Feed & Subs | Collections | Payments |
|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|
| `wechat.personal` | ◐ | ◐ | ● | ◐ | ◐ | ◐ | ● | ○ | ○ | ● | ● | ● | ● | ● |
| `wechat.oa` | ○ | ◐ | ◐ | ○ | ◐ | ◐ | ● | ● | ● | ○ | ○ | ○ | ○ | ○ |
| `telegram.mtproto` | ◐ | ● | ◐ | ● | ◐ | ◐ | ● | ● | ○ | ○ | ○ | ○ | ○ | ○ |
| `telegram.bot` | ○ | ◐ | ◐ | ◐ | ◐ | ◐ | ● | ○ | ● | ○ | ○ | ○ | ○ | ○ |
| `douyin.personal_web` | ◐ | ◐ | ◐ | ○ | ◐ | ● | ● | ● | ○ | ◐ | ○ | ◐ | ● | ○ |
| `douyin.open_api` | ◐ | ○ | ○ | ○ | ◐ | ◐ | ● | ● | ● | ○ | ○ | ○ | ○ | ○ |
| `xiaohongshu.personal_web` | ◐ | ○ | ◐ | ○ | ◐ | ● | ● | ● | ○ | ◐ | ○ | ◐ | ● | ○ |
| `xueqiu.personal_web` | ◐ | ○ | ◐ | ○ | ◐ | ◐ | ● | ● | ○ | ◐ | ○ | ● | ● | ○ |
| `dianping.personal_web` | ◐ | ○ | ◐ | ○ | ○ | ◐ | ◐ | ● | ○ | ◐ | ○ | ◐ | ● | ○ |
| `x.api_v2` | ◐ | ◐ | ◐ | ○ | ◐ | ◐ | ● | ● | ○ | ○ | ○ | ○ | ○ | ○ |
| `x.personal_web` | ◐ | ◐ | ◐ | ○ | ◐ | ◐ | ● | ● | ○ | ◐ | ○ | ● | ● | ○ |
| `x.guest_web` | ○ | ○ | ◐ | ○ | ○ | ◐ | ◐ | ◐ | ○ | ○ | ○ | ◐ | ○ | ○ |
| `tiktok.api` | ◐ | ○ | ○ | ○ | ◐ | ○ | ● | ● | ● | ○ | ○ | ○ | ○ | ○ |
| `mock.memory` | ● | ● | ● | ● | ● | ● | ● | ● | ● | ● | ● | ● | ● | ● |

---

## Full Capability Matrix (63 Capabilities × 14 Channels)

Legend: `✓` Supported | `✓*` Available without full login (guest mode on `x.personal_web`, anonymous mode on `xueqiu.personal_web`, or gateway read-only mode on `xiaohongshu.personal_web` / `dianping.personal_web`; on `dianping.personal_web`, `profile.read`, `analytics.account`, and `collection.read` require `member_id`) | `—` Not supported

| Domain | Capability | Capability Key | wechat.<br>personal | wechat.<br>oa | telegram.<br>mtproto | telegram.<br>bot | douyin.<br>personal_web | douyin.<br>open_api | xiaohongshu.<br>personal_web | xueqiu.<br>personal_web | dianping.<br>personal_web | x.<br>api_v2 | x.<br>personal_web | x.<br>guest_web | tiktok.<br>api | mock.<br>memory |
|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|
| Auth | QR code login | `auth.qr` | ✓ | — | — | — | ✓ | — | ✓* | — | — | — | — | — | — | ✓ |
| Auth | Code / cookie login | `auth.code` | — | — | ✓ | — | ✓ | — | ✓* | ✓* | ✓* | — | ✓* | — | — | ✓ |
| Auth | OAuth login | `auth.oauth` | — | — | — | — | — | ✓ | — | — | — | ✓ | — | — | ✓ | ✓ |
| Messaging | Send message | `messaging.send` | ✓ | ✓ | ✓ | ✓ | ✓ | — | — | — | — | ✓ | ✓ | — | — | ✓ |
| Messaging | Reply to message | `messaging.reply` | ✓ | ✓ | ✓ | ✓ | ✓ | — | — | — | — | — | ✓ | — | — | ✓ |
| Messaging | Recall message | `messaging.recall` | ✓ | — | ✓ | ✓ | — | — | — | — | — | — | — | — | — | ✓ |
| Messaging | Edit message | `messaging.edit` | — | — | ✓ | ✓ | — | — | — | — | — | — | — | — | — | ✓ |
| Messaging | Forward message | `messaging.forward` | ✓ | — | ✓ | ✓ | — | — | — | — | — | — | — | — | — | ✓ |
| Messaging | Message history | `messaging.history` | ✓ | — | ✓ | — | ✓ | — | — | — | — | ✓ | ✓ | — | — | ✓ |
| Messaging | Mark as read | `messaging.mark_read` | ✓ | — | ✓ | — | ✓ | — | — | — | — | — | ✓ | — | — | ✓ |
| Directory | List conversations / targets | `directory.targets` | ✓ | ✓ | ✓ | ✓ | ✓ | — | ✓ | ✓* | ✓* | ✓ | ✓* | ✓ | — | ✓ |
| Directory | Get & search contacts | `directory.contacts` | ✓ | ✓ | ✓ | ✓ | ✓ | — | ✓* | ✓* | ✓* | ✓ | ✓* | ✓ | — | ✓ |
| Directory | Set contact alias | `directory.alias` | ✓ | ✓ | — | — | — | — | — | — | — | — | — | — | — | ✓ |
| Directory | Sync directory | `directory.sync` | ✓ | ✓ | ✓ | — | ✓ | — | ✓ | ✓* | ✓* | — | ✓ | — | — | ✓ |
| Directory | Handle friend requests | `room.friendship` | ✓ | — | — | — | — | — | — | — | — | — | — | — | — | ✓ |
| Room Admin | Read room & members | `room.read` | ✓ | — | ✓ | ✓ | — | — | — | — | — | — | — | — | — | ✓ |
| Room Admin | Add & remove members | `room.members` | ✓ | — | ✓ | ✓ | — | — | — | — | — | — | — | — | — | ✓ |
| Room Admin | Set room topic | `room.topic` | ✓ | — | ✓ | ✓ | — | — | — | — | — | — | — | — | — | ✓ |
| Room Admin | Set room announcement | `room.announce` | ✓ | — | ✓ | ✓ | — | — | — | — | — | — | — | — | — | ✓ |
| Room Admin | Restrict / mute member | `room.moderate` | — | — | ✓ | ✓ | — | — | — | — | — | — | — | — | — | ✓ |
| Room Admin | Pin message | `room.pin` | ✓ | — | ✓ | ✓ | — | — | — | — | — | — | — | — | — | ✓ |
| Publishing | Publish text | `publish.text` | ✓ | — | ✓ | ✓ | — | — | — | ✓ | — | ✓ | ✓ | — | — | ✓ |
| Publishing | Publish image | `publish.image` | ✓ | — | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | — | ✓ | ✓ | — | — | ✓ |
| Publishing | Publish image gallery | `publish.gallery` | ✓ | — | — | — | ✓ | ✓ | ✓ | ✓ | — | ✓ | ✓ | — | — | ✓ |
| Publishing | Publish video | `publish.video` | ✓ | — | ✓ | ✓ | ✓ | ✓ | ✓ | — | — | ✓ | ✓ | — | ✓ | ✓ |
| Publishing | Publish HTML article | `publish.article_html` | — | ✓ | — | — | — | — | — | ✓ | — | — | — | — | — | ✓ |
| Publishing | Save draft | `publish.draft` | — | ✓ | — | — | ✓ | — | ✓ | — | — | — | — | — | ✓ | ✓ |
| Publishing | Schedule publication | `publish.schedule` | — | — | — | — | ✓ | — | ✓ | — | — | — | ✓ | — | — | ✓ |
| Publishing | Delete publication | `publish.delete` | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | — | ✓ | ✓ | — | — | ✓ |
| Engagement | Read comments / reviews | `engage.comments_read` | ✓ | ✓ | ✓ | — | ✓ | ✓ | ✓* | ✓* | ✓* | ✓ | ✓* | ✓ | — | ✓ |
| Engagement | Post & reply to comment | `engage.comments_reply` | ✓ | ✓ | ✓ | — | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | — | — | ✓ |
| Engagement | Delete comment | `engage.comments_delete` | ✓ | ✓ | ✓ | — | ✓ | — | ✓ | ✓ | ✓ | ✓ | ✓ | — | — | ✓ |
| Engagement | Pin featured comment | `engage.comments_pin` | — | ✓ | — | — | ✓ | ✓ | ✓ | — | — | — | — | — | — | ✓ |
| Engagement | Like / react | `engage.reaction` | ✓ | — | ✓ | ✓ | ✓ | — | ✓ | ✓ | ✓ | ✓ | ✓ | — | — | ✓ |
| Media | Upload media | `media.upload` | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | — | ✓ | ✓ | — | ✓ | ✓ |
| Media | Download & resolve media | `media.download` | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓* | ✓* | ✓* | ✓ | ✓* | ✓ | ✓ | ✓ |
| Analytics | Account metrics | `analytics.account` | — | ✓ | ✓ | — | ✓ | ✓ | ✓ | ✓ | ✓* | ✓ | ✓ | — | ✓ | ✓ |
| Analytics | Content / shop metrics | `analytics.content` | — | ✓ | ✓ | — | ✓ | ✓ | ✓* | ✓* | ✓* | ✓ | ✓* | ✓ | ✓ | ✓ |
| Webhooks | Inbound callbacks | `webhook.inbound` | — | ✓ | — | ✓ | — | ✓ | — | — | — | — | — | — | ✓ | ✓ |
| Profile & Status | Read own profile | `profile.read` | ✓ | — | — | — | ✓ | — | ✓ | ✓ | ✓* | — | ✓ | — | — | ✓ |
| Profile & Status | Update own profile | `profile.write` | ✓ | — | — | — | ✓ | — | ✓ | ✓ | ✓ | — | ✓ | — | — | ✓ |
| Profile & Status | Text status | `profile.status` | ✓ | — | — | — | — | — | — | — | — | — | — | — | — | ✓ |
| Profile & Status | Typing indicator | `presence.typing` | ✓ | — | — | — | — | — | — | — | — | — | — | — | — | ✓ |
| Conv. Ext. | Search messages | `messaging.search` | ✓ | — | — | — | — | — | — | — | — | — | — | — | — | ✓ |
| Conv. Ext. | Translate message | `messaging.translate` | ✓ | — | — | — | — | — | — | — | — | — | — | — | — | ✓ |
| Conv. Ext. | Transcribe voice message | `messaging.transcribe` | ✓ | — | — | — | — | — | — | — | — | — | — | — | — | ✓ |
| Conv. Ext. | Mute / pin conversation | `directory.target_settings` | ✓ | — | — | — | — | — | — | — | — | — | — | — | — | ✓ |
| Conv. Ext. | Manage contact details & labels | `directory.contact_manage` | ✓ | — | — | — | — | — | — | — | — | — | — | — | — | ✓ |
| Conv. Ext. | Read contact labels | `directory.labels_read` | ✓ | — | — | — | — | — | — | — | — | — | — | — | — | ✓ |
| Conv. Ext. | Create room | `room.create` | ✓ | — | — | — | — | — | — | — | — | — | — | — | — | ✓ |
| Conv. Ext. | Leave room | `room.leave` | ✓ | — | — | — | — | — | — | — | — | — | — | — | — | ✓ |
| Conv. Ext. | Advanced room settings | `room.settings` | ✓ | — | — | — | — | — | — | — | — | — | — | — | — | ✓ |
| Conv. Ext. | Read room QR code | `room.qr_code` | ✓ | — | — | — | — | — | — | — | — | — | — | — | — | ✓ |
| Conv. Ext. | Read friend requests | `room.friendship_read` | ✓ | — | — | — | — | — | — | — | — | — | — | — | — | ✓ |
| Feed & Subs | Browse feed / timeline | `feed.read` | ✓ | — | — | — | ✓ | — | ✓* | ✓* | ✓* | — | ✓* | ✓ | — | ✓ |
| Feed & Subs | Pin feed item | `feed.pin` | ✓ | — | — | — | ✓ | — | ✓ | ✓ | — | — | ✓ | — | — | ✓ |
| Feed & Subs | Read full article | `feed.article_read` | ✓ | — | — | — | — | — | — | ✓* | ✓* | — | ✓* | ✓ | — | ✓ |
| Feed & Subs | List subscriptions | `subscription.read` | ✓ | — | — | — | ✓ | — | ✓* | ✓* | ✓* | — | ✓* | ✓ | — | ✓ |
| Feed & Subs | Follow / unfollow & watch | `subscription.write` | ✓ | — | — | — | ✓ | — | ✓* | ✓* | ✓* | — | ✓* | ✓ | — | ✓ |
| Collections | Read collections & tags | `collection.read` | ✓ | — | — | — | ✓ | — | ✓ | ✓ | ✓* | — | ✓ | — | — | ✓ |
| Collections | Create / update / delete items | `collection.write` | ✓ | — | — | — | ✓ | — | ✓ | ✓ | ✓ | — | ✓ | — | — | ✓ |
| Payments | Read transfers & red packets | `payment.read` | ✓ | — | — | — | — | — | — | — | — | — | — | — | — | ✓ |
| Payments | Accept transfer / open red packet | `payment.act` | ✓ | — | — | — | — | — | — | — | — | — | — | — | — | ✓ |

---

## Installation

```bash
go get github.com/eslizn/society@v0.1.0
go get github.com/eslizn/society/provider/x_guest@v0.1.0
```

> Replace `x_guest` with any provider module you need. While consuming from a private repository or mirror, set `GOPRIVATE=github.com/eslizn/society*`.

---

## Quick Start

### Scenario 1: Create an Account, Send a Message, and Publish Content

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

if msg, ok := acc.Messaging(); ok {
	_, _ = msg.SendText(ctx, "room-1", "Hello from Society")
}
if pub, ok := acc.Publishing(); ok {
	_, _ = pub.PublishContent(ctx, provider.PublishContentRequest{
		Kind: domain.ContentKindPost,
		Body: "Publish once across platforms through a unified API",
	})
}
```

### Scenario 2: Subscribe to New Posts from an X User Without an Account

```go
client, err := society.New(society.WithProvider(xguest.NewFactory()))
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
	ProviderID: "x.guest_web",
	Config: map[string]any{
		"watch_users":           []string{"NASA"},
		"poll_interval_seconds": 60,
	},
})
acc, _ := client.Account(ctx, "watch-nasa")
_ = acc.Start(ctx)
```

---

## Aggregated feeds

X Personal, X Guest, and Dianping watch-list queries return successful items with `Partial: true` and sanitized `Failures` if some targets fail. Check both the returned error and `result.Partial`. A successful empty feed is distinct from all targets failing, which returns a domain error. Cancellation stops further queries.

## Event delivery

`SubscribeEvents` reads retained history and live events in store cursor order. Save the cursor of the last successfully processed event for recovery, not the latest store cursor. Slow consumers catch up while history is retained. Use the stream API to observe retention gaps; `OnMessage` and `OnPublication` remain live callback helpers.

## Shutdown

Listener stop functions cancel without waiting and can be called inside callbacks. Call `Close(ctx)` outside callbacks to wait for cleanup. On timeout, cleanup continues; call again to wait for completion. `NewFromEngine` leaves the supplied engine running.

## Built-in Safety

Custom stores must implement `MutateAccount`, `TryLockWrite` and `CompareAndSwapIdempotency` (see [storage contracts](docs/architecture.md)). Engines sharing a store must use the same encryption key.

- **Controlled writes**: Accounts can start in read-only mode to prevent accidental messages or posts. When writes are enabled, per-account cooldowns apply. Supply an idempotency key for duplicate protection on supported operations. Unknown outcomes block retries until [manual reconciliation](docs/architecture.md#keyed-write-recovery).
- **Protected credentials**: The default memory store uses a fresh encryption key. With `society.WithStore(st)`, supply `society.WithSecretBox(box)` using a stable key for persistent accounts. Direct `engine.New` also requires a box. Only explicit `security.NewPlaintextBox()` opts out of encryption for development. Authentication events carry status metadata only; use the direct auth API for challenge details.
- **Transparent errors**: Unauthenticated sessions, rate limits, verification challenges, and deleted items are surfaced as clear domain errors with actionable guidance—never silently swallowed or bypassed.

---

## Legal & Compliance Disclaimer

Private-protocol and guest adapters (`wechat.personal`, `douyin.personal_web`, `xiaohongshu.personal_web`, `xueqiu.personal_web`, `dianping.personal_web`, `x.personal_web`, and `x.guest_web`) are provided for authorized personal accounts, integration testing, and compliant research only. You are solely responsible for complying with each platform's Terms of Service, applicable laws, and privacy regulations, and for any account restrictions arising from their use. Society does not bypass CAPTCHAs, WAFs, or platform access controls.

---

## Further Reading

- End-to-end runnable demo: [examples/sdk-demo/main.go](examples/sdk-demo/main.go)
- Capability model and platform constraints: [docs/capability-model.md](docs/capability-model.md)
- System architecture and module boundaries: [docs/architecture.md](docs/architecture.md)
- Engineering specification and contributor rules: [AGENTS.md](AGENTS.md)
- Contributing & release workflow: [CONTRIBUTING.md](CONTRIBUTING.md)
- Changelog: [CHANGELOG.md](CHANGELOG.md)
- Security policy: [SECURITY.md](SECURITY.md)
- License (MIT): [LICENSE](LICENSE)
