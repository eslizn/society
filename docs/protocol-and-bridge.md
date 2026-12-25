# 通信协议、Remote Bridge、媒体中继与安全体系

本文档详细定义 Society v2 的对外 RPC 契约装配、事件游标与幂等机制、跨语言 Remote Bridge 协议、三态媒体中继模型、`SecretBox` 加密与敏感表单脱敏规范，以及与 `eslizn/harness` 对齐的纯 Go SDUI 架构。

---

## 1. 主协议栈：基于 Argos 的原生 ConnectRPC 与单端口三路复用

Society v2 以 `api/proto/society/v1/*.proto`（10 个 Protobuf 契约文件）作为 Canonical IR 单一事实来源，经 `protoc-gen-go` + `argos gen` 生成 `gen/go/society/v1/`，并通过 `github.com/argos-io/argos`（搭配 `argos/plugin/codec/proto`）原生组装传输层，**完全零依赖 `grpc-go` 与 `connect-go`**。

### 1.1 协议矩阵

| 协议形态 | 角色 | 说明 |
|---|---|---|
| **ConnectRPC（Protobuf / JSON over HTTP/1.1 & HTTP/2）** | **主协议** | 对浏览器、CLI、`curl`、Go/Python/TypeScript 客户端和企业反向代理最友好，天然兼容标准 HTTP 中间件与 Server Streaming。 |
| **gRPC / HTTP-JSON** | 可选开启 | 复用同一份 Argos Service 注册表与 `errmap` 映射表，在同一端口通过 Content-Type 自动协商，无需编写重复 Handler。 |
| **MCP（Model Context Protocol）** | 可选开启 | 由 `plugin/mcp/bridge` 将合规的 Unary RPC 投影为 AI Agent Tool（默认跳过 Streaming，写操作严格遵循账号级 `WriteEnabled` 与权限校验）。 |

### 1.2 单端口三路复用（Argos `MuxServerTransport`）

`plugin/ui/web` 使用 Argos `MuxServerTransport` 将单一 HTTP 端口划分为 3 条互不干扰的路由通道：

```text
HTTP Listener (e.g. :8080)
├── 1. Web SDUI 管理台         ->  /, /ui/*, /assets/*
├── 2. 动态 Scope 业务路由      ->  /webhooks/{provider}/{account}   (账号启动挂载，停止自动摘除)
│                                  /media/signed/{token}            (HMAC 签名短期媒体直链)
└── 3. Argos RPC & MCP 协议层   ->  /society.v1.*/*                  (ConnectRPC / gRPC / HTTP-JSON)
                                   /mcp                             (可选 MCP Agent 端点)
```

### 1.3 10 个核心 Protobuf 契约文件

| 文件 | 服务 / 内容 |
|---|---|
| `types.proto` | 公共枚举与 DTO：`CapabilityReport`、`MediaRef`、`Account`、`Message`、`ContentDraft`、`Publication`、`Comment`、`MetricSnapshot`、`EventEnvelope`、`ControlFrame`、`ProviderInfo`、`RemoteNodeInfo`、`PluginInfo` |
| `provider_service.proto` | `ProviderService`：Provider 描述与远程 Bridge 节点查询 |
| `account_service.proto` | `AccountService`：账号 CRUD、启停、写开关/冷却设置、能力查询、登录认证与 `WatchAuth` 流 |
| `messaging_service.proto` | `MessagingService`：收发/回复/撤回/编辑/转发、通讯录与群组管理 |
| `publishing_service.proto` | `PublishingService`：内容发布、草稿保存、定时排程、状态查询与删除 |
| `engagement_service.proto` | `EngagementService`：评论列表/回复/删除/置顶、互动表态与账号/内容指标查询 |
| `media_service.proto` | `MediaService`：流式上传/下载、元数据查询与 HMAC 签名 URL 生成 |
| `event_service.proto` | `EventService`：`SubscribeEvents` 游标回放与实时订阅流 |
| `plugin_service.proto` | `PluginService`：Goja/内置插件校验、保存、启停、64 行日志与隔离 KV 管理 |
| `bridge_service.proto` | `BridgeService`：远程 Worker 节点注册、心跳、指令下行流、幂等结果上报与事件上行 |

---

## 2. 事件流游标与全链路幂等性

### 2.1 `SubscribeEvents(cursor)` 与 `ControlFrame`

- 每条持久化事件分配单调递增整数游标 `cursor`（由存储层顺序生成）。
- 客户端断线重连后携带上次消费成功的 `cursor` 调用 `EventService.SubscribeEvents`：
  - 若 `cursor` 仍在保留窗口内，服务端先回放 `(cursor, head]` 的历史事件，再无缝切换为实时推送；
  - 若 `cursor` 早于服务端已清理的最早游标，服务端**不静默丢事件**，而是立即发送控制帧：
    ```protobuf
    ControlFrame {
      kind: EVENT_CONTROL_KIND_CURSOR_EXPIRED
      earliest_cursor: <当前可用最早游标>
      message: "requested cursor expired; resync state or resume from earliest_cursor"
    }
    ```
  - 空闲期间定期发送 `EVENT_CONTROL_KIND_HEARTBEAT` 保活帧，防止代理层空闲断连。

