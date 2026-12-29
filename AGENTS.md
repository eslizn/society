# AGENTS.md — Society v2 Pure Go SDK Engineering Specification

> This specification applies to all developers and AI agents working in `github.com/eslizn/society`. Every change must strictly comply with the module boundaries, zero-environment-variable constraints, error semantics, and acceptance criteria declared here.

---

## 1. Project Positioning

**Society v2** is a **pure Go in-process capability abstraction SDK** for integrating **instant messaging (IM) and social/content platform protocols (official public APIs and private protocols)**. Its core responsibility is to normalize heterogeneous platforms, access channels (`official` / `private`), and account kinds (`AccountKind`) into unified domain contracts, 14 orthogonal optional ports, and a dual-layer capability model, implemented via independent, pluggable `Provider` modules.

This repository does not ship an admin panel, Web UI, CLI server binary, RPC/MCP protocol layer, script sandbox, or external bridge runtime.

---

## 2. Hard Guardrails

### Guardrail 1: Strict Module Boundaries & Zero-Dependency Core

The repository uses an 18-module Go workspace (`go.work`). Module dependency boundaries are audited automatically by `make doctor`:

| Module Path | Go Module | Allowed Dependencies | Scope |
|---|---|---|---|
| `.` | `github.com/eslizn/society` | Only `society/core`, `society/sdk` | Root facade: `society.New`, `NewFromEngine`, `NewMemoryStore`, functional `Option`s |
| `core/` | `github.com/eslizn/society/core` | **0 external deps** (Go stdlib only) | `scope`, `event`, `i18n`, `capability`, `domain`, `security`, `engine`, `seam/{provider,storage,webhook}`, `storage/memory` |
| `sdk/` | `github.com/eslizn/society/sdk` | Only `society/core` | Unified `*sdk.Client`, `Backend`, `NewLocal`, capability-gated sub-clients |
| `provider/dianping_personal/` | `github.com/eslizn/society/provider/dianping_personal` | Only `society/core` (`societytest` for tests) | `dianping.personal_web` (`private` / `personal`, `runtime.private_web`) Dianping C-side feeds/reviews/writes + PUA obfuscation flag + optional gateway read-only fallback (20 caps logged in, 12-15 gateway read-only depending on `member_id`) |
| `provider/douyin_open/` | `github.com/eslizn/society/provider/douyin_open` | Only `society/core` (`societytest` for tests) | `douyin.open_api` (`official` / `open_authorized`) Douyin Open Platform official API |
| `provider/douyin_personal/` | `github.com/eslizn/society/provider/douyin_personal` | Only `society/core` (`societytest` for tests) | `douyin.personal_web` (`private` / `personal`, `runtime.private_web`) SM3/`a_bogus`/`X-Bogus`/Volcengine SigV4 + cookie hot-auth + watch polling (33 caps) |
| `provider/mock/` | `github.com/eslizn/society/provider/mock` | Only `society/core` (`societytest` for tests) | `mock.memory` full 14-port in-memory reference implementation |
| `provider/tiktok/` | `github.com/eslizn/society/provider/tiktok` | Only `society/core` (`societytest` for tests) | `tiktok.api` TikTok Content Posting API v2 |
| `provider/x_guest/` | `github.com/eslizn/society/provider/x_guest` | Only `society/core` (`societytest` for tests) | `x.guest_web` (`private` / `guest`, `runtime.private_web`) zero-account/zero-cookie X Guest GraphQL reads & user post subscriptions (10 caps, no `AuthPort`) |
| `provider/x_personal/` | `github.com/eslizn/society/provider/x_personal` | Only `society/core` (`societytest` for tests) | `x.personal_web` (`private` / `personal`, `runtime.private_web`) cookie/ticket X Web GraphQL/DM/bookmark/media/publish adapter with guest read-only fallback (32 caps logged in, 11 guest read-only) |
| `provider/xiaohongshu_personal/` | `github.com/eslizn/society/provider/xiaohongshu_personal` | Only `society/core` (`societytest` for tests) | `xiaohongshu.personal_web` (`private` / `personal`, `runtime.private_web`) pure-Go `xhshow` signing + `rnote.dev` gateway read-only fallback + cookie hot-auth + watch polling (29 caps logged in, 10 gateway read-only) |
| `provider/xueqiu_personal/` | `github.com/eslizn/society/provider/xueqiu_personal` | Only `society/core` (`societytest` for tests) | `xueqiu.personal_web` (`private` / `personal`, `runtime.private_web`) Xueqiu community user/ticker feeds, articles, pinning, metrics, and profile writes (27 caps logged in, 12 read-only anonymous) |
| `provider/wechat_personal/` | `github.com/eslizn/society/provider/wechat_personal` | Isolated `go.mod` | `wechat.personal` (`private` / `personal`, `runtime.native_protocol`) pure-Go native Linux PC WeChat protocol default (25 caps) + optional `agent-wechat` HTTP+SSE daemon mode (53 caps) |
| `provider/telegram/` | `github.com/eslizn/society/provider/telegram` | Isolated `go.mod` | `telegram.bot` / `telegram.mtproto` |
| `provider/wechat_oa/` | `github.com/eslizn/society/provider/wechat_oa` | Isolated `go.mod` | `wechat.oa` WeChat Official/Service Account official API |
| `provider/x/` | `github.com/eslizn/society/provider/x` | Isolated `go.mod` | `x.api_v2` X (Twitter) API v2 |
| `testing/societytest/` | `github.com/eslizn/society/testing/societytest` | Only `society/core` | `CoreSuite` + capability-discovered `PortSuites` TCK |
| `tools/dev/` | `github.com/eslizn/society/tools/dev` | **0 external deps** (Go stdlib only) | Cross-platform `Makefile` build and guardrail runner |

