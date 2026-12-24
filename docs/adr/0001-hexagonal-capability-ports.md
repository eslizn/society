# ADR-0001：六边形核心与 9 个可选隔离能力端口

- **状态**：Accepted
- **日期**：2026-12-24
- **关联文档**：[docs/capability-model.md](../capability-model.md)、[docs/architecture.md](../architecture.md)

---

## 背景与问题

早期多平台聊天机器人框架（如 Wechaty 经典 Puppet 接口）往往定义一个包含数十个方法的庞大统一接口，并伴随重载式 getter/setter（例如同一方法不传参为读、传参为写）。当 Society v2 需要同时管理**即时通讯**（微信个人号、Telegram Bot/MTProto）与**内容型社媒**（微信公众号、视频号、小红书、X、TikTok）以及**Goja 自定义 Webhook 驱动**时，胖接口会带来四个严重问题：

1. **大量空壳实现**：小红书/视频号驱动不得不为几十个不存在的群管或通讯录方法编写 `return ErrNotImplemented`。
2. **静态与运行时能力脱节**：即使平台理论上支持某项功能，当前账号也可能因为未扫码、未认证、API 套餐等级不足、写开关关闭或冷却中而暂时不可用；UI 和 AI Agent 无法准确判断当下可调用哪些能力。
3. **平台特有参数污染核心模型**：把各平台私有的 `parse_mode`、`poi_id`、`poll_options`、`need_open_comment` 堆砌进通用结构体，导致核心 API 迅速腐化。
4. **TCK 难以自动化校验**：驱动实现者无法只针对自己宣称支持的能力运行一致性测试。

---

## 决策

1. **极简 `ProviderFactory` + `AccountDriver`**：
   - `AccountDriver` 仅保留 `Descriptor()`、`Start(ctx)`、`Stop(ctx)`、`Health(ctx)`、`ResolveCapabilities(ctx)` 与 `Events() <-chan EventEnvelope` 六个最小方法。
2. **9 个正交可选隔离端口（Optional Segregated Ports）**：
   - 拆分为 `AuthPort`、`MessagingPort`、`DirectoryPort`、`RoomModerationPort`、`PublishingPort`、`EngagementPort`、`MediaPort`、`AnalyticsPort`、`WebhookInboundPort`。
   - 驱动按需组合实现；引擎统一在调用前检查端口与运行时能力，不支持则稳定返回 `domain.ErrUnsupportedCapability`。
3. **显式对称动词命名**：
   - 全面禁止重载式 getter/setter，统一采用 `Get*`/`Set*`/`List*`/`Send*`/`Reply*`/`Add*`/`Remove*`/`Publish*`/`Delete*`。
   - Provider 类型统一命名为 `<platform>.<runtime>`（如 `telegram.bot`、`wechat.oa`、`xhs.rpa`、`goja.<plugin_id>`）。
4. **双层能力解析（Static + Runtime）**：
   - `ProviderDescriptor` 声明 `StaticCaps`；运行时结合驱动状态与引擎策略（`WriteEnabled`、`Cooldown`、`Draining`）合成 `CapabilityReport{StaticCaps, ActiveCaps, DisabledReasons, Notes, SummaryChips}`。
5. **命名空间 `Extras` + `ExtraSchemas`**：
   - 平台特有字段放入 `<platform>.<field>` 命名空间的 `Extras` 中，并通过 `ExtraSchemas` 自描述给 SDUI 表单编译器与参数校验器。
6. **能力感知的零依赖 TCK（`testing/societytest`）**：
   - 拆分为所有驱动必过的 `CoreSuite` 与按端口类型断言自动触发的 `PortSuites`。

---

## 备选方案与权衡

- **备选 A：单一全量 Puppet 接口** —— 简单直观但严重耦合，导致内容社媒与轻量脚本 Provider 维护成本极高，且无法在编译期表达端口边界。**已否决**。
- **备选 B：完全无类型的动态 Command Bag（`Execute(op string, args map[string]any)`）** —— 灵活但丧失 Go 强类型安全、IDE 补全与静态契约校验。**已否决**（仅在 Remote Bridge 线协议边界内部进行编解码，对内核与 SDK 保持强类型）。

---

## 影响与约束

- **正面**：新平台 Provider（尤其是仅需发布或仅需收发的平台）开发工作量骤降；Web SDUI 与 MCP 能精准展示/灰显能力并给出 `DisabledReasons`；TCK 精准覆盖。
- **约束**：新增跨平台通用能力时需审慎评估应归入现有 9 个端口之一还是通过 `Extras` 表达，避免端口数量无序膨胀。
