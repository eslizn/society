# 能力模型与 14 大可选端口（Capability Model & Segregated Ports）

Society v2 面向跨平台即时通讯（IM）与社交/内容平台协议（涵盖**公有官方 API 与私有协议**）的整合，核心目标是将异构平台的认证、消息、群组治理、内容发布、互动、媒体、数据、订阅、收藏与支付等能力抽象为统一契约。通过**极简核心驱动 + 14 个正交可选端口（Optional Segregated Ports）+ 双层能力解析 + 命名空间 `Extras`**，宿主应用只需依赖抽象端口，各平台（Telegram、微信个人号/公众号、X 官方 API 与零账号访客订阅、TikTok、抖音、小红书、雪球、大众点评及自定义平台）均作为可插拔的 `Provider` 模块按需实现与装配。

---

## 1. 极简核心契约：`ProviderFactory` 与 `AccountDriver`

所有平台适配器只需实现两个最小接口（定义于 `core/seam/provider`）：

```go
// ProviderFactory 负责描述 Provider 元信息、凭据表单 Schema，并构造账号驱动实例。
type ProviderFactory interface {
    // Descriptor 返回静态描述，包括 Type ("<platform>.<runtime>")、
    // StaticCaps、ConfigSchema、ExtraSchemas 等。
    Descriptor() ProviderDescriptor

    // NewDriver 根据解密后的账号配置与运行时宿主服务构造一个 AccountDriver。
    NewDriver(ctx context.Context, cfg AccountConfig, host HostServices) (AccountDriver, error)
}

// AccountDriver 是每个账号实例的最小生命周期接口，不包含任何业务写操作。
type AccountDriver interface {
    Descriptor() ProviderDescriptor
    Start(ctx context.Context) error
    Stop(ctx context.Context) error
    Health(ctx context.Context) HealthReport
    ResolveCapabilities(ctx context.Context) capability.Report
    Events() <-chan domain.EventEnvelope
}
```

### 核心设计约束

1. **严格禁止重载式 Getter/Setter**：沿用清晰对称的显式动词规范，严禁重载式 Getter/Setter（如无参读、有参写的同名方法），统一采用 `Get*` / `Set*` / `List*` / `Send*` / `Reply*` / `Add*` / `Remove*` / `Publish*` / `Delete*`。
2. **端口按需组合**：`AccountDriver` 实现体按需实现下列 14 个可选接口中的任意子集；`core/engine` 在执行调用前校验端口实现与运行时能力状态，缺失时统一返回 `domain.ErrUnsupportedCapability`。
3. **Provider 命名与结构化元信息**：统一采用两段式 `<platform>.<runtime>`（区分官方/私有途径与账号类型时采用 `<platform>.<account>_<channel>`，如 `mock.memory`、`telegram.bot`、`telegram.mtproto`、`wechat.oa`、`wechat.personal`、`x.api_v2`、`x.guest_web`、`tiktok.api`、`douyin.open_api`、`douyin.personal_web`、`xiaohongshu.personal_web`、`xueqiu.personal_web`、`dianping.personal_web`）。同时在 `ProviderDescriptor` 中声明强类型字段 `AccessChannel`（`official` / `private` / `mock`）与 `AccountKind`（`personal` / `creator` / `official_account` / `bot` / `enterprise` / `merchant` / `open_authorized` / `guest` / `mock`），无需解析字符串即可按接入途径和账号类型筛选。
4. **运行时层级能力标识**：内置 5 个运行时层级常量：`runtime.official_api`（`RuntimeOfficialAPI`）、`runtime.bot_api`（`RuntimeBotAPI`）、`runtime.mtproto`（`RuntimeMTProto`）、`runtime.native_protocol`（`RuntimeNativeProtocol`）、`runtime.private_web`（`RuntimePrivateWeb`）。

---

## 2. 14 大可选隔离端口（Optional Segregated Ports）

