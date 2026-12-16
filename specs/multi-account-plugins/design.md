# Telegram 多账号、多目标与动态插件平台：技术设计

依据：[需求规格](requirements.md)。延续 **Laravel for Go (`go.laravel.com v0.1.1`) + SQLite WAL + Inertia/React/Filament 风格面板** 的单机架构，分两阶段演进为「多接入身份 × 多聊天目标 × 能力驱动动态插件」平台。

---

## 1. 总体架构与核心抽象

```text
                       ┌───────────────────────────────────────────────┐
                       │           Web Console (Inertia + UI)          │
                       │ Account Switcher │ Targets │ SchemaForm/Rep.  │
                       └───────────────────────┬───────────────────────┘
                                               │
                       ┌───────────────────────▼───────────────────────┐
                       │         Domain & Registry Layer               │
                       │  accounts │ targets │ capabilities │ plugins  │
                       └──────┬─────────────────────────────┬──────────┘
                              │                             │
         ┌────────────────────▼────────────┐   ┌────────────▼────────────────────┐
         │      Inbound Adapters           │   │     Outbound Dispatchers        │
         │ • Bot Webhook (/api/hooks/...)  │   │ • Chat-type-aware Pacer         │
         │ • Phase 2: gotd MTProto Loop    │   │ • Bot API Sender (telegram:work)│
         │ • Scheduler (plugin_schedules)  │   │ • Phase 2: MTProto Sender &     │
         └────────────────┬────────────────┘   │   Opt-in Bounded Media Bridge   │
                          │                    └────────────▲────────────────────┘
                          ▼                                 │
         ┌──────────────────────────────────────────────────┴────────────────────┐
         │              SQLite WAL (Persistent Inbox & Delivery Queue)           │
         │ accounts │ account_members │ account_targets │ plugin_bindings │ ...  │
         └───────────────────────────────────────────────────────────────────────┘
```

关键边界设计：
1. **接入身份（`Account`）只分两类**：`bot`（Bot API + Webhook）与 `personal`（MTProto + 长连接 Session）。
2. **聊天对象（`Target`）挂在 `Account` 之下**：`private`、`group`、`supergroup`、`channel`。同一物理频道若同时被你的 Bot 和 Personal 账号加入，会分别以两条 `(account_id, telegram_chat_id)` 存在，各自反映对应账号的真实权限与能力，互不污染。
3. **插件只面对统一事件信封与能力集**：插件不接触底层 Token 或 MTProto Session，只声明作用域、能力需求与 Schema、接收标准化 `Event`、产出受限的 `PlannedAction`，由统一投递层校验权限并执行。

---

## 2. 数据库设计与无损前向迁移（SQLite 安全）

严格遵守前向迁移原则，不修改任何历史迁移文件。**避免 SQLite 改外键与双写陷阱**：在单个前向迁移事务内建立新表并用纯 SQL 一次性拷贝存量数据，应用代码立即 **100% 切新表，绝不双写旧表**。

### 2.1 `accounts`（统一承载 `bot` 与 `personal`）

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `id` | `bigserial / pk` | 内部主键（从 `bots` 拷贝时保留原 `id`，确保既有书签/旧链接兼容） |
| `owner_user_id` | `bigint fk -> users cascade` | 租户隔离主键，索引 `(owner_user_id)` |
| `kind` | `string` | `bot` \| `personal` |
| `telegram_id` | `bigint` | Telegram Bot ID 或 User ID；唯一索引 `(kind, telegram_id)` |
| `username` | `string` | `@username`（部分个人号可为空） |
| `display_name` | `string` | 显示名 |
| `public_id` | `string nullable unique` | 仅 Bot Webhook 路由使用（个人号为 `NULL`） |
| `token_encrypted` | `text nullable` | Bot Token 认证密文（迁移时由 `bots.token_encrypted` 纯 SQL 直接拷贝，无需迁移期解密重加密） |
| `webhook_secret_encrypted` | `text nullable` | Bot Webhook Secret 认证密文（同上纯 SQL 直接拷贝） |
| `session_encrypted` | `text nullable` | Phase 2 Personal MTProto Session 认证密文 |
| `enabled` | `bool` | 是否启用事件处理 |
| `write_enabled` | `bool` | Bot 默认 `true`；Personal 默认 `false`（只读安全模式） |
| `status` | `string` | Bot：`pending`/`ok`/`failed`/`removed`；Personal：`auth_required`/`ready`/`connecting`/`connected`/`disconnected`/`revoked` |
| `status_error` | `string nullable` | 脱敏错误摘要 |
| `meta_json` | `text` | 非敏感扩展信息（如 `webhook_updates_version`、`can_join_groups`、`can_read_all_group_messages`、`phone_hint`、`last_dialogs_sync_at`） |
| `created_at` / `updated_at` | `timestamps` | — |

