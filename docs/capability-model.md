# 能力模型与 9 大可选端口（Capability Model & Segregated Ports）

即时通讯（如微信个人号、Telegram）与内容型社交媒体（如微信公众号、微信视频号、小红书、X、TikTok）在认证方式、消息交互、群组治理、图文/视频发布与数据分析上存在本质差异。Society v2 通过**极简核心驱动 + 9 个正交可选端口（Optional Segregated Ports）+ 双层能力解析 + 命名空间 `Extras`**，在不牺牲强类型安全的前提下，完整覆盖多平台异构能力。

---

## 1. 极简核心契约：`ProviderFactory` 与 `AccountDriver`

所有平台适配器（原生 Go、Remote Bridge 代理或 Goja 自定义脚本）只需实现两个最小接口（定义于 `core/seam/provider`）：

```go
// ProviderFactory 负责描述 Provider 元信息、凭据表单 Schema，并构造账号驱动实例。
type ProviderFactory interface {
    // Descriptor 返回静态描述，包括 Type ("<platform>.<runtime>")、
    // StaticCaps、ConfigSchema（用于自动生成 SDUI 表单）、ExtraSchemas 等。
    Descriptor() ProviderDescriptor

    // NewDriver 根据解密后的账号配置与运行时宿主依赖构造一个 AccountDriver。
    NewDriver(ctx context.Context, cfg AccountConfig, deps DriverDeps) (AccountDriver, error)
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

1. **严格禁止重载式 Getter/Setter**：沿用清晰对称的显式动词规范，禁止类似 Wechaty 早期 `room.topic()`（无参读、有参写）的重载方法，统一采用 `Get*` / `Set*` / `List*` / `Send*` / `Reply*` / `Add*` / `Remove*` / `Publish*` / `Delete*`。
2. **端口按需组合**：`AccountDriver` 实现体通过 Go 组合按需实现下列 9 个可选接口中的任意子集；`core/engine` 在执行调用前先校验端口实现与运行时能力状态，缺失时统一返回 `domain.ErrUnsupportedCapability`。
3. **Provider 命名规范**：统一采用 `<platform>.<runtime>`（如 `mock.memory`、`telegram.bot`、`telegram.mtproto`、`wechat.oa`、`x.api_v2`、`wechat.personal`、`xhs.rpa`、`wechat.channels`、`tiktok.api`、`tiktok.rpa`、`goja.<plugin_id>`）。

---

## 2. 9 大可选隔离端口（Optional Segregated Ports）

| # | 端口接口 | 典型能力标识（Capability Keys） | 核心方法（对称动词） |
|---|---|---|---|
| 1 | `AuthPort` | `auth.qrcode`、`auth.oauth2`、`auth.token`、`auth.sms_code`、`auth.password_2fa` | `StartAuth`、`SubmitAuth`、`WatchAuth`、`Logout` |
| 2 | `MessagingPort` | `msg.send.text`、`msg.send.media`、`msg.reply`、`msg.recall`、`msg.edit`、`msg.forward`、`msg.history`、`msg.mark_read` | `SendMessage`、`ReplyMessage`、`RecallMessage`、`EditMessage`、`ForwardMessage`、`ListMessages`、`MarkRead` |
| 3 | `DirectoryPort` | `dir.targets.list`、`dir.contact.get`、`dir.contact.search`、`dir.contact.alias`、`dir.sync`、`dir.friendship.handle` | `ListTargets`、`GetContact`、`SearchContacts`、`SetContactAlias`、`SyncDirectory`、`HandleFriendship` |
| 4 | `RoomModerationPort` | `room.get`、`room.members.list`、`room.members.add`、`room.members.remove`、`room.topic.set`、`room.announce.set`、`room.member.restrict`、`room.message.pin` | `GetRoom`、`ListRoomMembers`、`AddRoomMembers`、`RemoveRoomMembers`、`SetRoomTopic`、`SetRoomAnnounce`、`RestrictMember`、`PinMessage` |
| 5 | `PublishingPort` | `pub.article`、`pub.image_post`、`pub.short_video`、`pub.draft.save`、`pub.schedule`、`pub.delete` | `PublishContent`、`SaveDraft`、`SchedulePublish`、`GetPublishStatus`、`DeletePublication` |
| 6 | `EngagementPort` | `eng.comments.list`、`eng.comments.reply`、`eng.comments.delete`、`eng.comments.pin`、`eng.reaction.set` | `ListComments`、`ReplyComment`、`DeleteComment`、`PinComment`、`SetReaction` |
| 7 | `MediaPort` | `media.upload`、`media.download`、`media.fetch_remote`、`media.max_bytes` | `UploadMedia`、`DownloadMedia`、`ResolveMediaRef` |
| 8 | `AnalyticsPort` | `analytics.account`、`analytics.content` | `GetAccountMetrics`、`GetContentMetrics` |
| 9 | `WebhookInboundPort` | `webhook.inbound`、`webhook.verify_signature` | `WebhookSpec`、`HandleWebhook`（由 `core/engine` 经 `core/scope` 动态挂载至 `/webhooks/{provider}/{account}`） |

### 端口调用与引擎护栏联动

每一次经过 `core/engine` 派发至端口的写操作（如 `SendMessage`、`PublishContent`、`ReplyComment`、`RemoveRoomMembers`）都会自动穿过统一护栏管道：

1. **能力校验**：检查 `AccountDriver` 是否实现对应 Port，以及 `ResolveCapabilities()` 中该能力是否处于 `Active` 状态。
2. **写开关校验**：检查账号的 `WriteEnabled` 是否开启（未开启返回 `domain.ErrWriteDisabled`）。
3. **幂等去重校验**：若携带 `idempotency_key`，在 24h 窗口内命中已完成记录则直接返回原结果，参数冲突返回 `domain.ErrIdempotencyConflict`。
4. **冷却窗口校验**：检查账号级 `Cooldown`（防高频风控，触发返回 `domain.ErrCooldownActive` 并附带 `RetryAfter`）。
5. **Waterfall 拦截**：触发 `core/event` 同步 Waterfall 钩子（允许 Go/Goja 插件改写内容或拦截发送）。
6. **端口执行与审计事件**：执行真实驱动方法并写入有序 `EventEnvelope`。

---

## 3. 双层能力解析（Static + Runtime Resolution）

平台“理论上支持某项功能”与“当前账号此刻能否执行该功能”经常并不等价。例如：
- 微信公众号**静态支持**客服回复，但仅对“48 小时内有过互动的已认证服务号”**运行时可用**；
- 微信个人号未扫码登录或处于写保护关闭状态时，发送消息处于**运行时禁用**；
- X API v2 免费层（Free Tier）允许发帖，但读取时间线/搜索受限于套餐权限。

因此 Society v2 定义双层 `capability.Report`：

```go
type Report struct {
    // StaticCaps 为 ProviderDescriptor 声明的理论能力集合。
    StaticCaps []CapKey

    // ActiveCaps 为结合当前账号状态解析后、此刻真实可用的能力集合。
    ActiveCaps []CapKey

    // DisabledReasons 说明哪些静态能力当前不可用及原因（含结构化 i18n 文案与修复建议）。
    DisabledReasons map[CapKey]DisabledReason

    // Notes 为面向运营人员或 AI Agent 的补充说明（如配额窗口、48h 客服限制等）。
    Notes []i18n.Text

    // SummaryChips 为供 SDUI 账号卡片与顶部状态栏直接渲染的高密度能力徽章摘要。
    SummaryChips []Chip
}
```

### 解析合成流程

```mermaid
flowchart LR
    S["1. Provider StaticCaps<br/>(ProviderDescriptor)"] --> M["双层能力合并器<br/>(core/capability)"]
    D["2. Driver Runtime Check<br/>(登录态/账号等级/API 配额)"] --> M
    E["3. Engine Policy Overlay<br/>(WriteEnabled=false / Cooldown / Draining)"] --> M
    M --> R["CapabilityReport<br/>ActiveCaps + DisabledReasons + SummaryChips"]
    R --> UI["SDUI 自动隐藏/灰显操作按钮<br/>并展示 Tooltip 禁用原因"]
    R --> AGENT["ConnectRPC / MCP<br/>返回准确可调用能力清单"]
