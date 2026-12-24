# ADR-0002：双栈同构 SDK（Local + ConnectRPC）与原生 Argos 协议栈

- **状态**：Accepted
- **日期**：2026-12-24
- **关联文档**：[docs/architecture.md](../architecture.md)、[docs/protocol-and-bridge.md](../protocol-and-bridge.md)、[AGENTS.md](../../AGENTS.md)

---

## 背景与问题

Society v2 需要同时服务两类核心使用场景：

1. **嵌入式 Go SDK 场景**：开发者在自己的 Go 业务服务中直接引入 `society/core` 与 `society/sdk`，希望零外部依赖、零网络跳数、开箱即用，且可配合 `mock.memory` 跑毫秒级并发单测。
2. **独立中台 / 跨语言服务场景**：运维将 Society 部署为独立常驻进程，通过 RPC、Web 管理台、CLI 与 MCP 对外服务多个业务系统、远程 Bridge Worker 与 AI Agent。

如果直接引入 `google.golang.org/grpc` 或 `connectrpc.com/connect` 作为传输基座，会导致：
- 庞大的传递依赖树（数十个 `golang.org/x/*`、`google.golang.org/genproto/*` 包）污染核心与 SDK 模块；
- gRPC 在浏览器、HTTP/1.1 代理与 `curl` 调试下体验不佳；
- 难以在同一端口无缝复用 ConnectRPC、HTTP-JSON、MCP 与 Web SDUI，且容易出现 RPC Schema 与 AI Agent Tool Schema 分叉。

---

## 决策

1. **Canonical IR 单一事实来源（SSOT）**：
   - 在 `api/proto/society/v1/` 维护 10 个 `.proto` 文件，通过 `protoc-gen-go` + `argos gen` 生成 `gen/go/society/v1/`。
   - `gen/go/` 仅允许依赖 `google.golang.org/protobuf` 与 `github.com/argos-io/argos/core`，**严禁**引入 `google.golang.org/grpc` 或 `connectrpc.com/connect`。
2. **Argos 原生组装 ConnectRPC 主协议**：
   - 服务端在 `plugin/rpc/connect` 通过 Argos 原生协议组装 + `argos/plugin/codec/proto` 提供 ConnectRPC 主协议，并可在同一端口透明支持 gRPC、HTTP-JSON 与 MCP Tool 投影。
   - 领域错误（`core/domain` Sentinel Errors）到规范 RPC 状态码的转换严格集中于 Argos `errmap`，实现领域层与协议层彻底解耦。
3. **双栈同构 SDK（`sdk/` + `sdk/connect/`）**：
   - `sdk/`（独立模块，**0 第三方依赖**）定义面向业务方的统一 `*sdk.Client`、内部 `Backend` 接口与 `sdk.NewLocal(engine)`。
   - `sdk/connect/`（独立 `go.mod`）提供 `connectsdk.Dial(url, opts...)`，实现同一 `Backend` 接口并返回标准 `*sdk.Client`。
4. **单端口三路复用（Argos `MuxServerTransport`）**：
   - `plugin/ui/web` 通过 `MuxServerTransport` 在单一端口上同时承载 Web SDUI、动态 Scope 路由（`/webhooks/*`、`/media/signed/*`）与 Argos RPC/MCP。
5. **零环境变量配置优先级**：
   - 全仓禁止隐式读取环境变量，统一遵循 `code_default < --config YAML < persisted config < CLI --set < code_override`。

---

## 备选方案与权衡

- **备选 A：使用官方 `connect-go` + `grpc-go`** —— 生态成熟但破坏零外部 RPC 框架依赖约束，且无法复用 Argos 的 Canonical IR、零反射绑定器与单端口 MCP/Connect/Web 三路复用。**已否决**。
- **备选 B：Local 与 Remote 暴露两套不同 API** —— 迫使业务方在本地测试与线上部署间维护适配层。**已否决**。

---

## 影响与约束

- **正面**：`core/`、`sdk/`、`plugin/` 根模块保持 0 第三方依赖；业务代码一套写法无缝切换进程内与远程服务；单二进制即可同时对外提供 Web UI、ConnectRPC、Webhook 与 MCP。
- **约束**：任何 `.proto` 契约修改必须同时通过 `protoc` 与 `argos validate` / `argos gen` 验证，不可使用 Argos Proto 解析器不支持的非标准语法。
