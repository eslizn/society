# Society v2

**Society v2** 是面向**即时通讯（IM）与社交/内容平台协议（公有官方 API + 私有协议）整合**的**纯 Go 进程内能力抽象 SDK**。项目核心聚焦于将异构平台的账号、会话、内容发布、互动、媒体、数据、订阅与收藏等能力抽象为统一的领域契约、14 个正交可选端口与双层能力模型，并通过**可插拔的 `Provider` 模块**按需接入实现（已内置 Telegram、微信公众号/服务号、微信个人号、X、TikTok、抖音开放平台、抖音个人 Web、小红书个人 Web 与内存模拟驱动，同时支持自定义 `ProviderFactory` 零侵入挂载）。

---

## 核心特性

- **能力抽象优先（Capability-First Hexagonal Model）**：`AccountDriver` 仅保留最小生命周期与事件流，将异构平台能力正交拆分为 14 个可选隔离端口（认证、消息、通讯录、群管、内容发布、互动、媒体、数据分析、Webhook 入站、个人资料/状态/输入态、会话搜索/翻译/转写/设置、动态 Feed/文章阅读/订阅、收藏/笔记、转账/红包），内置 **65 项规范能力**（5 个运行时层级 + 60 项端口能力），并提供**静态能力 + 运行时状态**双层解析与命名空间 `Extras`。
- **公有 + 私有协议可插拔 `Provider` 体系**：所有协议实现均以独立可插拔的 `ProviderFactory` 经 `society.WithProvider` 或 `client.RegisterProvider` 挂载，官方开放接口与私有协议按 `<platform>.<account>_<channel>` 物理拆分独立子模块（对齐 `wechat_oa` / `wechat_personal`），并通过 `ProviderDescriptor` 的强类型 `AccessChannel`（`official` / `private` / `mock`）与 `AccountKind`（`personal` / `creator` / `official_account` / `bot` / `enterprise` / `merchant` / `open_authorized` / `mock`）显式建模接入途径与账号类型。
- **零第三方依赖内核与门面**：当前全部 **14 个工作区模块**（含 **9 个内置 Provider 子模块 / 10 个 Provider 实现**）均 **0 第三方依赖**（仅使用 Go 标准库）；同时 `provider/telegram`、`provider/wechat_oa`、`provider/x` 保持隔离为独立 `go.mod` 子模块，确保后续引入平台专属传输依赖时不会污染根门面或内核。
- **纯 Go 平台协议签名与安全边界**：
  - `provider/douyin_open`（`douyin.open_api`）：纯净的抖音开放平台 `OAuth 2.0` 与 `X-Douyin-Signature` SHA-1 Webhook 验签适配器，不含任何私有协议/逆向代码。
  - `provider/douyin_personal`（`douyin.personal_web`）：内置纯 Go `SM3`、`a_bogus`、`X-Bogus` 与火山引擎 `ImageX`/`VOD` `AWS4-HMAC-SHA256` 签名。
  - `provider/xiaohongshu_personal`（`xiaohongshu.personal_web`）：内置纯 Go `xhshow` 签名引擎（`XYS_`、`XYW_`、`x-s-common`、`x-rap-param`、`SessionManager` 与 `search_id`/`trace_id` 生成器），支持可选 `rnote.dev` 兼容数据网关回退（参考 `mom-index`）。
  - 所有适配器均不读取环境变量、不实现任何验证码/反爬绕过；上游风控、验证码与未登录响应统一映射为 `core/domain` 哨兵错误并附带可执行修复建议。
- **安全护栏内建**：
  - 账号级 `WriteEnabled` 写开关、发送冷却（Cooldown）与优雅停机排空（Graceful Drain）；
  - 关键写操作 `idempotency_key`（24h 窗口）防重发；
  - `SecretBox`（AES-256-GCM + HKDF）加密凭据存储与掩码回显（`***`）；
  - `HMAC-SHA256` 短生命周期媒体签名 URL；
  - 零环境变量读取（所有配置均通过显式 Go `Option` 与结构体注入）。
