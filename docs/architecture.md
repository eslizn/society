# Society v2 Pure Go SDK Architecture

This document describes the layered in-process Go SDK architecture of Society v2, the 7-module workspace dependency topology, core subpackage responsibilities, 7-interface storage seam, security primitives, event replay, and TCK conformance testing.

---

## 1. Design Principles

1. **Subject-Addressed Capability Abstraction**: `AccountDriver` defines only minimal lifecycle and event streaming. All platform interactions are modeled across 13 real-protocol-backed orthogonal optional ports (48 methods), unified `domain.SubjectRef` addressing, typed `domain.Entity` facets, namespaced `Extras`, and dual-layer capability resolution.
2. **7-Module Workspace with Zero-Dependency Core**: The root facade, `core/` (including `core/providerkit`), `sdk/`, `testing/societytest/`, and `tools/dev/` all maintain **0 third-party dependencies** (Go stdlib only). `provider/` (14 flat single-`NewFactory()` providers + `internal/`) permits only pure-Go `github.com/dop251/goja` (for sandboxed web challenge evaluation with no host I/O globals and a hard timeout). `provider/wechat_personal/` uses an isolated nested `go.mod` for its pure-Go native MMTLS protocol dependencies.
3. **Safe-by-Default Guardrails**: Account `WriteEnabled`, bucketed cooldown windows (`interactive` / `public` / `none`), atomic 24-hour `CompareAndSwapIdempotency`, `SecretBox` encryption, HMAC `MediaSigner`, universal Waterfall hooks, and `ReentrancyGuard` live directly inside `core/engine`.
4. **Zero Environment Variables & Explicit Wiring**: Zero `os.Getenv`/`os.LookupEnv` calls exist in non-test `.go` files. Default HTTP transports set `Proxy: nil`. All dependencies, credentials, clocks, and stores are injected explicitly.
5. **Reversible Lifecycle Scopes**: `core/scope` enforces LIFO teardown of registered providers, event streams, Waterfall hooks, schedulers, and dynamic webhook routes.

---

## 2. Layered Architecture & 7-Module Topology

```mermaid
flowchart TD
    APP["Host Go Application"]
    FACADE["github.com/eslizn/society (root facade)"]
    SDK["sdk/ (only society/core)"]
    TCK["testing/societytest/ (only society/core)"]
    DEV["tools/dev/ (stdlib only)"]

    subgraph Providers["Platform Providers (15 flat single-NewFactory)"]
        PSTD["provider/ (14 providers + internal/; pure-Go goja only)"]
        PWXP["provider/wechat_personal/ (isolated nested go.mod)"]
    end

    subgraph Core["core/ (0 external deps: Go stdlib only)"]
        ENGINE["core/engine (lifecycle, guardrails, schedulers, drain)"]
        PKIT["core/providerkit (DriverBase, OAuth2Manager, AuthSessionManager, EncodeQRPNG)"]
        DOMAIN["core/domain (SubjectRef, Entity facets, MediaRef, errors)"]
        CAP["core/capability (84 flat caps, buckets, dual-layer Report)"]
        SEC["core/security (SecretBox + MediaSigner)"]
        EVT["core/event (EventBus, Waterfall, ReentrancyGuard)"]
        SCOPE["core/scope (LIFO scope) & core/i18n"]
        SEAM["core/seam/{provider,storage,webhook}"]
        MEM["core/storage/memory (built-in 7-interface Store)"]
    end

    APP --> FACADE
    APP --> Providers
    FACADE --> SDK
    FACADE --> Core
    SDK --> Core
    PSTD --> Core
    PWXP --> Core
    TCK --> Core
    DEV -.->|Makefile| APP
```

---

## 3. Root Facade & `sdk/`

- **Root facade `github.com/eslizn/society`** ([society.go](../society.go)):
  - `society.New(opts ...Option) (*Client, error)`: Constructs and owns a default `core/storage/memory` store and `*engine.Engine`, configured via functional `Option`s (`WithStore`, `WithProvider`, `WithSecretBox`, `WithMediaSigner`, `WithEventBus`, `WithCatalog`, `WithWebhooks`, `WithBaseURL`, `WithClock`, `WithLogger`, `WithDrainTimeout`, `WithMaxUploadBytes`).
  - `society.NewFromEngine(eng *engine.Engine, opts ...sdk.Option) (*Client, error)`: Wraps a caller-managed `*engine.Engine` (`Close` closes only subscriptions and never shuts down `eng`).
- **`sdk/`**:
  - Provides `*sdk.Client`, `Backend`, and `sdk.NewLocal(eng, opts...)`.
  - `*sdk.AccountHandle` exposes **12 live single-value sub-clients** (no `, bool` gating): `Auth()`, `Entities()`, `Relations()`, `Rooms()`, `Messaging()`, `Content()`, `Interactions()`, `Collections()`, `Tags()`, `Watches()`, `Media()`, and `Insights()`. Every call dispatches straight through `core/engine` guardrails and returns `domain.ErrUnsupportedCapability` if inactive or unimplemented.

---

## 4. `core/` Subpackage Breakdown

