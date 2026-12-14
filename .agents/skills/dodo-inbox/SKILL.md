---
name: dodo-inbox
description: Exchange asynchronous messages, handoffs, and hook alerts across AI harnesses using Dodo's shared multi-harness inbox via `dodo inbox` (alias `dodo mux inbox`) or the built-in Dodo Agent `Inbox` tool. Use when coordinating parallel agents (Dodo, Claude Code, Codex, Gemini CLI, Antigravity/AGY, Pi, OpenCode, human), checking unread hook/permission alerts, posting direct `@agent` handoffs, acknowledging processed messages, or watching live `inbox.message` events.
tags: [inbox, messaging, multi-agent, handoff, collaboration, dodo]
user-invocable: true
---

# Dodo Shared Inbox (`dodo inbox` / `Inbox` Tool)

Dodo maintains a per-project shared mailbox so parallel AI harnesses (Dodo Native Agent, Claude Code, Codex, Gemini CLI, AGY, Pi, OpenCode) and the human operator can exchange handoffs and observe hook alerts asynchronously.

## 1. Choose the Right Interface

| Context | Use |
|---|---|
| Inside Dodo Native Agent | Built-in `Inbox` tool (`action: "list" \| "send" \| "ack"`) — available even in read-only modes (`plan`/`ask`/`review`), zero shell overhead |
| External CLI harness or shell script | `dodo inbox <list\|send\|ack\|watch\|clear\|path>` (or `dodo mux inbox ...`) — always pass `--json` when parsing |
| Need immediate interactive PTY input or synchronous turn wait | Use `dodo mux send` (`dodo-mux` skill) instead of Inbox |
| Need automatic turn-start delivery to hooked peers | Install hooks (`dodo-hooks` skill) + post direct `--to <agent>` messages |

### Online Daemon vs Offline JSONL Fallback
- When a Dodo daemon is reachable, `dodo inbox` routes over `mux.inbox` RPC (publishing live `inbox.message` events and updating the TUI Inbox tab & unread badge immediately).
- When no daemon is running (or `--inbox-file <path>` is passed), `list`, `send`, `ack`, and `clear` automatically fall back to the cross-process file-locked JSONL file (`$DODO_INBOX_FILE` or `<UserConfigDir>/dodo/inbox/<sha256(root)[:16]>.jsonl`). For those four commands, passing an unreachable explicit `--socket` or `--daemon` returns an error instead of silently falling back offline.
- **`dodo inbox path` behaves differently**: it does **not** accept `--inbox-file`, and even when an explicit `--socket` or `--daemon` is unreachable, it silently falls back to the computed local path and exits `0`. Do **not** use `dodo inbox path` to verify daemon connectivity (use `dodo inbox list --limit 1 --json` or `dodo mux ls --json`).

## 2. Addressing & Automatic Context Injection

- **Direct message (`--to codex`, `@codex`, or pane ref/UID `w1:t1:p2` / `pn_...`)**:
  - Recipient names are normalized (leading `@` stripped, lowercased).
  - Visible to that recipient, broadcasts/all views, and the human operator.
  - **Auto-injected at turn start** (up to 5 unread messages in the same workspace) into hooked `claude`, `gemini`, `codex`, `agy`, and `pi` sessions, and automatically marked read for that agent upon injection.
- **Broadcast (`--to "*"` or omitted)**:
  - Visible to everyone in the workspace and surfaced in Dodo's TUI Inbox tab & toast notifications.
  - **Not** auto-injected into external agent prompts (keeps prompts noise-free).

## 3. Standard Workflows

### A. Read Unread Messages Addressed to Your Harness
```sh
# Direct + broadcasts unread by codex (scoped to $DODO_WORKSPACE_ID inside Dodo, or all workspaces outside):
dodo inbox list --to codex --unread --json

# ONLY direct @codex messages (exclude broadcasts):
dodo inbox list --to codex --direct --unread --json

# Incremental polling since last seen ID across all workspaces:
dodo inbox list --since 42 --reader codex --all --json

# Filter hook alerts (permission / error / done / hook):
dodo inbox list --kind permission --unread --json
```
Inside a Dodo Native Agent, call the built-in tool:
```json
{"action": "list", "to": "dodo", "unread_only": true, "limit": 20}
```

### B. Send a Handoff or Status Update
```sh
# Direct handoff with concise title + attached file path:
dodo inbox send --from claude --to codex \
  --title "Auth middleware ready for tests" \
  --file internal/auth/middleware.go \
  "Refactored token validation; please add unit tests for expired JWTs."

# Multi-line body from stdin (when non-TTY):
cat handoff.md | dodo inbox send --from claude --to dodo --title "Design notes"

# Broadcast status to workspace + human TUI:
dodo inbox send --from codex --to "*" --kind done "All auth tests pass (go test -race ./...)"
```

### C. Acknowledge Processed Messages
```sh
# Mark specific message IDs read for your agent identity:
dodo inbox ack --reader codex 12 13 --json

# Mark all messages up to ID 15 read (IDs start at 1):
dodo inbox ack --reader codex --up-to 15 --json

# Mark all messages read for your agent identity:
dodo inbox ack --reader codex --all --json
```

### D. Watch Live Messages
```sh
# Stream indefinitely until interrupted (requires running daemon):
dodo inbox watch --json

# Bounded watch with timeout (use `dodo mux events`):
dodo mux events --types inbox.message --timeout 60s --json
```

### E. Inspect Storage Path, TUI Tab, or Clear Old Messages
```sh
dodo inbox path --json                   # Print backing JSONL path
dodo mux capture -t inbox                # Snapshot the TUI Inbox tab
dodo inbox clear -w 2 --json             # Clear workspace 2 messages
dodo inbox clear --all --json            # Clear all workspaces
```

## 4. Rules & Guardrails for Harnesses

1. **Always set `--from <your-agent-id>` on `dodo inbox send`** (CLI default is `"cli"`) so peers and the human know the sender and can reply directly to `@<your-agent-id>`.
2. **Always set `--reader <your-agent-id>` on `dodo inbox ack`** (CLI default is `"human"`) so automated agents never clear the human operator's TUI unread badge. Note that `ack` operates across the project inbox (no `-w` filter), so prefer explicit message IDs or `--up-to <id>` over `--all` when running parallel worktrees.
3. **Pass `--reader <your-agent-id>` on `dodo inbox list --json` when omitting `--unread`**: without `--unread`, the JSON response's `unread` count defaults to `"human"` unless `--reader` is set.
4. **Never pass `--up-to 0` to `dodo inbox ack`**: message IDs start at `1` (`--up-to 0` returns an error — use `--all` instead). Also note that omitting `--all`, `--up-to`, and explicit IDs defaults to `--all`.
5. **Use `dodo mux events --types inbox.message --timeout <dur> --json` for bounded waits**: `dodo inbox watch` has no `--timeout` flag and runs until killed.
6. **Pass `--workspace <id>` or `--all` when running `dodo inbox clear` offline** without `$DODO_WORKSPACE_ID` set.
7. **Keep messages concise**: the store retains the latest 300 messages, truncating titles at 160 bytes and bodies at 4 KiB. Put large diffs or logs in workspace files and link them with `--file <path>`.

For the full CLI flag matrix, native `Inbox` tool schema, `inbox.Message` JSONL schema, and `mux.inbox` batch RPC format, read [references/protocol.md](references/protocol.md).