Importing `google.golang.org/grpc`, `connectrpc.com/connect`, `github.com/argos-io/argos`, `github.com/dop251/goja`, `github.com/eslizn/cbs`, or any admin/UI/script-runtime package is strictly prohibited repository-wide.

### Guardrail 2: Zero Environment Variable Reads

Non-test `.go` files across the entire repository (including `tools/dev/` and `examples/`) **must never call `os.Getenv` or `os.LookupEnv`**. All configuration, credentials, clocks, loggers, and storage backends must be injected via explicit Go parameters, structs, or functional `Option`s.

Sensitive fields are encrypted at rest via `core/security.SecretBox` (AES-256-GCM + HKDF), masked as `***` on read, and preserved when empty or masked values are submitted.

### Guardrail 3: Domain Sentinel Error Boundary

- `core/domain` defines platform-agnostic sentinel errors (`ErrUnsupportedCapability`, `ErrAccountNotReady`, `ErrWriteDisabled`, `ErrCooldownActive`, `ErrAuthRequired`, `ErrIdempotencyConflict`, `ErrCursorExpired`, `ErrPermissionDenied`, `ErrNotFound`, `ErrAlreadyExists`, `ErrInvalidArgument`, `ErrRateLimited`, `ErrUpstreamTemporary`, `ErrPayloadTooLarge`, `ErrMaxReentrancyDepth`).
- All `core/`, `sdk/`, and `provider/` code must return `core/domain` sentinel errors (optionally wrapped with `domain.WrapError` attaching `Remediation`, `Retryable`, `RetryAfter`, and `Details`). Raw HTTP, SQL, or upstream errors must never leak across package boundaries.

### Guardrail 4: Go 1.27 Toolchain, Race Safety & Deterministic Tests

- `go.work` and every `go.mod` declare `go 1.27` (`toolchain go1.27.5`).
- All 18 modules must pass `go test -race ./...`.
- Timing logic such as cooldown windows, timeouts, and graceful drain should use injected clocks or `testing/synctest`.
- Any added or modified provider must pass `testing/societytest` `CoreSuite` and its matching `PortSuites` TCK suites.

