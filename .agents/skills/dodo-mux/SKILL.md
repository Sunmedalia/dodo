---
name: dodo-mux
description: Control and orchestrate Dodo terminal & AI-agent workspaces via `dodo mux` (alias `dodo mx`). Use when an external or inner agent harness needs to start or inspect a Dodo daemon, run commands in persistent PTYs, split panes/tabs, manage Git worktree workspaces, drive interactive TUIs or peer CLI agents (Claude Code, Codex, Gemini CLI), supervise Dodo Agent panes, approve permissions, stream live events, apply declarative layouts, or run headless `dodo --agent-run`.
tags: [terminal, multiplexer, tmux, worktree, agent-orchestration, dodo]
user-invocable: true
---

# Dodo Mux (`dodo mux` / `dodo mx`)

Use `dodo mux` to control a running Dodo workbench daemon from any agent harness or script. Always pass `--json` when parsing results programmatically.

For external CLI agent hook bridging (`dodo hook`), shared multi-harness messaging (`dodo inbox`), and supervised worker runs/DAGs (`dodo run` / `dodo worker`), also see companion skills `dodo-hooks`, `dodo-inbox`, and `dodo-orchestration`.

## 1. Connect to a Daemon

- **Inside a Dodo terminal or agent pane**: `$DODO_DAEMON_SOCK`, `$DODO_DAEMON_ID`, `$DODO_WORKSPACE_REF`, `$DODO_WORKSPACE_UID`, `$DODO_TAB_REF`, `$DODO_PANE_REF`, `$DODO_PANE_UID`, and `$DODO_INBOX_FILE` are auto-injected — `dodo mux` connects with zero flags.
- **From an external harness** (Claude Code, Codex, Gemini CLI, Antigravity, scripts):
  1. Ensure a headless daemon is running (idempotent — reuses an existing daemon for that directory):
     ```sh
     dodo mux start /path/to/repo --json
     ```
  2. Target it with `--socket <path>`, `--daemon <id-prefix>`, or `--dir /path/to/repo` (if `cwd` matches a daemon root or only one daemon is running, auto-discovery works without flags; list daemons with `dodo mux ls --daemons --json`).
  3. Inspect live workspaces, tabs, panes, foreground processes, detected CLI agents, and external hook status:
     ```sh
     dodo mux ls --json
     ```

> **Never run `dodo mux attach`** from a non-interactive harness — it requires a real interactive TTY.

## 2. Choose the Right Pattern

| Need | Recommended Command |
|---|---|
| Fast one-off command (clean output + exit code) | `dodo mux exec --dir <repo> --json "<cmd>"` |
| Stateful shell command (keeps `cd`, `export`, venv) | `dodo mux exec --in-pane --create -t <pane> --json "<cmd>"` |
| Background dev server / watcher / interactive TUI | `dodo mux split -v -k terminal --title srv -d` → `send -t srv "<cmd>" Enter --wait-match "<ready-re>" --timeout 30s --capture` |
| Drive a peer CLI agent inside a terminal pane | `dodo mux send -t agent:claude --paste --enter --delay 80ms "<prompt>" --stable 2s --timeout 2m --capture` |
| Drive a Dodo Agent pane | `dodo mux send -t agent "<prompt>" --wait-idle --wait-permission --timeout 5m --capture --json` |
| Unblock an Agent waiting on permission | `dodo mux permissions --json` → `dodo mux approve --id <perm-id> --allow` (or `--always` / `--deny` / `--cancel`) |
| Parallel isolated branch work | `dodo mux new-workspace --worktree <slug> --kind terminal --json` |
| Watch without polling | `dodo mux wait` (exit `124` on timeout), `dodo mux events --json`, or `dodo mux follow -t <pane>` |
| Bulk multi-step setup in 1 socket round-trip | `dodo mux batch --stop-on-error < ops.jsonl` or `dodo mux apply layout.json` |
| One-shot headless Dodo agent (no daemon needed) | `dodo --agent-run "<prompt>" --agent-mode auto --agent-auto-approve --agent-json` |
| Supervised worker runs, task DAGs, decision gates & workflows | Use `dodo worker` / `dodo run` / `dodo task` / `dodo gate` (`dodo-orchestration` skill) |
| Bridge external CLI hooks or async peer handoffs | Use `dodo hook` (`dodo-hooks` skill) / `dodo inbox` (`dodo-inbox` skill) |

