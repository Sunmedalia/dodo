---
name: dodo-dev
description: Build, test, and verify changes to the dodo Go codebase itself (not operating dodo). Use when compiling dodo binaries, running the CI-equivalent checks (gofmt, check_arch, go vet, go test -race), or debugging test failures that only occur in remote/cloud VMs.
---

# Developing dodo

Go version is pinned by `go.mod` (`go 1.26.2`); the Go toolchain downloads it
automatically on first use. No CGO, no secrets, no `.env` needed.

## Build

```sh
go mod download
make build        # ./dodo
make build-all    # also dodo-agent, dodo-server, dodo-tui (only /dodo is gitignored; don't commit the others)
./dodo --version
```

## CI-equivalent checks (Linux)

Run these from the repo root before opening a PR (mirrors `.github/workflows/ci.yml`):

```sh
test -z "$(gofmt -l cmd internal sdk)"
python3 scripts/check_arch.py        # >800-line WARNs are soft; >1000 lines or import-boundary violations fail
go mod verify
env -u DISPLAY -u WAYLAND_DISPLAY -u SSH_CLIENT -u SSH_CONNECTION -u SSH_TTY \
  go test -race -count=1 ./...
go vet ./...
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go vet ./...
```

Use focused packages during iteration, e.g. `go test -race ./internal/tui/ -run TestName`.

## Remote VM test caveat

Cloud dev VMs export `DISPLAY` (with `xclip` installed) and `SSH_CLIENT`/`SSH_CONNECTION`.
With those set, `internal/tui` clipboard tests fail because they hit the real
X clipboard (`TestTerminalCopyModeSearchQuickHintAndOSC8Link`) or take the SSH
OSC 52-only path (`TestOSC52BurstDoesNotDeadlockUIAndCoalescesLatest`). Always
unset them for test runs, as shown above. These are not code regressions.
