# AGENTS.md — Society v2 Pure Go SDK Engineering Specification

> This specification applies to all developers and AI agents working in `github.com/eslizn/society`. Every change must strictly comply with the module boundaries, zero-environment-variable constraints, error semantics, and acceptance criteria declared here.

---

## 1. Project Positioning

**Society v2** is a **pure Go in-process capability abstraction SDK** for integrating **instant messaging (IM) and social/content platform protocols (official public APIs and private protocols)**. Its core responsibility is to normalize heterogeneous platforms, access channels (`official` / `private` / `mock`), and account kinds (`AccountKind`) into unified `SubjectRef`-addressed domain contracts, 13 real-protocol-backed orthogonal optional ports (48 methods), and a dual-layer flat capability model, implemented via 15 flat single-`NewFactory()` providers.

This repository does not ship an admin panel, Web UI, CLI server binary, RPC/MCP protocol layer, script sandbox, or external daemon runtime.

---

## 2. Hard Guardrails

### Guardrail 1: Strict 7-Module Workspace & Zero-Dependency Core

The repository uses a 7-module Go workspace (`go.work`). Module dependency boundaries are audited automatically by `make doctor`:

| Module Path | Go Module | Allowed Dependencies | Scope |
|---|---|---|---|
| `.` | `github.com/eslizn/society` | Only `society/core`, `society/sdk` | Root facade: `society.New`, `NewFromEngine`, `NewMemoryStore`, functional `Option`s |
| `core/` | `github.com/eslizn/society/core` | **0 external deps** (Go stdlib only) | `scope`, `event`, `i18n`, `capability`, `domain`, `security`, `engine`, `providerkit`, `seam/{provider,storage,webhook}`, `storage/memory` |
| `provider/` | `github.com/eslizn/society/provider` | `society/core`, pure-Go `github.com/dop251/goja` (and its pure-Go transitive deps), `societytest` for tests | 14 flat single-`NewFactory()` providers (`mock`, `telegram_bot`, `telegram_mtproto`, `wechat_oa`, `x_api`, `x_web`, `tiktok_api`, `douyin_open`, `douyin_personal`, `xiaohongshu_personal`, `xueqiu_personal`, `dianping_personal`, `weibo_personal`, `douban_personal`) + `internal/{telegramcommon,xcommon}` |
| `provider/wechat_personal/` | `github.com/eslizn/society/provider/wechat_personal` | Isolated `go.mod` (forbids `society`, `society/sdk`, `society/provider`, `society/tools/dev`, `goja`) | `wechat.personal` (`private` / `personal`, `runtime.native_protocol`) pure-Go native Linux PC WeChat MMTLS protocol (27 caps, 8 ports) |
| `sdk/` | `github.com/eslizn/society/sdk` | Only `society/core` | Unified `*sdk.Client`, `Backend`, `NewLocal`, 12 live single-value sub-clients |
| `testing/societytest/` | `github.com/eslizn/society/testing/societytest` | Only `society/core` | `CoreSuite`, `CapabilityParitySuite`, and 13 auto-discovered `PortSuites` TCKs |
| `tools/dev/` | `github.com/eslizn/society/tools/dev` | **0 external deps** (Go stdlib only) | Cross-platform `Makefile` build, doctor, release, and `smoke-consumer` runner |

Importing `google.golang.org/grpc`, `connectrpc.com/connect`, `github.com/argos-io/argos`, `github.com/eslizn/cbs`, or any admin/UI package is strictly prohibited repository-wide. Pure-Go `github.com/dop251/goja` is permitted exclusively inside `github.com/eslizn/society/provider` for sandboxed protocol challenge evaluation (no host filesystem/network/env globals and hard execution timeout) and remains prohibited in all other modules.

### Guardrail 2: Zero Environment Variable Reads

Non-test `.go` files across the entire repository (including `tools/dev/` and `examples/`) **must never call `os.Getenv` or `os.LookupEnv`**. Default HTTP transports must set `Proxy: nil`. All configuration, credentials, clocks, loggers, and storage backends must be injected via explicit Go parameters, structs, or functional `Option`s.

Sensitive fields are encrypted at rest via `core/security.SecretBox` (AES-256-GCM + HKDF), masked as `***` on read, and preserved when empty or masked values are submitted.

### Guardrail 3: Domain Sentinel Error Boundary

- `core/domain` defines platform-agnostic sentinel errors (`ErrUnsupportedCapability`, `ErrAccountNotReady`, `ErrWriteDisabled`, `ErrCooldownActive`, `ErrAuthRequired`, `ErrIdempotencyConflict`, `ErrCursorExpired`, `ErrPermissionDenied`, `ErrNotFound`, `ErrAlreadyExists`, `ErrInvalidArgument`, `ErrRateLimited`, `ErrUpstreamTemporary`, `ErrPayloadTooLarge`, `ErrMaxReentrancyDepth`).
- All `core/`, `sdk/`, and `provider/` code must return `core/domain` sentinel errors (optionally wrapped with `domain.WrapError` attaching `Remediation`, `Retryable`, `RetryAfter`, and `Details`). Raw HTTP, SQL, or upstream errors must never leak across package boundaries.

### Guardrail 4: Go 1.27 Toolchain, Race Safety & Deterministic Tests

