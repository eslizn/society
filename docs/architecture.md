# Society v2 总体架构设计

本文档描述 Society v2 的系统愿景、分层架构、多模块依赖图、核心运行时组件、配置与生命周期模型，以及 TCK 测试与部署装配（Composition Root）规范。

---

## 1. 系统愿景与设计原则

Society v2 旨在打造一个**既可作为轻量 Go SDK 嵌入业务进程，又可独立部署为多协议社交中台**的统一 IM 与社交媒体管理平台，核心设计原则如下：

1. **极简驱动与正交能力端口**：即时通讯（微信/Telegram）与内容型社媒（公众号/小红书/视频号/X/TikTok）的能力差异巨大。Society v2 以极简 `AccountDriver` + 9 个正交可选端口（Optional Ports）+ 双层能力解析表达异构平台能力。
2. **零依赖内核与原生协议栈**：内核（`core/`）、本地 SDK（`sdk/`）、根插件（`plugin/`）、TCK（`testing/societytest/`）与跨平台构建工具（`tools/dev/`）坚持 **0 第三方依赖**；基于 `github.com/argos-io/argos` 原生组装 ConnectRPC / gRPC / HTTP-JSON / MCP，完全消除 `grpc-go` 与 `connect-go` 的传递依赖负担。
3. **跨语言 Remote Bridge**：并非所有平台都适合用 Go 直接实现（如桌面 Hook、浏览器 RPA、Python/Node 专属协议库）。`provider/remote` 与 `BridgeService` 让任何语言的外部 Worker 都能通过轻量标准库 SDK 接入并获得完整的队列、媒体中继、事件回放与 UI 托管能力。
4. **纯 Go SDUI 与运行时脚本扩展**：复用 `github.com/eslizn/harness` 的纯 Go SDUI AST（TailAdmin v4 + Alpine.js v3 + HTMX 2），并结合 Goja JS 沙箱，支持在不重新编译二进制的情况下实现事件自动化、消息拦截与自定义管理页面挂载。
5. **默认安全护栏（Safe-by-Default）**：写操作总开关、冷却限速、幂等键、密钥盒（`SecretBox`）、签名媒体访问、沙箱权限清单与重入保护均内建于核心引擎。

---

## 2. 分层架构与依赖拓扑

Society v2 严格遵循六边形架构（Hexagonal Architecture / Ports & Adapters）与单向无环依赖：

```mermaid
flowchart TD
    CMD["cmd/society (Composition Root)"]
    SDK_CONN["sdk/connect (isolated go.mod)"]
    SDK["sdk/ (0 external deps)"]
    PROTO["api/proto/society/v1 (10 .proto SSOT)"]
    GEN["gen/go/ (protobuf + argos/core only)"]
    BRIDGES["bridges/ (Python/Node zero-dep SDK)"]
    DEVTOOLS["tools/dev/ (0 external deps)"]

    subgraph Plugins["plugin/ (root: 0 external deps; heavy deps isolated)"]
        RPC["plugin/rpc/connect (+ errmap)"]
        BRIDGE["plugin/bridge (+ optional plugin/bridge/ws)"]
        UIWEB["plugin/ui/web (3-way MuxServerTransport)"]
        MCP["plugin/mcp/bridge & plugin/auth/oauth"]
        STOR["plugin/storage/memory & plugin/storage/cbs (isolated)"]
        GOJA["plugin/script/goja (isolated)"]
        BUILTIN["plugin/builtin"]
    end

    subgraph Providers["provider/ (<platform>.<runtime>)"]
        PMOCK["provider/mock (0 deps)"]
        PREMOTE["provider/remote (0 deps)"]
        PTIKTOK["provider/tiktok (0 deps)"]
        PEXT["provider/{telegram,wechat_oa,x} (isolated go.mod)"]
    end

    subgraph Core["core/ (0 external deps: stdlib + argos/core)"]
        ENGINE["core/engine (lifecycle, write/cooldown guardrails, drain)"]
        DOMAIN["core/domain (entities, idempotency, Extras, sentinel errors)"]
        CAP["core/capability (dual-layer resolution)"]
        SEC["core/security (SecretBox + HMAC media token)"]
        EVT["core/event (EventBus, Waterfall, ReentrancyGuard)"]
        SCOPE["core/scope (LIFO reversible scope) & core/i18n"]
        SEAM["core/seam/{provider,storage,script,ui,scheduler,webhook}"]
    end

    TCK["testing/societytest (0 external deps: CoreSuite + PortSuites)"]

    PROTO --> GEN
    CMD --> Plugins
    CMD --> Providers
    CMD --> SDK
    CMD --> Core
    BRIDGES -.->|ConnectRPC| BRIDGE
    DEVTOOLS -.->|Makefile| CMD
    SDK_CONN --> SDK
    SDK_CONN --> GEN
    SDK --> Core
    Plugins --> Core
    RPC --> GEN
    BRIDGE --> GEN
    Providers --> Core
    TCK --> Core
```

