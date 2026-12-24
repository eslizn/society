# ADR-0004：Goja 脚本沙箱、有界 Actor 队列与重入保护

- **状态**：Accepted
- **日期**：2026-12-24
- **关联文档**：[docs/plugin-goja.md](../plugin-goja.md)、[docs/architecture.md](../architecture.md)

---

## 背景与问题

社交自动化与运营中台高度依赖快速迭代的业务规则（关键词自动回复、敏感词拦截、定时早报发布、自定义控制面板卡片以及对接内部 Webhook 机器人）。如果每次微小改动都需要修改 Go 代码并重新编译发布二进制，运维与迭代成本过高。

引入嵌入式 JavaScript 引擎 `github.com/dop251/goja`（纯 Go、无 CGO）可以完美解决运行时可编程问题，但同时带来 5 个关键工程风险：

1. **单线程 VM 竞态风险**：`*goja.Runtime` 不是 goroutine 安全的，若多路事件与 HTTP/UI 请求并发调用同一 VM 将直接触发数据竞争（`go test -race` 崩溃）。
2. **慢脚本与死循环拖垮主链路**：同步拦截链（Waterfall）或死循环脚本可能阻塞消息发送与事件分发。
3. **重入死循环**：插件 A 监听消息后发送回复，回复触发新事件再次唤醒插件 A（或 A -> B -> A 互调），迅速耗尽资源并触发平台封号。
4. **热更新损坏生产状态**：保存有语法错误或运行时初始化异常的插件脚本时，若直接覆盖运行中实例，会导致已注册的钩子/页面/路由半残留或服务中断。
5. **沙箱越权与 SSRF**：恶意或缺陷脚本可能探测宿主机内网/云元数据接口或越权写账号。

---

## 决策

1. **独立子模块隔离依赖**：
   - 将 `github.com/dop251/goja` 严格隔离在 `plugin/script/goja/` 独立 `go.mod` 中，通过 `core/seam/script` 与内核解耦，并复用 `core/scope`（LIFO 可逆清理）与 `core/event`。
2. **有界异步 Actor 队列 + 单线程串行执行**：
   - 每个 Goja 插件实例由专属单协程 Actor 拥有其主 `*goja.Runtime`，事件通过有界队列投递（满载背压/丢弃并记录告警），彻底消除跨协程访问同一 VM 的数据竞争。
3. **Waterfall 禁止外部 I/O + `vm.Interrupt` 硬超时**：
   - 同步 Waterfall 钩子执行环境不注入 `http` 宿主对象，仅允许毫秒级纯计算与受控本地检查；
   - 所有脚本入口均挂载看门狗定时器，超时立即触发 `vm.Interrupt` 强行中止死循环。
4. **内核级 `ReentrancyGuard`（`pluginID` 集合 + `maxDepth = 4`）**：
   - 在 `core/event` 中通过 `context.Context` 透传已访问插件集合与调用深度，同时保护 Go 插件与 Goja 插件免受自触发与跨插件环路递归。
5. **自定义 Provider 每账号独立 VM（Per-AccountDriver Isolated VM）**：
   - 通过 `goja.<plugin_id>` 创建的每个 `AccountDriver` 实例拥有独立的 `*goja.Runtime` 与串行调度器，避免多账号相互阻塞或状态串扰。
6. **`TestScope` 预验证与原子切换 + 64 行日志环**：
   - 保存插件前先在隔离的 `TestScope` 中完成编译、Manifest 权限审查与试注册；只有全部通过才销毁旧 `Scope`（LIFO 回收）并原子切换至新实例；
   - 每个插件配固定 **64 行环形控制台缓冲区** 供 Web/RPC 查询，杜绝日志内存泄漏。
7. **声明式权限清单与出站 SSRF 防护**：
   - 8 项最小权限（`events`、`hooks`、`accounts:write`、`ui`、`kv`、`cron`、`http`、`provider`）按需注入全局绑定；
   - `http` 权限强制校验 `allowed_hosts` 域名白名单，并在拨号建连前拦截所有私网/环回/链路本地 IP（含 3xx 重定向重验）。

---

## 备选方案与权衡

- **备选 A：使用独立进程/Wasm（Wazero）作为唯一脚本运行时** —— 隔离更强但宿主对象绑定与调试门槛远高于纯 JS，且生态与运营脚本编写体验不及 Goja。**已否决**（未来可通过 `core/seam/script` 扩展其他运行时，当前首选 Goja）。
- **备选 B：使用全局互斥锁共享单个 Goja VM** —— 会导致多插件与多账号互相阻塞，且无法独立热重载。**已否决**。

---

## 影响与约束

- **正面**：纯 Go 单二进制无 CGO；`go test -race` 100% 通过；插件热更新安全可靠；Go 与 Goja 共享同一 `Scope` 与 `Event` 模型，学习成本极低。
- **约束**：Goja 运行时仅支持 ES5.1+ 与部分 ES6 特性（无完整 Node.js `fs`/`net` 生态），复杂重型平台协议应走 Remote Bridge（ADR-0003）而非塞进 Goja。
