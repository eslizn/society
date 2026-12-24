# ADR-0006：100% Harness 兼容的纯 Go SDUI 架构与三路复用 Web 入口

- **状态**：Accepted
- **日期**：2026-12-24
- **关联文档**：[docs/protocol-and-bridge.md](../protocol-and-bridge.md)、[docs/architecture.md](../architecture.md)、[docs/plugin-goja.md](../plugin-goja.md)

---

## 背景与问题

Society v2 需要一个现代、高密度、支持多账号状态监控、扫码/OAuth 登录、能力矩阵检视、消息/发布测试台、Bridge 节点监控与 Goja 插件在线编辑的 Web 控制面板。

如果采用传统前后端分离 SPA（React/Vue + Vite + Node.js 工具链），会面临四大痛点：
1. **构建链沉重**：Go 仓库被迫引入 `node_modules`、npm 锁文件与双构建流水线，影响开源贡献与跨平台单二进制发布。
2. **插件无法动态扩展 UI**：Go 内置插件与 Goja 运行时脚本很难向预编译的 SPA 前端动态注入页面、仪表盘卡片、配置表单与交互按钮。
3. **表单与 Schema 重复维护**：每新增一个平台 Provider 或 `ExtraSchemas` 字段，都需要同时手改后端校验与前端表单组件。
4. **生态割裂**：`github.com/eslizn/harness` 已经沉淀了一套成熟的纯 Go Server-Driven UI（SDUI）组件 AST、TailAdmin v4 / Alpine.js v3 / HTMX 2 渲染器、纯 Go SVG 图表引擎与 Argos `ConfigSchema` 表单编译器，另起炉灶将造成重复建设。

---

## 决策

1. **100% AST 兼容 `eslizn/harness` `core/seam/ui`**：
   - `core/seam/ui/`（0 第三方依赖）与 `eslizn/harness/core/seam/ui` 保持 100% 组件 AST、枚举 `Kind`、注册表协议与交互语义兼容：
     - 完整支持布局导航（`grid`/`card`/`tabs`/`stepper`/`empty_state` 等）、指标数据展示（`stat_metric`/`badge`/`alert`/`data_table`/`descriptions` 等）、纯 Go SVG 图表（`line_chart`/`bar_chart`/`pie_chart`/`radial_chart`/`radar_chart`）、表单控件（含 `ConfigSchema` 自动编译与 `***` 敏感字段掩码）、弹窗/抽屉/媒体组件、专用视图（`chat_workspace`/`timeline`/`code_block`/`diff_viewer`/`dag_graph`）及逃生舱（`html_fragment`/`sandbox_island`）。
     - 完整支持 `PageSpec`、`SlotEntry`、`ActionHandler`、`ActionResponse`（`replace`/`modal`/`drawer`/`toast`/`reload`）与 `DeclarativePluginManifest`，并接入 `core/scope` 实现插件卸载时页面与插槽的 LIFO 自动回收。
2. **面向 IM 与社媒的增量组件扩展**：
   - 在完全保持既有 AST 前向/后向兼容的前提下，增量补充社交运营高频组件（如双层能力徽章条与禁用原因提示、分步扫码/OAuth/2FA 认证流程卡片、多平台内容发布预览与 `ExtraSchemas` 动态高级选项表单、事件游标实时监视器）。
3. **零外部依赖渲染与三路复用 `MuxServerTransport`（`plugin/ui/web`）**：
   - `plugin/ui/web/` 归属零第三方依赖的 `plugin/` 根模块，使用纯 Go 模板 + 内嵌轻量静态资源输出 TailAdmin v4 / Alpine.js v3 / HTMX 2 页面；
   - 借助 Argos `MuxServerTransport` 在单一监听端口同时提供：
     1. Web SDUI 控制面板（`/`、`/ui/*`、`/assets/*`）；
     2. 动态 Scope 路由（`/webhooks/{provider}/{account}`、`/media/signed/{token}`）；
     3. Argos ConnectRPC / gRPC / HTTP-JSON 与可选 MCP 端点。

---

## 备选方案与权衡

- **备选 A：独立 React / Next.js 前端 + `embed.FS` 打包** —— UI 自由度高，但引入 Node 工具链与前后端双倍维护成本，且 Goja 插件难以在运行时无缝挂载一致风格的表单与组件。**已否决**。
- **备选 B：设计一套 Society 专属的全新 SDUI JSON 协议** —— 与 `eslizn/harness` 割裂，无法复用已有 TailAdmin 组件渲染器、纯 Go SVG 图表引擎与插件声明式 Manifest 经验。**已否决**。

---

## 影响与约束

- **正面**：全仓纯 Go 构建零 Node 依赖；内置 Go 插件与 Goja 插件均可用极少声明式代码挂载原生风格管理界面；新增 Provider 只需声明 `ConfigSchema` 与 `ExtraSchemas` 即可自动获得完整的账号配置与发布表单；与 `eslizn/harness` 保持双向组件复用能力。
- **约束**：新增 SDUI 扩展组件必须严格遵循 Harness 的 `Node{Kind, Props, Children}` 编码风格与多语言 `i18n.Text` 约定，且 `html_fragment`/`sandbox_island` 逃生舱对 Goja 插件需受安全净化或沙箱 iframe 约束，防止 XSS。