- **事件回放与重入保护**：单调递增 `cursor` 支持断线回放与 `ErrCursorExpired` 显式检测；`core/event` 内建同步 Waterfall 拦截链与 `ReentrancyGuard`（默认 `maxDepth = 4`）。
- **可逆生命周期作用域**：`core/scope` 按 LIFO 逆序自动清理已注册的 Provider、事件监听、Waterfall 钩子与动态 Webhook 路由。
- **三态媒体引用**：`MediaRef` 支持 `blob_sha256`（内容寻址去重）、`remote_url`（http/https）与 `inline_bytes`（上限 `2 MiB`）。

---

## 模块总览（14 个工作区模块）

| 目录 | Go 模块 | 依赖策略 | 说明 |
|---|---|---|---|
| `.` | `github.com/eslizn/society` | 仅 `society/core`、`society/sdk` | 顶层门面：`society.New(...)`、`NewFromEngine`、`NewMemoryStore`、函数式 `Option` |
| `core/` | `github.com/eslizn/society/core` | **0 外部依赖**（纯 stdlib） | `engine`、`capability`、`domain`、`event`、`scope`、`i18n`、`security`、`seam/*`、`storage/memory` |
| `sdk/` | `github.com/eslizn/society/sdk` | 仅 `society/core` | `*sdk.Client`、`Backend`、`NewLocal` 与能力感知强类型子客户端 |
| `provider/mock/` | `github.com/eslizn/society/provider/mock` | 仅 `society/core`（测试可用 `societytest`） | `mock.memory`（`mock` / `mock`）：全 14 端口内存参考实现 |
| `provider/telegram/` | `github.com/eslizn/society/provider/telegram` | 独立 `go.mod` | `telegram.bot`（`official` / `bot`）与 `telegram.mtproto`（`official` / `personal`） |
| `provider/wechat_oa/` | `github.com/eslizn/society/provider/wechat_oa` | 独立 `go.mod` | `wechat.oa`（`official` / `official_account`）微信公众号/服务号官方 API 适配器 |
| `provider/wechat_personal/` | `github.com/eslizn/society/provider/wechat_personal` | 仅 `society/core`（测试可用 `societytest`） | `wechat.personal`（`private` / `personal`，`runtime.native_protocol`）`agent-wechat` HTTP+SSE 原生协议适配器 |
| `provider/x/` | `github.com/eslizn/society/provider/x` | 独立 `go.mod` | `x.api_v2`（`official` / `open_authorized`）X（Twitter）API v2 适配器 |
| `provider/tiktok/` | `github.com/eslizn/society/provider/tiktok` | 仅 `society/core`（测试可用 `societytest`） | `tiktok.api`（`official` / `creator`）TikTok Content Posting API v2 适配器 |
| `provider/douyin_open/` | `github.com/eslizn/society/provider/douyin_open` | 仅 `society/core`（测试可用 `societytest`） | `douyin.open_api`（`official` / `open_authorized`）抖音开放平台官方 API 适配器（零私有协议代码） |
| `provider/douyin_personal/` | `github.com/eslizn/society/provider/douyin_personal` | 仅 `society/core`（测试可用 `societytest`） | `douyin.personal_web`（`private` / `personal`，`runtime.private_web`）纯 Go SM3/`a_bogus`/`X-Bogus`/火山 SigV4 |
| `provider/xiaohongshu_personal/` | `github.com/eslizn/society/provider/xiaohongshu_personal` | 仅 `society/core`（测试可用 `societytest`） | `xiaohongshu.personal_web`（`private` / `personal`，`runtime.private_web`）纯 Go `xhshow` 签名 + 可选 `rnote.dev` 网关回退 |
| `testing/societytest/` | `github.com/eslizn/society/testing/societytest` | 仅 `society/core` | `CoreSuite` + 能力自动发现的 `PortSuites` TCK 套件 |
| `tools/dev/` | `github.com/eslizn/society/tools/dev` | **0 外部依赖**（纯 stdlib） | 跨平台（Windows/macOS/Linux）`Makefile` 后端工具链 |

---

## 能力列表（65 项规范能力）

`core/capability` 共定义 **65 项**规范能力标识：**5 个运行时层级** + **60 项端口能力**（其中 **38 项**受 `IsWriteCap` 写开关/冷却护栏管控的 `Write` 能力，**27 项** `Read`/`Runtime` 能力）。

### 运行时层级（5 项）