| Subpackage | Responsibilities & Core Abstractions |
|---|---|
| `core/scope` | Cordis-style hierarchical reversible lifecycle scopes (`Scope`) executing cleanup callbacks strictly in LIFO order. |
| `core/event` | Typed event bus, priority-ordered synchronous Waterfall hooks (`TopicHookOutboundCommand`, `TopicHookInboundEvent`), and `context.Context`-based `ReentrancyGuard`. |
| `core/i18n` | Lock-free multilingual text primitives (`i18n.Text`, `i18n.Catalog`) for capability disable reasons and notes. |
| `core/capability` | 84 canonical target-dimensional flat capability constants, `CooldownBucket` (`none`, `interactive`, `public`), `BucketOf`, `IsWriteCap` (`watch.local` remains read-only), and dual-layer `Report` merger with bucketed guardrail overlays. |
| `core/domain` | `SubjectRef` addressing (`self`, `user`, `conversation`, `room`, `official_account`, `shop`, `symbol`, `work`, `feed`, `message`, `publication`, `draft`, `comment`, `collection`), unified `Entity` with typed facets (`ProfileFacet`, `ConversationFacet`, `RelationFacet`, `RoomFacet`, `OfficialFacet`, `ShopFacet`, `SymbolFacet`, `WorkFacet`), `AuthMethod`, `AuthChallenge` (with `Method`, `RefreshCount`, `PollInterval`, `FallbackMethods`), `RelationEdge`, `Message`, `ContentDraft`, `Publication`, `Comment`, `CollectionItem`, `Tag`, `ArticleContent`, `MetricSnapshot`, `WatchRule`, `SessionTier`, three-state `MediaRef`, `Extras`, and sentinel errors. |
| `core/providerkit` | Reusable zero-dep adapter building blocks: `DriverBase`, `OAuth2Manager`, `ParseOAuthCallbackInput`, `AuthSessionManager` (single-flight background QR polling, auto-renewal, preemption, deduplicated fan-out), `EncodeQRPNG` (pure-Go ISO/IEC 18004 Byte-mode Level-M QR PNG encoder), `NewHTTPClient` (`Proxy: nil`), `ReadBounded`, `FetchSafeURL`, `MapTransportError`, and `Unimplemented*Port` embeds. |
| `core/security` | `SecretBox` (AES-256-GCM + HKDF-SHA256 with `***` masking and ciphertext preservation) and `MediaSigner` (HMAC-SHA256 expiry- and digest-bound URL tokens). |
| `core/engine` | Account lifecycle, write/bucketed-cooldown/idempotency guardrails, session persistence hooks, `WatchScheduler`, `DraftScheduleRunner`, isolated `TopicInboundPublication` vs `TopicPublication` dispatch, and graceful shutdown drain. |
| `core/seam/provider` | `ProviderFactory`, `AccountDriver`, `ProviderDescriptor` (with `AccessChannel`, `AccountKind`, `AuthMethods`, `MediaPolicy`, `ConfigSchema`, `ExtraSchemas` using 13 canonical scopes), `HostServices.NotifyStateChanged`, 13 optional domain ports (48 methods), and secret field helpers. |
| `core/seam/storage` | Composed 7-interface persistence seam (see Section 5). |
| `core/seam/webhook` | Dynamic `Scope`-bound `webhook.Registry` (`http.Handler`) mounting `/webhooks/{provider}/{account}`. |
| `core/storage/memory` | Built-in concurrency-safe, zero-dependency 7-interface `storage.Store`. |

---

## 5. Storage Seam, Three-State Media & Schedulers

### 5.1 Mandatory 7-Interface Storage Seam (`core/seam/storage.Store`)

Custom stores implement these 7 composed sub-interfaces plus `Ping` and `Close`:

1. `AccountStore`: Account records, write/bucketed-cooldown settings, encrypted `Config`, atomic `MutateAccount`, and nonblocking `TryLockWrite`.
2. `EventStore`: Monotonically increasing `cursor` event log, filtered replay, and trimming (`ErrCursorExpired`).
3. `BlobStore`: Content-addressed media blob deduplication keyed by lowercase SHA-256 digest.
4. `IdempotencyStore`: 24-hour TTL write-operation fingerprints with atomic `CompareAndSwapIdempotency`.
5. `DraftStore`: Durable local drafts and scheduled sends/publications (`DraftScheduleRunner`).
6. `WatchStore`: Persisted `domain.WatchRule` entries and deduplication cursors (`WatchScheduler`).
7. `SessionStore`: Durable provider session/state snapshots outside static account config where supported.

### 5.2 Three-State Media References (`MediaRef`)

| State | Field | Constraints |
|---|---|---|
| `blob` | `blob_sha256` | Content-addressed `BlobStore` reference supporting streaming `OpenMedia` and HMAC `CreateSignedURL`. |
| `remote_url` | `remote_url` | Absolute `http` / `https` URL only. |
| `inline` | `inline_bytes` | Inline bytes strictly capped at `<= 2 MiB`; larger payloads return `domain.ErrPayloadTooLarge`. |

### 5.3 Event Replay, Keyed Write Recovery & Graceful Drain

- **Event Replay**: `SubscribeEvents` streams retained events strictly after a positive cursor, emits `replay_complete` at the snapshot boundary, and emits `cursor_expired` when retention overtakes a consumer.
- **Keyed Write Recovery**: Atomic `CompareAndSwapIdempotency` guards keyed writes for 24 hours; pending records older than 24 hours transition to `unknown` until reconciled via `client.ResolveIdempotency`.
- **Graceful Shutdown**: `client.Close(ctx)` and `engine.Shutdown(ctx)` trigger a single background drain, cancel streams, wait for admitted work within the deadline, stop drivers with fresh cleanup contexts, dispose `core/scope` callbacks in LIFO order, and close owned stores.

---

## 6. `testing/societytest` TCK

- `CoreSuite`: Validates `ProviderDescriptor`, `Start`/`Stop` lifecycle, `Health`, `SessionTier`, and `ResolveCapabilities` invariants.
- `CapabilityParitySuite`: Verifies every capability declared in `StaticCaps` is backed by its matching Go domain port interface.
- `PortSuites`: Auto-discovers and exercises all 13 optional port suites against real `httptest.Server` wire stubs (or `provider/mock`).