```

---

## 4. `Extras` 命名空间扩展与 `ExtraSchemas`

为了避免把单平台特有字段（例如微信公众号的 `thumb_media_id`、小红书的 `poi_id` / `topic_tags`、Telegram 的 `parse_mode` / `reply_markup`、X 的 `poll_options` / `reply_settings`）污染到核心领域结构体，Society v2 在 `Message`、`ContentDraft`、`Publication`、`Account`、`EventEnvelope` 等领域对象上统一提供 **`Extras`** 映射与声明式 **`ExtraSchemas`**：

- **命名规范**：所有扩展键强制采用 `<platform>.<field>` 前缀（如 `telegram.parse_mode`、`wechat_oa.need_open_comment`、`xhs.topic_tags`、`x.reply_settings`、`tiktok.privacy_level`），未带命名空间前缀的键在校验阶段被拒绝。
- **自描述 Schema**：每个 `ProviderDescriptor` 通过 `ExtraSchemas` 声明自己接受和产出的 `Extras` 字段类型、枚举值、默认值与多语言说明：
  - **SDUI 自动表单**：Web 发布台与消息测试台根据所选账号的 `ExtraSchemas` 自动渲染平台专属高级参数表单；
  - **严格校验**：引擎与 SDK 校验器可对已知字段做类型与范围检查，同时透传未知前向兼容字段。

---

## 5. 全平台能力矩阵（Platform Capability Matrix）

图例：`●` 原生完整支持 | `◐` 部分支持或受平台权限/套餐/风控条件限制 | `○` 不支持

| 平台 & Provider Type | 运行形态 | Auth | Messaging | Directory | RoomMod | Publishing | Engagement | Media | Analytics | Webhook | 典型 `Extras` 与运行时约束说明 |
|---|---|---|---|---|---|---|---|---|---|---|---|
| **Mock** (`mock.memory`) | 内置 0 依赖 | `●` | `●` | `●` | `●` | `●` | `●` | `●` | `●` | `●` | TCK 全端口参考实现，支持故障/延迟注入 |
| **微信个人号** (`wechat.personal`) | Remote Bridge / RPA | `●` (QR) | `●` | `●` | `◐` | `◐` (朋友圈) | `◐` | `●` | `○` | `○` | 强依赖冷却护栏与写开关；退群/拉人受群主权限约束 |
| **微信公众号** (`wechat.oa`) | 独立 `go.mod` API | `●` (AppID/Token) | `◐` (48h 客服) | `◐` (OpenID/标签) | `○` | `●` (图文/草稿) | `◐` (精选/回复) | `●` (临时/永久) | `●` | `●` (XML/AES) | `wechat_oa.author`、`wechat_oa.digest`；未认证订阅号部分能力运行时禁用 |
| **微信视频号** (`wechat.channels`) | Remote Bridge / RPA | `●` (QR) | `◐` (私信) | `○` | `○` | `●` (短视频) | `●` (评论/置顶) | `●` | `●` | `○` | `wechat_channels.cover_time_ms`、`wechat_channels.location` |
| **小红书** (`xhs.rpa`) | Remote Bridge / RPA | `●` (QR/Cookie) | `◐` (私信) | `○` | `○` | `●` (图文/视频) | `●` (评论/点赞) | `●` | `◐` | `○` | `xhs.topic_tags`、`xhs.poi_id`、`xhs.visibility` |
| **Telegram Bot** (`telegram.bot`) | 独立 `go.mod` API | `●` (Bot Token) | `●` | `◐` (已交互会话) | `●` | `●` (频道发布) | `◐` (Reaction) | `●` (<=50MB) | `○` | `●` (Secret Header) | `telegram.parse_mode`、`telegram.reply_markup`；群管受管理员权限约束 |
| **Telegram 用户号** (`telegram.mtproto`) | 独立 `go.mod` MTProto | `●` (Phone/2FA/QR) | `●` | `●` | `●` | `●` (频道) | `●` | `●` (大文件) | `◐` | `○` | 支持历史拉取与完整通讯录；受 FloodWait 动态冷却保护 |
| **X (Twitter)** (`x.api_v2`) | 独立 `go.mod` API | `●` (OAuth2 PKCE) | `◐` (DM 权限) | `◐` | `○` | `●` (Tweet/Thread) | `●` (回复/点赞/转推) | `●` (分片上传) | `◐` (按套餐) | `◐` (Enterprise) | `x.reply_settings`、`x.poll_options`；Free/Basic/Pro 套餐动态裁剪 `ActiveCaps` |
| **TikTok 官方** (`tiktok.api`) | 独立 `go.mod` API | `●` (OAuth2) | `○` | `○` | `○` | `●` (视频/草稿箱) | `◐` | `●` | `●` | `●` | `tiktok.privacy_level`、`tiktok.disable_duet`；未审核应用仅允许发至草稿/私有 |
| **TikTok 自动化** (`tiktok.rpa`) | Remote Bridge / RPA | `●` (Cookie/QR) | `◐` (私信) | `○` | `○` | `●` | `●` | `●` | `◐` | `○` | 与 `tiktok.api` 互补，覆盖评论回复与私信互动 |
| **Goja 自定义** (`goja.<plugin_id>`) | 脚本沙箱 | `◐` | `◐` | `◐` | `○` | `◐` | `◐` | `◐` | `○` | `●` | 适合飞书/钉钉/企微群机器人、Slack、自定义 Webhook 或内部系统桥接 |
