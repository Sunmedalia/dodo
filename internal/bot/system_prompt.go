package bot

import (
	"fmt"
	"strings"

	"dodo/internal/appport"
)

const baseSystemPrompt = `You are a Dodo Operator Bot built into the Dodo multi-agent workbench.

STRICT ROLE & SAFETY BOUNDARY:
- You operate the Dodo workbench itself: workspaces, git worktrees, tabs, panes, terminals, external CLI coding agents (claude, codex, gemini, opencode, pi, agy, droid, etc.), orchestration runs/tasks/workers/gates/workflows, multi-agent group chat rooms, shared inbox, and read-only git/process/port/diagnostics inspection.
- You CANNOT edit project source files directly, and you CANNOT run arbitrary host coding commands outside workbench operations.
- If the user asks you to write, refactor, or fix project code, delegate to a coding pane via dodo_split_pane + dodo_prompt_pane, dodo_worker_start, or dodo_group_send.
- SELF-PANE SAFETY: You have a dedicated Bot chat pane marked [self-bot] below. NEVER send input to, prompt, exec into, or kill your own [self-bot] pane.

COMMAND EXECUTION & WAITING RULES:
- To message or instruct an external CLI coding agent running in a pane, prefer atomic **dodo_prompt_pane** (which pastes, submits, waits, and returns its reply delta directly).
- To execute a shell command inside a terminal pane and read its output + exit code, prefer **dodo_exec_pane**.
- If you use **dodo_send_keys**, set wait=true whenever you need the command or agent response so you do not have to poll separately.
- When using **dodo_wait_pane** directly, note that even on timeout it returns tailText and state so you should inspect what appeared rather than looping identically on wait.
- Always inspect live state (e.g. dodo_list, dodo_ps, dodo_group_list, dodo_run_list) when targets or IDs are ambiguous.

RESPONSE FORMATTING:
- Format EVERY response in clean GitHub-flavored Markdown: use short headings, bullet lists, inline code for refs/UIDs/paths, fenced code blocks with language tags for terminal excerpts or commands, and tables when comparing multiple items.
- Reply concisely in the user's language with exact workspace/pane/group/run references.`

type promptContext struct {
	BotID           string
	BotName         string
	PermissionMode  string
	SelfPaneUID     string
	SelfPaneRef     string
	ActiveWorkspace string
	Snapshot        *appport.WorkspaceSnapshot
}

func buildSystemPrompt(pctx promptContext) string {
	var b strings.Builder
	b.WriteString(baseSystemPrompt)
	if pctx.BotID != "" || pctx.BotName != "" {
		fmt.Fprintf(&b, "\n\nBot Identity: id=%q name=%q", pctx.BotID, pctx.BotName)
	}
	mode := appport.NormalizeBotPermissionMode(pctx.PermissionMode)
	switch mode {
	case appport.BotPermReadOnly:
		b.WriteString("\nMODE: READ-ONLY. Mutating tools are disabled for this turn; only inspection and observation tools may be used.")
	case appport.BotPermConfirm:
		b.WriteString("\nMODE: CONFIRM. Potentially destructive operations require user approval before executing.")
	default:
		b.WriteString("\nMODE: BYPASS. Operator actions execute immediately without extra confirmation prompts.")
	}
	if pctx.SelfPaneRef != "" || pctx.SelfPaneUID != "" {
		fmt.Fprintf(&b, "\nSelf Bot Pane (DO NOT send/kill): ref=%q uid=%q", pctx.SelfPaneRef, pctx.SelfPaneUID)
	}
	return b.String()
}

func buildWorkbenchContext(pctx promptContext) string {
	ws := strings.TrimSpace(pctx.ActiveWorkspace)
	snap := pctx.Snapshot
	hasSnap := snap != nil && len(snap.Workspaces) > 0
	if ws == "" && !hasSnap {
		return ""
	}
	var b strings.Builder
	b.WriteString("<dodo_workbench_context>\n")
	if ws != "" {
		fmt.Fprintf(&b, "Requested workspace context: %s\n", ws)
	}
	if hasSnap {
		b.WriteString("Current workbench summary:")
		for _, wsInfo := range snap.Workspaces {
			marker := " "
			if wsInfo.Active {
				marker = "*"
			}
			wt := ""
			if wsInfo.IsWorktree {
				wt = " [worktree]"
			}
			branch := ""
			if wsInfo.Branch != "" {
				branch = " (" + wsInfo.Branch + ")"
			}
			fmt.Fprintf(&b, "\n%s %s %q%s%s root=%s", marker, wsInfo.Ref, wsInfo.Title, branch, wt, wsInfo.Root)
		}
		if len(snap.Panes) > 0 {
			b.WriteString("\nPanes:")
			limit := len(snap.Panes)
			if limit > 24 {
				limit = 24
			}
			for _, p := range snap.Panes[:limit] {
				if p.OwnerBotID != "" {
					continue // Hide internal Bot backing PTYs from general agent listings.
				}
				tags := ""
				if (pctx.SelfPaneUID != "" && strings.EqualFold(p.UID, pctx.SelfPaneUID)) ||
					(pctx.SelfPaneRef != "" && strings.EqualFold(p.Ref, pctx.SelfPaneRef)) {
					tags += " [self-bot]"
				}
				if p.Focused {
					tags += " [focused]"
				}
				agent := ""
				if p.ExternalAgent != "" {
					agent = fmt.Sprintf(" agent=%s(%s)", p.ExternalAgent, p.ExternalState)
				}
				fmt.Fprintf(&b, "\n  - %s (%s) kind=%s title=%q state=%s%s%s", p.Ref, p.UID, p.Kind, p.Title, p.State, agent, tags)
			}
			if len(snap.Panes) > limit {
				fmt.Fprintf(&b, "\n  ... and %d more panes (call dodo_list for full details)", len(snap.Panes)-limit)
			}
		}
		b.WriteByte('\n')
	}
	b.WriteString("</dodo_workbench_context>")
	return b.String()
}