### 依赖方向不变量

1. **`core/` 是纯粹的领域与端口中心**：除 Go 标准库与 `github.com/argos-io/argos/core` 之外，**不得导入任何第三方库**，也不得反向导入 `gen/go/`、`sdk/`、`plugin/` 或 `provider/`。
2. **`api/proto/society/v1/` 是契约单一事实来源（SSOT）**：10 个 `.proto` 文件经由 `protoc-gen-go` 与 `argos gen` 生成 `gen/go/society/v1/`，同时派生 Go 消息体、Argos Service/Client Stub、零反射绑定器、Canonical IR 与 MCP Tool Schema。
3. **重依赖一律隔离在嵌套子模块**：`plugin/script/goja`、`plugin/storage/cbs`、`plugin/bridge/ws`、`sdk/connect`、`provider/telegram`、`provider/wechat_oa`、`provider/x` 各自维护独立 `go.mod`；`provider/tiktok` 同样为独立子模块且保持 **0 第三方依赖**（仅依赖 `society/core`）。

---

## 3. `core/` 内核子包详解

| 子包 | 职责与核心抽象 |
|---|---|
| `core/scope` | Cordis 风格分层可逆作用域（`Scope`）。每个插件、账号实例、桥接节点或测试上下文拥有独立 `Scope`；销毁或重载时严格按 **LIFO（后进先出）** 逆序自动回收所有已注册的事件监听、Waterfall 钩子、HTTP Webhook 路由、SDUI 页面/插槽、Cron 任务与 Provider 工厂，彻底杜绝热重载泄漏。 |
| `core/event` | 统一事件总线（发布/订阅 + 持久化序号 `cursor`）与同步 **Waterfall 拦截链**（按优先级依次放行/改写/中止操作）。内建 **`ReentrancyGuard`**，通过 `context.Context` 携带已访问 `pluginID` 集合与调用深度（默认 `maxDepth = 4`），从根本上阻断插件互发消息或自触发导致的无限递归死循环。 |
| `core/i18n` | 对齐 `eslizn/harness` 的多语言文本抽象（`i18n.Text`、`i18n.Catalog`），确保所有错误提示、能力禁用原因、SDUI 组件标签与表单校验消息原生支持中/英切换。 |
| `core/capability` | 双层能力解析器。将 Provider 静态声明的 `StaticCaps` 与账号当前运行时状态（认证状态、写开关、冷却状态、平台额度/权限级别）合并计算为 `CapabilityReport{StaticCaps, ActiveCaps, DisabledReasons, Notes, SummaryChips}`。 |
| `core/domain` | 纯领域模型（`Account`、`Target`、`Contact`、`Message`、`ContentDraft`、`Publication`、`Comment`、`MetricSnapshot`、`MediaRef`、`EventEnvelope` 等）、幂等记录（`IdempotencyRecord`，默认 24h TTL）、扩展字段协议 `Extras`（`<platform>.<field>` 命名空间 + `ExtraSchemas` 自描述），以及全套平台无关的**哨兵错误（Sentinel Errors）**。 |
| `core/security` | 两大安全原语：<br>1. **`SecretBox`**：基于 `--secret-key-file` 加载根密钥，通过 HKDF 按上下文派生子密钥并执行 AES-256-GCM 认证加密；未配置密钥文件时显式回退至带明确标识的开发明文模式，并在日志与 Web UI 顶部展示显著警告。<br>2. **HMAC 签名媒体 Token**：为 `blob_sha256` 生成带有效期与用途绑定的短生命周期签名 URL Token，用于 `/media/signed/{token}` 安全分发（防止直接暴露内网路径或未授权遍历）。 |
| `core/engine` | 核心编排引擎：管理 `ProviderFactory` 注册表、账号状态机（`Created -> Starting -> AuthRequired / Ready -> Draining -> Stopped / Error`）、**写操作安全护栏**（账号级 `WriteEnabled` 总开关 + 令牌桶/冷却间隔 `Cooldown` 校验）、24h 幂等去重拦截器，以及**优雅停机排空（Graceful Drain）**（停止接收新写请求 -> 等待在途发送/回调完成 -> 持久化事件游标 -> 按 LIFO 逆序卸载所有 `Scope`）。 |
| `core/seam/*` | 6 大六边形端口契约：<br>- `seam/provider`：`ProviderFactory`、`AccountDriver` 与 9 个可选端口<br>- `seam/storage`：Account / Event / Blob / Plugin / Config / Idempotency 存储接口<br>- `seam/script`：脚本引擎宿主抽象<br>- `seam/ui`：100% 兼容 `eslizn/harness` 的纯 Go SDUI 组件 AST 与 Registry<br>- `seam/scheduler`：Cron 表达式与延迟触发调度端口<br>- `seam/webhook`：动态 Webhook 路由注册与回调分发端口 |

