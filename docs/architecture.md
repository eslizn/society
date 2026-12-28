# Society v2 纯 Go SDK 总体架构

本文档描述 Society v2 的纯进程内 Go SDK 分层架构、17 模块依赖拓扑、核心子包职责、存储与 Webhook 扩展点、安全原语、事件回放以及 TCK 测试规范。Society v2 聚焦于**跨平台 IM 与社交/内容平台协议（公有官方 API + 私有协议）的能力抽象**，通过**可插拔的 `Provider` 模块**实现统一接入。

---

## 1. 设计原则

1. **能力抽象优先与可插拔 Provider**：`AccountDriver` 仅保留最小生命周期与事件流，将公有官方接口与私有协议的异构能力抽象为 14 个正交可选隔离端口、命名空间 `Extras` 与静态 + 运行时双层能力解析；各平台协议以独立 `Provider` 子模块按需插拔装配（官方与私有协议物理隔离）。
2. **纯进程内零依赖内核**：根目录门面（`github.com/eslizn/society`）、`core/`、`sdk/`、`testing/societytest/`、`tools/dev/` 与 `provider/{dianping_personal,douyin_open,douyin_personal,mock,tiktok,wechat_personal,x_guest,xiaohongshu_personal,xueqiu_personal}/` 均保持 **0 外部依赖**，仅依赖 Go 标准库。
3. **默认安全护栏（Safe-by-Default）**：写开关（`WriteEnabled`）、发送冷却（`Cooldown`）、24h 幂等去重（`IdempotencyRecord`）、`SecretBox` 加密、HMAC 媒体签名与 `ReentrancyGuard` 均内建于 `core/engine`。
4. **零环境变量与显式装配**：全部依赖、凭据、时钟与存储通过显式 Go `Option` 或结构体注入，不读取任何进程环境变量。
5. **可逆生命周期**：通过 `core/scope` 保证 Provider、事件订阅、Waterfall 钩子与动态 Webhook 路由在账号停止或引擎关闭时按 LIFO 逆序清理。

---

## 2. 分层架构与依赖拓扑

```mermaid
flowchart TD
    APP["宿主 Go 应用"]
    FACADE["github.com/eslizn/society (root facade)"]
    SDK["sdk/ (only society/core)"]
    TCK["testing/societytest/ (only society/core)"]
    DEV["tools/dev/ (stdlib only)"]

    subgraph Providers["provider/ (<platform>.<runtime|account_channel>)"]
        PDPP["provider/dianping_personal (only society/core)"]
        PDYO["provider/douyin_open (only society/core)"]
        PDYP["provider/douyin_personal (only society/core)"]
        PMOCK["provider/mock (only society/core)"]
        PTIKTOK["provider/tiktok (only society/core)"]
        PWXP["provider/wechat_personal (only society/core)"]
        PXG["provider/x_guest (only society/core)"]
        PXHSP["provider/xiaohongshu_personal (only society/core)"]
        PXQP["provider/xueqiu_personal (only society/core)"]
        PTG["provider/telegram (isolated go.mod)"]
        PWX["provider/wechat_oa (isolated go.mod)"]
        PX["provider/x (isolated go.mod)"]
    end

    subgraph Core["core/ (0 external deps: Go stdlib only)"]
        ENGINE["core/engine (lifecycle, guardrails, drain)"]
        DOMAIN["core/domain (models, Extras, MediaRef, errors)"]
        CAP["core/capability (dual-layer resolution)"]
        SEC["core/security (SecretBox + MediaSigner)"]
        EVT["core/event (EventBus, Waterfall, ReentrancyGuard)"]
        SCOPE["core/scope (LIFO scope) & core/i18n"]
        SEAM["core/seam/{provider,storage,webhook}"]
        MEM["core/storage/memory (built-in Store)"]
    end

    APP --> FACADE
    APP --> Providers
    FACADE --> SDK
    FACADE --> Core
    SDK --> Core
    Providers --> Core
    TCK --> Core
    DEV -.->|Makefile| APP
```

---

## 3. 根门面与 `sdk/`