### 2.2 写操作 `idempotency_key`（24 小时窗口）

所有具有外部副作用的关键写接口（`CreateAccount`、`SendMessage`、`PublishContent`、`ReplyComment` 及 Bridge `ReportResult` 的 `command_id`）均支持 `idempotency_key`：

- 首次请求在存储层 `records` 表（`dom="idempotency"`）登记请求指纹与结果，保留 **24 小时（24h TTL）**；
- 相同 `idempotency_key` + 相同请求指纹重放时，直接返回缓存的成功结果，避免向真实社交平台重复发消息或重复发帖；
- 相同 `idempotency_key` + 不同请求指纹时，返回 `domain.ErrIdempotencyConflict`（经 `errmap` 映射为 `ALREADY_EXISTS` / `FAILED_PRECONDITION`）。

---

## 3. Remote Bridge 协议（跨语言 Worker 接入）

为了以极低门槛支持 Python（如 Playwright/RPA/Telethon）、Node.js（如 Puppeteer/协议 SDK）及桌面端/移动端桥接客户端，Society v2 **刻意避免**要求客户端实现复杂的全双工双向流（Bidirectional Stream），而是采用**“单条下行 ServerStream + 简单 Unary 上行”**的非对称设计：

```mermaid
sequenceDiagram
    participant W as Remote Worker (Python/Node/Go)
    participant B as plugin/bridge + provider/remote
    participant E as core/engine

    W->>B: 1. Unary RegisterNode(node_id, supported_providers, caps, auth_token)
    B-->>W: 2. Registered(lease_ttl, heartbeat_interval)
    W->>B: 3. ServerStream WatchCommands(node_id)
    loop 保活与事件上行
        W->>B: Unary Heartbeat(node_id, account_healths)
        W->>B: Unary PushEvents(events[])
        B->>E: 投递 EventEnvelope 至 EventBus
    end
    E->>B: 调用 AccountDriver.SendMessage(...)
    B-->>W: 通过 WatchCommands 下推 Command(command_id, account_id, op, payload)
    W->>W: 执行平台真实操作
    W->>B: Unary ReportResult(command_id, status, result_payload / error)
    B-->>E: 唤醒等待调用方并返回结果
```

### 3.1 设计要点

1. **网络穿透友好**：`ServerStream`（HTTP/1.1 chunked 或 HTTP/2）+ 普通 `Unary` POST 可无缝穿过 Nginx、Cloudflare、企业 HTTP 代理，无需任何反向连接或内网打洞。
2. **`command_id` 幂等回传**：每条下行指令携带全局唯一 `command_id`。若 Worker 上报 `ReportResult` 时遭遇网络抖动重试，服务端依据 `command_id` 幂等去重，不重复触发副作用。
3. **可选 Connect WebSocket（RFC 008）**：对于极端受限的代理环境或浏览器侧 Worker，可通过独立子模块 `plugin/bridge/ws`（基于 `argos/plugin/transport/ws`）开启标准 Connect WebSocket 传输，应用层契约保持完全不变。
4. **原生 Driver 投影**：`provider/remote`（0 外部依赖）将每个注册到远端节点的账号封装为标准 `AccountDriver`，无缝享有引擎的写开关、冷却保护、能力解析、事件落盘与 SDUI 展示。
5. **零依赖跨语言 SDK**：仓库内置基于标准库的 Python 3.12+ SDK（`bridges/python/`）与 Node.js 22+ / TypeScript SDK（`bridges/typescript/`），包含参考 RPA Worker 与端到端测试（通过 `make test-bridges` 运行）。

---

## 4. 三态媒体中继（3-State `MediaRef`）与签名直链

不同社交平台与桥接 Worker 对图片、语音、视频的处理方式差异极大（有些需要流式二进制上传，有些只接受公网可访问 URL，有些仅传输几十 KB 的小图）。Society v2 统一定义三态 **`MediaRef`**：

| 形态字段 | 适用场景 | 约束与处理方式 |
|---|---|---|
| `blob_sha256` | **大文件与复用媒体（推荐）** | 先通过 `MediaService.UploadBlob`（ClientStream）上传至存储层内容寻址 Blob 仓，获得 SHA-256 摘要；支持秒传去重、断点式重用，以及通过 `DownloadBlob`（ServerStream）流式拉取。 |
| `remote_url` | 外部已托管资源 | 引用远端 HTTPS 资源地址（消费时受 SSRF 防护与大小上限校验）。 |
| `inline_bytes` | 极小附件（头像、二维码、小图标） | 直接内联二进制载荷，**严格限制 `<= 2 MiB`**；超出上限立即拒绝并返回 `domain.ErrPayloadTooLarge`（映射为 `RESOURCE_EXHAUSTED` / `INVALID_ARGUMENT`）。 |