---

## 4. `sdk/` 双栈设计与零成本切换

Society v2 通过 `sdk.Backend` 内部抽象将业务调用与通信传输解耦：

- **`sdk/`（0 第三方依赖）**：提供强类型 `*sdk.Client`、事件流迭代器与 `sdk.NewLocal(eng *engine.Engine) *sdk.Client`。Local 模式直接调用 `core/engine` 方法，无任何序列化与网络拷贝开销。
- **`sdk/connect/`（独立 `go.mod`）**：提供 `connectsdk.Dial(ctx context.Context, endpoint string, opts ...Option) (*sdk.Client, error)`。其内部实现 `sdk.Backend`，通过 Argos 原生 ConnectRPC 客户端与 `argos/plugin/codec/proto` 序列化器调用服务端 10 个 Service 契约。

由此，业务方编写的机器人、运营自动化或 Agent 工具代码只需依赖 `*sdk.Client`：本地开发/集成测试直接注入 `NewLocal`，生产分布式部署替换为 `connectsdk.Dial`，业务代码零修改。

---

## 5. `plugin/` 体系与三路复用 HTTP 入口

### 5.1 根模块 `plugin/`（0 第三方依赖）

- **`plugin/rpc/connect`**：将 `core/engine` 绑定到 `gen/go/society/v1` 生成的 Argos Service Handler，并通过 Argos `errmap` 统一将 `core/domain` 哨兵错误映射为规范 ConnectRPC/gRPC/HTTP 状态码与 `Retryable` / `Remediation` 元数据。
- **`plugin/bridge`**：维护远程 Worker 节点注册表、在线心跳、`WatchCommands` 下行流分发与 `command_id` 幂等结果回传，并与 `provider/remote` 协同将远端节点投影为标准 `AccountDriver`。
- **`plugin/ui/web`**：基于 Argos **`MuxServerTransport`** 实现单端口三路精确路由复用：
  1. **Web 管理台（SDUI）**：`/`、`/ui/*`、`/assets/*`，渲染 TailAdmin v4 + Alpine.js v3 + HTMX 2 页面，支持 `Slot` 动态挂载、表单 `***` 敏感掩码回显与纯 Go SVG 数据看板；
  2. **动态 Scope 路由**：`/webhooks/{provider}/{account}`（随账号启停经 `core/scope` 动态挂入与摘除）以及 `/media/signed/{token}`（校验 `core/security` HMAC Token 后流式输出媒体文件）；
  3. **Argos RPC 与 MCP 端点**：`/society.v1.*/*`（ConnectRPC / gRPC / HTTP-JSON）以及可选的 `/mcp`（MCP AI Agent 协议端点）。
