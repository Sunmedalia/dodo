---
name: dodo-orchestration
description: Coordinate supervised workers through Dodo runs, task dependencies, gates and explicit completion reports. Use for dodo worker, task, run or workflow requests and inside Dodo managed worker sessions.
---

# Dodo orchestration

When available, use the executable from `DODO_CLI` for every `dodo` command below.

When `DODO_DISPATCH_ID` is present, work on the assigned task. Keep changes in the assigned checkout. Report through WorkerReport or the CLI before ending the turn. A Stop hook only ends the turn.

```sh
dodo worker done --status succeeded --summary "Added expiry checks" --evidence "go test ./auth passed" --json
```

Use `--status failed` with the blocker if the task could not be completed. For a decision, use `dodo task ask --question "Which API?" --option v1 --option v2 --json` and pause until the answer arrives. Do not issue a completion report while awaiting a decision.

For notifications with a notice ID, confirm receipt from the receiving pane using `dodo run ack <noticeId>` or `NoticeAck`. Unacknowledged batches can arrive again after five minutes. Check current run state before acting twice. After restart, resolve outstanding gates before retrying or reporting success.

## Coordinating

Use an existing daemon or start one with `dodo mux start . --json`. For a single assignment, use `dodo worker start --agent codex --task "..." --request-id <unique-key> --json`. Keep the receipt. Reuse the same key and parameters after an uncertain transport failure.

For parallel work create a Run once with `dodo run create --title "..." --max-parallel 3 --json`. Use `dodo task create --run <runId> --id <name> --agent <agent> --task "..." --json` for each task. Add `--depends-on a,b` after creating a and b. A dependency passes summaries and paths. Inspect upstream changes before integrating.

Use `dodo run show <runId> --json` to reconcile notifications. In a script or without working hooks, use `dodo task wait <name> --run <runId> --timeout 5m --json`. Exit 124 leaves execution unchanged. For unknown states check the workspace and actual process before authorizing retry. Use `dodo gate list` to identify pending decisions.

Inspect `dodo run diff <runId>` and `dodo run artifacts <runId>` before combining changes. `dodo run integrate <runId>` creates a separate checkout for review. `dodo run verify <runId>` checks Git whitespace only. Run appropriate project tests and report results separately.
