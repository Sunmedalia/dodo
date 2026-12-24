package core

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"dodo/internal/daemon"
	gitservice "dodo/internal/git"
)

// CreateSharedWorkspace creates a new workspace sharing the main repository root.
func (m *WorkspaceManager) CreateSharedWorkspace(title string, initialKind PaneKind) (*Workspace, *Pane) {
	return m.CreateSharedWorkspaceIn(title, initialKind, true)
}

// CreateSharedWorkspaceIn creates a new shared workspace and optionally switches global activeWSID to it.
func (m *WorkspaceManager) CreateSharedWorkspaceIn(title string, initialKind PaneKind, activate bool) (*Workspace, *Pane) {
	if initialKind == "" {
		initialKind = PaneAgent
	}
	// Read git status before taking the lock: it spawns a subprocess and
	// every render path needs m.mu.
	branch := ""
	if st, err := m.backend.GitReadStatus(context.Background(), m.root); err == nil {
		branch = st.Branch
	}
	m.mu.Lock()
	if strings.TrimSpace(title) == "" {
		title = fmt.Sprintf("workspace-%d", m.nextWSID)
	}
	ws, p := m.newWorkspaceLocked(title, m.root, false, branch, "", initialKind)
	m.workspaces = append(m.workspaces, ws)
	if activate {
		m.activeWSID = ws.ID
	}
	wsID := ws.ID
	m.mu.Unlock()
	m.publishEvent(daemon.MuxEvent{Type: "workspace.created", WorkspaceID: wsID, Detail: title})
	m.emitChange()
	return ws, p
}

// CreateWorktreeWorkspace creates a Git worktree on a new branch and opens an isolated workspace for it.
func (m *WorkspaceManager) CreateWorktreeWorkspace(ctx context.Context, name, baseRef string, initialKind PaneKind) (*Workspace, *Pane, error) {
	return m.CreateWorktreeWorkspaceWithOptions(ctx, WorktreeCreateOptions{
		Name:        name,
		BaseRef:     baseRef,
		InitialKind: initialKind,
		Activate:    true,
	})
}

// CreateWorktreeWorkspaceIn creates a Git worktree workspace and optionally switches global activeWSID to it.
func (m *WorkspaceManager) CreateWorktreeWorkspaceIn(ctx context.Context, name, baseRef string, initialKind PaneKind, activate bool) (*Workspace, *Pane, error) {
	return m.CreateWorktreeWorkspaceWithOptions(ctx, WorktreeCreateOptions{
		Name:        name,
		BaseRef:     baseRef,
		InitialKind: initialKind,
		Activate:    activate,
	})
}