| 能力键 | 常量 | 说明 |
|---|---|---|
| `runtime.official_api` | `RuntimeOfficialAPI` | 平台官方 Open API / OAuth 适配器 |
| `runtime.bot_api` | `RuntimeBotAPI` | 官方 Bot API（如 Telegram Bot） |
| `runtime.mtproto` | `RuntimeMTProto` | 平台官方用户协议（如 Telegram MTProto） |
| `runtime.native_protocol` | `RuntimeNativeProtocol` | 原生私有协议守护进程桥接（如 `agent-wechat` HTTP+SSE） |
| `runtime.private_web` | `RuntimePrivateWeb` | 非官方/私有网页与创作者中心纯 Go 签名协议适配器（如抖音、小红书个人号） |

### 14 大可选端口与规范能力清单（60 项）

| # | 端口接口 | SDK 子客户端 | 规范能力键（标注 `[W]` 为写护栏管控） | 核心方法 |
|---|---|---|---|---|
| 1 | `AuthPort` | `acc.Auth()` | `auth.qr`、`auth.code`、`auth.oauth` | `StartAuth`、`SubmitAuth`、`WatchAuth`、`Logout` |
| 2 | `MessagingPort` | `acc.Messaging()` | `messaging.send` `[W]`、`messaging.reply` `[W]`、`messaging.recall` `[W]`、`messaging.edit` `[W]`、`messaging.forward` `[W]`、`messaging.history`、`messaging.mark_read` `[W]` | `SendMessage`、`ReplyMessage`、`RecallMessage`、`EditMessage`、`ForwardMessage`、`ListMessages`、`MarkRead` |
| 3 | `DirectoryPort` | `acc.Directory()` | `directory.targets`、`directory.contacts`、`directory.alias` `[W]`、`directory.sync`、`room.friendship` `[W]` | `ListTargets`、`GetContact`、`SearchContacts`、`SetContactAlias`、`SyncDirectory`、`HandleFriendship` |
| 4 | `RoomModerationPort` | `acc.RoomModeration()` | `room.read`、`room.members` `[W]`、`room.topic` `[W]`、`room.announce` `[W]`、`room.moderate` `[W]`、`room.pin` `[W]` | `GetRoom`、`ListRoomMembers`、`AddRoomMembers`、`RemoveRoomMembers`、`SetRoomTopic`、`SetRoomAnnounce`、`RestrictMember`、`PinMessage` |
| 5 | `PublishingPort` | `acc.Publishing()` | `publish.text` `[W]`、`publish.image` `[W]`、`publish.gallery` `[W]`、`publish.video` `[W]`、`publish.article_html` `[W]`、`publish.draft` `[W]`、`publish.schedule` `[W]`、`publish.delete` `[W]` | `PublishContent`、`SaveDraft`、`SchedulePublish`、`GetPublishStatus`、`DeletePublication` |
| 6 | `EngagementPort` | `acc.Engagement()` | `engage.comments_read`、`engage.comments_reply` `[W]`、`engage.comments_delete` `[W]`、`engage.comments_pin` `[W]`、`engage.reaction` `[W]` | `ListComments`、`ReplyComment`、`DeleteComment`、`PinComment`、`SetReaction` |
| 7 | `MediaPort` | `acc.Media()` | `media.upload` `[W]`、`media.download` | `UploadMedia`、`DownloadMedia`、`ResolveMediaRef` |
| 8 | `AnalyticsPort` | `acc.Analytics()` | `analytics.account`、`analytics.content` | `GetAccountMetrics`、`GetContentMetrics` |
| 9 | `WebhookInboundPort` | `client.Webhooks()` | `webhook.inbound` | `WebhookSpec`、`HandleWebhook` |
| 10 | `ProfilePort` | `acc.Profile()` | `profile.read`、`profile.write` `[W]`、`profile.status` `[W]`、`presence.typing` `[W]` | `GetOwnProfile`、`UpdateOwnProfile`、`GetTextStatus`、`SetTextStatus`、`ClearTextStatus`、`SetTyping` |
| 11 | `ConversationPort` | `acc.Conversation()` | `messaging.search`、`messaging.translate`、`messaging.transcribe`、`directory.target_settings` `[W]`、`directory.contact_manage` `[W]`、`room.create` `[W]`、`room.leave` `[W]`、`room.settings` `[W]` | `SearchMessages`、`TranslateMessage`、`TranscribeMessage`、`SetTargetSettings`、`CreateRoom`、`LeaveRoom`、`UpdateRoomSettings`、`UpdateContact`、`ListContactLabels`、`ListFriendRequests` |
| 12 | `FeedPort` | `acc.Feed()` | `feed.read`、`feed.pin` `[W]`、`feed.article_read`、`subscription.read`、`subscription.write` `[W]` | `ListFeed`、`GetFeedItem`、`PinFeedItem`、`ReadArticle`、`ListSubscriptions`、`HandleSubscription` |
| 13 | `CollectionPort` | `acc.Collections()` | `collection.read`、`collection.write` `[W]` | `ListCollections`、`GetCollection`、`SaveCollection`、`UpdateCollection`、`DeleteCollection`、`ListCollectionTags` |
| 14 | `PaymentPort` | `acc.Payments()` | `payment.read`、`payment.act` `[W]` | `ListPayments`、`GetPayment`、`HandlePayment` |

