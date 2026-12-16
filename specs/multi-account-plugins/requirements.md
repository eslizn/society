# Telegram 多账号、多目标与动态插件平台：需求规格

## 1. 背景与目标

当前系统已实现「多 Bot 私聊管理 + 静态源码注册模块（`file_reply`）」闭环。本规格定义向 **多接入身份（Bot / Personal 个人账号）× 多聊天目标（Private / Group / Channel）× 能力驱动动态插件** 演进的完整需求与分阶段边界。

核心原则：
1. **接入身份与作用目标分离**：`Bot` 与 `Personal` 是可认证、可运行的「接入账号（Account）」；`Private`、`Group / Supergroup`、`Channel` 是挂载在账号下的「纳管目标（Target / Chat）」。
2. **混合接入与最小权限**：优先通过 Bot 接入其所在的群/频道；同时支持通过 Personal 个人账号接入无法添加 Bot 的群/频道/私聊。Personal 账号默认运行在**只读安全模式**，仅监听/同步或委托同所有者的 Bot 代发（Personal 读 + Bot 写），显式确认后才解锁主动发送与治理能力。
3. **能力驱动的动态配置**：插件为编译期内置 Go 插件，自声明适用作用域、账号/目标范围、所需能力（Capabilities）与配置 Schema；控制台根据当前对象实际能力实时判定支持程度（`full` / `partial` / `unsupported`）并动态渲染配置表单与降级提示，同时为复杂插件保留自定义页面逃生舱。
4. **平滑前向演进**：所有既有 Bot、白名单成员、模块配置与未终态待发任务必须通过前向迁移无损保留，不破坏既有 `file_reply` 行为与隔离约束。

## 2. 角色与核心对象

- **Web 所有者（Owner）**：登录控制台管理自己的接入账号、纳管目标、插件绑定与权限护栏；严格按 `owner_user_id` 隔离，禁止跨用户读取或操作。
- **接入账号（Account）**：
  - `bot`：通过 Bot Token 接入官方 Bot API（HTTPS + Webhook），支持私聊、入群的 Group/Supergroup、任管理员的 Channel。
  - `personal`：通过 MTProto 客户端协议接入个人 Telegram 账号（QR 扫码或手机号验证码 + 可选 2FA），维护加密 Session 与长连接；具备显式 `write_enabled` 开关（默认关闭）。
- **纳管目标（Target / Chat）**：归属某接入账号的私聊会话、群组或频道，记录 Telegram Chat ID、类型、标题/用户名、当前账号在该目标的角色与实时权限（如 `is_admin`、`can_post_messages`、`can_delete_messages`、`can_restrict_members`、`has_protected_content`）以及纳入管理状态。
- **内置插件（Plugin）**：编译进单二进制的 Go 功能模块，定义稳定的 `key`、版本、允许作用域（`account` / `target`）、适用矩阵、动态 Schema 生成器、服务端校验器与事件/动作处理器。

## 3. 验收需求

### M1 多账号管理与生命周期隔离

- Web 用户应能登记、启停、查看与删除自己的 `bot` 账号与 `personal` 账号；同一 `(kind, telegram_id)` 全局唯一，禁止重复登记或越权接管。
- Bot 账号的注册、Token 轮换、Webhook 同步与删除行为应完全兼容现有流程；Webhook 订阅升级时，存量 Bot 应能提示并在控制台或 CLI 一键同步。
- Personal 账号登录应支持 Web 交互式认证（推荐 QR 扫码自动刷新，备选手机号 + 验证码 + 2FA）；临时登录态严格绑定 `owner_user_id` 并设 5 分钟自动过期；凭据与 MTProto Session 加密落盘，绝不明文落库、回显或进入日志。
- Personal 账号新建时默认处于**只读安全模式**（`write_enabled = false`）。用户在账号设置中通过带风险提示的二次确认后，方可开启或随时关闭主动发送/治理权限；关闭或停用账号时应立即取消受影响的待发写任务。

### M2 目标发现、权限同步与成员白名单

- 对于 Bot 账号：当 Bot 被拉入/移出群或频道、权限变更（`my_chat_member`）或收到群/频道事件时，系统应自动发现并更新对应的 Target 记录与管理员权限；控制台同时提供手动刷新/按 Chat ID 或 `@username` 同步目标信息的能力。
- 对于 Personal 账号：连接成功后应同步账号已加入的 Channel、Group 与必要私聊列表，并可按类型筛选、搜索与选择纳管（仅已纳管的目标触发插件，防止全量会话误触发）。
- Bot 私聊白名单（`account_members`）继续生效；群/频道级治理或转发类插件使用目标自身的纳管状态与规则过滤，不强绑私聊白名单。