### HMAC 签名临时媒体链接（`/media/signed/{token}`）

许多平台官方 API（如微信公众号/X/部分 Webhook 消费方）或 Web 管理台 `<img>`/`<video>` 标签需要通过 HTTP URL 读取已存储在 Blob 仓中的媒体：

1. 调用 `MediaService.CreateSignedURL(blob_sha256, ttl)`，由 `core/security` 使用 HKDF 派生的签名子密钥生成带过期时间、用途与 `blob_sha256` 绑定的 **HMAC-SHA256 Token**。
2. `plugin/ui/web` 的动态 Scope 路由处理 `GET /media/signed/{token}`：严格校验 HMAC 签名（常量时间比较 `hmac.Equal`）与过期时间戳，验证通过后流式输出媒体并附带 `Content-Type`、`X-Content-Type-Options: nosniff` 等安全响应头。
3. Token 过期即失效，无需持久化临时会话表，也绝不暴露任何磁盘路径或内部对象键。

---

## 5. `SecretBox` 凭据加密与敏感表单掩码规范

### 5.1 `SecretBox`（AES-256-GCM + HKDF）

账号 Token、OAuth Client Secret、Webhook Secret、Cookie 等高敏凭据绝不允许明文落盘（默认生产配置下）或以环境变量传递：

- **密钥加载**：通过 `--secret-key-file /path/to/master.key` 显式加载主密钥文件（`society doctor` 会检查文件权限，建议为 `0600`）。
- **密钥派生与加密**：使用 HKDF-SHA256 按用途与实体 ID（例如 `purpose="account-secret"`, `info=account_id`）派生独立数据加密密钥（DEK），再以随机 96-bit Nonce 执行 **AES-256-GCM** 认证加密，密文携带版本头存储于 `accounts` 或 `configs` 中。
- **开发明文降级模式（Dev Plaintext Mode）**：当未指定 `--secret-key-file`（零配置本地开发）时，`SecretBox` 显式运行于 `plaintext-dev` 模式：
  - 启动日志必须输出醒目 `WARNING` 提示；
  - Web SDUI 顶栏持续展示醒目的安全告警 Banner；
  - `society doctor` 输出明确警告状态，提示生产部署必须配置 `--secret-key-file`。

### 5.2 敏感字段掩码回显与“留空保留原值”语义

在 `AccountService.GetAccount`、`config explain` 及 Web SDUI 账号配置表单中：

1. 所有在 `ConfigSchema` 中标记为 `secret: true` 的字段，服务端**永远不向前端或普通读接口回传明文**；已设置值统一回显为占位掩码 **`***`**，未设置回显为空字符串 `""`。
2. 更新账号配置（`UpdateAccount` 或表单提交）时：
   - 若敏感字段提交值为 **`""`（留空）** 或原样 **`"***"`**，引擎**保留存储层中原有密文不变**；
   - 仅当提交了新的非空非掩码值时，才用 `SecretBox` 重新加密覆盖；
   - 若需显式清空某个密钥，通过独立的显式清除标记（如 `clear_fields`）触发，彻底防止运营人员在修改非敏感项（如修改冷却时间）时误把已保存的 Token 覆盖成 `***` 或清空。

---

## 6. 100% Harness 兼容的纯 Go SDUI 架构

`core/seam/ui` 与 `plugin/ui/web` 与 [`github.com/eslizn/harness`](https://github.com/eslizn/harness) 的纯 Go Server-Driven UI 体系保持 **100% AST 兼容**：

- **零前端构建链**：基于内嵌静态资源 + 纯 Go 模板渲染 **TailAdmin v4 + Alpine.js v3 + HTMX 2**，图表由纯 Go SVG 引擎生成（`line_chart`、`bar_chart`、`pie_chart`、`radial_chart`、`radar_chart`），单二进制开箱即用。
- **核心 AST 完整复刻**：兼容 Harness 全套 72 个标准组件 Kind（布局、导航、数据展示、表单及 Argos ConfigSchema 自动表单编译、弹窗/抽屉、时间线、代码/Diff 视图、DAG 图及逃生舱 `html_fragment`、`sandbox_island`），以及 `PageSpec`、`SlotEntry`、`ActionHandler`、`ActionResponse`（`replace`/`modal`/`drawer`/`toast`/`reload`）与 `DeclarativePluginManifest`。
- **IM 与社媒增量组件**：在不破坏既有 AST 字段的前提下，增量扩展 5 个 Society v2 专属组件 Kind：`capability_matrix`、`qr_auth`、`activity_feed`、`permission_badges`、`publish_preview`（共 77 个规范 AST Kind；声明式插件路径由 `SanitizeDeclarativeNode` 拒绝 `raw_html` / `html_fragment` 等危险原语）。
