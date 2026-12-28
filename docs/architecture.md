# Society v2 Pure Go SDK Architecture

This document describes the layered in-process Go SDK architecture of Society v2, the 17-module dependency topology, core subpackage responsibilities, storage and webhook extension points, security primitives, event replay, and TCK testing conventions. Society v2 focuses on **cross-platform capability abstraction across IM and social/content platform protocols (official open APIs and private protocols)** through **pluggable `Provider` modules**.

---

## 1. Design Principles

1. **Capability-First Abstraction & Pluggable Providers**: `AccountDriver` defines only minimal lifecycle and event streaming. Heterogeneous capabilities from official APIs and private protocols are modeled as 14 orthogonal optional segregated ports, namespaced `Extras`, and dual-layer (static + runtime) capability resolution. Each platform protocol lives in an independent pluggable `Provider` module (with official and private protocols physically isolated).
2. **Zero-Dependency In-Process Core**: The root facade (`github.com/eslizn/society`), `core/`, `sdk/`, `testing/societytest/`, `tools/dev/`, and `provider/{dianping_personal,douyin_open,douyin_personal,mock,tiktok,wechat_personal,x_guest,xiaohongshu_personal,xueqiu_personal}/` all maintain **0 third-party dependencies** (Go standard library only).
3. **Safe-by-Default Guardrails**: Write toggle (`WriteEnabled`), send cooldown (`Cooldown`), 24-hour idempotency deduplication (`IdempotencyRecord`), `SecretBox` encryption, HMAC media signing, and `ReentrancyGuard` are built directly into `core/engine`.
4. **Zero Environment Variables & Explicit Wiring**: All dependencies, credentials, clocks, and storage backends are injected via explicit Go `Option` functions or structs. No process environment variables are ever read.
5. **Reversible Lifecycle Scopes**: `core/scope` guarantees LIFO teardown of registered providers, event listeners, Waterfall hooks, and dynamic webhook routes when an account stops or the engine shuts down.

---

## 2. Layered Architecture & Dependency Topology

```mermaid
flowchart TD
    APP["Host Go Application"]
    FACADE["github.com/eslizn/society (root facade)"]
    SDK["sdk/ (only society/core)"]
    TCK["testing/societytest/ (only society/core)"]
    DEV["tools/dev/ (stdlib only)"]

    subgraph Providers["provider/ (<platform>.<runtime|account_channel>)"]
        PDPP["provider/dianping_personal (only society/core)"]
        PDYO["provider/douyin_open (only society/core)"]
        PDYP["provider/douyin_personal (only society/core)"]
        PMOCK["provider/mock (only society/core)"]
        PTIKTOK["provider/tiktok (only society/core)"]
        PWXP["provider/wechat_personal (only society/core)"]
        PXG["provider/x_guest (only society/core)"]
        PXHSP["provider/xiaohongshu_personal (only society/core)"]
        PXQP["provider/xueqiu_personal (only society/core)"]
        PTG["provider/telegram (isolated go.mod)"]
        PWX["provider/wechat_oa (isolated go.mod)"]
        PX["provider/x (isolated go.mod)"]
    end

    subgraph Core["core/ (0 external deps: Go stdlib only)"]
        ENGINE["core/engine (lifecycle, guardrails, drain)"]
        DOMAIN["core/domain (models, Extras, MediaRef, errors)"]
        CAP["core/capability (dual-layer resolution)"]
        SEC["core/security (SecretBox + MediaSigner)"]
        EVT["core/event (EventBus, Waterfall, ReentrancyGuard)"]
        SCOPE["core/scope (LIFO scope) & core/i18n"]
        SEAM["core/seam/{provider,storage,webhook}"]
        MEM["core/storage/memory (built-in Store)"]
    end

    APP --> FACADE
    APP --> Providers
    FACADE --> SDK
    FACADE --> Core
    SDK --> Core
    Providers --> Core
    TCK --> Core
    DEV -.->|Makefile| APP
```

---

## 3. Root Facade & `sdk/`

