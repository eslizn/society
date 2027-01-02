<div align="center">

# Society

**One Go SDK for Instant Messaging & Social Platforms**

Unify **official open APIs**, **native client protocols**, and **zero-login guest feeds** across WeChat, Telegram, X, TikTok, Douyin, Xiaohongshu, Weibo, Douban, Xueqiu, and Dianping behind a single pluggable capability model.

[![CI](https://github.com/eslizn/society/actions/workflows/ci.yml/badge.svg)](https://github.com/eslizn/society/actions/workflows/ci.yml)
![Go 1.27+](https://img.shields.io/badge/Go-1.27%2B-00ADD8?style=flat-square&logo=go&logoColor=white)
![Zero Core Dependencies](https://img.shields.io/badge/core_deps-0-2EA44F?style=flat-square)
![Providers](https://img.shields.io/badge/providers-15-0969DA?style=flat-square)
![Capabilities](https://img.shields.io/badge/capabilities-84-8250DF?style=flat-square)
[![License: MIT](https://img.shields.io/badge/license-MIT-6E7781?style=flat-square)](LICENSE)

[What You Can Do](#what-you-can-do) · [Platforms & Channels](#platforms--channels) · [Capability Matrix](#capability-matrix) · [Quick Start](#quick-start) · [Built-in Safety](#built-in-safety) · [Documentation](#documentation)

</div>

---

## Why Society?

Integrating messaging apps and social networks usually means juggling incompatible APIs, auth flows, media pipelines, and rate limits. **Society** gives your Go application one clean, type-safe interface while letting every platform remain independently pluggable.

<table>
<tr>
<td width="50%">

**🔌 Pluggable Channels**  
Mix official APIs, native client protocols, and web/guest adapters side by side—or swap channels without rewriting application code.

</td>
<td width="50%">

**🧩 13 Orthogonal Domains**  
Auth, entities, relations, rooms, messaging, content, drafts, interactions, collections, tags, media, insights, and webhooks—composed per platform.

</td>
</tr>
<tr>
<td width="50%">

**👀 Zero-Account Monitoring**  
Track public X accounts, Douban movies/books/groups, Xueqiu users and stock tickers, or Xiaohongshu/Dianping feeds in read-only fallback mode, and upgrade live with a cookie or login.

</td>
<td width="50%">

**🛡️ Safe by Default**  
Read-only toggles, bucketed cooldowns, 24-hour duplicate protection, encrypted credential storage, and zero environment variable reads.

</td>
</tr>
</table>

---

## What You Can Do

| Scenario | Capabilities & Actions | Platforms |
|---|---|---|
| 💬 **Direct & Group Messaging** | Send, edit, forward, recall, pin, search, and read history; mark conversations read | WeChat (Personal / OA), Telegram (User / Bot), Douyin Personal, Weibo, Douban (Doumail), X (API / Web) |
| 👤 **Profiles, Works, Shops & Tickers** | Look up self, users, rooms, cultural works (movies/books/music/games), shops, and stock symbols; fetch QR codes; update profiles; sync directories | WeChat, Telegram, Douyin Personal, Xiaohongshu, Weibo, Douban, Xueqiu, Dianping, X, TikTok |
| 🤝 **Social Graph & Following** | List friends/followers; follow or unfollow users and shops; handle friend requests | WeChat Personal, Douyin Personal, Xiaohongshu, Weibo, Douban, Xueqiu, Dianping, X |
| 🏠 **Group Room Administration** | Create and leave rooms; list, add, remove, and moderate members | WeChat Personal, Telegram (User / Bot), Douban (leave group) |
| ✍️ **Content Publishing & Scheduling** | Publish text, images, galleries, videos, and HTML articles; manage remote drafts & schedules | WeChat OA, Telegram, Douyin (Personal / Open), Xiaohongshu, Weibo, Douban, Xueqiu, TikTok, X |
| ❤️ **Comments, Reviews & Reactions** | Browse and reply to comments or shop/work reviews; react, pin, recall, and delete items | WeChat, Telegram, Douyin, Xiaohongshu, Weibo, Douban, Xueqiu, Dianping, X |
| 📡 **Watch Rules & Local Scheduling** | Automatically monitor users, shops, works, or tickers for new posts and run durable local drafts/schedules | Available whenever a channel exposes the underlying read or publish capability |
| 🔖 **Collections & Tags** | Bookmark items, attach personal notes, and manage contact labels, subscriber tags, work marks, Doulists, or folders | WeChat, Douyin Personal, Xiaohongshu, Weibo, Douban (work marks & Doulists), Xueqiu, Dianping, X |
| 📊 **Media, Metrics & Articles** | Upload/download media, read account/content/work/shop metrics, extract full-text articles, receive webhooks | All platforms (scoped to real upstream capabilities) |

---

## Platforms & Channels

> Dual-channel platforms (WeChat, Telegram, Douyin, and X) are completely independent—pick official APIs, private protocols, or run both together.

| Platform | Provider ID | Channel | Account Kind | Sign-In & Fallback | Primary Use Cases |
|---|---|---|---|---|---|
| **WeChat** | `wechat.personal` | `private` | `personal` | QR code (native protocol, no daemon) | Direct & group chat, room QR, friend requests, contact labels, media |
| **WeChat** | `wechat.oa` | `official` | `official_account` | App credentials + webhook | Customer service messaging, HTML articles, remote drafts, subscriber tags, metrics |
| **Telegram** | `telegram.mtproto` | `private` | `personal` | Auth code or Ticket (`session_data`) + `bridge_url` | Full message history, directory sync, room moderation, channel publishing, metrics |
| **Telegram** | `telegram.bot` | `official` | `bot` | Bot token + webhook | Group automation, messaging & editing, channel publishing, reactions |
| **Douyin** | `douyin.personal_web` | `private` | `personal` | QR code or Ticket | DMs, image/video publishing, drafts & schedules, comments, collections, metrics |
| **Douyin** | `douyin.open_api` | `official` | `open_authorized` | OAuth2 or Ticket + webhook | Image/gallery/video publishing, comment replies & pinning, metrics |
| **Xiaohongshu** | `xiaohongshu.personal_web` | `private` | `personal` | PC QR (cold-start + split poll), SMS, or Ticket · _gateway read-only (10 caps)_ | Notes & videos, private-note drafts, scheduling, comments, collections, metrics |
| **Xueqiu** | `xueqiu.personal_web` | `private` | `personal` | Ticket · _anonymous read-only (10 caps)_ | User & stock-ticker feeds (e.g. `SH600519`), articles, publishing, bookmarks, metrics |
| **Dianping** | `dianping.personal_web` | `private` | `personal` | Ticket · _gateway read-only (10–13 caps)_ | Shop profiles & reviews, user feeds, follow users/shops, saved shops & notes, metrics |
| **Weibo** | `weibo.personal_web` | `private` | `personal` | Passport V2 / legacy QR code or Ticket | WebIM 1-on-1 DMs & group chats (`group:<gid>`), inbound polling, keepalive, feeds, publishing, comments, collections, metrics |
| **Douban** | `douban.personal_web` | `private` | `personal` | QR code or Ticket (`db1_` / Cookie) · _anonymous read-only (13 caps)_ | Movies/books/music/games (`SubjectWork`), wish/do/collect marks & Doulists, group topics, notes & long reviews, Doumail, broadcasts, metrics |
| **X (Twitter)** | `x.api_v2` | `official` | `open_authorized` | OAuth2 or Ticket (plan-tier aware) | Tweets & threads, media, DMs, search, bookmarks, official metrics |
| **X (Twitter)** | `x.web` | `private` | `personal` | Ticket · _guest fallback or `guest_only`_ | Zero-account user monitoring, DMs, threads, schedules, bookmark folders, articles |
| **TikTok** | `tiktok.api` | `official` | `creator` | OAuth2 or Ticket + webhook | Video publishing, remote drafts, account & video metrics |
| **Local Mock** | `mock.memory` | `mock` | `mock` | None | Local development, demos, and testing across all 76 domain port capabilities |

---

## Capability Matrix

### Domain Overview (15 Channels × 13 Domains)

Legend: `●` Broad domain support &nbsp;·&nbsp; `◐` Subset or fallback-gated &nbsp;·&nbsp; `○` Not supported

| Provider ID | Auth | Entity | Relation | Room | Messaging | Content | Drafts | Interact | Collect | Tags | Media | Insight | Webhook |
|---|:---:|:---:|:---:|:---:|:---:|:---:|:---:|:---:|:---:|:---:|:---:|:---:|:---:|
| `wechat.personal` | ◐ | ● | ◐ | ● | ● | ○ | ○ | ◐ | ○ | ● | ● | ○ | ○ |
| `wechat.oa` | ○ | ◐ | ○ | ○ | ◐ | ◐ | ● | ◐ | ○ | ● | ● | ◐ | ● |
| `telegram.mtproto` | ◐ | ◐ | ○ | ● | ● | ● | ○ | ◐ | ○ | ○ | ● | ◐ | ○ |
| `telegram.bot` | ○ | ◐ | ○ | ◐ | ◐ | ◐ | ○ | ◐ | ○ | ○ | ● | ○ | ● |
| `douyin.personal_web` | ◐ | ● | ● | ○ | ◐ | ● | ● | ● | ◐ | ◐ | ● | ◐ | ○ |
| `douyin.open_api` | ◐ | ○ | ○ | ○ | ○ | ◐ | ○ | ◐ | ○ | ○ | ● | ◐ | ● |
| `xiaohongshu.personal_web` | ● | ◐ | ● | ○ | ○ | ● | ● | ● | ◐ | ○ | ● | ◐ | ○ |
| `xueqiu.personal_web` | ◐ | ● | ● | ○ | ○ | ● | ○ | ◐ | ◐ | ○ | ● | ● | ○ |
| `dianping.personal_web` | ◐ | ◐ | ◐ | ○ | ○ | ◐ | ○ | ◐ | ● | ◐ | ◐ | ● | ○ |
| `weibo.personal_web` | ◐ | ● | ● | ○ | ● | ● | ○ | ◐ | ◐ | ○ | ● | ◐ | ○ |
| `douban.personal_web` | ◐ | ◐ | ◐ | ◐ | ◐ | ● | ○ | ◐ | ● | ◐ | ● | ● | ○ |
| `x.api_v2` | ◐ | ◐ | ● | ○ | ◐ | ● | ○ | ◐ | ◐ | ○ | ● | ◐ | ○ |
| `x.web` | ◐ | ◐ | ● | ○ | ◐ | ● | ○ | ◐ | ◐ | ◐ | ● | ● | ○ |
| `tiktok.api` | ◐ | ◐ | ○ | ○ | ○ | ◐ | ● | ○ | ○ | ○ | ○ | ◐ | ● |
| `mock.memory` | ● | ● | ● | ● | ● | ● | ● | ● | ● | ● | ● | ● | ● |

<details>
<summary><b>Expand Full Capability Matrix (84 Capabilities × 15 Channels)</b></summary>

<br>

Legend: `✓` Supported &nbsp;·&nbsp; `✓*` Available in read-only fallback mode (guest on `x.web`, anonymous on `xueqiu.personal_web` / `douban.personal_web`, gateway on `xiaohongshu.personal_web` / `dianping.personal_web`; on `dianping.personal_web`, `entity.read.self`, `collection.read`, and `insight.metrics.account` require `member_id`) &nbsp;·&nbsp; `—` Not supported

> `draft.local`, `schedule.local`, and `watch.local` are provided automatically by the SDK whenever a channel supports the underlying read or publish capability.

| Capability | wechat.<br>personal | wechat.<br>oa | telegram.<br>mtproto | telegram.<br>bot | douyin.<br>personal | douyin.<br>open | xhs.<br>personal | xueqiu.<br>personal | dianping.<br>personal | weibo.<br>personal | douban.<br>personal | x.<br>api_v2 | x.<br>web | tiktok.<br>api | mock.<br>memory |
|---|:---:|:---:|:---:|:---:|:---:|:---:|:---:|:---:|:---:|:---:|:---:|:---:|:---:|:---:|:---:|
| `runtime.official_api` | — | ✓ | — | — | — | ✓ | — | — | — | — | — | ✓ | — | ✓ | — |
| `runtime.bot_api` | — | — | — | ✓ | — | — | — | — | — | — | — | — | — | — | — |
| `runtime.mtproto` | — | — | ✓ | — | — | — | — | — | — | — | — | — | — | — | — |
| `runtime.native_protocol` | ✓ | — | — | — | — | — | — | — | — | — | — | — | — | — | — |
| `runtime.private_web` | — | — | — | — | ✓ | — | ✓* | ✓* | ✓* | ✓ | ✓* | — | ✓* | — | — |
| `auth.qr` | ✓ | — | — | — | ✓ | — | ✓* | — | — | ✓ | ✓* | — | — | — | ✓ |
| `auth.code` | — | — | ✓ | — | — | — | ✓* | — | — | — | — | — | — | — | ✓ |
| `auth.oauth` | — | — | — | — | — | ✓ | — | — | — | — | — | ✓ | — | ✓ | ✓ |
| `auth.ticket` | — | — | ✓ | — | ✓ | ✓ | ✓* | ✓* | ✓* | ✓ | ✓* | ✓ | ✓* | ✓ | ✓ |
| `entity.read.self` | ✓ | — | ✓ | ✓ | ✓ | — | ✓ | ✓ | ✓* | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ |
| `entity.read.user` | ✓ | ✓ | ✓ | ✓ | ✓ | — | ✓* | ✓* | ✓* | ✓ | ✓* | ✓ | ✓* | — | ✓ |
| `entity.read.conversation` | ✓ | — | ✓ | ✓ | ✓ | — | — | — | — | ✓ | ✓ | ✓ | ✓ | — | ✓ |
| `entity.read.room` | ✓ | — | ✓ | ✓ | — | — | — | — | — | ✓ | ✓* | — | — | — | ✓ |
| `entity.read.official_account` | — | — | — | — | — | — | — | — | — | — | — | — | — | — | ✓ |
| `entity.read.shop` | — | — | — | — | — | — | — | — | ✓* | — | — | — | — | — | ✓ |
| `entity.read.symbol` | — | — | — | — | — | — | — | ✓* | — | — | — | — | — | — | ✓ |
| `entity.read.work` | — | — | — | — | — | — | — | — | — | — | ✓* | — | — | — | ✓ |
| `entity.qr.self` | — | — | — | — | — | — | — | — | — | — | — | — | — | — | ✓ |
| `entity.qr.room` | ✓ | — | — | — | — | — | — | — | — | — | — | — | — | — | ✓ |
| `entity.sync` | ✓ | ✓ | ✓ | — | ✓ | — | ✓ | ✓ | — | ✓ | — | — | — | — | ✓ |
| `entity.write.self` | — | — | — | — | ✓ | — | ✓ | ✓ | ✓ | — | ✓ | — | ✓ | — | ✓ |
| `entity.write.user` | ✓ | ✓ | — | — | — | — | — | — | — | — | — | — | — | — | ✓ |
| `entity.write.conversation` | — | — | — | — | — | — | — | — | — | — | — | — | — | — | ✓ |
| `entity.write.room` | ✓ | — | ✓ | ✓ | — | — | — | — | — | — | — | — | — | — | ✓ |
| `relation.read.follow` | — | — | — | — | ✓ | — | ✓ | ✓ | — | ✓ | ✓ | ✓ | ✓ | — | ✓ |
| `relation.read.friend` | ✓ | — | — | — | — | — | — | — | — | ✓ | — | — | — | — | ✓ |
| `relation.read.block` | — | — | — | — | — | — | — | — | — | — | ✓ | — | — | — | ✓ |
| `relation.act.user` | — | — | — | — | ✓ | — | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | — | ✓ |
| `relation.act.official_account` | — | — | — | — | — | — | — | — | — | — | — | — | — | — | ✓ |
| `relation.act.shop` | — | — | — | — | — | — | — | — | ✓ | — | — | — | — | — | ✓ |
| `relation.act.symbol` | — | — | — | — | — | — | — | — | — | — | — | — | — | — | ✓ |
| `relation.act.friend` | ✓ | — | — | — | — | — | — | — | — | — | — | — | — | — | ✓ |
| `room.members_read` | ✓ | — | ✓ | ✓ | — | — | — | — | — | — | — | — | — | — | ✓ |
| `room.create` | ✓ | — | — | — | — | — | — | — | — | — | — | — | — | — | ✓ |
| `room.leave` | ✓ | — | — | — | — | — | — | — | — | — | ✓ | — | — | — | ✓ |
| `room.members_add` | ✓ | — | ✓ | — | — | — | — | — | — | — | — | — | — | — | ✓ |
| `room.members_remove` | ✓ | — | ✓ | ✓ | — | — | — | — | — | — | — | — | — | — | ✓ |
| `room.moderate` | — | — | ✓ | ✓ | — | — | — | — | — | — | — | — | — | — | ✓ |
| `messaging.history` | ✓ | — | ✓ | — | ✓ | — | — | — | — | ✓ | ✓ | ✓ | ✓ | — | ✓ |
| `messaging.search` | ✓ | — | — | — | — | — | — | — | — | — | — | — | — | — | ✓ |
| `messaging.mark_read` | — | — | ✓ | — | ✓ | — | — | — | — | ✓ | — | — | ✓ | — | ✓ |
| `messaging.typing` | — | — | — | — | — | — | — | — | — | — | — | — | — | — | ✓ |
| `messaging.send` | ✓ | ✓ | ✓ | ✓ | ✓ | — | — | — | — | ✓ | ✓ | ✓ | ✓ | — | ✓ |
| `messaging.edit` | — | — | ✓ | ✓ | — | — | — | — | — | — | — | — | — | — | ✓ |
| `messaging.forward` | ✓ | — | ✓ | ✓ | — | — | — | — | — | — | — | — | — | — | ✓ |
| `content.read` | — | ✓ | — | — | ✓ | ✓ | ✓* | ✓* | ✓* | ✓ | ✓* | ✓ | ✓* | ✓ | ✓ |
| `content.search` | — | — | — | — | ✓ | — | ✓* | ✓* | — | ✓ | ✓* | ✓ | ✓* | — | ✓ |
| `comment.read` | — | ✓ | ✓ | — | ✓ | ✓ | ✓* | ✓* | ✓* | ✓ | ✓* | ✓ | ✓* | — | ✓ |
| `publish.remote_draft` | — | ✓ | — | — | ✓ | — | ✓ | — | — | — | — | — | — | ✓ | ✓ |
| `publish.text` | — | — | ✓ | ✓ | — | — | — | ✓ | — | ✓ | ✓ | ✓ | ✓ | — | ✓ |
| `publish.image` | — | — | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | — | ✓ | ✓ | ✓ | ✓ | — | ✓ |
| `publish.gallery` | — | — | — | — | ✓ | ✓ | ✓ | ✓ | — | ✓ | ✓ | ✓ | ✓ | — | ✓ |
| `publish.video` | — | — | ✓ | ✓ | ✓ | ✓ | ✓ | — | — | — | — | ✓ | ✓ | ✓ | ✓ |
| `publish.article_html` | — | ✓ | — | — | — | — | — | ✓ | — | — | ✓ | — | — | — | ✓ |
| `publish.review_shop` | — | — | — | — | — | — | — | — | — | — | — | — | — | — | ✓ |
| `publish.remote_schedule` | — | — | — | — | ✓ | — | ✓ | — | — | — | — | — | ✓ | — | ✓ |
| `comment.write` | — | ✓ | ✓ | — | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | — | ✓ |
| `draft.local` | — | — | — | — | — | — | — | — | — | — | — | — | — | — | — |
| `schedule.local` | — | — | — | — | — | — | — | — | — | — | — | — | — | — | — |
| `watch.local` | — | — | — | — | — | — | — | — | — | — | — | — | — | — | — |
| `react.message` | — | — | ✓ | ✓ | — | — | — | — | — | — | — | — | — | — | ✓ |
| `react.publication` | — | — | — | — | ✓ | — | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | — | ✓ |
| `react.comment` | — | — | — | — | ✓ | — | ✓ | — | ✓ | — | ✓ | — | — | — | ✓ |
| `pin.conversation` | — | — | — | — | — | — | — | — | — | — | — | — | — | — | ✓ |
| `pin.message` | — | — | ✓ | ✓ | — | — | — | — | — | — | — | — | — | — | ✓ |
| `pin.publication` | — | — | — | — | ✓ | — | ✓ | ✓ | — | — | — | — | ✓ | — | ✓ |
| `pin.comment` | — | ✓ | — | — | ✓ | ✓ | ✓ | — | — | — | — | — | — | — | ✓ |
| `delete.message` | ✓ | — | ✓ | ✓ | — | — | — | — | — | — | — | — | — | — | ✓ |
| `delete.publication` | — | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | — | ✓ | ✓ | ✓ | ✓ | — | ✓ |
| `delete.comment` | — | ✓ | ✓ | — | ✓ | — | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | — | ✓ |
| `delete.collection` | — | — | — | — | ✓ | — | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | — | ✓ |
| `collection.read` | — | — | — | — | ✓ | — | ✓ | ✓ | ✓* | ✓ | ✓ | ✓ | ✓ | — | ✓ |
| `collection.bookmark` | — | — | — | — | ✓ | — | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | — | ✓ |
| `collection.note` | — | — | — | — | — | — | — | — | ✓ | — | ✓ | — | — | — | ✓ |
| `tag.read` | ✓ | ✓ | — | — | ✓ | — | — | — | ✓* | — | ✓ | — | ✓ | — | ✓ |
| `tag.manage` | ✓ | ✓ | — | — | — | — | — | — | — | — | — | — | — | — | ✓ |
| `tag.assign` | ✓ | ✓ | — | — | — | — | — | — | — | — | — | — | — | — | ✓ |
| `media.upload` | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | — | ✓ | ✓ | ✓ | ✓ | — | ✓ |
| `media.download` | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓* | ✓* | ✓* | ✓ | ✓* | ✓ | ✓* | — | ✓ |
| `insight.metrics.account` | — | ✓ | ✓ | — | ✓ | ✓ | ✓ | ✓ | ✓* | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ |
| `insight.metrics.content` | — | ✓ | ✓ | — | ✓ | ✓ | ✓* | ✓* | — | ✓ | ✓* | ✓ | ✓* | ✓ | ✓ |
| `insight.metrics.entity` | — | — | — | — | — | — | — | — | ✓* | ✓ | ✓* | — | — | — | ✓ |
| `insight.article_extract` | — | — | — | — | — | — | — | ✓* | ✓* | — | ✓* | — | ✓* | — | ✓ |
| `webhook.inbound` | — | ✓ | — | ✓ | — | ✓ | — | — | — | — | — | — | — | ✓ | ✓ |

</details>

---

## Quick Start

### Installation

```bash
go get github.com/eslizn/society@v0.1.0
go get github.com/eslizn/society/provider@v0.1.0
```

Add the standalone native WeChat module only when needed:

```bash
go get github.com/eslizn/society/provider/wechat_personal@v0.1.0
```

> When consuming from a private repository or mirror, set `GOPRIVATE=github.com/eslizn/society*`.

### 1. Send a Message & Publish Content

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

### 2. Monitor an X User Without an Account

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

_, _ = acc.Watches().Add(ctx, engine.AddWatchRequest{
	RuleID:   "nasa-posts",
	Target:   domain.UserSubject("NASA"),
	Interval: time.Minute,
})
```

### 3. Track a Stock Ticker & Extract Articles on Xueqiu (Anonymous)

```go
client, err := society.New(society.WithProvider(xueqiupersonal.NewFactory()))
if err != nil {
	log.Fatal(err)
}
defer client.Close(ctx)

_, _ = client.Accounts().Create(ctx, engine.CreateAccountRequest{
	AccountID:  "xq-public",
	ProviderID: "xueqiu.personal_web",
})
acc, _ := client.Account(ctx, "xq-public")
_ = acc.Start(ctx)

feed, _ := acc.Content().List(ctx, provider.ListContentRequest{
	Target:   domain.SymbolSubject("SH600519"),
	PageSize: 10,
})
if len(feed.Items) > 0 {
	article, _ := acc.Insights().ExtractArticle(ctx, provider.ExtractArticleRequest{
		Subject: feed.Items[0].Subject,
	})
	fmt.Println(article.Title)
}
```

---

## Built-in Safety

- **Read-Only Mode & Cooldowns**: Keep accounts read-only until ready, and throttle interactive and public writes independently to protect account health.
- **Duplicate Protection**: Pass an idempotency key on supported writes to prevent accidental double sends or reposts within a 24-hour window; uncertain outcomes pause retries until reconciled.
- **Encrypted Credentials**: Sensitive account fields are encrypted at rest, masked on read, and never pulled from environment variables.
- **Transparent Errors**: Expired sessions, rate limits, verification challenges, and missing items surface as clear errors with actionable hints—never silently swallowed or bypassed.

---

> [!NOTE]
> **Legal & Compliance**  
> Private-protocol and guest adapters (`wechat.personal`, `douyin.personal_web`, `xiaohongshu.personal_web`, `xueqiu.personal_web`, `dianping.personal_web`, `weibo.personal_web`, `douban.personal_web`, and `x.web`) are provided for authorized personal accounts, integration testing, and compliant research only. You are solely responsible for complying with each platform's Terms of Service, applicable laws, and privacy regulations. Society does not bypass CAPTCHAs, WAFs, or platform access controls.

---

## Documentation

| Guide | What's Inside |
|---|---|
| [examples/sdk-demo/main.go](examples/sdk-demo/main.go) | End-to-end runnable local SDK demo |
| [docs/capability-model.md](docs/capability-model.md) | Detailed 13-port contract, 84 capabilities, and per-provider notes |
| [docs/architecture.md](docs/architecture.md) | 7-module architecture, storage seams, event replay, and shutdown model |
| [AGENTS.md](AGENTS.md) | Engineering specification and contributor guardrails |
| [CONTRIBUTING.md](CONTRIBUTING.md) | Development workflow and release guide |
| [CHANGELOG.md](CHANGELOG.md) | Release history and migration notes |
| [SECURITY.md](SECURITY.md) | Vulnerability reporting policy |
| [LICENSE](LICENSE) | MIT License |