### M3 能力矩阵与支持度判定

- 系统应为任意 `(Account, Target)` 上下文计算实时 `CapabilitySet`（涵盖运行时协议能力、目标类型、账号读写开关、目标实际管理员权限、受保护内容标记、服务端媒体中转开关，以及同所有者是否存在可用的代发 Bot）。
- 每个插件必须对给定上下文返回明确的支持级别：
  - `full`：所需能力全部满足，全部配置项可用。
  - `partial`：核心能力满足但部分能力受限，返回面向用户的降级说明，并对受限字段或选项标记禁用原因（例如 Personal 只读模式下禁用直发并引导选 Bot 代发；Bot 非群管理员时禁用删消息选项；服务端关闭媒体中转或源频道受保护时禁用媒体重传选项）。
  - `unsupported`：缺少必需能力，插件在工作台可见但不可启用，并清晰展示缺少的条件（不出现无效保存或运行时静默失败）。

### M4 动态配置 Schema、Repeater 与逃生舱

- 后端插件应通过统一 `FormSchema` 声明配置区块、字段类型（`toggle`、`text`、`textarea`、`number`、`select`、`multi_select`、`checkbox_cards`、`tags`、`target_picker`、`account_picker` 及非嵌套结构化列表 `repeater`）、默认值、条件显隐（`visible_when`）、字段/选项级禁用原因与校验规则。
- 控制台前端应提供统一的 Filament 风格动态表单页（`SchemaForm`），直接按后端下发的 `FormSchema` 与支持度元信息渲染配置，无需为常规新插件新增前端页面。
- 服务端保存配置时必须基于同一份 Schema 与当前能力集执行严格校验：未知字段、超出条目上限、越权提交受限字段或禁用选项、指向非本人账号/目标的引用一律拒绝且不覆盖旧配置。
- 当极少数插件需要复杂自定义交互时，注册表允许声明 `CustomComponent` 覆盖默认渲染页，但仍复用统一的能力评估、存储、事务与取消语义。

### M5 插件作用域与覆盖语义

- 插件自声明允许的配置作用域（`ScopeAccount` / `ScopeTarget`）：
  - **账号默认 + 目标覆盖类（如 `file_reply`）**：可在账号工作台配置默认值，并可在单目标下选择 `inherit`（继承账号默认）、`override`（持有完整独立配置，首次切换时从账号默认克隆初始值，不做字段级深合并）或 `disabled`（仅在该目标禁用）。
  - **目标绑定类（如 `message_relay`、`chat_guard`）**：按具体 Target 独立绑定与配置；在账号工作台的对应插件页中汇总展示各目标的配置与支持度状态，并提供一键跳转至目标配置页的入口。
- 修改配置或禁用插件/目标时，应在同一事务内取消该作用域下尚未发出的 `pending` 交付任务。

### M6 控制台信息架构（账号主切换器）

- 侧栏顶部切换器升级为「账号切换器」，列出当前用户的全部 Bot 与 Personal 账号，展示账号类型徽标（`Bot` / `Personal`）、只读标记（如适用）与在线/启停状态点；URL 参数使用 `?account=<id>`（并兼容旧链接 `?bot=<id>` 自动跳转）。
- 选中账号后，工作台导航按账号能力动态渲染：`Overview`（概览与能力摘要）→ `Targets`（私聊/群/频道目标管理）→ `Members`（仅 Bot 账号展示，管理私聊白名单）→ 各已注册插件页（导航支持动态状态徽标）→ `Settings`（凭据/Webhook 或 Session/只读护栏/删除）。
- 全部写操作沿用 Filament 浮动通知、确认弹窗与局部重拉（`preserveScroll` + `only`）。

### M7 首批内置插件验收场景

1. **`file_reply`（文件原生回发，作用域：账号默认 + 目标覆盖）**
   - 迁移至动态 Schema 引擎，原有 Bot 私聊行为与 R4/R5 语义 100% 保持不变（不下载文件正文）。
   - 扩展至 Group 时，增加群聊触发门槛选项（默认仅允许白名单成员、群管理员或回复 Bot 触发，防止全群陌生人刷屏）；扩展至 Channel 时需具备 `WriteMedia` 权限。