---

## Provider 支持情况

### 1. 端口级总览矩阵（10 个内置 Provider × 14 大可选端口）

图例：`●` 完整支持 | `◐` 部分支持或受平台权限/套餐/风控约束 | `○` 不支持

| Provider | 接入途径 | 账号类型 | 运行时层级 | 静态能力数 | Auth<br>#1 | Msg<br>#2 | Dir<br>#3 | Room<br>#4 | Pub<br>#5 | Eng<br>#6 | Media<br>#7 | Stat<br>#8 | WH<br>#9 | Prof<br>#10 | Conv<br>#11 | Feed<br>#12 | Coll<br>#13 | Pay<br>#14 | 关键说明与约束 |
|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|
| `mock.memory` | `mock` | `mock` | `official_api` | 61 | ● | ● | ● | ● | ● | ● | ● | ● | ● | ● | ● | ● | ● | ● | TCK 全 14 端口参考实现 |
| `telegram.bot` | `official` | `bot` | `bot_api` | 21 | ○ | ◐ | ◐ | ◐ | ◐ | ◐ | ● | ○ | ● | ○ | ○ | ○ | ○ | ○ | Bot Token；无历史拉取与通讯录全量同步 |
| `telegram.mtproto` | `official` | `personal` | `mtproto` | 30 | ◐ | ● | ◐ | ◐ | ◐ | ◐ | ● | ● | ○ | ○ | ○ | ○ | ○ | ○ | Phone/2FA 登录；受 FloodWait 动态冷却保护 |
| `wechat.oa` | `official` | `official_account` | `official_api` | 19 | ○ | ◐ | ◐ | ○ | ◐ | ◐ | ● | ● | ● | ○ | ○ | ○ | ○ | ○ | 48h 客服消息；图文/草稿/精选评论/XML Webhook |
| `wechat.personal` | `private` | `personal` | `native_protocol` | 50 | ◐ | ◐ | ◐ | ◐ | ◐ | ◐ | ● | ○ | ○ | ● | ● | ● | ● | ● | 对接 `agent-wechat` HTTP+SSE；`HandlePayment` 强制 `Confirm: true` |
| `x.api_v2` | `official` | `open_authorized` | `official_api` | 20 | ◐ | ◐ | ◐ | ○ | ◐ | ◐ | ● | ● | ○ | ○ | ○ | ○ | ○ | ○ | OAuth2 PKCE；Tweet/Thread/DM/分片上传 |
| `tiktok.api` | `official` | `creator` | `official_api` | 9 | ◐ | ○ | ○ | ○ | ◐ | ○ | ● | ● | ● | ○ | ○ | ○ | ○ | ○ | Content Posting API v2；未审核应用仅限草稿/私有 |
| `douyin.open_api` | `official` | `open_authorized` | `official_api` | 14 | ◐ | ○ | ○ | ○ | ◐ | ◐ | ● | ● | ● | ○ | ○ | ○ | ○ | ○ | 抖音开放平台 OAuth2；视频/图文发布、评论置顶、数据与 SHA-1 Webhook |
| `douyin.personal_web` | `private` | `personal` | `private_web` | 28 | ◐ | ◐ | ◐ | ○ | ◐ | ◐ | ● | ● | ○ | ◐ | ○ | ◐ | ● | ○ | 抖音个人 Web/创作者私有协议；SM3/`a_bogus`/`X-Bogus`/火山 SigV4；风控映射领域错误 |
| `xiaohongshu.personal_web` | `private` | `personal` | `private_web` | 26 | ◐ | ○ | ◐ | ○ | ◐ | ◐ | ● | ● | ○ | ◐ | ○ | ◐ | ● | ○ | 小红书个人 Web/创作者私有协议；纯 Go `xhshow` 签名 + 可选 `rnote.dev` 网关回退 |