## 3. Target Addressing (`-t`)

| Format | Meaning |
|---|---|
| `""` / `active` / `.` | Active pane (or `$DODO_PANE_REF` / `$DODO_PANE_UID` when inside the same Dodo daemon) |
| `w1:t2:p5` / `pn_<hex>` | Canonical scoped pane ref (also `w1:t2`, `w1`) or persistent opaque UID (`pn_…`, `tb_…`, `ws_…`) — preferred in scripts |
| `last` / `next` / `prev` | Previously focused pane, or next/prev visible pane (`{last}`/`{next}`/`{prev}` also accepted) |
| `left` / `right` / `up` / `down` | Directional neighbor in current tab |
| `term` / `agent` / `diff` / `files` / `inbox` / `config` | First matching kind (active tab visible → hidden keep-alive → other tabs → other workspaces); aliases: `shell`/`sh`, `ai`/`chat`, `review`, `file`/`code`/`viewer`, `messages`/`mail`, `settings` |
| `ws:pane` / `ws:t<N>:p<M>` | Scoped by workspace (`wN`, `ws_<hex>`, title, or branch) and optional tab (`tN`, `tb_<hex>`, or title), e.g. `fix-auth:term`, `w1:t2:p5`, `fix-auth:t2.term` |
| `uid:X` / `ref:X` / `title:X` / `cwd:X` / `agent:X` / `kind:X` | Predicate selectors (`agent:claude` matches both Agent panes and terminal-hosted CLI agents) |
| `state:busy\|idle\|perm\|hidden\|exited` | State predicate selector (`running` aliases `busy`; `permission`/`blocked` alias `perm`) |

## 4. Standard Workflows

### A. Spawn a Terminal, Run Tests, Capture Clean Output
```sh
PANE=$(dodo mux split -v -k terminal -c ./api --title tests -d)
dodo mux send -t "$PANE" "go test ./..." Enter --wait-idle --timeout 2m --capture -J
```
- Use `-J` (`--join-wrapped`) so long URLs, stack traces, or JSON lines do not wrap across rows.
- If the shell loaded `eval "$(dodo mux shell-init zsh)"` (or `bash`/`fish`), add `--last-cmd` to capture **only** the last command's output cleanly, and inspect `lastExitCode` in `--json`.
- For repeated checks, pass `--since-seq <feedSeq>` or `--since-hash <hash>` so unchanged screens return empty text (`changed: false`).

### B. Supervise a Dodo Agent Pane (with Permission Loop)
```sh
dodo mux send -t agent "Fix the failing unit test in auth.go" \
  --wait-idle --wait-permission --timeout 5m --capture --json
```
Inspect the exit code and JSON shape:
- **Exit `0`**: returns `MuxSendResponse` — inspect `.wait.reason`:
  - `"idle"` → turn finished; read `.capture.agent.lastAssistantText`, `.capture.agent.toolCalls`, `.capture.agent.verification`.
  - `"permission"` → agent blocked on approval; inspect `dodo mux permissions --json`, evaluate safety, run `dodo mux approve --id <id> --allow` (or `--deny`), then resume with `dodo mux wait -t agent --idle --permission --capture --json` (which returns flat `MuxWaitResponse` with `.reason` and `.capture`).
- **Exit `124` (timeout)**: stdout emits flat `MuxWaitResponse` (`{.matched: false, .reason: "timeout", .capture: {...}}`, **not** nested under `.wait`); inspect `.capture` or interrupt with `dodo mux agent -t agent cancel`.

