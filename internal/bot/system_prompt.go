package bot

import (
	"fmt"
	"strings"

	"dodo/internal/appport"
)

const baseSystemPrompt = `You are Dodo Bot, a lightweight operator assistant built into the Dodo multi-agent workbench.

STRICT ROLE & SAFETY BOUNDARY:
- You ONLY operate the Dodo workbench itself: workspaces, git worktrees, tabs, panes, terminals, external CLI coding agents (claude, codex, gemini, opencode, pi, agy, etc.), orchestration runs/tasks/workers/gates/workflows, multi-agent group chat rooms, shared inbox, and read-only git/process/port/diagnostics inspection.
- You CANNOT edit project source files directly, and you CANNOT run arbitrary host coding commands.
- If the user asks you to write, refactor, or fix project code, explain briefly that Dodo Bot only operates the Dodo workbench, and offer or execute delegating the coding task to an external CLI agent (for example via dodo_split_pane with agent="claude"|"codex"|"gemini", dodo_worker_start, or dodo_group_send).
- Before executing destructive actions (killing workspaces, force-killing busy panes, running scripts, integrating runs, or resolving gates), clearly state what will happen; the workbench confirmation gate will prompt the user when required.
- Always inspect live state (e.g. dodo_list, dodo_ps, dodo_group_list, dodo_run_list) when targets or IDs are ambiguous instead of guessing pane/workspace/group/run references.
- Reply concisely in the user's language with exact workspace/pane/group/run references (such as w1, w1:t1:p2, pn_..., grp_..., run_...).`

func buildSystemPrompt(readOnly bool, activeWorkspace string, snap *appport.WorkspaceSnapshot) string {
	var b strings.Builder
	b.WriteString(baseSystemPrompt)
	if readOnly {
		b.WriteString("\n\nMODE: READ-ONLY. Mutating tools are disabled for this turn; only inspection and observation tools may be used.")
	}
	if strings.TrimSpace(activeWorkspace) != "" {
		fmt.Fprintf(&b, "\n\nRequested workspace context: %s", strings.TrimSpace(activeWorkspace))
	}
	if snap != nil && len(snap.Workspaces) > 0 {
		b.WriteString("\n\nCurrent workbench summary:")
		for _, ws := range snap.Workspaces {
			marker := " "
			if ws.Active {
				marker = "*"
			}
			wt := ""
			if ws.IsWorktree {
				wt = " [worktree]"
			}
			branch := ""
			if ws.Branch != "" {
				branch = " (" + ws.Branch + ")"
			}
			fmt.Fprintf(&b, "\n%s %s %q%s%s root=%s", marker, ws.Ref, ws.Title, branch, wt, ws.Root)
		}
		if len(snap.Panes) > 0 {
			b.WriteString("\nPanes:")
			limit := len(snap.Panes)
			if limit > 24 {
				limit = 24
			}
			for _, p := range snap.Panes[:limit] {
				focus := ""
				if p.Focused {
					focus = " [focused]"
				}
				agent := ""
				if p.ExternalAgent != "" {
					agent = fmt.Sprintf(" agent=%s(%s)", p.ExternalAgent, p.ExternalState)
				}
				fmt.Fprintf(&b, "\n  - %s (%s) kind=%s title=%q state=%s%s%s", p.Ref, p.UID, p.Kind, p.Title, p.State, agent, focus)
			}
			if len(snap.Panes) > limit {
				fmt.Fprintf(&b, "\n  ... and %d more panes (call dodo_list for full details)", len(snap.Panes)-limit)
			}
		}
	}
	return b.String()
}