| # | 端口接口 | 规范能力标识（`core/capability`） | 核心方法（对称动词） |
|---|---|---|---|
| 1 | `AuthPort` | `auth.qr`、`auth.code`、`auth.oauth` | `StartAuth`、`SubmitAuth`、`WatchAuth`、`Logout` |
| 2 | `MessagingPort` | `messaging.send`、`messaging.reply`、`messaging.recall`、`messaging.edit`、`messaging.forward`、`messaging.history`、`messaging.mark_read` | `SendMessage`、`ReplyMessage`、`RecallMessage`、`EditMessage`、`ForwardMessage`、`ListMessages`、`MarkRead` |
| 3 | `DirectoryPort` | `directory.targets`、`directory.contacts`、`directory.alias`、`directory.sync`、`room.friendship` | `ListTargets`、`GetContact`、`SearchContacts`、`SetContactAlias`、`SyncDirectory`、`HandleFriendship` |
| 4 | `RoomModerationPort` | `room.read`、`room.members`、`room.topic`、`room.announce`、`room.moderate`、`room.pin` | `GetRoom`、`ListRoomMembers`、`AddRoomMembers`、`RemoveRoomMembers`、`SetRoomTopic`、`SetRoomAnnounce`、`RestrictMember`、`PinMessage` |
| 5 | `PublishingPort` | `publish.text`、`publish.image`、`publish.gallery`、`publish.video`、`publish.article_html`、`publish.draft`、`publish.schedule`、`publish.delete` | `PublishContent`、`SaveDraft`、`SchedulePublish`、`GetPublishStatus`、`DeletePublication` |
| 6 | `EngagementPort` | `engage.comments_read`、`engage.comments_reply`、`engage.comments_delete`、`engage.comments_pin`、`engage.reaction` | `ListComments`、`ReplyComment`、`DeleteComment`、`PinComment`、`SetReaction` |
| 7 | `MediaPort` | `media.upload`、`media.download` | `UploadMedia`、`DownloadMedia`、`ResolveMediaRef` |
| 8 | `AnalyticsPort` | `analytics.account`、`analytics.content` | `GetAccountMetrics`、`GetContentMetrics` |
| 9 | `WebhookInboundPort` | `webhook.inbound` | `WebhookSpec`、`HandleWebhook`（由 `core/engine` 经 `core/scope` 动态挂载至 `/webhooks/{provider}/{account}`） |
| 10 | `ProfilePort` | `profile.read`、`profile.write`、`profile.status`、`presence.typing` | `GetOwnProfile`、`UpdateOwnProfile`、`GetTextStatus`、`SetTextStatus`、`ClearTextStatus`、`SetTyping`（6 个方法） |
| 11 | `ConversationPort` | `messaging.search`、`messaging.translate`、`messaging.transcribe`、`directory.target_settings`、`directory.contact_manage`、`room.create`、`room.leave`、`room.settings` | `SearchMessages`、`TranslateMessage`、`TranscribeMessage`、`SetTargetSettings`、`CreateRoom`、`LeaveRoom`、`UpdateRoomSettings`、`UpdateContact`、`ListContactLabels`、`ListFriendRequests`（10 个方法） |
| 12 | `FeedPort` | `feed.read`、`feed.pin`、`feed.article_read`、`subscription.read`、`subscription.write` | `ListFeed`、`GetFeedItem`、`PinFeedItem`、`ReadArticle`、`ListSubscriptions`、`HandleSubscription`（6 个方法） |
| 13 | `CollectionPort` | `collection.read`、`collection.write` | `ListCollections`、`GetCollection`、`SaveCollection`、`UpdateCollection`、`DeleteCollection`、`ListCollectionTags`（6 个方法） |
| 14 | `PaymentPort` | `payment.read`、`payment.act` | `ListPayments`、`GetPayment`、`HandlePayment`（3 个方法；强制 `Confirm: true`，受写开关、冷却与幂等护栏约束） |

### 端口调用与引擎护栏联动

每一次经过 `core/engine` 派发至端口的写操作（如 `SendMessage`、`PublishContent`、`ReplyComment`、`RemoveRoomMembers`）都会自动穿过统一护栏管道：