// CreateWorktreeWorkspaceWithOptions creates a Git worktree workspace and runs
// configured worktree copyFiles and setup commands (subject to TrustedFolders).
func (m *WorkspaceManager) CreateWorktreeWorkspaceWithOptions(ctx context.Context, opts WorktreeCreateOptions) (*Workspace, *Pane, error) {
	initialKind := opts.InitialKind
	if initialKind == "" {
		initialKind = PaneAgent
	}
	slug := gitservice.SanitizeWorktreeSlug(opts.Name)
	branch := opts.Name
	if !strings.Contains(branch, "/") {
		branch = "dodo/" + slug
	}
	wtDir := filepath.Join(m.root, ".worktrees", slug)
	info, err := gitservice.AddWorktree(ctx, m.root, wtDir, branch, opts.BaseRef)
	if err != nil {
		return nil, nil, err
	}

	m.mu.RLock()
	cfg := m.cfg
	m.mu.RUnlock()

	var copyRes WorktreeCopyResult
	var copyErr error
	skippedUntrusted := !opts.NoSetup && !cfg.Worktree.HasLifecycle() && cfg.HasUntrustedSkippedKey("worktree")
	if !opts.NoSetup && len(cfg.Worktree.CopyFiles) > 0 {
		copyRes, copyErr = CopyWorktreeFiles(m.root, info.Path, cfg.Worktree.CopyFiles)
	}

	m.mu.Lock()
	ws, p := m.newWorkspaceLocked(slug, info.Path, true, info.Branch, opts.BaseRef, initialKind)
	if skippedUntrusted {
		ws.SetSetupStatus(&WorktreeSetupStatus{
			State:     "skipped_untrusted",
			Message:   "worktree copyFiles/setup skipped (trust workspace in Settings to enable)",
			UpdatedAt: time.Now(),
		})
	} else if copyErr != nil {
		ws.SetSetupStatus(&WorktreeSetupStatus{
			State:       "failed",
			CopiedFiles: append([]string(nil), copyRes.Copied...),
			Message:     "copyFiles failed: " + copyErr.Error(),
			UpdatedAt:   time.Now(),
		})
	}
	m.workspaces = append(m.workspaces, ws)
	if opts.Activate {
		m.activeWSID = ws.ID
	}
	wsID := ws.ID
	m.mu.Unlock()
	m.publishEvent(daemon.MuxEvent{Type: "workspace.created", WorkspaceID: wsID, Detail: slug})
	m.emitChange()

	if !opts.NoSetup && copyErr == nil && !skippedUntrusted {
		if setupErr := m.runWorktreeSetupLifecycle(ctx, ws, cfg, copyRes, opts.WaitSetup); setupErr != nil && opts.WaitSetup {
			return ws, p, setupErr
		}
	}
	if opts.WaitSetup && copyErr != nil {
		return ws, p, copyErr
	}
	return ws, p, nil
}

// AttachExistingWorktreeWorkspace attaches an existing Git worktree directory
// on disk as a workspace (used by session resurrection when the worktree already
// exists so we never fail with git.ErrWorktreeExists).
func (m *WorkspaceManager) AttachExistingWorktreeWorkspace(ctx context.Context, title, wtDir, branch, baseRef string, initialKind PaneKind) (*Workspace, *Pane, error) {
	if initialKind == "" {
		initialKind = PaneAgent
	}
	wtDir = filepath.Clean(strings.TrimSpace(wtDir))
	if wtDir == "" {
		return nil, nil, errors.New("worktree path is required")
	}
	st, err := os.Stat(wtDir)
	if err != nil || !st.IsDir() {
		return nil, nil, fmt.Errorf("worktree directory %q does not exist", wtDir)
	}
	if gs, gerr := m.backend.GitReadStatus(ctx, wtDir); gerr == nil && gs.Branch != "" {
		branch = gs.Branch
	}
	if strings.TrimSpace(title) == "" {
		title = filepath.Base(wtDir)
	}
	m.mu.Lock()
	ws, p := m.newWorkspaceLocked(title, wtDir, true, branch, baseRef, initialKind)
	m.workspaces = append(m.workspaces, ws)
	m.activeWSID = ws.ID
	wsID := ws.ID
	m.mu.Unlock()
	m.publishEvent(daemon.MuxEvent{Type: "workspace.created", WorkspaceID: wsID, Detail: title})
	m.emitChange()
	return ws, p, nil
}

