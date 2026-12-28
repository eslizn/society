# Contributing to Society

Thank you for contributing to Society. All developers and automated agents working in this repository must follow the engineering specification and hard guardrails in [AGENTS.md](AGENTS.md).

## Prerequisites

- **Go 1.27+** (workspace uses `toolchain go1.27.5`)
- **Git** and **Make** (cross-platform; all build logic runs inside pure-Go `./tools/dev`)

## Local Verification

Run the full check suite before submitting a pull request:

```bash
make fmt
make check
```

`make check` executes:

1. `fmt-check` (`gofmt -s -l` across all Go files)
2. `vet` (`go vet ./...` across all 17 workspace modules)
3. `test-race` (`go test -count=1 -race ./...` across all 17 workspace modules)
4. `doctor` (workspace module sync, dependency boundaries, zero `os.Getenv`/`os.LookupEnv`, zero UI/admin imports, release metadata)
5. `demo` (`examples/sdk-demo/main.go`)
6. `smoke-consumer` (external standalone consumer build with `GOWORK=off`)

Individual commands:

```bash
make test MOD=./core/engine RUN=Publish
make doctor ARGS="--json"
make smoke-consumer
```

## Adding a New Provider

1. **Create an isolated module** under `provider/<platform>_<channel>/` (or `provider/<platform>/`) with its own `go.mod` declaring only `github.com/eslizn/society/core` (and `github.com/eslizn/society/testing/societytest` for tests) unless isolated third-party transport dependencies are approved.
2. **Follow naming and metadata rules**:
   - Use `<platform>.<runtime>` or `<platform>.<account>_<channel>` for `ProviderType`.
   - Set explicit `AccessChannel` (`official` / `private` / `mock`) and `AccountKind` on `ProviderDescriptor`.
   - Use symmetrical method verbs (`Get*`, `Set*`, `List*`, `Send*`, `Reply*`, `Add*`, `Remove*`, `Publish*`, `Delete*`).
3. **Respect hard guardrails**:
   - Never call `os.Getenv` or `os.LookupEnv` in non-test code.
   - Return `core/domain` sentinel errors (wrapped via `domain.WrapError`) — never leak raw HTTP or upstream errors.
   - Never implement CAPTCHA, WAF, or access-control bypasses.
   - Emit inbound events solely through `AccountDriver.Events()` (do not double-emit via `host.EmitEvent`).
4. **Register in the workspace**: Add the new module to `go.work`, `tools/dev/doctor.go`, `tools/dev/dev_test.go`, and `tools/dev/release.go` smoke imports.
5. **Pass the TCK**: Add tests executing `societytest.RunProviderTCK` covering `CoreSuite` and every implemented optional port.
6. **Update documentation**: Keep `README.md`, `docs/capability-model.md`, `docs/architecture.md`, and `AGENTS.md` in sync.

## Multi-Module Release Process

Because Society uses a 17-module Go workspace with independent `go.mod` files, releases use Go submodule tags in dependency order (`core/vX.Y.Z`, then `sdk`, `testing/societytest`, `tools/dev`, all `provider/*`, and finally root `vX.Y.Z`):

```bash
# 1. Align all internal require versions in go.mod files
make release-prepare VERSION=v0.1.0

# 2. Run the full verification suite including GOWORK=off consumer smoke test
make fmt && make check

# 3. Preview tags in dependency order (dry-run)
make release-tags VERSION=v0.1.0

# 4. After committing and pushing master, create and push all 17 annotated tags
make release-tags VERSION=v0.1.0 APPLY=1 PUSH=1
```

> Note: The root module path is `github.com/eslizn/society` (no `/v2` suffix), so valid tags are `v0.x.y` or `v1.x.y` per Go Semantic Import Versioning.

### Post-publication verification

After publishing all tags, run `make smoke-published` from the release checkout. Unlike the offline `make smoke-consumer` used by CI, this uses the configured Go module source, a fresh module cache, no local replacements and GOWORK=off. It downloads and verifies all workspace modules at the release version before building and running the consumer. This command does not publish or push anything. It requires read access to the release modules.