1. **能力校验**：检查 `AccountDriver` 是否实现对应 Port，以及 `ResolveCapabilities()` 中该能力是否处于 `Active` 状态。
2. **写开关校验**：检查账号的 `WriteEnabled` 是否开启（未开启返回 `domain.ErrWriteDisabled`）。
3. **幂等去重校验**：若携带 `idempotency_key`，在 24h 窗口内命中已完成记录则直接返回原结果，参数冲突返回 `domain.ErrIdempotencyConflict`。
4. **冷却窗口校验**：检查账号级 `Cooldown`（防高频风控，触发返回 `domain.ErrCooldownActive` 并附带 `RetryAfter`）。
5. **Waterfall 拦截**：触发 `core/event` 同步 Waterfall 钩子（允许宿主的业务回调改写内容或拦截发送）。
6. **端口执行与事件记录**：执行真实驱动方法并写入有序 `EventEnvelope`。

### 2.1 扩展端口（Ports #10–#14）能力、领域模型与 SDK 子客户端

`core/capability` 共内置 **65 个**规范能力标识（5 个运行时层级，含新增的 `RuntimePrivateWeb` + 60 个端口能力；其中 38 个写操作能力受 `IsWriteCap` 护栏管控，27 个为只读/运行时能力）。Ports #10–#14 新增 `RuntimeNativeProtocol` 与 **21 个能力标识**（12 个写能力 + 9 个只读能力）：

- **写能力（12）**：`profile.write`、`profile.status`、`presence.typing`、`directory.target_settings`、`directory.contact_manage`、`room.create`、`room.leave`、`room.settings`、`feed.pin`、`subscription.write`、`collection.write`、`payment.act`
- **只读能力（9）**：`profile.read`、`messaging.search`、`messaging.translate`、`messaging.transcribe`、`feed.read`、`feed.article_read`、`subscription.read`、`collection.read`、`payment.read`

**新增领域类型（`core/domain`）**：

- **5 个 `MessageKind` 值**：`MessageKindPat`（`"pat"`）、`MessageKindGroupNote`（`"group_note"`）、`MessageKindMiniProgram`（`"mini_program"`）、`MessageKindChatHistory`（`"chat_history"`）、`MessageKindPayment`（`"payment"`）
- **3 个枚举**：
  - `TypingMode`：`TypingModeTyping`（`"typing"`）、`TypingModeRecording`（`"recording"`）
  - `SubscriptionAction`：`SubscriptionActionFollow`（`"follow"`）、`SubscriptionActionUnfollow`（`"unfollow"`）、`SubscriptionActionStar`（`"star"`）、`SubscriptionActionUnstar`（`"unstar"`）、`SubscriptionActionMenuClick`（`"menu_click"`）
  - `PaymentAction`：`PaymentActionAcceptTransfer`（`"accept_transfer"`）、`PaymentActionRefuseTransfer`（`"refuse_transfer"`）、`PaymentActionOpenRedPacket`（`"open_red_packet"`）
- **12 个模型**：`OwnProfile`、`TextStatus`、`ContactLabel`、`FriendRequest`、`MessageTranslation`、`MessageTranscript`、`ArticleContent`、`Subscription`、`CollectionItem`、`CollectionTag`、`PaymentItem`、`PaymentActionResult`

**新增 SDK 强类型子客户端（`sdk/handles.go`，共 31 个方法）**：

| `AccountHandle` 访问器 | 返回子客户端 | 对应端口 | 门控能力集合 | 方法数 |
|---|---|---|---|---|
| `Profile()` | `*ProfileClient` | `ProfilePort` | `profile.read`、`profile.write`、`profile.status`、`presence.typing` | 6 |
| `Conversation()` | `*ConversationClient` | `ConversationPort` | `messaging.search`、`messaging.translate`、`messaging.transcribe`、`directory.target_settings`、`directory.contact_manage`、`room.create`、`room.leave`、`room.settings` | 10 |
| `Feed()` | `*FeedClient` | `FeedPort` | `feed.read`、`feed.pin`、`feed.article_read`、`subscription.read`、`subscription.write` | 6 |
| `Collections()` | `*CollectionClient` | `CollectionPort` | `collection.read`、`collection.write` | 6 |
| `Payments()` | `*PaymentClient` | `PaymentPort` | `payment.read`、`payment.act` | 3 |

