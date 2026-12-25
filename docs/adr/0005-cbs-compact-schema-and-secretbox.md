# ADR-0005：CBS 六表紧凑 Schema（Page-1 < 3000B）与 SecretBox 凭据加密

- **状态**：Accepted
- **日期**：2026-12-24
- **关联文档**：[AGENTS.md](../../AGENTS.md)、[docs/protocol-and-bridge.md](../protocol-and-bridge.md)

---

## 背景与问题

Society v2 需要一种**纯 Go、零 CGO、支持本地单文件与云端对象存储（S3）无缝迁移**的嵌入式持久化方案，同时安全保管多平台账号 Token、OAuth 密钥、Webhook Secret 与 Cookie。

在引入 [`github.com/eslizn/cbs`](https://github.com/eslizn/cbs)（纯 Go Cloud Backed SQLite）时，有两个核心架构约束必须前置解决：

1. **CBS Page-1 元数据约束**：SQLite 默认页大小为 4096 字节，Page 1 还包含 100 字节数据库文件头与 B-tree 页头/单元指针开销。在 CBS 的块存储与 OCC 机制下，保持全部表与索引的 `sqlite_schema` DDL 紧凑地驻留于单页 Page 1（严格控制在 **`< 3000B`** 预算内），可显著减少初始冷启动与元数据同步的页分裂开销并规避边界问题。
2. **高敏凭据存储与防误覆盖**：
   - 账号配置与动态持久化配置都落盘到同一数据库文件中，若直接明文存储，数据库备份或云端同步即意味着全平台账号沦陷；
   - Society v2 奉行零环境变量铁律，不能通过 `SOCIETY_MASTER_KEY` 环境变量传递主密钥；
   - Web 表单编辑非敏感项（如修改冷却秒数）时，如果前端回显明文或把掩码直接提交回服务端，会造成凭据泄露或误覆盖。

---

## 决策

1. **独立子模块 `plugin/storage/cbs/` 与 6 张紧凑表**：
   - 将 `github.com/eslizn/cbs` 严格隔离在独立 `go.mod` 中，通过 `core/seam/storage` 与内核解耦；默认仍提供零依赖 `plugin/storage/memory` 以支持零配置开箱即用。
   - CBS 数据库严格收口为 **6 张紧凑表 + 3 个显式索引**（辅以受控 JSON 载荷列以减少碎表与冗余索引，当前 DDL 总长 `851B`）：
     1. `meta`：存储 Schema 版本与元数据键值（`k`、`v`）；
     2. `configs`：系统持久化配置版本历史与当前值（配置优先级第 3 层，索引 `idx_cfg(path,cur)`）；
     3. `accounts`：账号元信息、Provider 类型、状态、写开关/冷却策略与经 `SecretBox` 加密的凭据密文；
     4. `events`：单调递增 `cursor` 事件日志（索引 `idx_ev(cursor,acc_id,topic)`），支撑 `SubscribeEvents(cursor)` 断线回放与 `CURSOR_EXPIRED` 判定；
     5. `blobs`：内容寻址媒体块元信息与二进制数据（`sha` 唯一索引）；
     6. `records`：多态版本化记录表（索引 `idx_rec(dom,k,cur)`），按 `dom` 区分承载 `plugins`（Goja 脚本与清单）、`plugin_kv`（插件隔离 KV）、`idempotency`（24h 幂等指纹与结果）、`remote_nodes`（远程 Bridge 节点）、`api_keys`（API 密钥哈希）、`schedules`（发布排程）与 `drafts`（内容草稿）。
   - **自动化预算门禁**：所有建表与索引 DDL 字符串总长度严格 **`< 3000B`**，并由 `plugin/storage/cbs` 的单元测试强制断言（同时在 `society doctor` 中纳入健康自检）。
2. **`core/security.SecretBox`（AES-256-GCM + HKDF，0 第三方依赖）**：
   - 仅基于 Go 标准库 `crypto/aes`、`crypto/cipher`、`crypto/hkdf`（或标准 SHA-256 HKDF 实现）与 `crypto/rand` 构建，位于 `core/security/`；
   - 主密钥通过显式命令行参数 `--secret-key-file <path>` 加载（杜绝环境变量）；
   - 按用途与实体 ID 派生独立子密钥执行 AES-256-GCM 认证加密；
   - 未提供 `--secret-key-file` 时显式进入 **Dev Plaintext 模式**，并在启动日志、`society doctor` 与 Web UI 顶栏给出醒目安全告警。
3. **敏感字段 `***` 掩码与留空保留原值**：
   - 任何读接口与 UI 表单对 `secret: true` 字段仅返回 `***`（已设置）或 `""`（未设置）；
   - 更新提交 `""` 或 `"***"` 一律保留原密文不变，仅提交新值才重新加密覆盖，显式清空需走独立清除指令。

---

## 备选方案与权衡

- **备选 A：使用 CGO `mattn/go-sqlite3` 或强制依赖外部 PostgreSQL** —— 破坏纯 Go 跨平台单二进制发布与零运维体验。**已否决**。
- **备选 B：为每种社交实体（联系人、群、消息、草稿、评论、指标等）建 20+ 张关系表** —— 远超 CBS Page-1 紧凑预算，且多平台异构字段变动频繁导致频繁 Schema 迁移。**已否决**（核心控制面状态收口于 6 张紧凑表，高频事件通过有序 `events` 流与外部索引按需投影）。

---

## 影响与约束

- **正面**：单二进制即可支持本地文件与 S3 云端 CBS 容器；Page-1 `< 3000B` 门禁确保极简稳定的持久化元数据；加密凭据与表单掩码机制从设计上杜绝误泄露与误覆盖。
- **约束**：后续任何表结构演进必须优先复用这 6 张表的受控 JSON 扩展字段，并在提交前验证 DDL `< 3000B` 与向上兼容迁移测试。
