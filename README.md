# Society v2

**Society v2** 是面向全平台即时通讯（IM）与社交媒体管理的 **Go SDK + ConnectRPC 服务平台**。它汲取 Wechaty v2/v3 的多平台抽象经验，以 [`github.com/argos-io/argos`](https://github.com/argos-io/argos) 作为通信与契约基座、以兼容 [`github.com/eslizn/harness`](https://github.com/eslizn/harness) 的纯 Go Server-Driven UI（SDUI）作为控制面板，将微信（个人号/公众号/视频号）、Telegram（Bot/MTProto）、X、小红书、TikTok 等异构平台统一到一套**零外部依赖内核、能力感知、安全可控、可脚本化**的架构之上。

---

## 核心特性

- **双栈统一 SDK（Local + Remote 同构）**：同一套 `*sdk.Client` 代码既可以通过 `sdk.NewLocal(engine)` 零网络开销嵌入进程内运行，也可以通过独立子模块 `connectsdk.Dial(url)` 透明切换至远程 ConnectRPC 服务。
- **六边形能力模型（Minimal Driver + 9 Optional Ports）**：`AccountDriver` 仅保留最小生命周期与事件流，按需实现 9 个高度解耦的可选端口（认证、消息、通讯录、群管、内容发布、互动、媒体、数据分析、Webhook 入站），并提供**静态能力 + 运行时状态**双层解析。
- **单端口三路复用（Argos `MuxServerTransport`）**：单一 HTTP 端口同时承载：
  1. 纯 Go SDUI Web 管理台（TailAdmin v4 / Alpine.js v3 / HTMX 2，无需 Node 构建链）；
  2. 动态 `Scope` 路由（`/webhooks/{provider}/{account}` 与 HMAC 签名媒体 `/media/signed/{token}`）；
  3. Argos ConnectRPC（及可选 gRPC / HTTP-JSON / MCP AI Agent Tool 投影）。
- **跨语言 Remote Bridge 与三态媒体中继**：Python/Node/Desktop/移动端 RPA 或协议 Worker 仅需实现极简 `BridgeService`（`ServerStream` 指令下行 + `Unary` 注册/结果/事件上行，可选 Connect WebSocket RFC 008）即可作为原生 `AccountDriver` 接入；支持 `blob_sha256` / `remote_url` / `inline_bytes (<= 2 MiB)` 三态 `MediaRef`。
- **安全护栏内建**：
  - 账号级 `WriteEnabled` 写开关、发送冷却（Cooldown）与优雅停机排空（Graceful Drain）；
  - 全链路 `idempotency_key`（24h 窗口）防重发；
  - `SecretBox`（AES-GCM + HKDF，通过 `--secret-key-file` 加载）加密凭据与表单掩码回显；
  - 零环境变量依赖与严格确定性的 5 层配置优先级。
- **Goja 运行时脚本插件**：内置零外部依赖 Go 插件与 Goja JS 沙箱共享 `core/scope`（LIFO 可逆卸载）与 `core/event`（Waterfall 拦截 + 重入保护），支持事件自动化、消息拦截改写、声明式 SDUI 面板挂载、Cron + 隔离 KV 以及自定义轻量 Provider。
- **零依赖内核 + 紧凑持久化**：`core/`、`sdk/`、`plugin/` 根模块与 `testing/societytest/` 均保持 **0 第三方依赖**；可选 `plugin/storage/cbs` 基于 `github.com/eslizn/cbs` 提供 6 张紧凑表（DDL `< 3000B` 稳定落入 Page 1）。

---

## 模块总览

| 目录 | 依赖策略 | 说明 |
|---|---|---|
| `api/proto/society/v1/` | 纯 `.proto` | 10 个 Protobuf 契约文件（Canonical IR SSOT） |
| `gen/go/` | `protobuf` + `argos/core` | `protoc-gen-go` 与 `argos gen` 产物（零 `grpc-go`/`connect-go`） |
| `core/` | **0 第三方依赖** | 内核引擎、能力模型、`Scope`、`Event`、`SecretBox` 与 6 大 `seam` 端口 |
| `sdk/` / `sdk/connect/` | 根 0 依赖 / 子模块隔离 | 统一 `*sdk.Client`（进程内 `NewLocal` 与远程 `connectsdk.Dial`） |
| `plugin/` | 根 0 依赖 / 重依赖子模块隔离 | ConnectRPC、Bridge、SDUI Web、OAuth、MCP、Memory/CBS 存储、Goja 沙箱、WS 桥接 |
| `provider/` | `mock`/`remote`/`tiktok` 0 依赖；其他平台独立 `go.mod` | `mock.memory`、`remote`、`telegram`、`wechat_oa`、`x`、`tiktok.api` 等适配器 |
| `bridges/` | Python 3.12 / Node 22 零第三方依赖 | 跨语言 Remote Bridge SDK（`python/`、`typescript/`）与 RPA 参考 Worker |
| `examples/` | 示例配置与演示代码 | 生产示例 `society.yaml` 与零环境变量 `sdk-demo` |
| `testing/societytest/` | **0 外部依赖** | `CoreSuite` + 能力自动发现的 `PortSuites` TCK 一致性测试套件 |
| `tools/dev/` | **0 外部依赖** | 跨平台（Windows/macOS/Linux）纯 Go 构建/测试/热重载/生成工具链 |
| `cmd/society/` | Composition Root | CLI 入口：`serve`、`status`、`config`、`doctor`、`call` |

---

## 快速开始

### 0. 跨平台 Makefile 工具链（Windows / macOS / Linux）

根目录 `Makefile` 将全部复杂逻辑委托给零第三方依赖的 `go run ./tools/dev`，不依赖 bash 循环或外部脚本：

```bash
make help               # 查看全部目标与变量
make env                # 查看 OS/Arch、Go、工作区模块与可选工具
make build              # 构建本机二进制到 bin/society[.exe]
make build-all          # 交叉编译 Linux/macOS/Windows 六平台产物并生成 checksums.txt
make serve              # 启动服务（支持 LISTEN / STORAGE / DSN / CONFIG / SECRET_KEY_FILE）
make dev                # 跨平台轮询热重载开发模式
make keygen             # 生成 32B hex SecretBox 主密钥（.society/secret.key，0600）
make check              # 完整校验：fmt-check -> vet -> test-race -> doctor -> test-bridges
```

### 1. 零配置启动服务

Society v2 奉行**零配置文件、零环境变量**一等公民设计。不提供任何配置文件即可使用内置内存存储与 `mock.memory` 驱动直接启动：

```bash
# 启动服务（默认监听 127.0.0.1:8080，提供 Web 管理台 + ConnectRPC + Webhook/Media 路由）
go run ./cmd/society serve

# 使用 YAML 配置与独立主密钥文件启动（生产推荐）
go run ./cmd/society serve \
  --config ./society.yaml \
  --secret-key-file ./secrets/master.key \
  --set storage.driver=cbs \
  --set storage.cbs.dsn=./data/society.db
```

### 2. CLI 常用子命令

```bash
# 环境与配置健康自检（支持 --json 机器可读输出）
go run ./cmd/society doctor --json

# 查看当前服务状态与在线账号/远程节点
go run ./cmd/society status --json

# 查看生效配置及各字段来源（code_default / yaml / persisted / cli_set / code_override）
go run ./cmd/society config explain

# 通过 CLI 直接调用 ConnectRPC 操作
go run ./cmd/society call society.v1.AccountService/ListAccounts '{}'
```

### 3. Go SDK 双栈用法

```go
// 模式 A：进程内直连（零网络、零外部依赖，适合嵌入式应用与单元测试）
localClient := sdk.NewLocal(eng)

// 模式 B：远程 ConnectRPC（使用独立子模块 sdk/connect，与 Local 共享同一 *sdk.Client API）
remoteClient, err := connectsdk.Dial("http://127.0.0.1:8080")
if err != nil {
    return err
}

// 统一的业务代码（无需关心底层是 Local 还是 ConnectRPC）
res, err := localClient.SendMessage(ctx, domain.SendMessageInput{
    AccountID:      "acc_demo",
    TargetID:       "room_general",
    IdempotencyKey: "msg-20261224-001",
    Kind:           domain.MessageText,
    Text:           "Hello from Society v2!",
})
```

### 4. 运行测试与一致性套件

```bash
# 全仓静态检查与竞态测试（跨平台）
make vet
make test-race
```

---

## 文档索引

- **架构铁律与开发规范**：[AGENTS.md](AGENTS.md)
- **总体架构与分层设计**：[docs/architecture.md](docs/architecture.md)
- **能力模型、9 大可选端口与平台能力矩阵**：[docs/capability-model.md](docs/capability-model.md)
- **Goja 脚本沙箱、并发安全与插件模型**：[docs/plugin-goja.md](docs/plugin-goja.md)
- **通信协议、Remote Bridge、媒体中继与安全体系**：[docs/protocol-and-bridge.md](docs/protocol-and-bridge.md)
- **架构决策记录（ADR）**：[docs/adr/README.md](docs/adr/README.md)
  - [ADR-0001：六边形核心与 9 个可选能力端口](docs/adr/0001-hexagonal-capability-ports.md)
  - [ADR-0002：双栈同构 SDK 与原生 ConnectRPC 协议栈](docs/adr/0002-dual-stack-sdk-and-connectrpc.md)
  - [ADR-0003：Remote Bridge 下行流/上行单向模型与三态媒体中继](docs/adr/0003-remote-bridge-and-media-relay.md)
  - [ADR-0004：Goja 脚本沙箱、有界 Actor 与重入保护](docs/adr/0004-goja-sandbox-and-concurrency.md)
  - [ADR-0005：CBS 六表紧凑 Schema（Page-1 < 3000B）与 SecretBox](docs/adr/0005-cbs-compact-schema-and-secretbox.md)
  - [ADR-0006：100% Harness 兼容的纯 Go SDUI 架构](docs/adr/0006-harness-compatible-sdui.md)
