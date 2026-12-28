# AGENTS.md — Society v2 纯 Go SDK 工程规范

> 本文件面向所有在 `github.com/eslizn/society` 仓库工作的开发者与 AI Agent。任何改动都必须严格遵守本文件声明的模块边界、零环境变量约束、错误规范与验收标准。

---

## 1. 项目定位

**Society v2** 是面向**即时通讯（IM）与社交/内容平台协议（公有官方 API + 私有协议）整合**的**纯 Go 进程内能力抽象 SDK**。项目的核心职责是将不同平台、接入途径（`official` / `private`）与账号类型（`AccountKind`）的能力抽象为统一的领域契约、14 个正交可选端口与双层能力模型，并通过独立、可插拔的 `Provider` 模块按需实现与组合。

仓库不提供管理端、Web UI、CLI 服务二进制、RPC/MCP 协议层、脚本沙箱或外部桥接运行时。

---

## 2. 不可妥协的架构铁律（Hard Guardrails）

### 铁律 1：严格模块边界与零第三方依赖内核

仓库使用 17 模块 Go Workspace（`go.work`），各模块依赖边界由 `make doctor` 自动化强制审计：

| 模块路径 | Go 模块 | 允许的依赖 | 职责范围 |
|---|---|---|---|
| `.` | `github.com/eslizn/society` | 仅 `society/core`、`society/sdk` | 顶层门面：`society.New`、`NewFromEngine`、`NewMemoryStore`、函数式 `Option` |
| `core/` | `github.com/eslizn/society/core` | **0 外部依赖**（纯 Go stdlib） | `scope`、`event`、`i18n`、`capability`、`domain`、`security`、`engine`、`seam/{provider,storage,webhook}`、`storage/memory` |
| `sdk/` | `github.com/eslizn/society/sdk` | 仅 `society/core` | 统一 `*sdk.Client`、`Backend`、`NewLocal`、能力感知子客户端 |
| `provider/dianping_personal/` | `github.com/eslizn/society/provider/dianping_personal` | 仅 `society/core`（测试可用 `societytest`） | `dianping.personal_web`（`private` / `personal`，`runtime.private_web`）大众点评 C 端个人动态/点评 + PUA 混淆标记 + 可选网关回退 |
| `provider/douyin_open/` | `github.com/eslizn/society/provider/douyin_open` | 仅 `society/core`（测试可用 `societytest`） | `douyin.open_api`（`official` / `open_authorized`）抖音开放平台官方 API |
| `provider/douyin_personal/` | `github.com/eslizn/society/provider/douyin_personal` | 仅 `society/core`（测试可用 `societytest`） | `douyin.personal_web`（`private` / `personal`，`runtime.private_web`）SM3/`a_bogus`/`X-Bogus`/火山 SigV4 |
| `provider/mock/` | `github.com/eslizn/society/provider/mock` | 仅 `society/core`（测试可用 `societytest`） | `mock.memory` 全端口内存参考实现 |
| `provider/tiktok/` | `github.com/eslizn/society/provider/tiktok` | 仅 `society/core`（测试可用 `societytest`） | `tiktok.api` TikTok Content Posting API v2 |
| `provider/wechat_personal/` | `github.com/eslizn/society/provider/wechat_personal` | 仅 `society/core`（测试可用 `societytest`） | `wechat.personal`（`private` / `personal`，`runtime.native_protocol`）`agent-wechat` HTTP+SSE 原生协议适配器 |
| `provider/x_guest/` | `github.com/eslizn/society/provider/x_guest` | 仅 `society/core`（测试可用 `societytest`） | `x.guest_web`（`private` / `guest`，`runtime.private_web`）零账号/零 Cookie X Guest GraphQL 用户发言订阅 |
| `provider/xiaohongshu_personal/` | `github.com/eslizn/society/provider/xiaohongshu_personal` | 仅 `society/core`（测试可用 `societytest`） | `xiaohongshu.personal_web`（`private` / `personal`，`runtime.private_web`）纯 Go `xhshow` 签名 + `rnote.dev` 网关回退 |
| `provider/xueqiu_personal/` | `github.com/eslizn/society/provider/xueqiu_personal` | 仅 `society/core`（测试可用 `societytest`） | `xueqiu.personal_web`（`private` / `personal`，`runtime.private_web`）雪球社区用户/股票动态（登录 22 项，匿名降级 10 项只读） |
| `provider/telegram/` | `github.com/eslizn/society/provider/telegram` | 独立 `go.mod` | `telegram.bot` / `telegram.mtproto` |
| `provider/wechat_oa/` | `github.com/eslizn/society/provider/wechat_oa` | 独立 `go.mod` | `wechat.oa` 微信公众号/服务号官方 API |
| `provider/x/` | `github.com/eslizn/society/provider/x` | 独立 `go.mod` | `x.api_v2` X（Twitter）API v2 |
| `testing/societytest/` | `github.com/eslizn/society/testing/societytest` | 仅 `society/core` | `CoreSuite` + 能力自动发现的 `PortSuites` TCK 套件 |
| `tools/dev/` | `github.com/eslizn/society/tools/dev` | **0 外部依赖**（纯 Go stdlib） | 跨平台 `Makefile` 后端构建检查工具链 |

全仓严禁引入 `google.golang.org/grpc`、`connectrpc.com/connect`、`github.com/argos-io/argos`、`github.com/dop251/goja`、`github.com/eslizn/cbs` 以及任何管理端/UI/脚本运行时包。

### 铁律 2：零环境变量读取

全仓所有非测试 `.go` 文件（含 `tools/dev/` 与 `examples/`）**严禁调用 `os.Getenv` 或 `os.LookupEnv`**。所有配置、凭据、时钟、日志器与存储实现必须通过显式 Go 参数、结构体或函数式 `Option` 注入。

