# Telegram 多 Bot 平台：首版设计

依据：[首版需求](requirements.md)。选择 **Laravel for Go 单体 + SQLite 持久收件箱 + Telegram Cloud Bot API 原生回发**。同一个镜像运行 Web 和一个后台 worker；只有更新和处理状态进应用，附件正文始终由 Telegram 交付。

## 1. 文件链路与方案取舍

首选用当前 Bot 收到的 `file_id` 调用同类型发送方法（`sendDocument`、`sendPhoto`、`sendVideo`、`sendAudio`）。不用 `file_unique_id` 发送，也不把 `file_id` 交给其他 Bot。Telegram 复用已存文件时不受[下载或重新上传的大小上限](https://core.telegram.org/bots/api#sending-files)约束；文件是否能回发仍取决于 Telegram 能否识别该引用、原媒体类型以及会话权限。这样每次处理只传输小型 API 请求，不需要文件缓存、临时卷或对象存储。`copyMessage` 也是零搬运选项，但以可复制消息为单位，可能保留原说明；首版只回复附件本身。

只有附件已明确无法回发，且仍允许向发起者回复时，才走来源链接兜底。从 `forward_origin` 的 `MessageOriginChannel` 取原频道与消息 ID，用 `getChat` 核对当前频道身份、公开用户名和内容保护状态后，按 [Telegram 消息链接格式](https://core.telegram.org/api/links#message-links) 生成 `t.me` 链接。来源不明、无法核验、受保护或不可访问时不生成。链接打开的是源消息，源消息删除或频道改为私有后可能失效。

其他常用方案及启用条件：

- **Cloud Bot API → 应用流式代理**：适合将小附件交付给浏览器，应用可不落盘，但 [`getFile`](https://core.telegram.org/bots/api#getfile) 只能下载最多 20 MB，不能作为大文件兜底。上游下载地址含 Bot Token，不能重定向或暴露给用户。
- **自建 Local Bot API → 鉴权下载**：[Local Bot API](https://core.telegram.org/bots/api#using-a-local-bot-api-server) 不设下载大小上限，可提供本地文件路径。需要单独运维、管理文件工作目录与磁盘使用量，并为浏览器下载做鉴权、限额和生命周期管理。只有需要读取大文件正文或提供浏览器直链时才值得引入。
- **S3 兼容私有对象存储 → 短期签名链接**：适合重复下载或把下载流量移出应用，但文件必须先从可读取的来源上传，对象存储本身不能突破 `getFile` 上限。链接[持有者可用](https://docs.aws.amazon.com/AmazonS3/latest/userguide/using-presigned-url.html)，不是使用者身份校验。若未来仍要求不转授权限，需在应用或下载网关做身份检查。

## 2. 管理面与基底复用

以同级已实现的 Laravel Go 管理端项目为基底，其 `go.mod` 使用 `go.laravel.com v0.1.1`；首版以这个已核对的版本作为起点。复用 Inertia/React 面板外壳、登录会话、表单控件、构建与部署结构，不引入示例商城和通用业务表。`panel` 是独立 Go 模块，但其页面通过相对路径引用模块前端源码；交付时将所需代码和资产纳入本仓库版本控制，Docker build 只依赖本仓库构建上下文，不引用同级项目目录。

- **Bot 页**：列出自己的 Bot；登记、更新 Token、启停；展示 Webhook 的配置状态和脱敏错误。登记先用 `getMe` 验证并识别 Bot，再按 Telegram Bot ID 全局唯一登记。不能用别人的 ID 修改归属，也不能静默接管已经指向其他服务的 Webhook。
- **成员与模块页**：按 Telegram 数字 ID 维护当前 Bot 的白名单；配置当前 Bot 的模块、启用状态与校验错误。文件模块首版可配置允许的附件类型和是否静默回复。无效参数不写入；更新在后续处理时生效。
- **租户约束**：Web 路由用登录会话识别所有者，数据库查询必须从 `owner_user_id` 限定范围开始。基底 `panel/resource.go` 的通用列表先做 `ViewAny`，再直接使用 `model.Query[T]()`；这不是行级隔离。首版复用界面，但 Bot、白名单、配置和统计走应用自己的范围查询与授权处理。

## 3. 数据与模块边界

- `users`：Web 登录账号，首版由部署方开通。
- `bots`：内部 ID、面向 Webhook 的不透明公开 ID、`owner_user_id`、唯一 `telegram_bot_id`、加密凭据、启用状态及 Webhook 配置状态。公开 ID 用于路由选择，不是鉴权凭据。
- `bot_members`：`(bot_id, telegram_user_id)` 唯一，表示使用权限。同一 Telegram 用户在不同 Bot 的授权互不影响。Telegram ID 使用 64 位整数，传给前端时用十进制字符串表示。
- `bot_modules`：`(bot_id, module_key)` 唯一，记录 `enabled`、`schema_version` 和校验后的配置。Web 不能创建不在注册表中的模块。
- `telegram_updates`：以 `(bot_id, update_id)` 唯一去重，保存必要的发件人、会话与消息 ID、媒体引用和可选的公开来源定位，以及当前动作、处理状态、尝试次数和下次可执行时间。不保存原始更新、正文、原说明或文件内容。结案清除执行载荷，仅短期保留去重键和结果码。建议首版让未处理任务 24 小时过期，终态去重记录保留 48 小时，可按实际流量调整。

模块由 Go 源码注册稳定的键、可处理事件、配置版本及校验逻辑。运行层完成 Bot 路由、白名单检查、调用限额和发送；模块接口只接收当前 Bot 的已授权事件及配置，并返回限定的回复动作，不提供 Bot Token，也不允许指定其他会话。首版每条消息只由一个模块消费，单个 Bot 不允许同时启用匹配范围重叠的模块。

## 4. Webhook 与后台处理

1. **注册**：用 Fly HTTPS 域名给每个 Bot 注册 `POST /api/hooks/telegram/{public_bot_id}`（API 路由组带 `/api` 前缀），为该 Bot 生成独立随机密钥并传给 [`setWebhook`](https://core.telegram.org/bots/api#setwebhook) 的 `secret_token`。本地分别记录期望启停状态与远端注册结果；失败须可见、可重试。停用先在本地阻断处理，再移除 Webhook；不在常规启停时丢弃 Telegram 待投递更新。
2. **接收**：用 URL 查 Bot，以恒定时间验证 `X-Telegram-Bot-Api-Secret-Token`。在有限请求体内解析 `message` 更新；只接收私聊中的白名单发件人，依据当前 `message.from.id` 授权，不依据 `forward_origin` 授权。拒绝不合法的调用；合法但不在处理范围的更新确认并丢弃。
3. **入队**：把最小化事件和去重键用一次 SQLite 写入持久收件箱，提交后返回 2xx；重投时原任务仍有效，不创建新任务。写入失败返回非 2xx。收件箱兼做队列，避免额外 Redis 和「已去重、未成功入队」的窗口。
4. **执行**：worker 用短事务将到期任务从 `pending` 原子领取为 `sending`，不在事务内调用 Telegram。发送前重新检查 Bot、发件人权限及最新模块配置。撤权或停用同时取消受影响的待发任务；已通过最后一次检查的发送不能承诺撤回。发送目标始终是该事件的私聊。请求设超时，控制每 Bot 和会话的发送速率；显式 `429` 按 `retry_after` 延后该动作，有重试上限。
5. **结案**：确认附件回复、来源链接回复或无法回复后记录短期状态；只有明确未送达才进入链接分支。发送请求超时，或重启后发现遗留的 `sending` 且无法确认结果时，标记为 `delivery_unknown`，不自动补发。收件箱幂等不等于 Telegram 发送严格一次。

用框架的登录会话与 CSRF 保护管理写操作，Webhook 不借用 Web 登录。Bot Token、Webhook 密钥用认证加密存入数据库，加密主密钥由 Fly Secrets 注入并与备份分开保管。密文不进页面数据，原值不进请求日志、异常、队列载荷或业务指标。Telegram 客户端固定访问官方 API，不跟随用户指定地址或重定向。日志优先记录脱敏状态和延迟；管理面不展示具体会话或附件内容。

## 5. Fly.io 交付

- 交付多阶段 `Dockerfile`、`fly.toml`、启动/迁移配置和操作说明。构建阶段用固定版本和锁文件生成 Inertia 静态资源及 Go 二进制，运行阶段 Web 与 worker 以非 root 用户运行。复用基底的启动与监督结构，不启动未使用的后台服务。
- 一个 Machine 挂载 `/data`，存放 SQLite 和持久作业状态。可从基底的 shared CPU 和 512 MB 内存配置起步，实际余量以演练为准。关闭自动停机，让 worker 能处理已有积压；`/up` 在启动迁移完成、可服务后才通过。
- SQLite 使用适合单机 Web/worker 并发的 WAL 和有限写等待。迁移在挂载卷后的启动阶段完成，不放入[无法访问挂载卷](https://fly.io/docs/volumes/overview/#when-volumes-are-not-available)的 Fly `release_command`。限制持久队列积压并定期清理，不把日志堆入卷。
- 卷与 Machine 一对一、不自动复制。短暂停机是首版取舍，且 Telegram 最多保留 24 小时未成功投递的更新。用 SQLite 一致性备份保留卷外副本，文档明确备份频率、恢复步骤、密钥保管和恢复演练；不能只拷贝运行中的主数据库文件或只依赖卷快照。需要多实例时，再迁移共享关系库与任务领取机制。

## 6. 验证与上线门槛

- **隔离（R1、R3）**：两个 Web 用户、三个 Bot、不同和相同的 Telegram 成员；验证列表与写操作不跨所有者，同一成员不能从一个 Bot 继承另一 Bot 的授权，转发来源 ID 不能代替当前发件人。
- **模块（R2）**：关闭模块时不发附件；更改白名单或配置无需重启，只影响对应 Bot；无效配置不改变旧值；队列积压期间撤权也不会继续发送尚未发起的回复。
- **文件链路（R4、R5）**：用 Telegram API 替身验证只发送媒体引用；用测试 Bot 分别回复小附件及一份超过 20 MB 的附件，确认客户端可下载且应用不调用 `getFile`、不产生附件文件。另验证可核验的公开来源、私有/未知来源、受保护内容及结果不明时的差别。
- **可靠性与交付（R6）**：验证错误 Webhook 凭据、重复投递、入队失败、`429`、发送结果不明和重启恢复；从干净构建上下文构建镜像，验证重启数据持久化、卷外备份恢复和 Fly 健康检查。

首个实机门槛是用一个测试 Bot 验证「转发超过 20 MB 的文档 → 同一私聊按 `file_id` 回发」。官方规格支持这条链路，但本设计尚未用真实 Bot 或 Fly Machine 演练。