### 2.2 `account_members`（从 `bot_members` 一次性迁移）

- `(id, account_id fk -> accounts cascade, telegram_user_id, created_at, updated_at)`，唯一索引 `(account_id, telegram_user_id)`。
- 迁移时 `INSERT INTO account_members (id, account_id, telegram_user_id, created_at, updated_at) SELECT id, bot_id, telegram_user_id, created_at, updated_at FROM bot_members`。

### 2.3 `account_targets`（群 / 频道 / 私聊目标）

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `id` | `bigserial / pk` | 内部主键 |
| `account_id` | `bigint fk -> accounts cascade` | 归属接入账号 |
| `telegram_chat_id` | `bigint` | Telegram Chat ID（频道通常为 `-100...`）；唯一索引 `(account_id, telegram_chat_id)` |
| `chat_type` | `string` | `private` \| `group` \| `supergroup` \| `channel` |
| `title` | `string` | 群名/频道名/私聊昵称 |
| `username` | `string` | 公开 `@username`（可为空） |
| `managed` | `bool` | 是否纳入插件处理范围（Bot 被拉入群/Personal 同步对话后默认 `false`，需用户在控制台显式纳管，防止全量误触发） |
| `role` | `string` | `member` \| `administrator` \| `creator` \| `restricted` \| `left` \| `kicked` |
| `permissions_json` | `text` | 细粒度权限缓存：`{can_post_messages, can_send_messages, can_send_media, can_delete_messages, can_restrict_members, can_pin_messages, has_protected_content}` |
| `access_hash` | `bigint nullable` | Phase 2 Personal MTProto 定位 Peer 所需（绝不回传前端） |
| `last_synced_at` | `timestamp nullable` | 最近一次权限/元信息同步时间 |
| `created_at` / `updated_at` | `timestamps` | — |

索引：`(account_id, chat_type)`、`(account_id, managed)`。

### 2.4 `plugin_bindings`（账号级默认 + 目标级覆盖）

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `id` | `bigserial / pk` | 内部主键 |
| `account_id` | `bigint fk -> accounts cascade` | 归属账号 |
| `target_id` | `bigint nullable fk -> account_targets cascade` | `NULL` 为账号级默认；非空为目标级绑定 |
| `target_key` | `bigint default 0` | 派生键（账号级为 `0`，目标级等于 `target_id`），用于唯一索引 `(account_id, target_key, plugin_key)` 避开 SQLite `NULL` 唯一性坑 |
| `plugin_key` | `string` | 注册表插件唯一键 |
| `mode` | `string` | 账号级固定 `override`；目标级可选 `inherit` \| `override` \| `disabled` |
| `enabled` | `bool` | 启停开关 |
| `schema_version` | `int` | 配置版本 |
| `config_json` | `text` | 完整配置 JSON（`override` 为整份独立配置，不做字段级深合并） |
| `created_at` / `updated_at` | `timestamps` | — |

迁移时将 `bot_modules` 直接拷贝为 `plugin_bindings(target_id=NULL, target_key=0, mode='override')`。

### 2.5 `delivery_tasks`（统一持久收件箱与投递队列）