- **顶层门面 `github.com/eslizn/society`**（[society.go](../society.go)）：
  - `society.New(opts ...Option) (*Client, error)`：默认构造并托管 `core/storage/memory` 存储与 `*engine.Engine`，通过 `WithStore`、`WithProvider`、`WithSecretBox`、`WithMediaSigner`、`WithEventBus`、`WithCatalog`、`WithWebhooks`、`WithBaseURL`、`WithClock`、`WithLogger`、`WithDrainTimeout`、`WithMaxUploadBytes` 显式注入。
  - `society.NewFromEngine(eng *engine.Engine, opts ...sdk.Option) (*Client, error)`：包装调用方托管的 `*engine.Engine`（`Close` 仅关闭订阅，不终止 `eng`）。
  - `Client.Engine()`、`Client.Webhooks()`、`Client.RegisterProvider(...)` 与 `Client.Close(ctx)`。
- **`sdk/`**：
  - 提供 `*sdk.Client`、内部 `Backend` 接口与 `sdk.NewLocal(eng, opts...)`。
  - 暴露强类型且能力感知的操作句柄：`Providers()`、`Accounts()`、`Account(ctx, id)`（下挂 13 个能力子客户端：`Messaging()`、`Directory()`、`RoomModeration()`、`Publishing()`、`Engagement()`、`Media()`、`Analytics()`、`Auth()`、`Profile()`、`Conversation()`、`Feed()`、`Collections()`、`Payments()`），以及 `UploadBlob`、`DownloadBlob`、`GetBlobMeta`、`CreateSignedURL`、`SubscribeEvents`、`OnMessage`、`OnPublication`（默认订阅 `engine.TopicInboundPublication`，与出站 `engine.TopicPublication` 隔离）。

---

## 4. `core/` 内核子包详解

| 子包 | 职责与核心抽象 |
|---|---|
| `core/scope` | Cordis 风格分层可逆作用域（`Scope`）。销毁时严格按 **LIFO** 逆序执行已注册的清理回调。 |
| `core/event` | 类型化事件总线、优先级排序的同步 **Waterfall 拦截链**（支持 `hook.inbound.message`、`hook.outbound.send_message`、`hook.outbound.publish`、`hook.outbound.reply_comment`）以及基于 `context.Context` 的 **`ReentrancyGuard`**（默认 `maxDepth = 4`）。 |
| `core/i18n` | 无锁多语言文本抽象（`i18n.Text`、`i18n.Catalog`），用于能力禁用原因与结构化文案。 |
| `core/capability` | 双层能力解析器，合并静态 `StaticCaps` 与账号运行时状态/写开关/冷却状态，输出 `Report{StaticCaps, ActiveCaps, DisabledReasons, Notes, SummaryChips}`；内置 65 个规范能力标识（5 个运行时层级含 `runtime.native_protocol`、`runtime.private_web` + 60 个端口能力）。 |
| `core/domain` | 纯领域实体（基础实体 `Account`、`Target`、`Contact`、`Room`、`RoomMember`、`Message`、`ContentDraft`、`Publication`（含可选作者元信息 `AuthorID`、`AuthorName`、`AuthorHandle`、`AuthorAvatarURL`）、`Comment`、`MetricSnapshot`、`BlobMeta`、`EventEnvelope`（含 `EventTopicInboundPublication = "event.inbound.publication"`），以及扩展端口实体 `OwnProfile`、`TextStatus`、`ContactLabel`、`FriendRequest`、`MessageTranslation`、`MessageTranscript`、`ArticleContent`、`Subscription`、`CollectionItem`、`CollectionTag`、`PaymentItem`、`PaymentActionResult`）、扩展消息类型（`Pat`、`GroupNote`、`MiniProgram`、`ChatHistory`、`Payment`）与枚举（`TypingMode`、`SubscriptionAction`、`PaymentAction`）、24h `IdempotencyRecord`、命名空间 `Extras`、三态 `MediaRef` 与平台无关哨兵错误。 |
| `core/security` | 1. **`SecretBox`**：AES-256-GCM + HKDF-SHA256 按上下文派生 DEK；未配置密钥文件时显式处于 `plaintext` 开发模式并输出告警；对外回显敏感字段掩码为 `***`，空提交或掩码提交保留原密文。<br>2. **`MediaSigner`**：生成并常量时间校验带有效期与 `blob_sha256` 绑定的 HMAC-SHA256 签名媒体 URL Token。 |
| `core/engine` | 核心编排引擎：Provider 注册表、账号生命周期、写开关与冷却护栏、24h 幂等拦截、`TopicInboundPublication` 与 `TopicPublication` 隔离分发、优雅停机排空（`BeginShutdown` / `Shutdown`）。 |
| `core/seam/provider` | `ProviderFactory`、`AccountDriver`、`ProviderDescriptor`（含 `AccessChannel`、`AccountKind` 含 `AccountKindGuest` 结构化元信息）、14 个可选隔离端口及纯标准库敏感字段识别（`SecretFieldNames` / `IsSecretField`）。 |
| `core/seam/storage` | 精简的 5 大持久化子接口（见第 5 节）。 |
| `core/seam/webhook` | 动态 `Scope` 绑定的 `webhook.Registry`（实现 `http.Handler`），随账号启停挂入与摘除 `/webhooks/{provider}/{account}`。 |
| `core/storage/memory` | 内置并发安全零依赖内存 `storage.Store`。 |