### 2. 细粒度能力支持矩阵（65 项规范能力 × 10 个内置 Provider）

<details>
<summary>展开查看全部 65 项能力 × 10 个 Provider 对照表（与代码 <code>StaticCaps()</code> 一一对应）</summary>

| 能力键 | 属性 | mock.<br>memory | telegram.<br>bot | telegram.<br>mtproto | wechat.<br>oa | wechat.<br>personal | x.<br>api_v2 | tiktok.<br>api | douyin.<br>open_api | douyin.<br>personal_web | xiaohongshu.<br>personal_web |
|---|---|---|---|---|---|---|---|---|---|---|---|
| `runtime.official_api` | Runtime | ✓ | — | — | ✓ | — | ✓ | ✓ | ✓ | — | — |
| `runtime.bot_api` | Runtime | — | ✓ | — | — | — | — | — | — | — | — |
| `runtime.mtproto` | Runtime | — | — | ✓ | — | — | — | — | — | — | — |
| `runtime.native_protocol` | Runtime | — | — | — | — | ✓ | — | — | — | — | — |
| `runtime.private_web` | Runtime | — | — | — | — | — | — | — | — | ✓ | ✓ |
| `auth.qr` | Read | ✓ | — | — | — | ✓ | — | — | — | ✓ | ✓ |
| `auth.code` | Read | ✓ | — | ✓ | — | — | — | — | — | — | ✓ |
| `auth.oauth` | Read | ✓ | — | — | — | — | ✓ | ✓ | ✓ | — | — |
| `messaging.send` | Write | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | — | — | ✓ | — |
| `messaging.reply` | Write | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | — | — | ✓ | — |
| `messaging.recall` | Write | ✓ | ✓ | ✓ | — | ✓ | — | — | — | — | — |
| `messaging.edit` | Write | ✓ | ✓ | ✓ | — | — | — | — | — | — | — |
| `messaging.forward` | Write | ✓ | ✓ | ✓ | — | ✓ | — | — | — | — | — |
| `messaging.history` | Read | ✓ | — | ✓ | — | ✓ | ✓ | — | — | ✓ | — |
| `messaging.mark_read` | Write | ✓ | — | ✓ | — | ✓ | — | — | — | ✓ | — |
| `directory.targets` | Read | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | — | — | ✓ | ✓ |
| `directory.contacts` | Read | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | — | — | ✓ | ✓ |
| `directory.alias` | Write | ✓ | — | — | ✓ | ✓ | — | — | — | — | — |
| `directory.sync` | Read | ✓ | — | ✓ | ✓ | ✓ | — | — | — | ✓ | ✓ |
| `room.read` | Read | ✓ | ✓ | ✓ | — | ✓ | — | — | — | — | — |
| `room.members` | Write | ✓ | — | ✓ | — | ✓ | — | — | — | — | — |
| `room.topic` | Write | ✓ | ✓ | ✓ | — | ✓ | — | — | — | — | — |
| `room.announce` | Write | ✓ | ✓ | ✓ | — | ✓ | — | — | — | — | — |
| `room.moderate` | Write | ✓ | ✓ | ✓ | — | — | — | — | — | — | — |
| `room.pin` | Write | ✓ | ✓ | ✓ | — | ✓ | — | — | — | — | — |
| `room.friendship` | Write | ✓ | — | — | — | ✓ | — | — | — | — | — |
| `publish.text` | Write | ✓ | ✓ | ✓ | — | ✓ | ✓ | — | — | — | — |
| `publish.image` | Write | ✓ | ✓ | ✓ | — | ✓ | ✓ | — | ✓ | ✓ | ✓ |
| `publish.gallery` | Write | ✓ | — | — | — | ✓ | ✓ | — | ✓ | ✓ | ✓ |
| `publish.video` | Write | ✓ | ✓ | ✓ | — | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ |
| `publish.article_html` | Write | ✓ | — | — | ✓ | — | — | — | — | — | — |
| `publish.draft` | Write | ✓ | — | — | ✓ | — | — | ✓ | — | — | ✓ |
| `publish.schedule` | Write | ✓ | — | — | — | — | — | — | — | ✓ | ✓ |
| `publish.delete` | Write | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | — | ✓ | ✓ | ✓ |
| `engage.comments_read` | Read | ✓ | — | ✓ | ✓ | ✓ | ✓ | — | ✓ | ✓ | ✓ |
| `engage.comments_reply` | Write | ✓ | — | ✓ | ✓ | ✓ | ✓ | — | ✓ | ✓ | ✓ |
| `engage.comments_delete` | Write | ✓ | — | ✓ | ✓ | ✓ | ✓ | — | — | ✓ | ✓ |
| `engage.comments_pin` | Write | ✓ | — | — | ✓ | — | — | — | ✓ | — | — |
| `engage.reaction` | Write | ✓ | ✓ | ✓ | — | ✓ | ✓ | — | — | ✓ | ✓ |
| `media.upload` | Write | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ |
| `media.download` | Read | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ |
| `analytics.account` | Read | ✓ | — | ✓ | ✓ | — | ✓ | ✓ | ✓ | ✓ | ✓ |
| `analytics.content` | Read | ✓ | — | ✓ | ✓ | — | ✓ | ✓ | ✓ | ✓ | ✓ |
| `webhook.inbound` | Read | ✓ | ✓ | — | ✓ | — | — | ✓ | ✓ | — | — |
| `profile.read` | Read | ✓ | — | — | — | ✓ | — | — | — | ✓ | ✓ |
| `profile.write` | Write | ✓ | — | — | — | ✓ | — | — | — | — | — |
| `profile.status` | Write | ✓ | — | — | — | ✓ | — | — | — | — | — |
| `presence.typing` | Write | ✓ | — | — | — | ✓ | — | — | — | — | — |
| `messaging.search` | Read | ✓ | — | — | — | ✓ | — | — | — | — | — |
| `messaging.translate` | Read | ✓ | — | — | — | ✓ | — | — | — | — | — |
| `messaging.transcribe` | Read | ✓ | — | — | — | ✓ | — | — | — | — | — |
| `directory.target_settings` | Write | ✓ | — | — | — | ✓ | — | — | — | — | — |
| `directory.contact_manage` | Write | ✓ | — | — | — | ✓ | — | — | — | — | — |
| `room.create` | Write | ✓ | — | — | — | ✓ | — | — | — | — | — |
| `room.leave` | Write | ✓ | — | — | — | ✓ | — | — | — | — | — |
| `room.settings` | Write | ✓ | — | — | — | ✓ | — | — | — | — | — |
| `feed.read` | Read | ✓ | — | — | — | ✓ | — | — | — | ✓ | ✓ |
| `feed.pin` | Write | ✓ | — | — | — | ✓ | — | — | — | — | — |
| `feed.article_read` | Read | ✓ | — | — | — | ✓ | — | — | — | — | — |
| `subscription.read` | Read | ✓ | — | — | — | ✓ | — | — | — | ✓ | ✓ |
| `subscription.write` | Write | ✓ | — | — | — | ✓ | — | — | — | ✓ | ✓ |
| `collection.read` | Read | ✓ | — | — | — | ✓ | — | — | — | ✓ | ✓ |
| `collection.write` | Write | ✓ | — | — | — | ✓ | — | — | — | ✓ | ✓ |
| `payment.read` | Read | ✓ | — | — | — | ✓ | — | — | — | — | — |
| `payment.act` | Write | ✓ | — | — | — | ✓ | — | — | — | — | — |

