# Goja 脚本沙箱与插件模型（Plugin & Goja Sandbox）

Society v2 同时支持 **Go 原生内置插件**（编译期静态装配）与 **Goja JavaScript 运行时插件**（运行期热加载/热更新）。两者共享同一套 `core/scope` 可逆生命周期与 `core/event` 总线/Waterfall 拦截体系，使开发者既能用 Go 编写高性能核心模块，也能通过 Web 管理台或 API 即时编排自动化规则、消息过滤、控制面板扩展与轻量自定义 Provider。

---

## 1. 统一插件基底：Go 插件与 Goja 插件共享原语

| 共享原语 | 所在包 | 行为保证 |
|---|---|---|
| **可逆作用域（`Scope`）** | `core/scope` | 每个插件启动时获得独立子 `Scope`；卸载、禁用或热更新时按 **LIFO（后进先出）** 自动撤销所有事件监听、Waterfall 钩子、SDUI 页面/插槽、Cron 任务、Webhook 路由与自定义 Provider，确保零状态残留。 |
| **事件总线与 Waterfall** | `core/event` | 事件通知采用异步发布/订阅；写操作拦截采用同步 Waterfall 链（按优先级依次放行、改写或中止）。 |
| **重入保护（`ReentrancyGuard`）** | `core/event` | 跨插件与跨事件调用自动透传 `pluginID` 访问集合与深度计数（`maxDepth = 4`），阻断环形触发。 |
| **SDUI Registry** | `core/seam/ui` | 插件可通过声明式 Manifest 或处理函数向侧边栏导航与命名插槽（Slot）挂载纯 Go SDUI 组件。 |
| **隔离存储与调度** | `core/seam/storage`、`core/seam/scheduler` | 提供按 `plugin_id` 物理/前缀隔离的 KV 存储与 Cron 调度绑定。 |

---

## 2. Goja 插件的 5 大核心能力

在独立模块 `plugin/script/goja/`（唯一依赖 `github.com/dop251/goja`）中，脚本通过标准模块入口导出配置与注册回调，最多可启用 5 类能力：

### 2.1 事件自动化（Event Automation）
- 订阅 `message.received`、`account.ready`、`comment.created`、`publication.completed` 等主题事件。
- 在异步 Actor 队列中执行业务逻辑（例如关键词自动回复、跨平台转发、消息归档、告警通知）。

### 2.2 Waterfall 拦截（Waterfall Interception）
- 通过 `ctx.hooks.waterfall(...)` 挂载同步拦截钩子（`hook.inbound.message`、`hook.outbound.send_message`、`hook.outbound.publish`、`hook.outbound.reply_comment`）。
- 可执行敏感词检测、自动追加签名/免责声明、内容脱敏改写，或直接拒绝本次发送并返回结构化提示。
- **严格约束**：Waterfall 钩子执行路径**禁止发起任何外部网络 I/O（禁止调用 `ctx.http.fetch`）**，且受更严格的 CPU 超时上限保护，避免拖慢主发送链路。

### 2.3 声明式 Harness 兼容 SDUI 挂载
- 通过 `ctx.ui.mount(...)` / `ctx.ui.registerPage(...)` / `ctx.ui.registerSlot(...)` 与 `ctx.ui.onAction(...)` 挂载独立页面或向现有页面插槽注入组件（使用与 `eslizn/harness` 100% 兼容的 SDUI JSON AST，如 `card`、`stat_metric`、`data_table`、`form`、`badge`、`line_chart` 等）。
- 当用户在 Web 端点击按钮或提交表单时，HTMX POST 触发对应 Goja `ActionHandler`，返回标准 `ActionResponse`（`replace` / `modal` / `drawer` / `toast` / `reload`）。

### 2.4 Cron 定时任务 + 隔离 KV 存储
- 通过 `ctx.scheduler.cron(expr, fn)` / `ctx.scheduler.schedule(expr, fn)` / `ctx.scheduler.after(ms, fn)`（别名 `ctx.cron`）注册定时或延迟任务（例如每日早报定时发布、定时巡检账号健康、定期汇总互动指标）。
- 通过 `ctx.kv.get / set / delete / list` 访问仅属于本 `plugin_id` 命名空间的持久化 KV 存储（受单插件键数量与值大小配额约束）。