敏感字段由 `core/security.SecretBox`（AES-256-GCM + HKDF）加密存储，对外回显统一掩码为 `***`，空值或掩码提交保留原密文。

### 铁律 3：领域哨兵错误边界

- `core/domain` 定义平台无关的哨兵错误（如 `ErrUnsupportedCapability`、`ErrAccountNotReady`、`ErrWriteDisabled`、`ErrCooldownActive`、`ErrAuthRequired`、`ErrIdempotencyConflict`、`ErrCursorExpired`、`ErrPermissionDenied`、`ErrNotFound`、`ErrAlreadyExists`、`ErrInvalidArgument`、`ErrRateLimited`、`ErrUpstreamTemporary`、`ErrPayloadTooLarge`、`ErrMaxReentrancyDepth`）。
- 所有 `core/`、`sdk/` 与 `provider/` 代码均返回 `core/domain` 哨兵错误（可经 `domain.WrapError` 附带 `Remediation`、`Retryable`、`RetryAfter` 与 `Details`），禁止泄露底层 HTTP/SQL/上游原始错误。

### 铁律 4：Go 1.27 工具链、并发安全与确定性测试

- `go.work` 与各模块 `go.mod` 统一声明 `go 1.27`（`toolchain go1.27.5`）。
- 全仓 17 个模块必须全部通过 `go test -race ./...`。
- 冷却窗口、超时取消与优雅停机排空（Graceful Drain）等时序逻辑优先使用注入时钟或 `testing/synctest`。
- 任何新增或修改的 Provider 必须接入 `testing/societytest` 的 `CoreSuite` 与对应能力 `PortSuites` TCK 套件并通过断言。

### 铁律 5：Provider 命名、结构化元信息与接口对称性

- Provider 类型命名严格遵循 `<platform>.<runtime>` 规范；当需要区分「官方/私有接入途径」与「账号类型」时采用两段式 `<platform>.<account>_<channel>`（例如 `mock.memory`、`telegram.bot`、`telegram.mtproto`、`wechat.oa`、`wechat.personal`、`x.api_v2`、`x.guest_web`、`tiktok.api`、`douyin.open_api`、`douyin.personal_web`、`xiaohongshu.personal_web`、`xueqiu.personal_web`、`dianping.personal_web`）。
- 所有 `ProviderDescriptor` 必须显式填写 `AccessChannel`（`official` / `private` / `mock`）与 `AccountKind`（`personal` / `creator` / `official_account` / `bot` / `enterprise` / `merchant` / `open_authorized` / `guest` / `mock`），由 `CoreSuite/DescriptorValidation` 校验。
- 所有 `AccountDriver`、14 个可选端口与 SDK 方法严禁重载式 getter/setter，必须使用显式对称动词（`Get*` / `Set*` / `List*` / `Send*` / `Reply*` / `Add*` / `Remove*` / `Publish*` / `Delete*`）。

---

## 3. 目录结构速查

```text
society/
├── AGENTS.md                   # 本文件：工程规范与架构铁律
├── README.md                   # 项目总览与快速上手
├── go.work                     # 17 模块 Go Workspace
├── go.mod                      # 根门面模块 github.com/eslizn/society
├── society.go                  # 根门面实现（New / NewFromEngine / Options）
├── core/                       # 0 外部依赖内核（纯 stdlib）
│   ├── capability/             # 双层能力解析与护栏叠加
│   ├── domain/                 # 领域模型、Extras、三态 MediaRef、哨兵错误
│   ├── engine/                 # 账号生命周期、写开关/冷却/幂等护栏、优雅排空
│   ├── event/                  # 事件总线、Waterfall 钩子、ReentrancyGuard
│   ├── i18n/                   # 多语言文本与 Catalog
│   ├── scope/                  # Cordis 风格 LIFO 可逆作用域
│   ├── seam/                   # 3 大六边形端口：provider/、storage/、webhook/
│   ├── security/               # SecretBox（AES-256-GCM/HKDF）+ MediaSigner
│   └── storage/memory/         # 内置零依赖内存 storage.Store
├── sdk/                        # 0 外部依赖（仅 society/core）：*sdk.Client 与能力子客户端
├── provider/                   # 12 个独立平台 Provider 子模块
├── testing/societytest/        # 0 外部依赖（仅 society/core）：CoreSuite + PortSuites TCK
├── tools/dev/                  # 0 外部依赖（纯 stdlib）：跨平台 Makefile 工具链
├── examples/sdk-demo/main.go   # 零环境变量纯 SDK 运行示例
└── docs/                       # 架构与能力模型文档
```

---

## 4. 变更与提交前验收清单（Definition of Done）

1. **完整校验**：运行 `make check`（依次执行 `fmt-check`、`vet`、`test-race`、`doctor`、`demo`），17 个模块全部通过。
2. **依赖与纯净度守卫**：确认 `make doctor` 通过（`go.work` 与磁盘 `go.mod` 完全一致、无禁用依赖、非测试代码零 `os.Getenv`/`os.LookupEnv`、零 UI/管理端残留导入）。
3. **TCK 校验**：修改 Provider 或 `core/seam/provider` 时，确认对应 `testing/societytest` 套件全部通过。
4. **文档同步**：调整公开 API、模块边界、能力端口或安全原语时，同步更新 `README.md` 与 `docs/`。

---

## 5. 文档导航

- 项目总览与快速开始：[README.md](README.md)
- 系统总体架构与核心子包：[docs/architecture.md](docs/architecture.md)
- 能力模型、14 大可选端口与平台能力矩阵：[docs/capability-model.md](docs/capability-model.md)