// ResetLastWorkspace replaces the sole remaining workspace wsID with a fresh
// default workspace on m.root after stopping all panes/shells/agents of wsID.
func (m *WorkspaceManager) ResetLastWorkspace(wsID int) error {
	branch := ""
	if st, err := m.backend.GitReadStatus(context.Background(), m.root); err == nil {
		branch = st.Branch
	}
	m.mu.Lock()
	idx := -1
	for i, ws := range m.workspaces {
		if ws.ID == wsID {
			idx = i
			break
		}
	}
	if idx < 0 {
		m.mu.Unlock()
		return fmt.Errorf("workspace %d not found", wsID)
	}
	oldWS := m.workspaces[idx]
	panes := make([]*Pane, 0, len(oldWS.Panes)+1)
	for _, p := range oldWS.Panes {
		panes = append(panes, p)
	}
	if oldWS.Floating != nil && oldWS.Floating.Pane != nil {
		panes = append(panes, oldWS.Floating.Pane)
	}
	freshWS, _ := m.newWorkspaceLocked("main", m.root, false, branch, "", PaneAgent)
	m.workspaces[idx] = freshWS
	m.activeWSID = freshWS.ID
	m.mu.Unlock()

	for _, p := range panes {
		if p != nil {
			var tabID int
			if p.tab != nil {
				tabID = p.tab.ID
			}
			m.publishEvent(daemon.MuxEvent{Type: "pane.closed", WorkspaceID: oldWS.ID, TabID: tabID, PaneID: p.ID, PaneUID: p.UID})
		}
		closePaneResources(p)
	}
	m.publishEvent(daemon.MuxEvent{Type: "workspace.closed", WorkspaceID: oldWS.ID, Detail: oldWS.DisplayTitle()})
	m.emitChange()
	return nil
}

// CloseWorkspace closes a workspace and stops its shells and agents (refuses
// closing the last remaining workspace). It never touches the disk; use
// RemoveWorktree afterwards to delete a worktree workspace's directory.
//
// The closed *Workspace is left untouched: renderers may still hold it while it
// is being detached, so it must not be mutated here.
func (m *WorkspaceManager) CloseWorkspace(wsID int) error {
	m.mu.Lock()
	if len(m.workspaces) <= 1 {
		m.mu.Unlock()
		return fmt.Errorf("cannot close the last workspace")
	}
	idx := -1
	for i, ws := range m.workspaces {
		if ws.ID == wsID {
			idx = i
			break
		}
	}
	if idx < 0 {
		m.mu.Unlock()
		return fmt.Errorf("workspace %d not found", wsID)
	}
	ws := m.workspaces[idx]
	panes := make([]*Pane, 0, len(ws.Panes)+1)
	for _, p := range ws.Panes {
		panes = append(panes, p)
	}
	if ws.Floating != nil && ws.Floating.Pane != nil {
		panes = append(panes, ws.Floating.Pane)
	}
	m.workspaces = append(m.workspaces[:idx], m.workspaces[idx+1:]...)
	if m.activeWSID == ws.ID {
		nextIdx := idx
		if nextIdx >= len(m.workspaces) {
			nextIdx = len(m.workspaces) - 1
		}
		m.activeWSID = m.workspaces[nextIdx].ID
	}
	m.mu.Unlock()

	for _, p := range panes {
		if p != nil {
			var tabID int
			if p.tab != nil {
				tabID = p.tab.ID
			}
			m.publishEvent(daemon.MuxEvent{Type: "pane.closed", WorkspaceID: ws.ID, TabID: tabID, PaneID: p.ID, PaneUID: p.UID})
		}
		closePaneResources(p)
	}
	m.publishEvent(daemon.MuxEvent{Type: "workspace.closed", WorkspaceID: ws.ID})
	m.emitChange()
	return nil
}

// ErrWorktreeKept reports that a workspace was closed but its worktree could not be removed.
var ErrWorktreeKept = errors.New("workspace closed, but worktree kept")

// WorktreeChangedError reports that a worktree's uncommitted changes differ from
// the ones the user confirmed discarding, so the forced removal was not run.
type WorktreeChangedError struct {
	Current gitservice.WorktreeSnapshot
}

func (e *WorktreeChangedError) Error() string {
	return fmt.Sprintf("uncommitted changes differ from the confirmed ones (now %d change(s))", e.Current.Len())
}

// RemoveWorktree deletes the directory of an already closed worktree workspace;
// its branch is always kept. With confirmed == nil the removal is safe and git
// refuses a dirty worktree. Otherwise the removal is forced, but only if the
// worktree's changes still equal confirmed, i.e. exactly what the user agreed to
// discard; if not, the returned error wraps a *WorktreeChangedError carrying the
// current changes. Every failure wraps ErrWorktreeKept.
func (m *WorkspaceManager) RemoveWorktree(ctx context.Context, root string, confirmed *gitservice.WorktreeSnapshot) error {
	return m.RemoveWorktreeWithOptions(ctx, root, confirmed, WorktreeRemoveOptions{})
}

