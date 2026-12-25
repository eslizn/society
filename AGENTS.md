# AGENTS.md — Society v2 架构护栏与工程规范

> 本文件面向所有在 `github.com/eslizn/society` 仓库工作的开发者与 AI Agent。任何改动都必须严格遵守本文件声明的架构边界、依赖守卫、配置优先级与验收标准。

---

## 1. 项目定位与技术基座

**Society v2** 是面向全平台即时通讯（IM）与社交媒体管理的 **Go SDK + ConnectRPC 服务平台**（灵感源自 Wechaty v2/v3，并面向现代多平台、跨语言桥接与 Agent 时代重构）：

- **通信与插件基座**：[`github.com/argos-io/argos`](https://github.com/argos-io/argos)（原生协议组装、Canonical IR、ConnectRPC / gRPC / HTTP-JSON / MCP、零环境变量配置、DAG 生命周期与 `errmap` 领域错误映射）。
- **控制面板 UI 基座**：对齐 [`github.com/eslizn/harness`](https://github.com/eslizn/harness) 的纯 Go Server-Driven UI（SDUI）体系（TailAdmin v4 / Alpine.js v3 / HTMX 2 / 纯 Go SVG 图表 / 可逆 `Scope` 注册）。
- **嵌入式存储**：[`github.com/eslizn/cbs`](https://github.com/eslizn/cbs)（纯 Go Cloud Backed SQLite，通过独立子模块隔离）。
- **脚本扩展**：[`github.com/dop251/goja`](https://github.com/dop251/goja)（纯 Go ES5.1+/ES6 沙箱，通过独立子模块隔离）。

---

## 2. 不可妥协的架构铁律（Hard Guardrails）

### 铁律 1：严格模块边界与依赖隔离（Zero-Dependency Core & Isolated Sub-Modules）

仓库使用多模块 Go Workspace（`go.work`），各模块的依赖边界必须通过自动化守卫脚本与 `go.mod` 审计严格强制执行：

| 模块路径 | 允许的外部依赖 | 严禁引入 | 职责范围 |
|---|---|---|---|
| `api/proto/society/v1/` | 无（纯 `.proto` 源码） | — | 10 个 `.proto` 契约文件，Canonical IR 单一事实来源（SSOT） |
| `gen/go/` | 仅 `google.golang.org/protobuf` + `argos/core` | `google.golang.org/grpc`、`connectrpc.com/connect` | `protoc-gen-go` 生成的 `.pb.go` + `argos gen` 生成的 Service/Client Stub 与 IR |
| `core/` | **0 第三方依赖**（仅 Go stdlib + `argos/core`） | 任何第三方库、`gen/go`、具体 Provider/Storage/UI 实现 | `scope`、`event`（含 `ReentrancyGuard`）、`i18n`、`capability`、`domain`、`security`、`engine`、`seam/*` |
| `sdk/` | **0 第三方依赖**（仅 `society/core` + Go stdlib） | 任何 RPC/网络重依赖、`gen/go` | 统一 `*sdk.Client`、`Backend` 接口、`NewLocal(...)` 进程内零开销模式 |
| `sdk/connect/` | 独立 `go.mod`：`society/sdk`、`society/gen/go`、`argos/core`、`argos/plugin`、`argos/plugin/codec/proto`、`google.golang.org/protobuf` | `google.golang.org/grpc`、`connectrpc.com/connect` | `connectsdk.Dial(...)` 远程 ConnectRPC 客户端实现 |
| `plugin/`（根模块） | **0 第三方依赖**（仅 `society/core` + `society/gen/go` + `argos/*` 标准零依赖模块） | `goja`、`cbs`、平台 SDK、`grpc-go`、`connect-go` | `rpc/connect`、`bridge`、`ui/web`、`auth/oauth`、`mcp/bridge`、`storage/memory`、`builtin` |
| `plugin/script/goja/` | 独立 `go.mod`：`github.com/dop251/goja` | — | Goja JS 沙箱、事件 Actor 队列、Waterfall 钩子、SDUI/KV/Cron/Provider 绑定 |
| `plugin/storage/cbs/` | 独立 `go.mod`：`github.com/eslizn/cbs` | — | CBS 6 张紧凑表持久化、WAL/OCC、Page-1 DDL `< 3000B` 校验 |
| `plugin/bridge/ws/` | 独立 `go.mod`：`argos/plugin/transport/ws` | — | 可选 Connect WebSocket（RFC 008）双向桥接传输插件 |
| `provider/mock/` | **0 外部依赖**（仅 `society/core`） | 第三方库 | 内存模拟 Provider（`mock.memory`），用于本地开发与 TCK 基准 |
| `provider/remote/` | **0 外部依赖**（仅 `society/core`） | 第三方库 | 通用远程桥接代理 Provider，将外部 Worker 节点投影为标准 `AccountDriver` |
| `provider/telegram/` | 独立 `go.mod` | — | `telegram.bot` / `telegram.mtproto` 适配器 |
| `provider/wechat_oa/` | 独立 `go.mod` | — | `wechat.oa` 公众号/服务号官方 API 适配器 |
| `provider/x/` | 独立 `go.mod` | — | `x.api_v2` X（Twitter）API v2 适配器 |
| `provider/tiktok/` | **0 外部依赖**（仅 `society/core`） | 第三方库 | `tiktok.api` TikTok Content Posting API v2 适配器 |
| `bridges/` | Python 3.12 / Node 22 标准库 | 第三方运行时依赖 | 跨语言 Remote Bridge SDK 与 RPA 参考 Worker |
| `testing/societytest/` | **0 外部依赖**（仅 `society/core` + stdlib） | 第三方测试框架 | `CoreSuite` + 按能力自动发现的 `PortSuites` TCK 一致性套件 |
| `tools/dev/` | **0 外部依赖**（仅 Go stdlib） | 任何第三方库 | 跨平台（Windows/macOS/Linux）`Makefile` 后端构建、测试、热重载与生成工具链 |
| `cmd/society/` | 组合根（Composition Root），聚合所有内置与可选模块 | 业务逻辑 | CLI 入口：`serve`、`status`、`config`、`doctor`、`call` |

> **严禁引入第三方 RPC 框架**：除可能的独立黑盒互操作测试模块外，全仓任何运行时模块与 `gen/go/` **严禁直接或间接依赖 `google.golang.org/grpc` 或 `connectrpc.com/connect`**。ConnectRPC / gRPC / HTTP-JSON / MCP 一律通过 Argos 原生协议组装与 `argos/plugin/codec/proto` 完成。

### 铁律 2：零环境变量依赖与确定性配置优先级

全仓所有内核、插件、Provider 与 CLI **严禁隐式读取进程环境变量**（`os.Getenv` / `os.LookupEnv`，包括 `SOCIETY_*`、`HTTP_PROXY`、`TELEGRAM_TOKEN` 等）。

配置必须完全通过显式路径注入，且优先级严格固定为以下 5 层（由低到高覆盖）：

```text
code_default  <  --config YAML 文件  <  persisted config（存储层持久化配置）  <  CLI --set / flags  <  code_override
```

- **零配置文件一等公民**：不提供 `--config` 时，系统必须能以 `code_default`（内存存储 + `mock.memory` + 默认监听地址）直接启动运行。
- **YAML 解析隔离**：YAML 解析仅通过 `argos/plugin/config/yaml` 完成，核心模块不耦合任何配置文件格式。
- **敏感凭据**：严禁明文环境变量或明文打印到日志/UI；统一由 `core/security.SecretBox`（`--secret-key-file`）加密存储，表单回显统一掩码为 `***`，空提交保留原值。

### 铁律 3：领域错误映射隔离（`errmap` Boundary）

- `core/domain` 定义平台无关的哨兵错误（Sentinel Errors，如 `ErrUnsupportedCapability`、`ErrAccountNotReady`、`ErrWriteDisabled`、`ErrCooldownActive`、`ErrAuthRequired`、`ErrIdempotencyConflict`、`ErrCursorExpired`、`ErrPermissionDenied`、`ErrNotFound`、`ErrRateLimited`、`ErrUpstreamTemporary`、`ErrPayloadTooLarge`）。
- 所有 `core/`、`sdk/` 与 `provider/` 代码**仅返回 `core/domain` 领域错误**（可携带结构化上下文与重试建议），禁止在核心与 Provider 边界泄露底层 HTTP/SQL/SDK 原始错误或协议码。
- 领域错误到规范 RPC 状态码（ConnectRPC / gRPC / HTTP）的映射必须集中声明在 `plugin/rpc/connect` 的 Argos `errmap` 映射表中，严禁在业务 Handler 内手写零散状态码转换。

### 铁律 4：CBS Page-1 紧凑 Schema 守卫（DDL `< 3000B`）

- `plugin/storage/cbs` 严格控制在 **6 张紧凑表** 内（`meta`、`configs`、`accounts`、`events`、`blobs`、`records`，配 3 个显式索引），其中 `records` 按 `(dom, k, ver, cur)` 多态承载 `plugins`、`plugin_kv`、`idempotency`、`remote_nodes`、`api_keys`、`schedules`、`drafts` 领域数据。所有 DDL 语句写入 SQLite `sqlite_schema` 的总字节数必须严格 **`< 3000B`**（当前实测 `851B`），确保全部 schema 定义稳定装入单页 Page 1（4 KiB 减去 100B 文件头与 B-tree 单元开销），避免 CBS 初始元数据跨页分裂。
- 任何修改 `plugin/storage/cbs` DDL 的提交必须附带单元测试断言 `len(ddl) < 3000` 并通过 CBS 真实建表验证。

### 铁律 5：Go 1.27 工具链、并发安全与确定性测试

- **Go 工具链**：`go.work` 与各子模块 `go.mod` 统一声明 `go 1.27`（`toolchain go1.27.5`），与 `argos-io/argos` 和 `testing/synctest` 保持一致。
- 全仓所有测试**必须通过 `go test -race ./...`**。
- 涉及冷却窗口、超时取消、心跳保活、优雅停机排空（Graceful Drain）、Actor 队列与重入保护的测试，优先采用确定性时钟/虚拟时间或 Go 标准库 `testing/synctest`，避免脆弱的长 `time.Sleep`。
- 任何新增或修改的 Provider 必须接入 `testing/societytest` 的 `CoreSuite` 与对应能力 `PortSuites` TCK 套件并通过全部断言。

### 铁律 6：Provider 命名与接口对称性

- Provider 类型命名严格遵循 `<platform>.<runtime>` 规范：
  - 内置 / 官方 API：`mock.memory`、`telegram.bot`、`telegram.mtproto`、`wechat.oa`、`x.api_v2`、`tiktok.api`
  - 桥接 / RPA / 协议扩展：`wechat.personal`、`wechat.channels`、`xhs.rpa`、`tiktok.rpa`
  - 脚本自定义：`goja.<plugin_id>`
- 所有 `AccountDriver`、Optional Ports、SDK 与 RPC 方法**严禁重载式 getter/setter**（例如禁止 `Topic(args...)` 同时充当读和写），必须使用显式对称动词（`Get*` / `Set*` / `List*` / `Send*` / `Add*` / `Remove*` / `Publish*` / `Delete*`）。

### 铁律 7：`doctor` 依赖与环境健康自检

- `cmd/society doctor`（支持 `--json`）必须自动执行可机读的诊断检查，覆盖：
  - 模块配置解析与优先级解释（`config explain`）
  - `--secret-key-file` 存在性、权限（推荐 `0600`）或开发明文模式显式告警
  - 存储驱动健康状态（CBS 连通性、Schema 版本、Page-1 约束校验）
  - 已注册 Provider 与远程 Bridge 节点健康状态及缺失凭据提示
  - Goja 沙箱状态与插件清单合法性校验

---

## 3. 核心目录与代码组织速查

```text
society/
├── AGENTS.md                       # 本文件：架构铁律与 Agent 协作指南
├── README.md                       # 项目总览与快速上手
├── go.work                         # 多模块 Go Workspace
├── api/proto/society/v1/           # 10 个 Protobuf 契约文件（SSOT）
├── gen/go/society/v1/              # protoc-gen-go + argos gen 生成代码
├── core/                           # 0 第三方依赖内核
│   ├── scope/                      # Cordis 风格 LIFO 可逆生命周期作用域
│   ├── event/                      # 事件总线、Waterfall 钩子、ReentrancyGuard
│   ├── i18n/                       # 结构化多语言文本（对齐 Harness）
│   ├── capability/                 # 双层能力解析、DisabledReasons、SummaryChips
│   ├── domain/                     # 实体、幂等键、Extras、哨兵错误
│   ├── security/                   # SecretBox (AES-GCM/HKDF) + HMAC 签名媒体 Token
│   ├── engine/                     # 账号生命周期、写开关/冷却护栏、优雅排空
│   └── seam/                       # 6 大六边形端口契约
│       ├── provider/               # ProviderFactory + AccountDriver + 9 Optional Ports
│       ├── storage/                # Account/Event/Blob/Plugin/Config/Idempotency Store
│       ├── script/                 # 脚本运行时端口（Goja 宿主抽象）
│       ├── ui/                     # 100% 兼容 Harness 的纯 Go SDUI AST 与 Registry
│       ├── scheduler/              # Cron 与延迟任务调度端口
│       └── webhook/                # 动态 Scope 路由注册端口
├── sdk/                            # 0 第三方依赖统一 SDK（*sdk.Client + NewLocal）
│   └── connect/                    # 独立 go.mod：ConnectRPC 远程拨号（connectsdk.Dial）
├── plugin/                         # 0 第三方依赖内置插件根模块
│   ├── rpc/connect/                # Argos ConnectRPC 服务绑定 + errmap
│   ├── bridge/                     # Remote Bridge 服务端 + 命令分发 + 事件上行
│   │   └── ws/                     # 独立 go.mod：可选 Connect WebSocket RFC 008
│   ├── ui/web/                     # 3 路 MuxServerTransport + TailAdmin/HTMX SDUI 渲染器
│   ├── auth/oauth/                 # OAuth2 / PKCE 回调辅助插件
│   ├── mcp/bridge/                 # Argos MCP Tool 投影桥接
│   ├── storage/memory/             # 零依赖内存存储（默认开箱可用）
│   ├── storage/cbs/                # 独立 go.mod：CBS 6 表紧凑持久化
│   ├── script/goja/                # 独立 go.mod：Goja JS 沙箱运行时
│   └── builtin/                    # 默认内置管理插件集合
├── provider/                       # 平台适配层（<platform>.<runtime>）
│   ├── mock/                       # 0 外部依赖：mock.memory
│   ├── remote/                     # 0 外部依赖：远程节点通用代理驱动
│   ├── telegram/                   # 独立 go.mod：telegram.bot / telegram.mtproto
│   ├── wechat_oa/                  # 独立 go.mod：wechat.oa
│   ├── x/                          # 独立 go.mod：x.api_v2
│   └── tiktok/                     # 0 外部依赖：tiktok.api
├── bridges/                        # 跨语言零依赖 Remote Bridge SDK（python/、typescript/）
├── examples/                       # 生产配置示例 society.yaml 与 sdk-demo
├── testing/societytest/            # 0 外部依赖：CoreSuite + PortSuites TCK
├── tools/dev/                      # 0 外部依赖：跨平台 Makefile Go 工具链（go run ./tools/dev）
├── cmd/society/                    # Composition Root（serve/status/config/doctor/call）
└── docs/                           # 架构文档与 ADR
```

---

## 4. 变更与提交前验收清单（Definition of Done）

1. **契约优先**：任何 RPC / 事件 / DTO 变更必须先修改 `api/proto/society/v1/*.proto`，再执行代码生成脚本同步 `gen/go/`，严禁手改生成代码。
2. **依赖守卫检查**：
   - 验证 `core/`、`sdk/`、`plugin/`（根模块）、`provider/mock/`、`provider/remote/`、`testing/societytest/` 无任何禁止的第三方依赖。
   - 验证全仓无 `google.golang.org/grpc` 与 `connectrpc.com/connect`。
3. **竞态与静态检查**：运行 `go vet ./...` 与 `go test -race ./...`，所有模块全部通过。
4. **CBS Schema 预算检查**：若修改 `plugin/storage/cbs`，确认 DDL 总长度 `< 3000B` 且迁移/建表测试通过。
5. **TCK 校验**：若修改 Provider 或 Port 接口，运行 `testing/societytest` 的 `CoreSuite` 与对应 `PortSuites`。
6. **文档与 ADR 同步**：修改架构边界、能力端口、安全模型或协议格式时，同步更新 `docs/` 与 `docs/adr/`。

---

## 5. 文档导航

- 项目总览与快速开始：[README.md](README.md)
- 系统总体架构与分层设计：[docs/architecture.md](docs/architecture.md)
- 能力模型、9 大可选端口与平台能力矩阵：[docs/capability-model.md](docs/capability-model.md)
- Goja 脚本沙箱、并发隔离与插件模型：[docs/plugin-goja.md](docs/plugin-goja.md)
- 通信协议、Remote Bridge、媒体中继与安全模型：[docs/protocol-and-bridge.md](docs/protocol-and-bridge.md)
- 架构决策记录索引（ADR 0001–0006）：[docs/adr/README.md](docs/adr/README.md)
