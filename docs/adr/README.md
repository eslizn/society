# 架构决策记录（Architecture Decision Records, ADR）

本目录记录 Society v2 的关键架构决策及其背景、权衡与长期影响。任何改变 `core/` 公开接口、协议栈、存储约束、安全边界或 SDUI 契约的设计变更，必须同步追加或修订对应 ADR。

| 编号 | 标题 | 状态 | 关联文档 |
|---|---|---|---|
| [ADR-0001](0001-hexagonal-capability-ports.md) | 六边形核心与 9 个可选隔离能力端口 | Accepted | [docs/capability-model.md](../capability-model.md) |
| [ADR-0002](0002-dual-stack-sdk-and-connectrpc.md) | 双栈同构 SDK（Local + ConnectRPC）与原生 Argos 协议栈 | Accepted | [docs/architecture.md](../architecture.md)、[docs/protocol-and-bridge.md](../protocol-and-bridge.md) |
| [ADR-0003](0003-remote-bridge-and-media-relay.md) | Remote Bridge 非对称流控模型与三态媒体中继 | Accepted | [docs/protocol-and-bridge.md](../protocol-and-bridge.md) |
| [ADR-0004](0004-goja-sandbox-and-concurrency.md) | Goja 脚本沙箱、有界 Actor 队列与重入保护 | Accepted | [docs/plugin-goja.md](../plugin-goja.md) |
| [ADR-0005](0005-cbs-compact-schema-and-secretbox.md) | CBS 六表紧凑 Schema（Page-1 < 3000B）与 SecretBox 凭据加密 | Accepted | [docs/protocol-and-bridge.md](../protocol-and-bridge.md)、[AGENTS.md](../../AGENTS.md) |
| [ADR-0006](0006-harness-compatible-sdui.md) | 100% Harness 兼容的纯 Go SDUI 架构与三路复用 Web 入口 | Accepted | [docs/protocol-and-bridge.md](../protocol-and-bridge.md)、[docs/architecture.md](../architecture.md) |