### Guardrail 5: Provider Naming, Structured Metadata & Interface Symmetry

- Provider type names follow `<platform>.<runtime>`, or `<platform>.<account>_<channel>` when distinguishing official vs. private access channels and account kinds (e.g., `mock.memory`, `telegram.bot`, `telegram.mtproto`, `wechat.oa`, `wechat.personal`, `x.api_v2`, `x.personal_web`, `x.guest_web`, `tiktok.api`, `douyin.open_api`, `douyin.personal_web`, `xiaohongshu.personal_web`, `xueqiu.personal_web`, `dianping.personal_web`).
- Every `ProviderDescriptor` must explicitly declare `AccessChannel` (`official` / `private` / `mock`) and `AccountKind` (`personal` / `creator` / `official_account` / `bot` / `enterprise` / `merchant` / `open_authorized` / `guest` / `mock`), verified by `CoreSuite/DescriptorValidation`.
- `AccountDriver`, all 14 optional ports, and SDK methods must never use overloaded getters/setters; use explicit symmetrical verbs (`Get*` / `Set*` / `List*` / `Send*` / `Reply*` / `Add*` / `Remove*` / `Publish*` / `Delete*`).

---

## 3. Directory Overview

```text
society/
├── AGENTS.md                   # This file: engineering rules and hard guardrails
├── README.md                   # Capability overview and orthogonal support matrices
├── go.work                     # 18-module Go workspace
├── go.mod                      # Root facade module github.com/eslizn/society
├── society.go                  # Root facade implementation (New / NewFromEngine / Options)
├── core/                       # Zero-dependency kernel (Go stdlib only)
│   ├── capability/             # Dual-layer capability resolution and guardrail overlay
│   ├── domain/                 # Domain models, Extras, three-state MediaRef, sentinel errors
│   ├── engine/                 # Account lifecycle, write/cooldown/idempotency guardrails, graceful drain
│   ├── event/                  # Event bus, Waterfall hooks, ReentrancyGuard
│   ├── i18n/                   # Multilingual text and Catalog
│   ├── scope/                  # Cordis-style LIFO reversible scopes
│   ├── seam/                   # 3 hexagonal seams: provider/, storage/, webhook/
│   ├── security/               # SecretBox (AES-256-GCM/HKDF) + MediaSigner
│   └── storage/memory/         # Built-in zero-dependency in-memory storage.Store
├── sdk/                        # Only society/core: *sdk.Client and capability sub-clients
├── provider/                   # 13 independent platform provider submodules
├── testing/societytest/        # Only society/core: CoreSuite + PortSuites TCK
├── tools/dev/                  # Zero-dependency stdlib cross-platform Makefile runner
├── examples/sdk-demo/main.go   # Zero-environment pure SDK demo
└── docs/                       # Architecture and capability model documentation
```

---

## 4. Definition of Done

1. **Full check suite**: Run `make check` (`fmt-check`, `vet`, `test-race`, `doctor`, `demo`) and ensure all 18 modules pass.
2. **Dependency & purity guard**: Confirm `make doctor` passes (`go.work` matches all on-disk `go.mod` files, zero forbidden dependencies, zero `os.Getenv`/`os.LookupEnv` in non-test code, zero UI/admin imports).
3. **TCK verification**: When modifying a provider or `core/seam/provider`, verify all matching `testing/societytest` suites pass.
4. **Documentation sync**: Keep `README.md` and `docs/` aligned whenever public APIs, module boundaries, capability ports, or security primitives change.

---

## 5. Documentation Navigation

- Overview & quick start: [README.md](README.md)
- System architecture & core packages: [docs/architecture.md](docs/architecture.md)
- Capability model, 14 optional ports & platform matrix: [docs/capability-model.md](docs/capability-model.md)