演进自 `telegram_updates`（迁移时将旧表 `status='pending'` 行无损迁入）：
- `account_id`（事件来源账号，fk `accounts cascade`）
- `executor_account_id`（实际执行投递账号，fk `accounts cascade`；直发时等于 `account_id`，Personal 读 + Bot 写时指向用户选定 Bot）
- `target_id`（来源目标，可为空，fk `account_targets set null`）
- `plugin_key`、`dedupe_key`（如 `bot_update:<update_id>`、`mtproto:<chat_id>:<msg_id>`、`schedule:<schedule_id>:<minute_bucket>`），唯一索引 `(account_id, plugin_key, dedupe_key)`
- `dest_chat_id`、`dest_chat_type`（供分级 `Pacer` 使用）、`action_type`（`send_attachment` \| `send_source_link` \| `send_text` \| `copy_message` \| `forward_message` \| `reupload_media` \| `delete_message`）
- `payload_json`：最小化执行载荷（仅保留执行所需 ID/受限文本，**绝不持久化文件正文**；终态清空）
- `status`：`pending` \| `sending` \| `done` \| `cancelled` \| `failed` \| `delivery_unknown`、`attempts`、`next_attempt_at`、`result_code`
- 索引：`(status, next_attempt_at)`、`(account_id, status)`、`(executor_account_id, status)`、`(status, created_at)`。

### 2.6 `plugin_schedules` 与 `relay_fingerprints`

- `plugin_schedules`：`(id, binding_id fk -> plugin_bindings cascade, rule_id, cron_expr, timezone, next_run_at, last_run_at, enabled)`，索引 `(enabled, next_run_at)`。仅允许最小间隔 ≥ 15 分钟的周期。
- `relay_fingerprints`：`(id, account_id, chat_id, message_id, expires_at)`，索引 `(account_id, chat_id, message_id)` 与 `(expires_at)`。`message_relay` 发送成功后写入 24h 短期指纹，入站事件命中指纹时跳过路由，从根本上阻断多规则循环转发（随 `telegram:prune` 定期清理）。

> **旧表收尾**：迁移完成后，`bots`、`bot_members`、`bot_modules`、`telegram_updates` 不再被代码读写，保留一个发布周期作为只读应急备份，随后通过单独清理迁移安全删除。

---

## 3. 能力矩阵引擎（`capabilities` 包）

```go
package capabilities

type Cap string

const (
    RuntimeBotAPI      Cap = "runtime:bot_api"
    RuntimeMTProto     Cap = "runtime:mtproto"

    TargetPrivate      Cap = "target:private"
    TargetGroup        Cap = "target:group"
    TargetChannel      Cap = "target:channel"

    ReadPrivate        Cap = "read:private"
    ReadGroup          Cap = "read:group"
    ReadChannel        Cap = "read:channel"
    ReadHistory        Cap = "read:history"

    WriteMessage       Cap = "write:message"
    WriteMedia         Cap = "write:media"
    WriteForward       Cap = "write:forward"
    WriteDelete        Cap = "write:delete"
    WriteRestrict      Cap = "write:restrict"
    WritePin           Cap = "write:pin"

    RelayViaBotText    Cap = "relay:via_bot_text"    // 同所有者存在已启用 Bot 可代发文本/链接
    RelayDirectMedia   Cap = "relay:direct_media"    // 同账号可零搬运转发/复制媒体
    RelayReuploadMedia Cap = "relay:reupload_media"  // Phase 2 且服务端开启 MEDIA_BRIDGE_MAX_MB>0 且源非受保护
)
```

能力解析规则（`Resolve(ctx, account, target, cfg)`）：
1. **Bot 账号**：
   - 基础具备 `RuntimeBotAPI`、`ReadPrivate`、`WriteMessage`、`WriteMedia`、`WriteForward`、`RelayDirectMedia`。
   - 绑定具体 `Target` 时，结合 `target.Permissions` 精确叠加/收紧：
     - Channel：仅在 `is_admin && can_post_messages` 时授予 `WriteMessage` / `WriteMedia` / `WriteForward`。
     - Group / Supergroup：结合 `can_send_messages`、`can_delete_messages`、`can_restrict_members`、`can_pin_messages` 动态赋权；若 Bot 隐私模式开启（`!can_read_all_group_messages && !is_admin`），写入提示说明仅能看到指令、回复或管理员场景消息。