- `go.work` and every `go.mod` declare `go 1.27` (`toolchain go1.27.5`).
- All 7 modules must pass `go test -race ./...`.
- Production providers contain zero `transport_memory.go` simulators, zero `poller.go` loops, and zero `use_in_memory_transport` flags. `provider/mock` is the sole in-memory reference provider; real providers are verified with `httptest.Server` wire-contract TCK suites.
- Timing logic such as cooldown windows, timeouts, and graceful drain should use injected clocks or `testing/synctest`.
- Any added or modified provider must pass `testing/societytest` `CoreSuite`, `CapabilityParitySuite`, and its matching `PortSuites` TCK suites.

### Guardrail 5: Provider Naming, Structured Metadata & Interface Symmetry

- Every provider directory exposes a single `NewFactory()` function and canonical `<platform>.<runtime>` or `<platform>.<account>_<channel>` type (`mock.memory`, `telegram.bot`, `telegram.mtproto`, `wechat.oa`, `wechat.personal`, `x.api_v2`, `x.web`, `tiktok.api`, `douyin.open_api`, `douyin.personal_web`, `xiaohongshu.personal_web`, `xueqiu.personal_web`, `dianping.personal_web`, `weibo.personal_web`, `douban.personal_web`).
- Every `ProviderDescriptor` must explicitly declare `AccessChannel` (`official` / `private` / `mock`), `AccountKind` (`personal` / `creator` / `official_account` / `bot` / `enterprise` / `merchant` / `open_authorized` / `guest` / `mock`), `MediaPolicy`, and `ExtraSchemas` using canonical scopes (`account`, `entity`, `relation`, `room`, `message`, `publication`, `draft`, `comment`, `interaction`, `collection`, `tag`, `media`, `event`).
- Never declare a static capability not backed by a real protocol endpoint and its corresponding Go domain port interface.
- `AccountDriver`, all 13 optional ports, and SDK methods must use explicit symmetrical verbs (`Get*` / `List*` / `Update*` / `Sync*` / `Act*` / `Send*` / `Edit*` / `Forward*` / `Publish*` / `Post*` / `Save*` / `Delete*` / `Set*`).

---

## 3. Directory Overview

```text
society/
├── AGENTS.md                   # Engineering specification and hard guardrails
├── README.md                   # Capability overview and orthogonal support matrices
├── CHANGELOG.md                # Release changelog
├── go.work                     # 7-module Go workspace
├── go.mod                      # Root facade module github.com/eslizn/society
├── society.go                  # Root facade implementation (New / NewFromEngine / Options)
├── core/                       # Zero-dependency kernel (Go stdlib only)
│   ├── capability/             # 84 flat target-dimensional caps, CooldownBucket, dual-layer Report
│   ├── domain/                 # SubjectRef, Entity facets, three-state MediaRef, sentinel errors
│   ├── engine/                 # Lifecycle, bucketed guardrails, WatchScheduler, DraftScheduleRunner
│   ├── event/                  # EventBus, universal Waterfall hooks, ReentrancyGuard
│   ├── i18n/                   # Multilingual text and Catalog
│   ├── providerkit/            # DriverBase, OAuth2Manager, AuthSessionManager, EncodeQRPNG, Media helpers, stubs
│   ├── scope/                  # Cordis-style LIFO reversible scopes
│   ├── seam/                   # 3 hexagonal seams: provider/, storage/, webhook/
│   ├── security/               # SecretBox (AES-256-GCM/HKDF) + MediaSigner
│   └── storage/memory/         # Built-in zero-dependency 7-interface storage.Store
├── provider/                   # Shared module hosting 14 flat providers + internal/ (pure-Go goja only)
│   ├── wechat_personal/        # Isolated nested go.mod (pure-Go native Linux PC WeChat protocol)
│   └── internal/               # Shared helpers (telegramcommon, xcommon)
├── sdk/                        # Only society/core: *sdk.Client and 12 live single-value sub-clients
├── testing/societytest/        # Only society/core: CoreSuite + CapabilityParitySuite + PortSuites
├── tools/dev/                  # Zero-dependency stdlib cross-platform Makefile runner
├── examples/sdk-demo/main.go   # Zero-environment pure SDK demo
└── docs/                       # Architecture and capability model documentation
```

---

## 4. Definition of Done

1. **Full check suite**: Run `make fmt && make check` (`fmt-check`, `vet`, `test-race`, `doctor`, `demo`) and ensure all 7 modules pass.
2. **Dependency & purity guard**: Confirm `make doctor` passes (`go.work` matches all on-disk `go.mod` files, zero forbidden dependencies, zero `os.Getenv`/`os.LookupEnv` in non-test code, zero UI/admin imports).
3. **External consumer smoke check**: Confirm `go -C tools/dev run . smoke-consumer` passes under `GOWORK=off` loading all 15 providers.
4. **TCK verification**: When modifying a provider or `core/seam/provider`, verify all matching `testing/societytest` suites pass.
5. **Documentation sync**: Keep `README.md`, `AGENTS.md`, `CHANGELOG.md`, and `docs/` aligned in 100% English whenever public APIs, module boundaries, capability ports, or security primitives change.

---

## 5. Documentation Navigation

- Overview & quick start: [README.md](README.md)
- System architecture & core packages: [docs/architecture.md](docs/architecture.md)
- Capability model, 13 optional ports & platform matrix: [docs/capability-model.md](docs/capability-model.md)