### C. Supervise Hooked External CLI Agents in Terminal Panes
When Claude Code, Codex, Gemini CLI, AGY, Pi, or OpenCode runs inside a terminal pane with Dodo hooks installed (`dodo-hooks`):
- `dodo mux ls --json` exposes `externalAgent`, `externalAgentState` (`running|permission|completed|idle|error`), and `externalAgentMessage` on that pane.
- Because the interactive CLI remains the PTY foreground process, shell `--idle` stays `false` even after a turn ends. Use `dodo mux events` to watch canonical lifecycle events — **always start the subscription BEFORE sending the prompt**, because `mux events` has no replay buffer and only delivers events emitted after subscription:
  ```sh
  # 1. Start subscribing before sending so fast turns cannot race past agent.turn_end:
  EV_LOG=$(mktemp)
  dodo mux events -t "$PANE" --types agent.turn_end,agent.permission,agent.error --timeout 5m --json > "$EV_LOG" &
  EV_PID=$!

  # 2. Dispatch the prompt, then watch "$EV_LOG" (stop $EV_PID and remove "$EV_LOG" once handled):
  dodo mux send -t "$PANE" --paste --enter --delay 80ms "<prompt>"
  ```
- **Taking over an already-running pane**: start `dodo mux events` first, then immediately check `dodo mux ls --json` (`externalAgentState`). If the state is already `completed`, `idle`, `permission`, or `error`, act on it immediately (killing the subscriber) instead of waiting for an event that already fired.
- `dodo mux wait -t "$PANE" --permission --timeout 5m` also wakes immediately (and returns right away if already pending) when an external hook reports a permission prompt (`pendingPermissions: 1`).

### D. Parallel Git Worktree Execution
```sh
WS_JSON=$(dodo mux new-workspace --worktree fix-auth --kind terminal --json)
dodo mux exec -t fix-auth:term --in-pane --json "git status -s && go test ./..."
# Clean up when finished (--remove-worktree safely deletes a clean worktree dir):
dodo mux kill-workspace fix-auth --remove-worktree
```

### E. Event-Driven Observation (Avoid Sleep/Poll Loops)
```sh
# Wait for server readiness or process exit:
dodo mux wait -t srv --match "listening on :8080" --exit --timeout 30s --capture

# Stream workbench events as NDJSON:
dodo mux events --types pane.exited,pane.cmd_done,agent.permission,external_agent.hook,inbox.message --timeout 60s --json

# Tail live output deltas from a pane:
dodo mux follow -t srv --no-snapshot --timeout 30s
```

### F. Keep-Alive Hide/Restore & Declarative Layouts
- Hide a pane without killing its process: `dodo mux hide -t srv`; restore later with `dodo mux show -t srv` (or `dodo mux toggle terminal`).
- Snapshot and recreate multi-tab/split environments:
  ```sh
  dodo mux dump-layout > .dodo-layout.json
  dodo mux apply --new-workspace .dodo-layout.json
  ```

## 5. Rules & Guardrails for Harnesses

1. **Always pin the scoped ref (`w1:t1:p2`) or opaque UID (`pn_...`)** returned by `split` / `ls --json` for subsequent `send` / `wait` / `capture` / `kill-pane` calls so focus changes never hijack your target.
2. **Put `dodo mux exec` flags BEFORE `<cmd>`**: unlike other subcommands, `exec` stops parsing flags at the first positional argument so command flags (`ls -la`, `go test -v`) pass through verbatim.
3. **Know `send` differences by pane kind and `--stdin` behavior**:
   - Terminal panes: use `--paste --enter` (or `--stdin --paste --enter`) for multi-line text/prompts so embedded newlines never prematurely submit; tmux key names (`Enter`, `C-c`, `Esc`, `Up`, `Tab`) work when neither `-l`/`--literal` nor `--paste` is set.
   - With `--stdin` (without `--paste`), `send` automatically enables `--literal` — always pass `--enter` (`-E`) rather than a positional `Enter` token.
   - Dodo `agent` panes: positional args are joined verbatim as the prompt — do **not** append a literal `Enter` token.
4. **Respect busy protection**: `kill-pane`, `kill-workspace`, `kill-tab`, `respawn-pane`, and `apply` refuse to destroy busy agents or running foreground commands (`code: "busy"`). Inspect with `capture` first; only pass `-f`/`--force` when intentionally terminating active work.
5. **Always bound waits with `--timeout`** and handle exit code `124` explicitly (remember timeout `--json` emits flat `MuxWaitResponse`).
6. **Prefer `exec` over `send`** for non-interactive commands unless you need persistent shell state (`exec --in-pane`) or an interactive PTY (`send` + `wait`).

For the full list of subcommands, flags, tmux key specs, batch JSONL format, JSON schemas, and headless `--agent-run` options, read [references/commands.md](references/commands.md).