2. **`message_relay`（消息路由与转发，作用域：目标级绑定，支持多条路由规则）**
   - 支持配置多条路由规则（`repeater`），按媒体类型、关键词过滤消息并路由到指定目标（频道/群/私聊）。
   - 支持按需选择执行通道与媒体处理策略：
     - **同账号直发（`direct`）**：零搬运调用 Bot `copyMessage`/`forwardMessage` 或 Personal MTProto `forwardMessages`（需源账号具备写权限与目标访问权限）。
     - **委托 Bot 代发（`relay_bot`，适配 Personal 只读监听 + Bot 投递）**：可按需选择媒体策略：
       - `text_and_link`（默认，零正文搬运）：代发文本/说明摘要与可核验的公开频道 `t.me` 链接；
       - `reupload_media`（按需开启，Phase 2）：流式拉取受限大小的媒体并通过 Bot API 重传，受服务端单文件上限（`MEDIA_BRIDGE_MAX_MB`，硬顶 50 MB）与并发上限约束，不落盘持久化；若源内容为 `has_protected_content` 或服务端关闭中转，则强制禁用该选项并提示原因；
       - `skip_media`：仅代发纯文本消息。
   - 禁止形成转发死循环（配置校验拒绝源目标等于目的目标，运行时对已转发产出的消息做短期防回环去重）。
3. **`chat_guard`（群/频道轻量治理，作用域：目标级绑定，私聊为 `unsupported`）**
   - 支持多条关键词回复规则（`repeater`：关键词、匹配方式、回复内容、可选触发后删除原消息）、入群欢迎消息（Group/Supergroup，支持大群 `chat_member` 事件）与定时公告消息（最小调度间隔 ≥ 15 分钟，支持明确时区）。
   - 根据账号在目标中的真实权限动态启停字段：无发帖/发消息权限时不可启用回复与公告；无 `can_delete_messages` 时「触发后删除原消息」自动置灰并提示需授予删帖权限。

### M8 可靠性、防风控与部署边界

- 延续既有核心不变量：持久收件箱去重、原子认领、未确认发送标记 `delivery_unknown` 永不自动补发、单账号待发积压上限、显式 `429 / FloodWait` 退避。
- 主动节流按会话类型分级：Bot 私聊 `≥ 1s/chat`、Bot 群/频道 `≥ 3s/chat`（对齐 Telegram 20 msg/min 群限速）、Personal 账号 `≥ 2s/chat` 且受账号级每分钟写入预算约束。
- Personal 账号在单机内受严格单实例租约保护，登录交接时必须确保临时客户端彻底断开再由常驻进程接管，防止 `AUTH_KEY_DUPLICATED`。
- 单机 Fly.io（512 MB 起步，建议单机活跃 Personal 账号 ≤ 5 个；更多账号或开启媒体中转时可平滑升至 1 GB）继续通过 `supervisord` 托管：Web + 投递 Worker + 调度器 +（Phase 2）MTProto 运行时。

## 4. 分阶段范围与暂不做项

- **Phase 1（优先交付）**：前向迁移底座（`accounts` / `account_members` / `account_targets` / `plugin_bindings` / `delivery_tasks` / `plugin_schedules`）、能力矩阵引擎、含 `Repeater` 的动态 `SchemaForm` 渲染与校验、`panel` 动态可见性与徽标扩展、Bot 群/频道发现与权限同步（含 `allowed_updates` 升级同步）、控制台账号工作台升级、`file_reply` 迁移 + `message_relay`（Phase 1 完成 Bot 直发与文本/链接代发）+ `chat_guard`。
- **Phase 2（随后接入）**：纯 Go `gotd/td` MTProto 客户端、加密 Session 存储、Web 交互式 QR/短信/2FA 登录（含安全交接）、`telegram:mtproto` 常驻运行进程、Personal 对话同步、只读安全模式与 `message_relay` 的 Personal 读 + Bot 写（含按需流式媒体中转 `reupload_media`）。
- **暂不做**：运行时热插拔第三方二进制/WASM 插件、多用户协作共享同一账号、全量历史聊天记录持久化检索、永久媒体文件存储/转码/浏览器直链、绕过 `has_protected_content` 保护限制、多机分布式 MTProto 分片集群。