### 2.5 自定义轻量 Provider（`goja.<plugin_id>`）
- 适合快速对接 Webhook 型机器人或私有 HTTP 平台（如企业微信群机器人、钉钉/飞书自定义机器人、内部工单系统）。
- 脚本通过 `ctx.providers.register({ id, capabilities, configSchema, createDriver })`（别名 `ctx.provider`）注册标准 `ProviderFactory`，自动获得账号管理、写开关、冷却护栏、能力矩阵与 SDUI 配置表单支持。

---

## 3. 并发模型、安全护栏与热更新机制

Goja 的 `*goja.Runtime` **非并发安全（Single-threaded VM）**。Society v2 通过严格的隔离架构将其包装为高可靠、可并发测试的运行时：

```mermaid
flowchart TD
    BUS["core/event EventBus"] -->|投递事件| Q["Bounded Async Actor Queue<br/>(有界队列 + 满载背压/丢弃策略)"]
    Q --> VM_MAIN["Plugin Main Actor VM<br/>(单线程串行执行事件/Cron/UI Action)"]

    WF["core/event Waterfall Hook"] -->|"同步快速路径<br/>(禁止外部 HTTP I/O)"| VM_WF["Dedicated Waterfall VM / 锁保护短执行"]

    DRV1["AccountDriver #1 (goja.mybot)"] --> VM_D1["Isolated Per-AccountDriver VM #1"]
    DRV2["AccountDriver #2 (goja.mybot)"] --> VM_D2["Isolated Per-AccountDriver VM #2"]

    GUARD["ReentrancyGuard<br/>(pluginID set + maxDepth=4)"] -.-> BUS
    TIMER["Watchdog Timer<br/>(vm.Interrupt 硬超时中断)"] -.-> VM_MAIN
    TIMER -.-> VM_WF
    TIMER -.-> VM_D1
    RING["64-line Console Ring Buffer"] -.-> VM_MAIN
```

### 3.1 关键并发与稳定性保障

1. **有界异步事件 Actor 队列**：
   - 每个 Goja 插件拥有独立的单协程 Actor 循环与有界事件通道（默认容量如 `256`）。
   - 队列满时按策略丢弃最旧/最新事件并记录指标与控制台告警，绝不阻塞 `core/event` 主总线或其他插件。
2. **重入保护（`ReentrancyGuard`）**：
   - 当插件 `A` 响应事件并调用 `accounts.sendMessage(...)` 时，新产生的派生事件/Waterfall 上下文会记录 `visited = {A}` 且 `depth = depth + 1`。
   - 若再次命中已在 `visited` 集合中的 `pluginID`，或 `depth > 4`（`maxDepth = 4`），引擎立即阻断并记录告警，彻底消除“回复触发回复”与多插件环路死循环。
3. **Waterfall 禁止外部 I/O**：
   - Waterfall 钩子运行的受限环境不注入 `http` 宿主对象，仅保留纯计算、字符串/正则处理、只读内存配置与受控 KV 读操作，确保拦截延迟稳定在毫秒级。
4. **自定义 Provider 每实例独立 VM（Per-AccountDriver Isolated VM）**：
   - 由 `goja.<plugin_id>` 创建的每一个 `AccountDriver` 实例拥有自己独立的 `*goja.Runtime` 与串行调度器，彼此状态完全隔离，互不抢锁，一个账号的异常或重载不会影响同一 Provider 下的其他账号。
5. **`TestScope` 预验证与原子切换（Atomic Swap）**：
   - 保存或更新插件代码时，先在隔离的临时 **`TestScope`** 中执行语法编译、Manifest 权限校验与顶层注册试运行（Dry-run / Shadow Init），不污染生产注册表与真实账号；
   - 只有 `TestScope` 完全通过后，才销毁旧生产 `Scope`（LIFO 自动清理旧钩子/路由/页面/Cron）并原子切换激活新实例；校验失败则原版本保持不受影响并返回精确行号错误。
6. **`vm.Interrupt` 强超时中断**：
   - 每次进入 Goja 执行均受基于 `context.WithTimeout` 的看门狗监控，一旦脚本出现死循环或超出预算（如单次事件处理默认 `5s`、Waterfall 默认 `200ms`），立即调用 `vm.Interrupt(ErrExecutionTimeout)` 强制终止并回收栈帧。
