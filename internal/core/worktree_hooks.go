package core

import (
	"context"
	"fmt"
	"strings"
	"time"

	"dodo/internal/config"
	"dodo/internal/core/events"
	"dodo/internal/core/hookctrl"
	"dodo/internal/terminal"
)

// Re-export worktree hook status/copy types from internal/core/hookctrl.
type (
	WorktreeSetupStatus = hookctrl.WorktreeSetupStatus
	WorktreeCopyResult  = hookctrl.WorktreeCopyResult
	worktreeHookRunOpts = hookctrl.WorktreeHookRunOpts
)

// WorktreeCreateOptions controls optional lifecycle behavior when creating a
// Git worktree workspace.
type WorktreeCreateOptions struct {
	Name        string
	BaseRef     string
	InitialKind PaneKind
	Activate    bool
	NoSetup     bool
	WaitSetup   bool
}

// WorktreeRemoveOptions controls optional teardown behavior when removing a
// Git worktree directory.
type WorktreeRemoveOptions struct {
	NoTeardown bool
	Force      bool
}

// CopyWorktreeFiles copies configured relative paths or globs from repoRoot into wtRoot.
func CopyWorktreeFiles(repoRoot, wtRoot string, patterns []string) (WorktreeCopyResult, error) {
	return hookctrl.CopyWorktreeFiles(repoRoot, wtRoot, patterns)
}

func runWorktreeLifecycleCommands(ctx context.Context, opts worktreeHookRunOpts) (string, error) {
	if strings.TrimSpace(opts.Shell) == "" {
		opts.Shell = terminal.DefaultShell()
	}
	return hookctrl.RunWorktreeLifecycleCommands(ctx, opts)
}

func (m *WorkspaceManager) runWorktreeSetupLifecycle(ctx context.Context, ws *Workspace, cfg config.Config, copyRes WorktreeCopyResult, wait bool) error {
	if ws == nil {
		return nil
	}
	wsID := ws.ID
	wsRef := ws.ScopeRef()
	wsUID := ws.UID
	wtRoot := ws.Root
	branch := ws.Branch
	setupCmds := append([]string(nil), cfg.Worktree.Setup...)
	timeout := time.Duration(cfg.Worktree.EffectiveSetupTimeoutSec()) * time.Second
	shell := cfg.Shell

	if len(setupCmds) == 0 {
		if len(copyRes.Copied) > 0 {
			msg := fmt.Sprintf("copied %d file(s): %s", len(copyRes.Copied), strings.Join(copyRes.Copied, ", "))
			ws.SetSetupStatus(&WorktreeSetupStatus{
				State:       "ok",
				CopiedFiles: append([]string(nil), copyRes.Copied...),
				Message:     msg,
				UpdatedAt:   time.Now(),
			})
			m.publishEvent(events.Event{
				Type:        "worktree.setup.finished",
				WorkspaceID: wsID,
				Detail:      msg,
			})
			m.emitChange()
		}
		return nil
	}

	ws.SetSetupStatus(&WorktreeSetupStatus{
		State:       "running",
		CopiedFiles: append([]string(nil), copyRes.Copied...),
		Message:     fmt.Sprintf("running %d setup command(s)…", len(setupCmds)),
		UpdatedAt:   time.Now(),
	})
	m.publishEvent(events.Event{
		Type:        "worktree.setup.started",
		WorkspaceID: wsID,
		Detail:      fmt.Sprintf("%d command(s)", len(setupCmds)),
	})
	m.emitChange()

	run := func(runCtx context.Context) error {
		out, err := runWorktreeLifecycleCommands(runCtx, worktreeHookRunOpts{
			Phase:        "setup",
			RepoRoot:     m.root,
			WorktreeRoot: wtRoot,
			Branch:       branch,
			WorkspaceRef: wsRef,
			WorkspaceUID: wsUID,
			Shell:        shell,
			Timeout:      timeout,
			Commands:     setupCmds,
		})
		if err != nil {
			ws.SetSetupStatus(&WorktreeSetupStatus{
				State:       "failed",
				CopiedFiles: append([]string(nil), copyRes.Copied...),
				Message:     err.Error(),
				Output:      out,
				UpdatedAt:   time.Now(),
			})
			m.publishEvent(events.Event{
				Type:        "worktree.setup.failed",
				WorkspaceID: wsID,
				Detail:      err.Error(),
				Text:        out,
			})
			m.emitChange()
			return err
		}
		msg := fmt.Sprintf("setup completed (%d command(s))", len(setupCmds))
		if len(copyRes.Copied) > 0 {
			msg = fmt.Sprintf("copied %d file(s), %s", len(copyRes.Copied), msg)
		}
		ws.SetSetupStatus(&WorktreeSetupStatus{
			State:       "ok",
			CopiedFiles: append([]string(nil), copyRes.Copied...),
			Message:     msg,
			Output:      out,
			UpdatedAt:   time.Now(),
		})
		m.publishEvent(events.Event{
			Type:        "worktree.setup.finished",
			WorkspaceID: wsID,
			Detail:      msg,
			Text:        out,
		})
		m.emitChange()
		return nil
	}

	if wait {
		return run(ctx)
	}
	m.spawnBG(func(bgCtx context.Context) {
		_ = run(bgCtx)
	})
	return nil
}
