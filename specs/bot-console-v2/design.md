# 管理台改版：设计（Bot 工作台与 Filament 式交互）

依据：[改版需求](requirements.md)。参考同类平台（grambot-panel、Steeper 等自托管多 Bot 面板）的通行布局：侧栏顶部 Bot 切换器，导航按当前 Bot 作用域分组，功能各成一页。

## 1. 信息架构与路由

全局页（不依赖选中 Bot）：

| Panel key | 路径 | 页面 | 内容 |
| --- | --- | --- | --- |
| （根） | `/` | Dashboard | 现有统计卡 |
| `bots` | `/bots` | Bots 列表 | 自己全部 Bot 概要行 + 注册新 Bot（Section 表单） |

单 Bot 工作台页（必须带 `?bot=<内部ID>`，导航分组标题为当前 Bot 的 `@username`）：

| Panel key | 页面 | 内容 |
| --- | --- | --- |
| `bot_overview` | 概览 | 身份信息、Webhook 地址/状态、启停头部动作、模块摘要（状态 + 跳转）、成员数与待投递数统计卡 |
| `bot_members` | 成员 | 白名单表格（Telegram ID、加入时间）、添加表单、行内移除（确认弹窗） |
| `module_<key>` | 每模块一页 | 如 `module_file_reply`：模块说明、enabled 开关、kinds 多选、silent 开关；注册表新增模块即自动生成导航项与页面 |
| `bot_settings` | 设置 | 替换 Token（密码框 + 说明）、Webhook 状态与「重新注册 Webhook」按钮 |

排序：组内概览 → 成员 → 各模块（注册表顺序）→ 设置。无 Bot 可用时，工作台导航项整体不渲染。

## 2. Bot 上下文与导航栏选择器

- **解析**：`admin` 包的 `currentBot(r)` 以 `?bot=` 取内部 ID，按 `owner_user_id` 收作用域查询。参数缺失时：名下有 Bot 则重定向到第一个 Bot 的概览页（内部 ID 升序），无 Bot 则重定向 `/bots`；参数存在但无效或非本人，返回 404（与现行越权语义一致）。
- **Panel 扩展（vendored）**：现有 `View` loader 只能返回组件与 props，无法表达重定向/404，为工作台页面新增 `ViewPage(key, label, icon, sort, botScoped, handle)` 注册与导出的 `Panel.Render(...)`，handle 自行完成上下文解析与渲染；`page` 结构增加 `botScoped` 标记。
- **Shell 导航**：`shell(r)` 通过新增的 `BotSwitcher` 钩子（与 `ResolveUser` 同类，由宿主注入）取得当前用户 Bot 列表与当前 Bot ID；`botScoped` 页面仅在存在当前 Bot 时进入导航，分组标题为 `@username`，链接统一追加 `?bot=<id>`。
- **选择器 UI**：Shell 侧栏品牌区下方渲染下拉（现成 `fi-dropdown` 结构）：触发器显示当前 Bot 的 `@username` 与状态点（启用绿/停用灰），菜单列出全部 Bot（当前项打勾）、分割线、`所有 Bot`（→`/bots`）、`注册新 Bot`（→`/bots` 并定位注册表单）。选中后在宿主侧用 `router.visit` 跳转：当前在 bot-scoped 页则保持路径只换 `?bot=`，否则去 `bot_overview?bot=`。选择器数据只含 ID、用户名与启用状态，不含凭据。
- 页内所有指向工作台的链接都必须携带 `?bot=`；POST 端点仍为 `/bots/{id}/...` 绝对路径，不依赖选择器状态。

## 3. 操作反馈：Filament 式通知

- **数据契约**：flash 由散字符串改为结构化 `notification = {status: success|danger|warning|info, title, body?}`。`panel` 包提供 `Notification` 类型与 `FlashNotification(r, n)`；admin 的 `backWith/backError` 改为发送通知（标题短句、原因为正文）。登录成功的旧 `toast` 键在 Shell 内兼容映射为 success 通知，页面不再自行渲染横幅（消除现状的重复渲染）。
- **渲染**：Shell 沿用 `fi-no` 右上角容器与 `fi-no-notification` 卡片，升级为：状态图标（success 绿勾、danger 红叉、warning 黄叹号、info 蓝信息，图标补进 panel `icons`）、标题粗体、可选正文、关闭按钮；success/info/warning 约 6 秒自动消失，danger 常驻至手动关闭；动画复用现有 fi-no 过渡类。
- **确认弹窗**：移除成员、停用 Bot、替换 Token 使用 panel 现有 `Modal` 组件做二次确认，文案说明影响（Filament danger action 风格：红色确认按钮）。

