# ADR-0003：Remote Bridge 非对称流控模型与三态媒体中继

- **状态**：Accepted
- **日期**：2026-12-24
- **关联文档**：[docs/protocol-and-bridge.md](../protocol-and-bridge.md)

---

## 背景与问题

在多平台社交自动化实践中，大量关键平台无法或不宜使用纯 Go 直接接入（例如微信个人号桌面/协议客户端、小红书/视频号/TikTok 的 Playwright/Appium RPA、Python/Node 社区维护的协议库）。因此 Society v2 需要一套对跨语言 Worker 极度友好的 Remote Bridge 协议，并同时解决大文件媒体（图片、语音、高清短视频）在控制面与 Worker 之间的高效、安全流转问题。

常见误区包括：
1. **强制要求全双工 Bidirectional gRPC Stream**：在 Python/Node 轻量脚本、HTTP/1.1 代理（如部分 CDN、企业内网反向代理）与浏览器环境中配置困难且容易半开假死。
2. **把大媒体二进制直接塞入普通 RPC / Event JSON**：极易引发内存暴涨、事件日志膨胀与代理 413 拒收。
3. **把本地存储路径或未签名静态目录直接暴露给公网**：存在任意文件遍历与越权泄露风险。

---

## 决策

1. **Remote Bridge 非对称协议（`ServerStream` 下行 + `Unary` 上行）**：
   - `BridgeService` 仅包含 5 个清晰原语：
     - `RegisterNode`（Unary）：上报节点元信息、支持的 `<platform>.<runtime>` 类型与能力；
     - `WatchCommands`（ServerStream）：服务端向下推送操作指令与心跳帧；
     - `ReportResult`（Unary）：Worker 上报指令执行结果，强制按 `command_id` 幂等去重；
     - `PushEvents`（Unary）：Worker 批量上报平台收到的消息/评论/状态事件；
     - `Heartbeat`（Unary）：上报节点与账号健康度。
   - 对无法维持标准 HTTP/1.1 或 HTTP/2 `ServerStream` 的极端网络环境，提供独立的 **`plugin/bridge/ws`** 子模块（基于 `argos/plugin/transport/ws` 的 Connect WebSocket RFC 008），上层契约零改动。
2. **零依赖内核投影（`provider/remote`）**：
   - `provider/remote`（0 外部依赖）将远端节点托管的账号投影为标准 `AccountDriver` 与相应 Optional Ports，完整继承写开关、冷却护栏、双层能力解析与 SDUI 展示。
3. **三态 `MediaRef` 媒体中继**：
   - 统一以 `MediaRef` 表示媒体载荷，支持三种形态互斥或按需解析：
     - `blob_sha256`：经 `MediaService.UploadBlob`（ClientStream）写入内容寻址 Blob 仓，通过 `DownloadBlob`（ServerStream）流式读取；
     - `remote_url`：引用外部托管 HTTPS 链接（消费时执行 SSRF 防护与体积上限校验）；
     - `inline_bytes`：小文件内联模式，硬性限制 **`<= 2 MiB`**，超限返回 `domain.ErrPayloadTooLarge`。
4. **HMAC 签名短期媒体直链（`/media/signed/{token}`）**：
   - 通过 `MediaService.CreateSignedURL` 生成带 TTL 与 `blob_sha256` 绑定的 HMAC-SHA256 Token；
   - 由 `plugin/ui/web` 校验签名与过期时间后流式分发，无需额外会话表，杜绝路径穿越与未授权抓取。

---

## 备选方案与权衡

- **备选 A：单条 Bidirectional Stream 承载一切通信** —— 协议面少但跨语言客户端实现与 HTTP/1.1 代理兼容性显著下降，断线重连后对单次指令结果的幂等重试更难控制。**已否决**。
- **备选 B：强制要求外部对象存储（如 S3/MinIO）作为唯一媒体中继** —— 破坏零配置开箱即用体验。Society v2 将 Blob 抽象为 `seam/storage.BlobStore`，默认可落入内存或 CBS，未来可平滑接入外部对象存储。**已采纳抽象方案**。

---

## 影响与约束

- **正面**：任何支持标准 HTTP 客户端的语言（Python/Node/Rust/Go/C#）都能在百余行代码内接入成为一等 Provider；大视频传输不阻塞控制面消息队列。
- **约束**：`WatchCommands` 必须内置定期心跳与租约超时检测，Worker 异常离线时服务端能迅速将关联账号能力标记为运行时不可用（`DisabledReasons`）。