// RemoveWorktreeWithOptions runs configured worktree teardown commands (unless
// opts.NoTeardown is set) and removes the worktree directory safely.
func (m *WorkspaceManager) RemoveWorktreeWithOptions(ctx context.Context, root string, confirmed *gitservice.WorktreeSnapshot, opts WorktreeRemoveOptions) error {
	kept := func(err error) error { return fmt.Errorf("%w: %w", ErrWorktreeKept, err) }
	m.mu.RLock()
	for _, ws := range m.workspaces {
		if filepath.Clean(ws.Root) == filepath.Clean(root) {
			m.mu.RUnlock()
			return kept(fmt.Errorf("workspace %q still uses %s", ws.DisplayTitle(), root))
		}
	}
	cfg := m.cfg
	m.mu.RUnlock()

	force := confirmed != nil || opts.Force
	if confirmed != nil {
		// Re-read right before removing: shells, agents or the user may have
		// written files since the confirmation was shown.
		current, err := gitservice.SnapshotWorktreeChanges(ctx, root)
		if err != nil {
			return kept(err)
		}
		if !current.Equal(*confirmed) {
			return kept(&WorktreeChangedError{Current: current})
		}
	}
	if !opts.NoTeardown && len(cfg.Worktree.Teardown) > 0 {
		branch := ""
		if st, err := m.backend.GitReadStatus(ctx, root); err == nil {
			branch = st.Branch
		}
		timeout := time.Duration(cfg.Worktree.EffectiveTeardownTimeoutSec()) * time.Second
		if _, err := runWorktreeLifecycleCommands(ctx, worktreeHookRunOpts{
			Phase:        "teardown",
			RepoRoot:     m.root,
			WorktreeRoot: root,
			Branch:       branch,
			Shell:        cfg.Shell,
			Timeout:      timeout,
			Commands:     cfg.Worktree.Teardown,
		}); err != nil && !opts.Force {
			return kept(err)
		}
	}
	if err := gitservice.RemoveWorktree(ctx, m.root, root, force, false); err != nil {
		return kept(err)
	}
	return nil
}

// Close tears down every agent session, terminal PTY, background task, and backend cleanly.
func (m *WorkspaceManager) Close() {
	if m.closed.Swap(true) {
		return
	}
	m.stopBackgroundDrain()
	m.stopGroupFeedback()
	m.closeGroups()
	m.bgMu.Lock()
	m.bgClosed = true
	cancel := m.bgCancel
	m.bgMu.Unlock()
	if cancel != nil {
		cancel()
	}
	close(m.termInspectStop)
	<-m.termInspectDone
	close(m.termDrainStop)
	// Ensure termDrainOnce won't spawn a new goroutine after Close, and wait if it did.
	drainerStarted := true
	m.termDrainOnce.Do(func() { drainerStarted = false })
	if drainerStarted {
		<-m.termDrainDone
	}
	m.mu.Lock()
	var panes []*Pane
	for _, ws := range m.workspaces {
		for _, p := range ws.Panes {
			panes = append(panes, p)
		}
		if ws.Floating != nil && ws.Floating.Pane != nil {
			panes = append(panes, ws.Floating.Pane)
			ws.Floating = nil
		}
		ws.Panes = nil
	}
	m.workspaces = nil
	m.mu.Unlock()
	for _, p := range panes {
		closePaneResources(p)
	}
	m.stopTermEventWorker()
	// Wait for tracked background goroutines (e.g. initial RefreshTree) to finish
	// before closing the backend so Windows directory watchers/handles cannot resurrect.
	m.bgWG.Wait()
	if m.backend != nil {
		_ = m.backend.Close()
	}
}