> **说明**：
> - `PaymentPort.HandlePayment` 在 `core/engine` 与 `provider/wechat_personal` 双重校验 `Confirm: true`，同时受 `WriteEnabled`、`Cooldown` 与 24h `idempotency_key` 护栏约束。
> - 为统一支持跨平台公开动态与用户订阅，`core/domain.Publication` 新增可选作者元信息字段（`AuthorID`、`AuthorName`、`AuthorHandle`、`AuthorAvatarURL`），同时引入规范入站主题 `domain.EventTopicInboundPublication`（`"event.inbound.publication"`，对应 `engine.TopicInboundPublication` 与 `sdk.Client.OnPublication`），与出站 `PublishingPort` 发布的 `event.publication` 严格隔离。

---

## 3. 双层能力解析（Static + Runtime Resolution）

平台“理论上支持某项功能”与“当前账号此刻能否执行该功能”并不总是等价。因此 Society v2 定义双层 `capability.Report`：

```go
type Report struct {
    // StaticCaps 为 ProviderDescriptor 声明的理论能力集合。
    StaticCaps Set

    // ActiveCaps 为结合当前账号状态解析后、此刻真实可用的能力集合。
    ActiveCaps Set

    // DisabledReasons 说明哪些静态能力当前不可用及原因（含结构化 i18n 文案）。
    DisabledReasons map[Cap]i18n.Text

    // Notes 为面向调用方的补充说明（如配额窗口、48h 客服限制等）。
    Notes []i18n.Text

    // SummaryChips 为用于内省展示的能力与护栏徽章摘要。
    SummaryChips []SummaryChip
}
```

### 解析合成流程

```mermaid
flowchart LR
    S["1. Provider StaticCaps<br/>(ProviderDescriptor)"] --> M["双层能力合并器<br/>(core/capability)"]
    D["2. Driver Runtime Check<br/>(登录态/账号等级/API 配额)"] --> M
    E["3. Engine Policy Overlay<br/>(WriteEnabled=false / Cooldown / Draining)"] --> M
    M --> R["CapabilityReport<br/>ActiveCaps + DisabledReasons + SummaryChips"]
    R --> SDK["sdk.AccountHandle 按能力门控<br/>返回强类型子客户端"]
```

---

## 4. `Extras` 命名空间扩展与 `ExtraSchemas`

为了避免单平台特有字段污染核心领域结构体，Society v2 在 `Message`、`ContentDraft`、`Publication`、`Account`、`EventEnvelope` 等对象上统一提供 **`Extras`** 映射与声明式 **`ExtraSchemas`**：

- **命名规范**：所有扩展键强制采用 `<platform>.<field>` 前缀（如 `telegram.parse_mode`、`wechat_oa.need_open_comment`、`x.reply_settings`、`x.rest_id`、`tiktok.privacy_level`、`douyin.visibility`、`xiaohongshu.xsec_token`、`xueqiu.symbol`、`xueqiu.is_long_article`、`dianping.feed_type`、`dianping.text_obfuscated`），未带命名空间前缀的键在校验阶段被拒绝。
- **自描述 Schema**：每个 `ProviderDescriptor` 通过 `ExtraSchemas` 声明接受和产出的字段类型、枚举值、默认值与多语言说明，便于宿主应用进行校验与动态配置渲染。

---

## 5. 内置原生 Go Provider 能力矩阵

图例：`●` 原生完整支持 | `◐` 部分支持或受平台权限/套餐/风控条件限制 | `○` 不支持