## 4. 局部更新

现状澄清：Inertia 本身已是 SPA，不存在整页刷新；体感差的真正原因是所有 POST 都重定向到全局 `/bots`（丢上下文、回顶部、表单清空、全量 props 重拉）。本轮改为：

- **重定向回源页**：所有工作台 POST 成功/失败后 `web.Back()` 回到来源功能页（URL 含 `?bot=`），不再统一跳 `/bots`；无 Referer 时回退到该 Bot 的概览页。注册新 Bot 成功则直接进入新 Bot 概览页。
- **保留状态**：相关 `<Form>` 设置 `preserveScroll`；布尔与多选字段改为受控组件（`Toggle` + 隐藏字段、`Checks` 式复选组），以数据更新时间为键在服务端数据变化时重挂载（沿用现有模式），失败时不重挂载、输入保留。
- **按需局部重拉**：易变切片（成员列表、Webhook 状态、模块行）保持普通 props（首屏即有数据）；「重新注册 Webhook」等头部动作在 `onSuccess` 后 `router.reload({only: [...]})` 只取变化的键。框架侧行为由现有 `ReloadOnly` 测试辅助方法覆盖验证。

## 5. 样式对齐清单（Filament 语言）

- `panel/ui.tsx` 新增导出的 `Section`（标题 + 可选说明 + 头部动作 + 内容，`fi-section` 结构），各页统一使用，替代页面内手拼的 section div。
- 页头：`Page` 的 title + `actions` 放主操作（概览页启停按钮组、成员页添加入口）。
- 字段：bool 一律为 `Toggle` 开关（含隐藏提交值）；附件类型为带标签的多选组；Token 为密码框 + 帮助文本；错误信息走 `Field` 的 error 位。
- 列表与状态：成员用表格结构（ID / 加入时间 / 操作）；Bot 与 Webhook 状态用 `fi-badge` 徽标；无成员、无 Bot 时给空状态文案 + 主按钮。
- Dashboard 保持 `StatsGrid`，与工作台卡片同属一套视觉。

## 6. 改动落点

- `panel/panel.go`：`ViewPage` 与 `Render` 导出、`botScoped` 导航分组与链接追加 `?bot=`、`BotSwitcher` 钩子与 shell 数据、登录通知改结构化 flash。
- `panel/resources/js/ui.tsx`、`types.ts`、`icons.tsx`：Shell 选择器下拉、通知渲染（兼容旧 `toast`）、`Section` 组件、状态图标。
- `admin/register.go`、`admin/bots.go`：页面拆分（列表/概览/成员/设置/模块页 loader 与 handler）、`currentBot`、redirect-back、通知 flash；模块页按注册表循环生成。
- 前端页面：`Panel/Bots.tsx` 精简为列表页；新增 `Panel/BotOverview.tsx`、`Panel/BotMembers.tsx`、`Panel/BotSettings.tsx`、`Panel/ModuleFileReply.tsx`。
- 测试：选择器 props 与归属隔离、缺失/无效 `?bot=` 的重定向与 404、模块页自动出现在导航、POST 后回源页、通知 flash 结构、ReloadOnly 局部重拉；既有用例随重定向目标变化同步更新。

## 7. 风险与取舍

- vendored panel 的定制面扩大（路由、shell、通知），后续再同步上游基底时冲突点集中在 `panel.go` 与 `ui.tsx`，已在文件内以新增方法/字段为主，尽量不改既有签名。
- `web.Back()` 依赖 Referer：Inertia 提交必带，已有回退兜底。
- 不做乐观更新（已确认）：开关与增删成员以服务端结果为准，短暂 processing 态可接受。

## 8. 实施任务（确认设计后执行）

1. panel：`ViewPage`/`Render`、`botScoped` 导航与 `?bot=` 链接、选择器钩子与数据。
2. panel 前端：Shell 选择器、`Section`、通知（结构化 + 自动消失 + 兼容 `toast`）、状态图标。
3. admin：页面拆分与 `currentBot`、模块页循环注册、redirect-back、通知 flash。
4. 前端页面：Bots 列表精简 + 四个新页面（概览/成员/设置/文件回复模块页）。
5. 测试与验证：更新既有用例、新增上下文/通知/局部重拉用例；`go test`、`types:check`、`npm run build`、镜像冒烟。
