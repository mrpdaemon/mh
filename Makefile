# The only build entry point, for people and agents alike (docs/design/m0.md §4.1).
# Go runs directly when it's on PATH; otherwise inside the toolbox container
# named by GO_TOOLBOX, which keeps the working directory but not the environment.

GO_TOOLBOX ?= go-dev
PREFIX     ?= $(HOME)/.local
PKG        ?= ./...
RUN        ?=
TESTFLAGS  ?=

VERSION := $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -X main.version=$(VERSION)

COMPLETIONS := $(PREFIX)/share/bash-completion/completions

# Single-quote $(1) for the shell.
sq = '$(subst ','\'',$(1))'

# GO*, CGO_* and MH_* variables set in the environment or on the make command line.
FORWARD_VARS := $(foreach v,$(filter GO% CGO_% MH_%,$(.VARIABLES)),$(if $(filter environment command,$(firstword $(origin $v))),$(v)))

ifneq ($(shell command -v go 2>/dev/null),)
  WITH_GO :=
else ifneq ($(shell command -v toolbox 2>/dev/null),)
  # toolbox run reports exit code 127 (command not found) as 0, so turn it into 1.
  CATCH_127 = env "$$@"; rc=$$?; [ $$rc -ne 127 ] || { \
    echo "command not found in toolbox container $$0: install it there, or set GO_TOOLBOX to a container with Go, gofmt and golangci-lint" >&2; \
    exit 1; }; exit $$rc
  WITH_GO := toolbox run -c $(GO_TOOLBOX) env $(foreach v,$(FORWARD_VARS),$(call sq,$(v)=$(value $(v)))) \
    sh -c $(call sq,$(CATCH_127)) $(call sq,$(GO_TOOLBOX))
  # scripts/check.sh stops what has this variable. Only processes in the container
  # may get it: what toolbox and podman start outside can outlive the run.
  unexport MH_TEST_CHECK
else
  WITH_GO = $(error go is not on PATH and toolbox is not installed: install Go 1.27+, or create a toolbox container with Go and set GO_TOOLBOX (default go-dev))
endif

# Echo a Go command, then run it (in the container if needed). The forwarded
# variables aren't echoed, since GO* can match credentials such as GOOGLE_*.
gorun = @echo $(call sq,$(1)) && $(WITH_GO) $(1)

.DEFAULT_GOAL := build
.PHONY: build install test test-race e2e lint fmt golden tidy check

build:
	$(call gorun,CGO_ENABLED=0 go build -ldflags '$(LDFLAGS)' -o bin/mh ./cmd/mh)

install: build
	bin/mh completion bash > bin/mh.bash
	install -d "$(PREFIX)/bin" "$(COMPLETIONS)"
	install -m 0755 bin/mh "$(PREFIX)/bin/mh"
	install -m 0644 bin/mh.bash "$(COMPLETIONS)/mh"

test:
	$(call gorun,go test $(PKG) -run $(call sq,$(RUN)) $(TESTFLAGS))

test-race:
	$(call gorun,CGO_ENABLED=1 go test -race $(PKG) -run $(call sq,$(RUN)) $(TESTFLAGS))

# The tests build mh in a subprocess, so Go's test cache misses changes to its code.
e2e:
	$(call gorun,MH_E2E=1 go test -count=1 ./e2e/... -run $(call sq,$(RUN)) $(TESTFLAGS))

lint:
	$(call gorun,golangci-lint run ./...)
	$(call gorun,sh -c 'files=$$(gofmt -l .) || exit; test -z "$$files" || { echo "gofmt needed:"; echo "$$files"; exit 1; }')
	sh scripts/hygiene.sh

fmt:
	$(call gorun,gofmt -w .)

golden:
	$(call gorun,go test ./internal/prompt -update)

tidy:
	$(call gorun,go mod tidy)

# Runs lint, test and e2e at the same time, and all of them even if one fails.
check:
	@$(WITH_GO) true # starts the container if needed, once and outside the phases
	@sh scripts/check.sh $(MAKE) --no-print-directory