- **Root facade `github.com/eslizn/society`** ([society.go](../society.go)):
  - `society.New(opts ...Option) (*Client, error)`: Constructs and owns a default `core/storage/memory` store and `*engine.Engine`, configured via `WithStore`, `WithProvider`, `WithSecretBox`, `WithMediaSigner`, `WithEventBus`, `WithCatalog`, `WithWebhooks`, `WithBaseURL`, `WithClock`, `WithLogger`, `WithDrainTimeout`, and `WithMaxUploadBytes`.
  - `society.NewFromEngine(eng *engine.Engine, opts ...sdk.Option) (*Client, error)`: Wraps a caller-managed `*engine.Engine` (`Close` closes only subscriptions and does not shut down `eng`).
  - `Client.Engine()`, `Client.Webhooks()`, `Client.RegisterProvider(...)`, and `Client.Close(ctx)`.
- **`sdk/`**:
  - Provides `*sdk.Client`, the internal `Backend` interface, and `sdk.NewLocal(eng, opts...)`.
  - Exposes typed, capability-gated handles: `Providers()`, `Accounts()`, `Account(ctx, id)` (with 13 capability sub-clients: `Messaging()`, `Directory()`, `RoomModeration()`, `Publishing()`, `Engagement()`, `Media()`, `Analytics()`, `Auth()`, `Profile()`, `Conversation()`, `Feed()`, `Collections()`, and `Payments()`), plus `UploadBlob`, `DownloadBlob`, `GetBlobMeta`, `CreateSignedURL`, `SubscribeEvents`, `OnMessage`, and `OnPublication` (subscribes to `engine.TopicInboundPublication` by default, isolated from outbound `engine.TopicPublication`).

---

## 4. `core/` Subpackage Breakdown

| Subpackage | Responsibilities & Core Abstractions |
|---|---|
| `core/scope` | Cordis-style hierarchical reversible lifecycle scopes (`Scope`). Cleanup callbacks run strictly in **LIFO** order on disposal. |
| `core/event` | Typed event bus, priority-ordered synchronous **Waterfall interceptor chain** (`hook.inbound.message`, `hook.outbound.send_message`, `hook.outbound.publish`, `hook.outbound.reply_comment`), and `context.Context`-based **`ReentrancyGuard`** (default `maxDepth = 4`). |
| `core/i18n` | Lock-free multilingual text primitives (`i18n.Text`, `i18n.Catalog`) for capability disable reasons and structured messages. |
| `core/capability` | Dual-layer capability resolver merging static `StaticCaps` with runtime account health, write toggle, and cooldown state into `Report{StaticCaps, ActiveCaps, DisabledReasons, Notes, SummaryChips}`. Defines 65 canonical capability keys (5 runtime tiers including `runtime.native_protocol` and `runtime.private_web` + 60 port capabilities). |
| `core/domain` | Pure domain models (`Account`, `Target`, `Contact`, `Room`, `RoomMember`, `Message`, `ContentDraft`, `Publication` with optional author metadata `AuthorID`/`AuthorName`/`AuthorHandle`/`AuthorAvatarURL`, `Comment`, `MetricSnapshot`, `BlobMeta`, `EventEnvelope` with `EventTopicInboundPublication = "event.inbound.publication"`, plus extended port models `OwnProfile`, `TextStatus`, `ContactLabel`, `FriendRequest`, `MessageTranslation`, `MessageTranscript`, `ArticleContent`, `Subscription`, `CollectionItem`, `CollectionTag`, `PaymentItem`, `PaymentActionResult`), extended message kinds (`Pat`, `GroupNote`, `MiniProgram`, `ChatHistory`, `Payment`), enums (`TypingMode`, `SubscriptionAction`, `PaymentAction`), 24-hour `IdempotencyRecord`, namespaced `Extras`, three-state `MediaRef`, and platform-agnostic sentinel errors. |
| `core/security` | 1. **`SecretBox`**: AES-256-GCM + HKDF-SHA256 with context-derived DEKs. Without a key file, explicitly runs in `plaintext` dev mode with a warning. Masks secret fields as `***` on read and preserves stored ciphertext on empty or masked updates.<br>2. **`MediaSigner`**: Mints and constant-time verifies expiry- and `blob_sha256`-bound HMAC-SHA256 signed media URL tokens. |
| `core/engine` | Core orchestration engine: provider registry, account lifecycle, write-toggle and cooldown guardrails, 24-hour idempotency interception, isolated dispatch of `TopicInboundPublication` vs `TopicPublication`, and graceful shutdown drain (`BeginShutdown` / `Shutdown`). |
| `core/seam/provider` | `ProviderFactory`, `AccountDriver`, `ProviderDescriptor` (with structured `AccessChannel` and `AccountKind` including `AccountKindGuest`), 14 optional segregated ports, and stdlib-only secret field inspection (`SecretFieldNames` / `IsSecretField`). |
| `core/seam/storage` | Minimal 5-interface persistence seam (see Section 5). |
| `core/seam/webhook` | Dynamic `Scope`-bound `webhook.Registry` (implements `http.Handler`), mounting and unmounting `/webhooks/{provider}/{account}` as accounts start and stop. |
| `core/storage/memory` | Built-in concurrency-safe, zero-dependency in-memory `storage.Store`. |