2. **Personal 账号**：
   - 基础具备 `RuntimeMTProto`、`ReadPrivate`、`ReadGroup`、`ReadChannel`、`ReadHistory`。
   - 若 `account.WriteEnabled == false`（默认只读模式）：**不授予任何 `Write*` 与 `RelayDirectMedia`**，并在 `MissingReasons` 给出清晰引导（开启主动发送或切 Bot 代发）。
   - 若同所有者有已启用 Bot：授予 `RelayViaBotText`；若同时满足 `MEDIA_BRIDGE_MAX_MB > 0` 且当前目标 `has_protected_content == false`，额外授予 `RelayReuploadMedia`（否则在 `MissingReasons[RelayReuploadMedia]` 说明原因：受保护内容禁止下载或服务端未开启媒体中转）。
   - 若 `account.WriteEnabled == true`：授予 `WriteMessage` / `WriteMedia` / `WriteForward` / `RelayDirectMedia`，并在群/频道管理员场景下按实际权限叠加 `WriteDelete` / `WriteRestrict`。

---

## 4. 插件注册表与动态 Schema 引擎（`plugins` + `schemaform`）

### 4.1 统一插件接口

```go
package plugins

type Scope string

const (
    ScopeAccount Scope = "account"
    ScopeTarget  Scope = "target"
)

type SupportLevel string

const (
    SupportFull        SupportLevel = "full"
    SupportPartial     SupportLevel = "partial"
    SupportUnsupported SupportLevel = "unsupported"
)

type SupportReport struct {
    Level       SupportLevel `json:"level"`
    Summary     string       `json:"summary,omitempty"`
    Limitations []string     `json:"limitations,omitempty"`
    Missing     []string     `json:"missing,omitempty"`
}

type Plugin interface {
    Key() string
    Label() string
    Description() string
    Icon() string
    SchemaVersion() int
    SupportedScopes() []Scope
    CustomComponent() string // 空串走通用 Panel/PluginConfig，非空为自定义页面逃生舱

    Evaluate(capCtx capabilities.Context) SupportReport
    Schema(capCtx capabilities.Context) schemaform.Schema
    Validate(capCtx capabilities.Context, raw json.RawMessage) (json.RawMessage, error)
    Plan(ctx context.Context, evt Event, cfg json.RawMessage, capCtx capabilities.Context) ([]PlannedAction, error)
}
```

### 4.2 动态 `FormSchema` 契约（含非嵌套 `Repeater`）

```go
package schemaform

type FieldType string

const (
    FieldToggle        FieldType = "toggle"
    FieldText          FieldType = "text"
    FieldTextarea      FieldType = "textarea"
    FieldNumber        FieldType = "number"
    FieldSelect        FieldType = "select"
    FieldMultiSelect   FieldType = "multi_select"
    FieldCheckboxCards FieldType = "checkbox_cards"
    FieldTags          FieldType = "tags"
    FieldTargetPicker  FieldType = "target_picker"
    FieldAccountPicker FieldType = "account_picker"
    FieldRepeater      FieldType = "repeater" // 非嵌套结构化规则列表，供多路由/多关键词规则使用
)

type Condition struct {
    Field  string `json:"field"`
    Equals any    `json:"equals,omitempty"`
    In     []any  `json:"in,omitempty"`
}

type Option struct {
    Value          string `json:"value"`
    Label          string `json:"label"`
    Description    string `json:"description,omitempty"`
    Icon           string `json:"icon,omitempty"`
    Disabled       bool   `json:"disabled,omitempty"`
    DisabledReason string `json:"disabled_reason,omitempty"`
}

type Field struct {
    Key            string     `json:"key"`
    Type           FieldType  `json:"type"`
    Label          string     `json:"label"`
    Description    string     `json:"description,omitempty"`
    Placeholder    string     `json:"placeholder,omitempty"`
    Required       bool       `json:"required,omitempty"`
    Default        any        `json:"default,omitempty"`
    Options        []Option   `json:"options,omitempty"`
    ItemFields     []Field    `json:"item_fields,omitempty"` // 仅 FieldRepeater 使用，禁止嵌套 repeater
    ItemLabel      string     `json:"item_label,omitempty"`  // 如 "Add rule" / "Add route"
    VisibleWhen    *Condition `json:"visible_when,omitempty"`
    Disabled       bool       `json:"disabled,omitempty"`
    DisabledReason string     `json:"disabled_reason,omitempty"`
    Min            *int       `json:"min,omitempty"`
    Max            *int       `json:"max,omitempty"`
    MaxItems       *int       `json:"max_items,omitempty"`
}
```