</details>

---

## 快速开始

### 1. 安装

```bash
go get github.com/eslizn/society
# 按需引入平台 Provider
go get github.com/eslizn/society/provider/mock
go get github.com/eslizn/society/provider/telegram
go get github.com/eslizn/society/provider/douyin_open
go get github.com/eslizn/society/provider/douyin_personal
go get github.com/eslizn/society/provider/xiaohongshu_personal
```

### 2. 基础用法

```go
package main

import (
	"context"
	"log"
	"net/http"

	"github.com/eslizn/society"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/engine"
	"github.com/eslizn/society/core/seam/storage"
	"github.com/eslizn/society/provider/mock"
)

func main() {
	ctx := context.Background()

	client, err := society.New(
		society.WithProvider(mock.NewFactory()),
		// 可选：注入自定义持久化存储、SecretBox、Logger、BaseURL 等
	)
	if err != nil {
		log.Fatal(err)
	}
	defer func() { _ = client.Close(context.Background()) }()

	// 如需接收平台 Webhook，可直接将 client.Webhooks() 挂载到任意 net/http ServeMux
	mux := http.NewServeMux()
	mux.Handle("/webhooks/", client.Webhooks())

	// 订阅入站消息
	stop, err := client.OnMessage(storage.EventFilter{}, func(_ context.Context, msg domain.Message, _ domain.EventEnvelope) {
		log.Printf("recv: %s -> %s", msg.AccountID, msg.Text)
	})
	if err != nil {
		log.Fatal(err)
	}
	defer stop()

	// 创建并启动账号
	if _, err := client.Accounts().Create(ctx, engine.CreateAccountRequest{
		AccountID:    "demo-1",
		ProviderID:   "mock.memory",
		DisplayName:  "Demo Bot",
		WriteEnabled: true,
	}); err != nil {
		log.Fatal(err)
	}

	acc, err := client.Account(ctx, "demo-1")
	if err != nil {
		log.Fatal(err)
	}
	if err := acc.Start(ctx); err != nil {
		log.Fatal(err)
	}

	// 能力感知强类型子客户端
	if msgCli, ok := acc.Messaging(); ok {
		_, err = msgCli.SendText(ctx, "room-general", "hello from Society v2", "idem-001")
		if err != nil {
			log.Fatal(err)
		}
	}
}
```

