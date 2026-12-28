# 能力模型与 9 大可选端口（Capability Model & Segregated Ports）

即时通讯（Telegram）与内容型社交媒体（微信公众号、X、TikTok）在认证方式、消息交互、群组治理、图文/视频发布与数据分析上存在本质差异。Society v2 通过**极简核心驱动 + 9 个正交可选端口（Optional Segregated Ports）+ 双层能力解析 + 命名空间 `Extras`**，在纯 Go 强类型体系下完整覆盖异构平台能力。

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
2. **端口按需组合**：`AccountDriver` 实现体按需实现下列 9 个可选接口中的任意子集；`core/engine` 在执行调用前校验端口实现与运行时能力状态，缺失时统一返回 `domain.ErrUnsupportedCapability`。
3. **Provider 命名规范**：统一采用 `<platform>.<runtime>`（如 `mock.memory`、`telegram.bot`、`telegram.mtproto`、`wechat.oa`、`x.api_v2`、`tiktok.api`）。

---

## 2. 9 大可选隔离端口（Optional Segregated Ports）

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

### 端口调用与引擎护栏联动

每一次经过 `core/engine` 派发至端口的写操作（如 `SendMessage`、`PublishContent`、`ReplyComment`、`RemoveRoomMembers`）都会自动穿过统一护栏管道：

1. **能力校验**：检查 `AccountDriver` 是否实现对应 Port，以及 `ResolveCapabilities()` 中该能力是否处于 `Active` 状态。
2. **写开关校验**：检查账号的 `WriteEnabled` 是否开启（未开启返回 `domain.ErrWriteDisabled`）。
3. **幂等去重校验**：若携带 `idempotency_key`，在 24h 窗口内命中已完成记录则直接返回原结果，参数冲突返回 `domain.ErrIdempotencyConflict`。
4. **冷却窗口校验**：检查账号级 `Cooldown`（防高频风控，触发返回 `domain.ErrCooldownActive` 并附带 `RetryAfter`）。
5. **Waterfall 拦截**：触发 `core/event` 同步 Waterfall 钩子（允许宿主的业务回调改写内容或拦截发送）。
6. **端口执行与事件记录**：执行真实驱动方法并写入有序 `EventEnvelope`。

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

- **命名规范**：所有扩展键强制采用 `<platform>.<field>` 前缀（如 `telegram.parse_mode`、`wechat_oa.need_open_comment`、`x.reply_settings`、`tiktok.privacy_level`），未带命名空间前缀的键在校验阶段被拒绝。
- **自描述 Schema**：每个 `ProviderDescriptor` 通过 `ExtraSchemas` 声明接受和产出的字段类型、枚举值、默认值与多语言说明，便于宿主应用进行校验与动态配置渲染。

---

## 5. 内置原生 Go Provider 能力矩阵

图例：`●` 原生完整支持 | `◐` 部分支持或受平台权限/套餐/风控条件限制 | `○` 不支持

| 平台 & Provider Type | 模块与依赖 | Auth | Messaging | Directory | RoomMod | Publishing | Engagement | Media | Analytics | Webhook | 典型 `Extras` 与运行时约束说明 |
|---|---|---|---|---|---|---|---|---|---|---|---|
| **Mock** (`mock.memory`) | `provider/mock`（0 外部依赖） | `●` | `●` | `●` | `●` | `●` | `●` | `●` | `●` | `●` | TCK 全端口参考实现，支持故障/延迟注入 |
| **微信公众号** (`wechat.oa`) | `provider/wechat_oa`（独立 `go.mod`） | `●` (AppID/Token) | `◐` (48h 客服) | `◐` (OpenID/标签) | `○` | `●` (图文/草稿) | `◐` (精选/回复) | `●` (临时/永久) | `●` | `●` (XML/AES) | `wechat_oa.author`、`wechat_oa.digest`；未认证订阅号部分能力运行时禁用 |
| **Telegram Bot** (`telegram.bot`) | `provider/telegram`（独立 `go.mod`） | `●` (Bot Token) | `●` | `◐` (已交互会话) | `●` | `●` (频道发布) | `◐` (Reaction) | `●` (<=50MB) | `○` | `●` (Secret Header) | `telegram.parse_mode`、`telegram.reply_markup`；群管受管理员权限约束 |
| **Telegram 用户号** (`telegram.mtproto`) | `provider/telegram`（独立 `go.mod`） | `●` (Phone/2FA/QR) | `●` | `●` | `●` | `●` (频道) | `●` | `●` (大文件) | `◐` | `○` | 支持历史拉取与完整通讯录；受 FloodWait 动态冷却保护 |
| **X (Twitter)** (`x.api_v2`) | `provider/x`（独立 `go.mod`） | `●` (OAuth2 PKCE) | `◐` (DM 权限) | `◐` | `○` | `●` (Tweet/Thread) | `●` (回复/点赞/转推) | `●` (分片上传) | `◐` (按套餐) | `◐` (Enterprise) | `x.reply_settings`、`x.poll_options`；Free/Basic/Pro 套餐动态裁剪 `ActiveCaps` |
| **TikTok 官方** (`tiktok.api`) | `provider/tiktok`（0 外部依赖） | `●` (OAuth2) | `○` | `○` | `○` | `●` (视频/草稿箱) | `◐` | `●` | `●` | `●` | `tiktok.privacy_level`、`tiktok.disable_duet`；未审核应用仅允许发至草稿/私有 |