---

## 5. 存储接口、三态媒体与事件游标

### 5.1 自定义存储扩展（`core/seam/storage.Store`）

宿主应用可注入任何实现以下 5 个子接口（外加 `Ping` 与 `Close`）的持久化适配器：

1. `AccountStore`：账号定义、写开关/冷却参数与加密后的 `Config`。
2. `EventStore`：单调递增 `cursor` 事件持久化、过滤回放与裁剪（`ErrCursorExpired`）。
3. `BlobStore`：按小写 SHA-256 摘要内容寻址的媒体 Blob 去重存储。
4. `IdempotencyStore`：24h TTL 写操作指纹与序列化结果缓存。
5. `DraftStore`：未发布内容草稿存储。

### 5.2 三态媒体引用（`MediaRef`）

| 状态 | 字段 | 约束与用途 |
|---|---|---|
| `blob` | `blob_sha256` | 引用 `BlobStore` 内容寻址对象，支持秒传去重与 HMAC 签名直链（`CreateSignedURL`）。 |
| `remote_url` | `remote_url` | 仅允许绝对 `http` / `https` URL。 |
| `inline` | `inline_bytes` | 小附件内联字节，严格限制 **`<= 2 MiB`**，超限返回 `domain.ErrPayloadTooLarge`。 |

### 5.3 事件回放与 `ErrCursorExpired`

- `EventStore.AppendEvent` 为每条事件分配单调递增整数游标 `cursor`（从 1 开始）。
- 调用 `client.SubscribeEvents(ctx, filter, cursor, opts...)` 时，先从 `cursor` 回放历史事件，再无缝切换为实时推送。
- 若请求的 `cursor` 早于已被裁剪的最早保留游标，存储层返回 `domain.ErrCursorExpired`，上层可据此发送过期控制帧提示调用方重新同步状态。

---

## 6. 优雅停机与 TCK 测试

### 6.1 优雅停机（Graceful Drain）

调用 `client.Close(ctx)`（或 `engine.Shutdown(ctx)`）时严格按以下顺序执行：

1. 关闭全部活跃事件/认证订阅流，并标记 `draining` 拒绝新操作；
2. 等待所有已准入的在途操作完成（受 `ctx` / `DrainTimeout` 约束）；
3. 逐一停止运行中的账号驱动并排空其事件泵；
4. 按 **LIFO** 逆序关闭 `RootScope`（卸载所有 Provider、Waterfall 钩子与 Webhook 路由）；
5. 若由 `society.New` 创建并持有默认内存存储，则关闭存储。

### 6.2 `testing/societytest` TCK

- `CoreSuite`：校验 `ProviderDescriptor`、`Start`/`Stop` 幂等性、`Health` 状态转换、`ResolveCapabilities` 一致性、`Events()` 通道关闭及未实现能力返回 `domain.ErrUnsupportedCapability`。
- `PortSuites`：按接口断言自动探测驱动实现的可选端口，仅运行对应端口的契约测试。