7. **64 行控制台环形缓冲区（Console Ring Buffer）**：
   - 注入受控 `console.log / warn / error`，每个插件维护固定容量的 **64 行环形日志缓冲区**，可通过 `PluginService.GetPluginLogs` 与 Web 插件编辑器实时查看，避免日志刷屏导致内存泄漏。

---

## 4. 声明式权限清单与网络安全（Permission Manifest & SSRF 防护）

Goja 插件遵循**最小权限原则（Least Privilege）**：任何未在插件 Manifest 中显式声明的能力，其宿主绑定对象根本不会注入到 JS 全局作用域中。

### 4.1 权限列表

| 权限标识 | 简写别名（Goja Manifest） | 授权能力 |
|---|---|---|
| `read_events` | `events` | 订阅平台事件（只读观察） |
| `send_messages` | `accounts:write`（组合） | 发送/回复消息（仍受账号级 `WriteEnabled` 与冷却护栏约束） |
| `publish_content` | `accounts:write`（组合） | 发布内容/草稿/排程（受写开关与冷却护栏约束） |
| `engage` | `accounts:write`（组合） | 回复评论与互动操作（受写开关与冷却护栏约束） |
| `manage_accounts` | `accounts:read` | 读取/管理账号信息 |
| `access_media` | — | 访问与处理媒体资源 |
| `kv_storage` | `kv` | 读写本插件命名空间下的隔离 KV 存储 |
| `http_outbound` | `http` | 发起受限外网 HTTP 请求（必须同时声明 `allowed_hosts` 域名白名单） |
| `hooks` | — | 注册同步 Waterfall 拦截钩子（禁止外部 I/O） |
| `ui` | — | 挂载 SDUI 页面、Slot 组件与 Action 处理函数 |
| `cron` | — | 注册定时与延迟调度任务 |
| `provider` | — | 注册 `goja.<plugin_id>` 自定义轻量 Provider 与 Webhook 入站处理 |

> 组合简写别名 `accounts:write` 会展开为 `send_messages` + `publish_content` + `engage`。

### 4.2 HTTP 出站 SSRF 防护与域名白名单

开启 `http_outbound`（别名 `http`）权限时，宿主 `ctx.http.fetch` 强制经过安全 `DialContext` 校验：

1. **域名白名单强制匹配（Domain Allowlist）**：请求的 Host 必须精确匹配或通配匹配 Manifest 中声明的 `allowed_hosts`（严禁全局 `*` 通配，除非管理员显式覆盖策略）；重定向（3xx）后的目标域名同样重新执行白名单校验。
2. **DNS 解析后 IP 黑名单（防 DNS Rebinding & SSRF）**：在真实建连前解析目标 IP，一律阻断环回地址（`127.0.0.0/8`、`::1`）、RFC1918 私网段（`10.0.0.0/8`、`172.16.0.0/12`、`192.168.0.0/16`）、链路本地与云厂商元数据地址（`169.254.0.0/16`、`fe80::/10`、`fc00::/7`）。
3. **响应体上限与超时**：强制限制单次请求超时与最大响应体积，杜绝内存耗尽。

---

## 5. 插件脚本示例

```javascript
// manifest:
// {
//   "id": "welcome-bot",
//   "permissions": ["read_events", "send_messages", "kv_storage", "ui"],
//   "allowed_hosts": []
// }

function apply(ctx) {
  // 1. 事件自动化（异步 Actor 队列执行，自动受 ReentrancyGuard 与 WriteEnabled 保护）
  ctx.events.on("message.received", function(ev) {
    if (ev.payload && ev.payload.text === "/ping") {
      var count = Number(ctx.kv.get("ping_count") || "0") + 1;
      ctx.kv.set("ping_count", String(count));
      ctx.accounts.sendMessage({
        account_id: ev.account_id,
        target_id: ev.target_id,
        idempotency_key: "pong:" + ev.event_id,
        kind: "text",
        text: "pong (#" + count + ")"
      });
    }
  });

  // 2. 挂载 Harness 兼容 SDUI 卡片到仪表盘插槽
  ctx.ui.registerSlot("dashboard.widgets", {
    id: "welcome-bot-stat",
    order: 50,
    render: function() {
      return {
        kind: "stat_metric",
        label: "Ping 响应次数",
        value: ctx.kv.get("ping_count") || "0"
      };
    }
  });
}
```