| 平台 & Provider Type | 接入途径 / 账号类型 | 模块与依赖 | Auth | Messaging | Directory | RoomMod | Publishing | Engagement | Media | Analytics | Webhook | 典型 `Extras` 与运行时约束说明 |
|---|---|---|---|---|---|---|---|---|---|---|---|---|
| **Mock** (`mock.memory`) | `mock` / `mock` | `provider/mock`（0 外部依赖） | `●` | `●` | `●` | `●` | `●` | `●` | `●` | `●` | `●` | TCK 全 14 端口参考实现，支持故障/延迟注入 |
| **微信个人号** (`wechat.personal`) | `private` / `personal` | `provider/wechat_personal`（0 外部依赖） | `●` (QR) | `◐` (无编辑) | `●` | `◐` (无禁言/踢封) | `◐` (朋友圈) | `◐` (无置顶评论) | `●` | `○` | `○` | `runtime.native_protocol`，对接 `agent-wechat` HTTP+SSE daemon（显式 `Proxy: nil`，可选 `use_in_memory_transport` 内存模拟器）；`wechat.pat_target`、`wechat.group_note`、`wechat.note_outcome`、`wechat.conflict_copy_id`、`wechat.red_packet_greeting`；遇 `needs_review` 禁重发 |
| **微信公众号** (`wechat.oa`) | `official` / `official_account` | `provider/wechat_oa`（独立 `go.mod`） | `●` (AppID/Token) | `◐` (48h 客服) | `◐` (OpenID/标签) | `○` | `●` (图文/草稿) | `◐` (精选/回复) | `●` (临时/永久) | `●` | `●` (XML/AES) | `wechat_oa.author`、`wechat_oa.digest`；未认证订阅号部分能力运行时禁用 |
| **Telegram Bot** (`telegram.bot`) | `official` / `bot` | `provider/telegram`（独立 `go.mod`） | `●` (Bot Token) | `●` | `◐` (已交互会话) | `●` | `●` (频道发布) | `◐` (Reaction) | `●` (<=50MB) | `○` | `●` (Secret Header) | `telegram.parse_mode`、`telegram.reply_markup`；群管受管理员权限约束 |
| **Telegram 用户号** (`telegram.mtproto`) | `official` / `personal` | `provider/telegram`（独立 `go.mod`） | `●` (Phone/2FA/QR) | `●` | `●` | `●` | `●` (频道) | `●` | `●` (大文件) | `◐` | `○` | 支持历史拉取与完整通讯录；受 FloodWait 动态冷却保护 |
| **X (Twitter)** (`x.api_v2`) | `official` / `open_authorized` | `provider/x`（独立 `go.mod`） | `●` (OAuth2 PKCE) | `◐` (DM 权限) | `◐` | `○` | `●` (Tweet/Thread) | `●` (回复/点赞/转推) | `●` (分片上传) | `◐` (按套餐) | `◐` (Enterprise) | `x.reply_settings`、`x.poll_options`；Free/Basic/Pro 套餐动态裁剪 `ActiveCaps` |
| **X 零账号订阅** (`x.guest_web`) | `private` / `guest` | `provider/x_guest`（0 外部依赖） | `○` (免登录) | `○` | `◐` (仅用户查询) | `○` | `○` | `○` | `◐` (仅下载) | `◐` (单帖指标) | `○` | `runtime.private_web`；零账号/零 Cookie/零 API Key；`x.rest_id`、`x.view_count`、`x.is_retweet`；`feed_mode`: `originals`（默认时间序 `UserTweets` 过滤转推 + 游标分页，首页 `429` 自动回退 `UserOriginalsTimeline`）/ `all` / `highlights`；默认零第三方 CDN 请求（`query_id_manifest_url` 严格可选），兼容置顶旧推文 |
| **TikTok 官方** (`tiktok.api`) | `official` / `creator` | `provider/tiktok`（0 外部依赖） | `●` (OAuth2) | `○` | `○` | `○` | `●` (视频/草稿箱) | `◐` | `●` | `●` | `●` | `tiktok.privacy_level`、`tiktok.disable_duet`；未审核应用仅限草稿/私有 |
| **抖音开放平台** (`douyin.open_api`) | `official` / `open_authorized` | `provider/douyin_open`（0 外部依赖） | `◐` (OAuth2) | `○` | `○` | `○` | `◐` (图文/视频/删除) | `◐` (评论/回复/置顶) | `●` | `●` | `●` (SHA-1) | `runtime.official_api`；声明 14 项静态能力，支持 `X-Douyin-Signature` 验签，不含私有协议代码 |
| **抖音个人 Web** (`douyin.personal_web`) | `private` / `personal` | `provider/douyin_personal`（0 外部依赖） | `◐` (QR) | `◐` | `◐` | `○` | `◐` (图文/视频/定时/删除) | `◐` (无置顶评论) | `●` | `●` | `○` | `runtime.private_web`；纯 Go `SM3`/`a_bogus`/`X-Bogus`/火山 `ImageX`/`VOD` SigV4；`douyin.visibility`、`douyin.feed_source`、`douyin.search_sort`、`douyin.collect_folder_id`；支持 `use_in_memory_transport`，风控统一映射领域错误 |
| **小红书个人 Web** (`xiaohongshu.personal_web`) | `private` / `personal` | `provider/xiaohongshu_personal`（0 外部依赖） | `◐` (QR/Code) | `○` | `◐` | `○` | `◐` (图文/视频/草稿/定时/删除) | `◐` (无置顶评论) | `●` | `●` | `○` | `runtime.private_web`；纯 Go `xhshow` 签名（`XYS_`/`XYW_`/`x-s-common`/`x-rap-param`）+ 可选 `rnote.dev` 数据网关回退；`xiaohongshu.xsec_token`、`xiaohongshu.note_type`、`xiaohongshu.search_sort`；支持 `use_in_memory_transport` |
| **雪球个人 Web** (`xueqiu.personal_web`) | `private` / `personal` | `provider/xueqiu_personal`（0 外部依赖） | `◐` (Cookie) | `○` | `◐` | `○` | `◐` (图文/删除) | `◐` (无置顶评论) | `●` | `○` | `○` | `runtime.private_web`；`xueqiu.symbol`、`xueqiu.is_original`、`xueqiu.is_long_article`；未登录无阻塞降级为 10 项只读能力（惰性 `/hq` 刷新 `xq_a_token`），绝不绕过阿里云 WAF |
| **大众点评个人 Web** (`dianping.personal_web`) | `private` / `personal` | `provider/dianping_personal`（0 外部依赖） | `◐` (Cookie) | `○` | `◐` | `○` | `○` | `◐` (仅读评价) | `◐` (仅下载) | `●` | `○` | `runtime.private_web`；`dianping.feed_type`、`dianping.shop_id`、`dianping.star`、`dianping.text_obfuscated`；JSON 解码前识别登录/`yoda` 跳转，透明标记 PUA 混淆，可选 `data_gateway_url` 回退 |