完整可运行示例见 [examples/sdk-demo/main.go](examples/sdk-demo/main.go)。

### 3. 自定义扩展与生产集成

- **持久化存储**：默认内置零依赖内存 `society.NewMemoryStore()`；生产环境通过 `society.WithStore(store)` 注入自定义 `core/seam/storage.Store`（仅需实现 `AccountStore`、`EventStore`、`BlobStore`、`IdempotencyStore`、`DraftStore` 与 `Ping`/`Close`）。
- **凭据加密与媒体签名**：通过 `society.WithSecretBox(...)` 启用 AES-256-GCM + HKDF 静默加密存储，通过 `society.WithMediaSigner(...)` 与 `society.WithBaseURL(...)` 生成短期 HMAC-SHA256 签名媒体链接。
- **自定义平台适配器与 Webhook 挂载**：通过 `society.WithProvider(...)` 或 `client.RegisterProvider(...)` 注册任意实现 `core/seam/provider.ProviderFactory` 的驱动；将 `client.Webhooks()` 直接挂载至宿主 `net/http` 路由即可接收 `/webhooks/{provider}/{account}` 入站回调。
- **托管外部引擎**：若宿主应用自行管理 `*engine.Engine` 生命周期，可使用 `society.NewFromEngine(eng)` 包装为 `*society.Client`。

### 4. 跨平台 Makefile 工具链（Windows / macOS / Linux）

根目录 `Makefile` 通过零外部依赖的 `go run ./tools/dev` 提供一致的跨平台命令：

```bash
make help         # 查看全部目标
make env          # 查看 OS/Arch、Go 版本与工作区模块
make demo         # 运行 examples/sdk-demo/main.go
make fmt-check    # 校验代码格式
make vet          # 全仓 14 模块静态检查
make test-race    # 全仓 14 模块竞态测试
make doctor       # 依赖边界、零环境变量与纯净度 AST 审计（支持 ARGS="--json"）
make check        # 完整流水线：fmt-check -> vet -> test-race -> doctor -> demo
```

---

## 文档索引

- **工程规范与架构铁律**：[AGENTS.md](AGENTS.md)
- **总体架构与核心子包**：[docs/architecture.md](docs/architecture.md)
- **能力模型、14 大可选端口与平台能力矩阵**：[docs/capability-model.md](docs/capability-model.md)