---

## 5. Storage Seams, Three-State Media & Event Cursors

### 5.1 Custom Storage Extensions (`core/seam/storage.Store`)

Host applications can inject any persistence adapter implementing these 5 sub-interfaces (plus `Ping` and `Close`):

1. `AccountStore`: Account records, write/cooldown settings, and encrypted `Config`.
2. `EventStore`: Monotonically increasing `cursor` event log, filtered replay, and trimming (`ErrCursorExpired`).
3. `BlobStore`: Content-addressed media blob deduplication keyed by lowercase SHA-256 digest.
4. `IdempotencyStore`: 24-hour TTL write-operation request fingerprints and cached serialized responses.
5. `DraftStore`: Unpublished content drafts.

### 5.2 Three-State Media References (`MediaRef`)

| State | Field | Constraints & Purpose |
|---|---|---|
| `blob` | `blob_sha256` | References a content-addressed `BlobStore` object for deduplication and HMAC-signed direct URLs (`CreateSignedURL`). |
| `remote_url` | `remote_url` | Allows only absolute `http` / `https` URLs. |
| `inline` | `inline_bytes` | Inline bytes for small attachments, strictly capped at **`<= 2 MiB`**; exceeding returns `domain.ErrPayloadTooLarge`. |

### 5.3 Event Replay & `ErrCursorExpired`

- `EventStore.AppendEvent` assigns each event a monotonically increasing integer `cursor` starting at `1`.
- `client.SubscribeEvents(ctx, filter, cursor, opts...)` replays persisted events from `cursor` and seamlessly switches to live delivery.
- If the requested `cursor` precedes the earliest retained cursor after trimming, the store returns `domain.ErrCursorExpired`, allowing callers to emit an expiry control frame and resynchronize state.

---

## 6. Graceful Drain & TCK Testing

### 6.1 Graceful Shutdown Drain

Calling `client.Close(ctx)` (or `engine.Shutdown(ctx)`) executes strictly in this order:

1. Close all active event/auth subscription streams and set `draining` to reject new operations;
2. Wait for all admitted in-flight operations to complete (bounded by `ctx` / `DrainTimeout`);
3. Stop each running account driver and drain its event pump;
4. Dispose `RootScope` in **LIFO** order (unmounting all providers, Waterfall hooks, and webhook routes);
5. Close the owned in-memory store if created by `society.New`.

### 6.2 `testing/societytest` TCK

- `CoreSuite`: Validates `ProviderDescriptor`, `Start`/`Stop` idempotency, `Health` transitions, `ResolveCapabilities` consistency, `Events()` channel handling, and `domain.ErrUnsupportedCapability` for unimplemented capabilities.
- `PortSuites`: Auto-discovers implemented optional ports via interface assertions and executes only the corresponding contract suites.
