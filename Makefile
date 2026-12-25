# Cross-platform Makefile for Society v2 (Windows, macOS, Linux).
# All complex logic lives in the zero-dependency Go runner ./tools/dev
# invoked via `go run ./tools/dev` — no bash/sh loops or external scripts.

.DEFAULT_GOAL := help

GO  ?= go
DEV := $(GO) run ./tools/dev

.PHONY: help env build build-all install run serve dev status \
	config-explain config-schema call doctor keygen demo \
	fmt fmt-check tidy vet test test-race test-bridges check \
	gen gen-check docker clean

help:
	$(DEV) help

env:
	$(DEV) env

build:
	$(DEV) build$(if $(OUT), --out $(OUT))$(if $(GOOS), --os $(GOOS))$(if $(GOARCH), --arch $(GOARCH))$(if $(CGO), --cgo $(CGO))

build-all:
	$(DEV) build-all$(if $(OUT_DIR), --out-dir $(OUT_DIR))$(if $(PLATFORMS), --platforms $(PLATFORMS))$(if $(CGO), --cgo $(CGO))

install:
	$(DEV) install

run: serve

serve:
	$(DEV) serve$(if $(LISTEN), --listen $(LISTEN))$(if $(STORAGE), --storage $(STORAGE))$(if $(DSN), --dsn $(DSN))$(if $(CONFIG), --config $(CONFIG))$(if $(SECRET_KEY_FILE), --secret-key-file $(SECRET_KEY_FILE))$(if $(filter 1 true,$(ENABLE_MCP)), --enable-mcp)$(if $(filter 1 true,$(ENABLE_BRIDGE_WS)), --enable-bridge-ws)$(if $(ARGS), -- $(ARGS))

dev:
	$(DEV) dev$(if $(LISTEN), --listen $(LISTEN))$(if $(STORAGE), --storage $(STORAGE))$(if $(DSN), --dsn $(DSN))$(if $(CONFIG), --config $(CONFIG))$(if $(SECRET_KEY_FILE), --secret-key-file $(SECRET_KEY_FILE))$(if $(filter 1 true,$(ENABLE_MCP)), --enable-mcp)$(if $(filter 1 true,$(ENABLE_BRIDGE_WS)), --enable-bridge-ws)$(if $(ARGS), -- $(ARGS))

status:
	$(DEV) status $(ARGS)

config-explain:
	$(DEV) config-explain $(ARGS)

config-schema:
	$(DEV) config-schema $(ARGS)

call:
	$(DEV) call $(ARGS)

doctor:
	$(DEV) doctor $(ARGS)

keygen:
	$(DEV) keygen$(if $(OUT), --out $(OUT))$(if $(filter 1 true,$(FORCE)), --force)

demo:
	$(DEV) demo$(if $(MODE), --mode $(MODE))$(if $(ENDPOINT), --endpoint $(ENDPOINT))$(if $(API_KEY), --api-key $(API_KEY))

fmt:
	$(DEV) fmt

fmt-check:
	$(DEV) fmt --check

tidy:
	$(DEV) tidy$(if $(MOD), --module $(MOD))

vet:
	$(DEV) vet$(if $(MOD), --module $(MOD))

test:
	$(DEV) test$(if $(MOD), --module $(MOD))$(if $(RUN), --run $(RUN))$(if $(filter 1 true,$(COVER)), --cover)$(if $(filter 1 true,$(VERBOSE)), --verbose)

test-race:
	$(DEV) test --race$(if $(MOD), --module $(MOD))$(if $(RUN), --run $(RUN))$(if $(filter 1 true,$(COVER)), --cover)$(if $(filter 1 true,$(VERBOSE)), --verbose)

test-bridges:
	$(DEV) test-bridges$(if $(BIN), --bin $(BIN))

check:
	$(DEV) check

gen:
	$(DEV) gen

gen-check:
	$(DEV) gen --check

docker:
	$(DEV) docker$(if $(IMAGE), --image $(IMAGE))

clean:
	$(DEV) clean