**前后端一致性与防篡改规则**：
1. **前端通用渲染 `Panel/PluginConfig.tsx`**：
   - 根据 `support` 渲染顶部状态徽标与降级说明 `Callout`；`unsupported` 自动锁定开关与保存按钮。
   - 若为 `ScopeAccount` + `ScopeTarget` 双作用域插件且处于目标页，顶部展示 `Inherit` / `Override` / `Disabled` 切换器（从 `Inherit` 切到 `Override` 时自动带入账号默认配置作为初值）。
   - `FieldRepeater` 渲染为 Filament 风格的卡片式规则列表（支持新增、删除、折叠，受 `max_items` 上限约束；子项内部同样支持 `visible_when` 与单字段 `disabled_reason`）。
2. **服务端通用校验 `schemaform.Validate(schema, raw)`**：
   - 拒绝未知键与嵌套 Repeater；校验必填、类型、范围、条目上限；
   - 对 `disabled: true` 的字段或 `Option.Disabled: true` 的选项，服务端一律拒绝非法启用或回退安全值，防止绕过前端提权；
   - 对 `target_picker` / `account_picker`，强制校验所选 ID 在服务端根据当前 `owner_user_id` 生成的 `Options` 白名单中。

### 4.3 首批 3 个插件矩阵设计

| 插件 | 作用域 | 支持度与能力降级示例 | 核心动态配置 |
| --- | --- | --- | --- |
| **`file_reply`** | `account` + `target` | Bot Private = `full`；Bot Group = `partial`（提示群聊触发门槛与隐私模式）；Bot Channel 无 `WriteMedia` = `unsupported`；Personal 只读 = `unsupported` | `kinds`（`checkbox_cards`）、`silent`（`toggle`）、`group_trigger`（仅 Group 可见：`authorized_members` / `admins` / `reply_to_bot`） |
| **`message_relay`** | `target`（账号页汇总各目标） | 同账号有写权限 = `full`；Personal 只读 + 有可用 Bot = `partial`（`direct` 选项置灰，仅可选 `relay_bot`，并按 `RelayReuploadMedia` 动态决定 `reupload_media` 媒体策略是否可用）；无写且无 Bot = `unsupported` | `routes`（`repeater`，上限 10 条）：`delivery_mode`（`direct` / `relay_bot`）、`relay_bot_id`（`account_picker`）、`dest_target_id`（`target_picker`，禁止等于源目标）、`media_strategy`（`text_and_link` / `reupload_media` / `skip_media`）、`kinds`、`include_keywords`（`tags`）、`silent` |
| **`chat_guard`** | `target`（仅 Group/Channel，Private = `unsupported`） | 具备发消息 + 删帖 = `full`；仅发消息无删帖 = `partial`（`delete_trigger` 置灰并说明需删帖管理员权限）；无发消息权限 = `unsupported` | `welcome_enabled` + `welcome_text`（仅 Group）；`keyword_rules`（`repeater`，上限 20 条：`keywords`、`match_mode`、`reply_text`、`delete_trigger`）；`schedules`（`repeater`，上限 5 条：`preset` / `cron`（≥15m）、`timezone`、`message_text`、`silent`） |

---

## 5. 传输层、节流与运行态设计

### 5.1 Phase 1：Bot API 扩展与存量 Webhook 同步

