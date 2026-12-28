# Society v2

**Society v2** 是面向全平台即时通讯（IM）与社交媒体管理的**纯 Go 进程内 SDK**。核心与门面模块保持 **0 第三方依赖**，将 Telegram（Bot / MTProto）、微信公众号/服务号（`wechat.oa`）、微信个人号（`wechat.personal`）、X（`x.api_v2`）、TikTok（`tiktok.api`）与内存模拟驱动（`mock.memory`）统一到一套能力感知、安全可控、可嵌入的 Go API 之上。

---

## 核心特性

- **零第三方依赖内核与门面**：当前全部 11 个工作区模块（含 6 个内置平台 Provider）均 **0 第三方依赖**（仅使用 Go 标准库）；同时 `provider/telegram`、`provider/wechat_oa`、`provider/x` 保持隔离为独立 `go.mod` 子模块，确保后续引入平台专属传输依赖时不会污染根门面或内核。
- **六边形能力模型（Minimal Driver + 14 Optional Ports）**：`AccountDriver` 仅保留最小生命周期与事件流，按需实现 14 个可选端口（认证、消息、通讯录、群管、内容发布、互动、媒体、数据分析、Webhook 入站、个人资料/状态/输入态、会话搜索/翻译/转写/设置、动态 Feed/文章阅读/订阅、收藏/笔记、转账/红包），并提供**静态能力 + 运行时状态**双层解析。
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

## 模块总览（11 个工作区模块）

| 目录 | Go 模块 | 依赖策略 | 说明 |
|---|---|---|---|
| `.` | `github.com/eslizn/society` | 仅 `society/core`、`society/sdk` | 顶层门面：`society.New(...)`、`NewFromEngine`、`NewMemoryStore`、函数式 `Option` |
| `core/` | `github.com/eslizn/society/core` | **0 外部依赖**（纯 stdlib） | `engine`、`capability`、`domain`、`event`、`scope`、`i18n`、`security`、`seam/*`、`storage/memory` |
| `sdk/` | `github.com/eslizn/society/sdk` | 仅 `society/core` | `*sdk.Client`、`Backend`、`NewLocal` 与能力感知强类型子客户端 |
| `provider/mock/` | `github.com/eslizn/society/provider/mock` | 仅 `society/core` | `mock.memory`：全端口内存参考实现 |
| `provider/telegram/` | `github.com/eslizn/society/provider/telegram` | 独立 `go.mod` | `telegram.bot` / `telegram.mtproto` 适配器 |
| `provider/wechat_oa/` | `github.com/eslizn/society/provider/wechat_oa` | 独立 `go.mod` | `wechat.oa` 微信公众号/服务号官方 API 适配器 |
| `provider/wechat_personal/` | `github.com/eslizn/society/provider/wechat_personal` | 仅 `society/core`（测试可用 `societytest`） | `wechat.personal`（`runtime.native_protocol`）`agent-wechat` HTTP+SSE 原生协议适配器 |
| `provider/x/` | `github.com/eslizn/society/provider/x` | 独立 `go.mod` | `x.api_v2` X（Twitter）API v2 适配器 |
| `provider/tiktok/` | `github.com/eslizn/society/provider/tiktok` | 仅 `society/core` | `tiktok.api` TikTok Content Posting API v2 适配器 |
| `testing/societytest/` | `github.com/eslizn/society/testing/societytest` | 仅 `society/core` | `CoreSuite` + 能力自动发现的 `PortSuites` TCK 套件 |
| `tools/dev/` | `github.com/eslizn/society/tools/dev` | **0 外部依赖**（纯 stdlib） | 跨平台（Windows/macOS/Linux）`Makefile` 后端工具链 |

---

## 快速开始

### 1. 安装

```bash
go get github.com/eslizn/society
# 按需引入平台 Provider
go get github.com/eslizn/society/provider/mock
go get github.com/eslizn/society/provider/telegram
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
make vet          # 全仓 11 模块静态检查
make test-race    # 全仓 11 模块竞态测试
make doctor       # 依赖边界、零环境变量与纯净度 AST 审计（支持 ARGS="--json"）
make check        # 完整流水线：fmt-check -> vet -> test-race -> doctor -> demo
```

---

## 文档索引

- **工程规范与架构铁律**：[AGENTS.md](AGENTS.md)
- **总体架构与核心子包**：[docs/architecture.md](docs/architecture.md)
- **能力模型、14 大可选端口与平台能力矩阵**：[docs/capability-model.md](docs/capability-model.md)