- **`plugin/auth/oauth`**：提供标准 OAuth 2.0 / PKCE 授权跳转与回调接收（同样通过 `Scope` 动态挂载回调路径），供 `x.api_v2`、`tiktok.api`、`wechat.oa` 等官方 API Provider 复用。
- **`plugin/mcp/bridge`**：基于 Argos Canonical IR 将符合规则的 Unary RPC 自动投影为 MCP Tools（配合 `WriteEnabled` 与账号权限校验，支持只读安全模式给 AI Agent 使用）。
- **`plugin/storage/memory`**：零依赖并发安全内存存储，作为默认 `code_default` 存储引擎，兼顾快速启动与全量单元测试。
- **`plugin/builtin`**：默认内置管理插件（账号面板、消息收发工作台、发布排程台、能力矩阵检视器、Bridge 节点监控、Goja 插件编辑器与系统诊断面板）。

### 5.2 独立子模块（重依赖隔离）

- **`plugin/script/goja`**：封装 `github.com/dop251/goja`，提供完整沙箱运行时（详见 [docs/plugin-goja.md](plugin-goja.md)）。
- **`plugin/storage/cbs`**：封装 `github.com/eslizn/cbs`，实现 6 张紧凑表（`meta`、`configs`、`accounts`、`events`、`blobs`、`records` 与 3 个显式索引，单页 Page-1 约束 `DDL < 3000B`）持久化与 OCC/WAL 支持。
- **`plugin/bridge/ws`**：封装 `argos/plugin/transport/ws`，提供可选的 Connect WebSocket（RFC 008）双向流传输，适合穿透严格代理或在浏览器/受限网络中运行 Bridge Worker。

---

## 6. `provider/` 命名规范与模块清单

所有 Provider 类型标识符采用 `<platform>.<runtime>` 两段式命名，清晰区分“目标平台”与“底层协议/运行方式”：

| Provider Type | 模块位置 | 依赖隔离 | 典型用途 |
|---|---|---|---|
| `mock.memory` | `provider/mock` | 0 外部依赖 | 本地演示、自动化测试、TCK 参考实现 |
| `wechat.personal` | `provider/remote` + 外部 Worker | 0 外部依赖（内核侧） | 微信个人号协议/桌面/RPA 桥接 |
| `wechat.channels` | `provider/remote` + 外部 Worker | 0 外部依赖（内核侧） | 微信视频号创作者发布与评论互动 |
| `xhs.rpa` | `provider/remote` + 外部 Worker | 0 外部依赖（内核侧） | 小红书图文/视频发布与私信/评论 RPA |
| `tiktok.rpa` | `provider/remote` + 外部 Worker | 0 外部依赖（内核侧） | TikTok 浏览器/移动端自动化桥接 |
| `telegram.bot` | `provider/telegram` | 独立 `go.mod` | Telegram Bot API（Webhook / Long Polling） |
| `telegram.mtproto` | `provider/telegram` | 独立 `go.mod` | Telegram 用户账号 MTProto 客户端 |
| `wechat.oa` | `provider/wechat_oa` | 独立 `go.mod` | 微信公众号 / 服务号官方 API + Webhook |
| `x.api_v2` | `provider/x` | 独立 `go.mod` | X（Twitter）官方 API v2（OAuth2 PKCE） |
| `tiktok.api` | `provider/tiktok` | 0 外部依赖（仅 `society/core`） | TikTok 官方 Content Posting API v2 |
| `goja.<plugin_id>` | `plugin/script/goja` | 独立 `go.mod` | 由 Goja 脚本注册的自定义轻量 Webhook/HTTP Provider |

