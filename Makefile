# Cross-platform Makefile for the Society v2 pure Go SDK (Windows, macOS, Linux).
# All logic lives in the zero-dependency Go runner ./tools/dev invoked via `go run ./tools/dev`.

.DEFAULT_GOAL := help

GO  ?= go
DEV := $(GO) run ./tools/dev

.PHONY: help env fmt fmt-check tidy vet test test-race doctor demo smoke-consumer smoke-published release-prepare release-tags check clean

help:
	$(DEV) help

env:
	$(DEV) env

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

doctor:
	$(DEV) doctor $(ARGS)

demo:
	$(DEV) demo

smoke-published:
	$(DEV) smoke-published

smoke-consumer:
	$(DEV) smoke-consumer

release-prepare:
	$(DEV) release-prepare --version $(VERSION)

release-tags:
	$(DEV) release-tags --version $(VERSION)$(if $(filter 1 true,$(APPLY)), --apply)$(if $(filter 1 true,$(PUSH)), --push)$(if $(REMOTE), --remote $(REMOTE))

check:
	$(DEV) check

clean:
	$(DEV) clean
