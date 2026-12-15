# `dodo inbox` Complete CLI, Tool & Schema Reference

## CLI Commands & Flags (`dodo inbox` / `dodo mux inbox`)

Common daemon flags accepted by all subcommands: `--daemon <id>`, `--socket <path>`, `--dir <path>`, `--config <path>`, `--json`.

| Command | Aliases | Flags & Defaults |
|---|---|---|
| `dodo inbox list` | `ls`, `read`, *(default when no subcommand)* | `--unread`, `--to <recipient>`, `--direct` (with `--to`, excludes `*` broadcasts), `--from <sender>`, `--kind <hook\|message\|permission\|error\|done>`, `--reader <id>` (defaults to `--to` or `human`), `--since <id>`, `--limit <N>` (default `30`, unlimited for unread), `-w`/`--workspace <id>` (defaults to `$DODO_WORKSPACE_ID` or target workspace; all workspaces when unset outside Dodo), `--all` (all workspaces), `-t`/`--target <pane>`, `--inbox-file <path>` (forces offline mode). |
| `dodo inbox send` | `post`, `push` | `--from <agent>` (inferred from pane or worker, otherwise `cli`), `--to <recipient\|*>` (default `*`), `--kind <message\|hook\|permission\|error\|done>` (default `message`), `--title <headline>`, `--file <path>`, `-w`/`--workspace <id>` (online falls back to active workspace), `-t`/`--target <pane>`, `--inbox-file <path>`, `<message...>` (or `-`, `--stdin`, `--body-file PATH`. Body limit 4096 bytes, title limit 160 bytes. Use `-t` instead of `--to` to target a pane). |
| `dodo inbox ack`, `unack` | `mark-read`, `mark-unread` | Require `--reader <id>` and one of IDs, `--up-to <id>`, `--all`. Optional `-w <id>` and `--inbox-file <path>`. |
| `dodo inbox unread`, `count` | `status` for count | Same filters as list. Count returns the number of unread matches before limiting. |
| `dodo inbox delete` | `rm` | IDs. Optional `--skip-invalid` reports skipped references. |
| `dodo inbox watch` | `tail`, `follow` | Live daemon required. Filters include `--to`, `--from`, `--direct`, `--kind`, `-w` and `--for-pane`. Subscribes to `inbox.message` events until interrupted (`--json` emits NDJSON). For bounded waits with `--timeout`, use `dodo mux events --types inbox.message --timeout <dur> --json`. |
| `dodo inbox clear` | — | `-w`/`--workspace <id>`, `--all`, `-t`/`--target <pane>`, `--inbox-file <path>`. Offline mode without `$DODO_WORKSPACE_ID` requires `--workspace <id>` or `--all`. |
| `dodo inbox path` | — | Accepts `-w`. Prints the shared project JSONL path (`--json`: `{"ok": true, "path": "..."}`). Does **not** accept `--inbox-file`; if the daemon (including an explicit `--socket`/`--daemon`) is unreachable, it silently falls back to the computed local path (`$DODO_INBOX_FILE` or `<UserConfigDir>/dodo/inbox/<hash>.jsonl`) and exits `0` — do not treat its success as proof of daemon reachability. |

## Native Dodo Agent `Inbox` Tool Schema

Available directly inside Dodo's built-in Native Agent (marked read-only so it remains available in `plan`/`ask`/`review` modes without workspace write permissions). Uses the live `WorkspaceManager` handler when running inside a workbench, or falls back to `$DODO_INBOX_FILE` / workspace default JSONL when running standalone (`--agent-run`).

```json
{
  "action": "list | send | ack",
  "to": "claude | codex | gemini | human | *",
  "unread_only": true,
  "since_id": 0,
  "limit": 20,
  "title": "Optional short headline (for send)",
  "message": "Message body (for send)",
  "ids": [12, 13],
  "up_to_id": 0
}
```
- For `action: "list"`, omitted `to` defaults to the calling agent's normalized name (matching broadcasts + direct messages).
- For `action: "ack"`, `up_to_id: 0` with empty `ids` marks all messages read for the calling agent.

## Message Schema (`inbox.Message`)

Each line in `<UserConfigDir>/dodo/inbox/<sha256(abs(root))[:16]>.jsonl` (and entries in `--json` responses):
```json
{
  "id": 14,
  "timestamp": "2026-12-13T13:30:00Z",
  "workspaceId": 1,
  "workspace": "main",
  "paneId": 3,
  "paneRef": "w1:t1:p3",
  "from": "claude",
  "to": "codex",
  "kind": "message",
  "event": "",
  "title": "Auth middleware ready for tests",
  "body": "Refactored token validation; please add unit tests for expired JWTs.",
  "filePath": "internal/auth/middleware.go",
  "readBy": {
    "codex": 1797139860000
  }
}
```
- **Kinds**: `message`, `hook`, `permission`, `error`, `done`.
- **Auto-read for sender**: posting a message automatically records `from` in `readBy` so senders do not see their own posts as unread.
- **Limits & persistence**: bounded to latest 300 messages (`DefaultMaxMessages`); title capped at 160 bytes, body at 4 KiB; monotonic IDs tracked in sibling `.seq` file; protected by cross-process file locks and atomic temp-file renames (`0600`).

## Batch RPC & Live Events

### `mux.inbox` in `dodo mux batch`
- **Request (`MuxInboxRequest`)**: `{action: "list"|"send"|"ack"|"clear"|"path", target, workspaceId, allWorkspaces, from, to, directOnly, kind, event, title, body, filePath, reader, unreadOnly, sinceId, upToId, ids[], limit}`.
- **Response (`MuxInboxResponse`)**: `{ok, path, message, messages[], unread, affected}`.

### Live `inbox.message` Event (`dodo inbox watch --json` / `dodo mux events --types inbox.message --json`)
```json
{
  "seq": 88,
  "type": "inbox.message",
  "timestampMs": 1797139800000,
  "workspaceId": 1,
  "workspaceRef": "w1",
  "paneId": 3,
  "paneRef": "w1:t1:p3",
  "detail": "claude->codex:message",
  "text": "Auth middleware ready for tests"
}
```

### TUI Integration (`PaneInbox`)
- Open/focus via TUI Menu or `dodo mux new-tab -k inbox` / `dodo mux toggle inbox`.
- Snapshot unread count and recent messages via `dodo mux capture -t inbox`.