- **`SetWebhook` 订阅升级**：显式传递 `allowed_updates: ["message", "channel_post", "my_chat_member", "chat_member"]`（覆盖大群入群欢迎所需的 `chat_member` 与权限感知所需的 `my_chat_member`）。
- **存量 Bot 同步**：在 `accounts.meta_json` 记录 `webhook_updates_version`（当前值 `2`）；低于当前版本时，控制台在概览与设置页显示黄色提示引导点击「Re-register webhook」，同时提供 `telegram:webhooks:sync` CLI 命令一键批量同步所有启用 Bot。
- **扩展 `telegram.Client`**：新增 `GetChatMember`、`CopyMessage`、`ForwardMessage`、`DeleteMessage`，以及 Phase 2 媒体中转用的 multipart `SendMediaStream`（仅用于 `reupload_media` 模式）。保持禁止 3xx 重定向与 1 MiB Webhook 请求体上限。
- **分级主动节流 `Pacer`**：
  - Bot 私聊：`≥ 1s / (executor_account_id, dest_chat_id)`
  - Bot 群 / 频道：`≥ 3s / (executor_account_id, dest_chat_id)`（贴合 Telegram 20 msg/min 群限速）
  - Personal 账号：`≥ 2s / (executor_account_id, dest_chat_id)` + 单账号每分钟写操作总上限（默认 15 次/分钟）
  - 维持既有无队头阻塞 SQL 跳过与 `429 / FloodWait` 退避重排机制。

### 5.2 Phase 2：Personal MTProto 运行时（`gotd/td`）与按需媒体中转

1. **纯 Go 协议栈**：引入 `github.com/gotd/td`，零 CGO 保持 Alpine 轻量镜像；全局 `TELEGRAM_API_ID` 与 `TELEGRAM_API_HASH` 通过 Fly Secrets 注入（未配置时控制台禁用 Personal 接入入口并清晰提示）。
2. **安全登录交接（杜绝 `AUTH_KEY_DUPLICATED`）**：
   - Web 端启动临时登录协程（优先 QR 扫码并支持 30 秒自动刷新 Token，备选手机号 + 验证码 + 2FA），临时会话绑定 `owner_user_id` 与 5 分钟 TTL。
   - 认证成功后：**先加密保存 Session 到 `accounts.session_encrypted`（此时 `status='connecting'` 保持未就绪）→ 完整 `Close()` 并等待临时 `gotd` 客户端彻底断开 → 再将 `status` 置为 `ready`**，随后由 `telegram:mtproto` 独占拉起长连接。
