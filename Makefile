.PHONY: build build-all build-windows test check check-modules lint-arch run bench soak test-upgrade-compat clean

BUILD_ID ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo dev)
LDFLAGS ?= -s -w -X main.buildID=$(BUILD_ID)

build:
	go build -trimpath -ldflags "$(LDFLAGS)" -o dodo ./cmd/dodo

build-all: build
	go build -trimpath -ldflags "$(LDFLAGS)" -o dodo-agent ./cmd/dodo-agent
	go build -trimpath -ldflags "$(LDFLAGS)" -o dodo-server ./cmd/dodo-server
	go build -trimpath -ldflags "$(LDFLAGS)" -o dodo-tui ./cmd/dodo-tui

build-windows:
	@ver=$$(awk -F'"' '/^[[:space:]]*version[[:space:]]*=[[:space:]]*"/ {print $$2; exit}' cmd/dodo/main.go); \
	go run ./cmd/winres --version "$$ver" --arch amd64 --out cmd/dodo/rsrc_windows_amd64.syso; \
	trap 'rm -f cmd/dodo/rsrc_windows_amd64.syso' EXIT; \
	GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o dodo.exe ./cmd/dodo

run:
	go run ./cmd/dodo .

test:
	go test ./...

lint-arch:
	python3 scripts/check_arch.py

check-modules:
	python3 scripts/check_arch.py
	go test -race ./internal/daemon/... ./internal/terminal/... ./internal/term/... ./internal/client/... ./internal/ui/... ./internal/cli/...
	go test -race ./internal/core/...

check:
	python3 scripts/check_arch.py
	go test -race ./...
	go vet ./...

bench:
	go test ./internal/agent/harness ./internal/agent/tools ./internal/review ./internal/search -run '^$$' -bench . -benchmem -count=3

SOAK_ARGS ?= --quick

soak:
	go test -race -count=1 -v ./internal/server -run 'Test(MultiProjectMultiPTYConcurrentSoak|RealPTYMultiWorkspaceLifecycleLeakCheck)'
	@bin=$$(mktemp "$${TMPDIR:-/tmp}/dodo-soak-bin.XXXXXX"); \
	trap 'rm -f "$$bin"' EXIT; \
	go build -trimpath -ldflags "$(LDFLAGS)" -o "$$bin" ./cmd/dodo && \
	python3 scripts/soak_workbench.py --bin "$$bin" $(SOAK_ARGS)

test-upgrade-compat:
	go test -race -count=1 ./internal/core ./internal/server -run 'Test(RPCCompatibility|CrossVersion|WorkbenchSnapshot)'
	go test -race -count=1 ./internal/cli -run 'Test(CLICompatibility|CLIUpgradeCompat)'
	@bin=$$(mktemp "$${TMPDIR:-/tmp}/dodo-compat-bin.XXXXXX"); \
	trap 'rm -f "$$bin"' EXIT; \
	go build -trimpath -ldflags "$(LDFLAGS)" -o "$$bin" ./cmd/dodo && \
	python3 scripts/test_upgrade_compat.py --candidate-bin "$$bin" $(if $(BASELINE_BIN),--baseline-bin "$(BASELINE_BIN)") $(if $(BASELINE_TAG),--baseline-tag "$(BASELINE_TAG)")

clean:
	rm -f dodo dodo.exe dodo-agent dodo-server dodo-tui cmd/dodo/rsrc_windows_*.syso coverage.out