### 扩展端口能力矩阵（Ports #10–#14）

| 平台 & Provider Type | Profile (#10) | Conversation (#11) | Feed (#12) | Collection (#13) | Payment (#14) | 说明 |
|---|---|---|---|---|---|---|
| **Mock** (`mock.memory`) | `●` | `●` | `●` | `●` | `●` | 全端口参考实现，均通过 `testing/societytest` 契约套件 |
| **微信个人号** (`wechat.personal`) | `●` | `●` | `●` | `●` | `●` | 实现 12 个可选端口（不含 `AnalyticsPort` 与 `WebhookInboundPort`），声明 50 项静态能力；`HandlePayment` 强制 `Confirm: true` |
| **抖音个人 Web** (`douyin.personal_web`) | `◐` | `○` | `◐` | `●` | `○` | 实现 10 个可选端口，声明 28 项静态能力；`ProfileRead`、`FeedRead`/`Subscription*`、`CollectionRead`/`CollectionWrite` |
| **小红书个人 Web** (`xiaohongshu.personal_web`) | `◐` | `○` | `◐` | `●` | `○` | 实现 9 个可选端口，声明 26 项静态能力；`ProfileRead`、`FeedRead`/`Subscription*`、`CollectionRead`/`CollectionWrite` |
| **雪球个人 Web** (`xueqiu.personal_web`) | `◐` | `○` | `◐` | `●` | `○` | 实现 8 个可选端口，声明 **22 项**静态能力；未登录默认降级 **10 项只读能力**（12 项写/个人能力禁用并附原因），支持 `SubmitAuth` 热升级与 `watch_users`/`watch_symbols` 轮询 |
| **大众点评个人 Web** (`dianping.personal_web`) | `◐` | `○` | `◐` | `◐` | `○` | 实现 8 个可选端口，声明 **14 项**静态能力；`ProfileRead`、`FeedRead`/`Subscription*`、`CollectionRead`（只读） |
| **X 零账号订阅** (`x.guest_web`) | `○` | `○` | `◐` | `○` | `○` | 实现 4 个可选端口（无 `AuthPort`），声明 **7 项**静态能力；`FeedRead`/`SubscriptionRead`/`SubscriptionWrite` 驱动 `watch_users` 增量轮询（`WriteEnabled: false` 亦可执行声明式订阅） |
| 其他内置 Provider（`wechat.oa`、`telegram.*`、`x.api_v2`、`tiktok.api`、`douyin.open_api`） | `○` | `○` | `○` | `○` | `○` | 按需扩展实现 |