3. **常驻进程 `telegram:mtproto`**（加入 [deploy/supervisord.conf](file:///home/antigravity/eslizn/telegram/deploy/supervisord.conf)）：
   - 单机租约防重复启动；每 5 秒 reconcile 数据库活跃 Personal 账号并维护对应连接与 `updates.Manager`（pts/qts 断线补拉）。
   - 对话/频道同步写入 `account_targets`（默认 `managed=false`）。
   - 收到新消息后构造统一 `plugins.Event` 经 `Plan(...)` 写入 `delivery_tasks`：
     - `executor_account_id` 为 Bot 且为文本/链接：`telegram:work` 直接发送，Personal 零写操作。
     - `executor_account_id` 为 Bot 且 `action_type == reupload_media`：**受控流式媒体中转**——由具备 `gotd` 连接的 `telegram:mtproto` 消费该任务（严格单并发信号量 = 1）：先校验原消息非 `has_protected_content` 且文件体积 ≤ `MEDIA_BRIDGE_MAX_MB`（默认 `20` MB，硬顶 `50` MB；为 `0` 则禁用），通过 `gotd` 流式下载到临时文件（`defer os.Remove` 立即清理，绝不落库），调用目标 Bot 的 Bot API 上传发送后立即删除临时文件并更新任务终态。
     - `executor_account_id` 为 Personal：仅在 `account.WriteEnabled == true` 时由 `telegram:mtproto` 执行发送并施加个人号保守节流。

---

## 6. `panel/` 壳层扩展与控制台信息架构

为避免 Phase 1 临时侵入壳层，明确 [panel/panel.go](file:///home/antigravity/eslizn/telegram/panel/panel.go) 的最小增量改动：
1. **账号切换器**：`BotSwitcher` 泛化为 `AccountSwitcher`（保留 `AccountOption{ID, Kind, Username, DisplayName, Enabled, ReadOnly, Status}`），URL 参数升级为 `?account=<id>`，旧 `?bot=<id>` 自动兼容重定向。
2. **动态导航页面选项**：为 `ViewPage` 增加可选配置（如 `ViewPageWithOptions`）：
   - `Scoped bool`：仅在选中账号时显示。
   - `Visible func(*web.Request) bool`：按当前账号能力动态显隐（例如 `Members` 页仅对 `bot` 账号可见）。
   - `Badge func(*web.Request) string`：动态显示导航徽标（如目标数、Webhook 升级提示或 `Partial` 标记）。
3. **控制台路由结构**：
   - 全局：`/`（Dashboard）、`/accounts`（全部账号 Tab 列表 + 注册 Bot / 连接 Personal；`/bots` 兼容重定向至 `/accounts`）。
   - 账号工作台（`?account=<id>`）：`account_overview` → `account_targets`（群/频道/私聊表格、筛选、纳管开关、权限同步）→ `account_members`（Bot 私聊白名单）→ `plugin_<key>`（账号级插件页：支持账号默认配置或目标绑定汇总）→ `target_plugin`（`?account=<id>&target=<tid>&plugin=<key>` 单目标配置页）→ `account_settings`。

---

## 7. 分阶段实施任务与验收门槛

### Phase 1（抽象底座 + 动态 Schema + Bot 管群/频道 + 3 插件）

1. **迁移与模型**：新增前向迁移创建 `accounts`、`account_members`、`account_targets`、`plugin_bindings`、`delivery_tasks`、`plugin_schedules`、`relay_fingerprints`，纯 SQL 无损迁入存量数据；更新 `models/` 与 factories。
2. **能力与 Schema 引擎**：新增 `capabilities/`、`schemaform/`（含 `FieldRepeater`、条件显隐、防篡改校验）与 `plugins/` 注册表。
3. **3 个内置插件**：迁移 `file_reply`（增群触发门槛），新增 `message_relay`（多路由、防环、执行通道与媒体策略配置），新增 `chat_guard`（多条关键词回复、欢迎消息、≥15m 定时公告、权限驱动字段禁用）。
4. **Bot 传输层与调度器**：更新 `telegram.Client`、`SetWebhook` `allowed_updates` + `telegram:webhooks:sync`、分级 `Pacer`、`delivery_tasks` 统一投递器与 `schedule:work` 定时公告扫描。
5. **Panel 壳层与前端**：`panel` 升级 `AccountSwitcher` + `Visible`/`Badge`；新增 `Panel/Accounts.tsx`、`Panel/AccountTargets.tsx`、`Panel/PluginConfig.tsx`（通用 Filament 动态表单 + `Repeater` 渲染器）。
6. **Phase 1 验收测试**：
   - 存量数据前向迁移完整性测试 + 既有全部 35 个回归测试绿灯（适配路由兼容）。
   - 目标自动发现与 `my_chat_member`/`chat_member` 权限更新、Bot 非管理员下 `chat_guard` 删帖字段自动禁用且服务端拒绝绕过。
   - `file_reply` 群触发门槛与 `inherit`/`override`/`disabled` 完整覆盖语义、`message_relay` 防自环与防互转死循环、跨租户 picker ID 越权拒绝、群/频道 3 秒分级节流。

### Phase 2（Personal MTProto + 按需媒体中转）

1. **MTProto 适配层**：引入 `gotd/td`、加密 Session 存储、Web QR（30s 自动刷新）/ 短信 / 2FA 登录流（`Close()` 后再置 `ready` 交接）。
2. **运行时与部署**：新增 `telegram:mtproto` 接入 [deploy/supervisord.conf](file:///home/antigravity/eslizn/telegram/deploy/supervisord.conf)、对话同步、单机租约与个人号保守节流；在 Fly.io 文档注明 512 MB 推荐 ≤ 5 个活跃个人号及 `MEDIA_BRIDGE_MAX_MB` 配置。
3. **Personal 读 + Bot 写全链路**：验证默认只读安全模式、`text_and_link` 零搬运代发、`reupload_media` 受控流式临时中转（含超限拒收与 `has_protected_content` 硬拒绝）、显式开启 `write_enabled` 后动态解锁直发能力。