---

## 7. 配置优先级与优雅停机生命周期

### 7.1 5 层配置优先级（零环境变量）

Society v2 严格禁止读取任何进程环境变量，所有配置按如下固定顺序合并（右侧覆盖左侧）：

```text
1. code_default      （模块内置安全默认值）
2. --config YAML     （可选单文档 YAML，经 argos/plugin/config/yaml 加载）
3. persisted config  （存储层 configs 中保存的 Web UI / API 动态修改项）
4. CLI --set / flags （启动命令行显式覆盖，如 --set listen=:9090）
5. code_override     （嵌入式 Go 调用方通过 WithOverride(...) 显式强制锁定）
```

> 使用 `society config explain` 可查看每个配置项的最终生效值与覆盖来源，并自动对 `SecretBox` 管理的敏感字段进行掩码脱敏。

### 7.2 启动与优雅停机（Graceful Drain）

```mermaid
sequenceDiagram
    participant CLI as cmd/society
    participant Eng as core/engine
    participant Mux as MuxServerTransport
    participant Acc as AccountDrivers
    participant Scope as core/scope (LIFO)

    CLI->>Eng: Start(ctx) + 注册内置/Goja插件与Provider
    Eng->>Acc: 并发启动 auto_start 账号
    Eng->>Mux: 启动三路复用 HTTP 监听
    Note over CLI,Mux: 正常运行期（写护栏 + 冷却 + 幂等 + 事件落盘）
    CLI->>Eng: 收到 SIGINT/SIGTERM -> Shutdown(drainTimeout)
    Eng->>Mux: 停止接受新写 RPC 与新 Webhook
    Eng->>Eng: 等待在途写操作、Waterfall 与桥接指令结果完成
    Eng->>Acc: 逐一 Stop() 并刷盘最后事件游标
    Eng->>Scope: 按 LIFO 逆序执行全部 Scope Cleanup
    Eng-->>CLI: 干净退出（无 goroutine 泄漏）
```

---

## 8. 质量保证：`testing/societytest` TCK 与 `cmd/society`

- **`testing/societytest/`（0 外部依赖）**：
  - `CoreSuite`：验证所有 `AccountDriver` 的基础生命周期（`Descriptor`、`Start`/`Stop` 幂等性、`Health`、`ResolveCapabilities`、`Events` channel 关闭与取消语义）。
  - `PortSuites`：通过接口类型断言自动探测被测驱动实现了哪几个可选端口（`AuthPort`、`MessagingPort`、`DirectoryPort`、`RoomModerationPort`、`PublishingPort`、`EngagementPort`、`MediaPort`、`AnalyticsPort`、`WebhookInboundPort`），仅执行对应端口的契约断言，并对未声明的能力验证必须返回 `domain.ErrUnsupportedCapability`。
- **`cmd/society/`（Composition Root）**：
  - `serve`：装配内核、存储、Provider、Goja 沙箱与三路复用 HTTP 服务。
  - `status`：查询节点、账号与能力健康摘要（支持 `--json`）。
  - `config`：`explain` / `schema` 配置自省子命令。
  - `doctor`：全链路环境与依赖自检（`--secret-key-file` 权限、CBS Page-1 与连接状态、Provider 配置与远端节点连通性、Goja 插件清单合法性）。
  - `call`：通用命令行 RPC 调用器，支持 JSON 入参与 `--json` 结构化响应输出。
