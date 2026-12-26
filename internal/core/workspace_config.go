package core

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"dodo/internal/config"
	"dodo/internal/core/events"
	gitservice "dodo/internal/git"
	"dodo/internal/terminal"
	"dodo/internal/workspace"
)

// TerminalThemeColors aliases terminal.ThemeColors so higher layers do not
// require core to import image/color directly.
type TerminalThemeColors = terminal.ThemeColors

// RefreshWorkspaceBranches checks each workspace's .git/HEAD without spawning
// git subprocesses and syncs ws.Branch whenever a branch switch occurs outside
// Dodo's own branch switcher (e.g. via an integrated/external terminal or agent).
func (m *WorkspaceManager) RefreshWorkspaceBranches() bool {
	if m == nil {
		return false
	}
	type rootProbe struct {
		root   string
		branch string
	}
	m.mu.RLock()
	seen := make(map[string]struct{}, len(m.workspaces))
	probes := make([]rootProbe, 0, len(m.workspaces))
	for _, ws := range m.workspaces {
		if ws == nil || ws.Root == "" {
			continue
		}
		root := filepath.Clean(ws.Root)
		if m.switching[root] {
			continue
		}
		if _, dup := seen[root]; dup {
			continue
		}
		seen[root] = struct{}{}
		probes = append(probes, rootProbe{root: root, branch: ws.Branch})
	}
	m.mu.RUnlock()

	changed := false
	for _, pr := range probes {
		headBranch, detachedOID, ok := gitservice.ReadHeadRef(pr.root)
		if !ok || headBranch == "" || headBranch == pr.branch {
			continue
		}
		// When HEAD is detached, git rev-parse --short may return 8-12 hex chars
		// while ReadHeadRef returns a 7-char prefix; treat matching hex prefixes
		// of the same full OID as unchanged to avoid a 1 Hz refresh loop.
		if detachedOID != "" && len(pr.branch) >= 7 && strings.HasPrefix(detachedOID, strings.ToLower(pr.branch)) {
			continue
		}
		if !m.syncCheckoutBranchIfIdle(pr.root, headBranch) {
			continue
		}
		changed = true

		// Refresh reviews on this checkout asynchronously so ahead/behind counts
		// and Diff baselines follow the new branch too.
		m.mu.RLock()
		var reviews []*ReviewController
		for _, ws := range m.workspaces {
			if ws != nil && filepath.Clean(ws.Root) == pr.root && ws.Review != nil {
				reviews = append(reviews, ws.Review)
			}
		}
		m.mu.RUnlock()
		for _, rev := range reviews {
			r := rev
			m.spawnBG(func(ctx context.Context) {
				subCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
				defer cancel()
				_ = r.RefreshFromGit(subCtx)
			})
		}
	}
	return changed
}

func (m *WorkspaceManager) Root() string { return m.root }

func (m *WorkspaceManager) Backend() workspace.Backend { return m.backend }

func (m *WorkspaceManager) Config() config.Config {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.cfg
}

func themeTerminalColors(t config.Theme) TerminalThemeColors {
	bg := strings.TrimSpace(t.Background)
	if strings.EqualFold(bg, "opaque") {
		if preset, ok := config.FindTheme(t.Name); ok && strings.HasPrefix(strings.TrimSpace(preset.Theme.Background), "#") {
			bg = preset.Theme.Background
		} else if preset, ok := config.FindTheme(t.EffectiveDark()); ok && strings.HasPrefix(strings.TrimSpace(preset.Theme.Background), "#") {
			bg = preset.Theme.Background
		}
	}
	return terminal.ThemeColorsFromHex(t.Name, t.Foreground, bg, t.ANSI)
}

func (m *WorkspaceManager) effectiveTerminalColorsLocked() TerminalThemeColors {
	if m.customTermTheme {
		return m.customTermColors
	}
	return themeTerminalColors(m.cfg.Theme)
}

// SetTerminalThemeColors synchronizes the resolved theme's foreground,
// background, ANSI 0-15 palette, and light/dark flag into all live and future
// embedded PTYs.
func (m *WorkspaceManager) SetTerminalThemeColors(tc TerminalThemeColors) {
	if tc.Palette != nil {
		cp := *tc.Palette
		tc.Palette = &cp
	}
	m.mu.Lock()
	m.customTermTheme = true
	m.customTermColors = tc
	for _, ws := range m.workspaces {
		for _, p := range ws.Panes {
			for _, tab := range p.Terms {
				tab.VTMu.Lock()
				if tab.Session != nil {
					tab.Session.ApplyThemeColors(tc)
				}
				tab.VTMu.Unlock()
			}
		}
	}
	m.mu.Unlock()
}

func (m *WorkspaceManager) UpdateConfig(cfg config.Config) {
	m.updateConfig(cfg, false, nil)
}

// ReloadConfig applies freshly loaded configuration across all workspaces and
// forces MCP server re-discovery/reconciliation so manual reloads pick up
// workspace .mcp.json edits even when config.json itself did not change.
func (m *WorkspaceManager) ReloadConfig(cfg config.Config) {
	m.updateConfig(cfg, true, nil)
}

// UpdateConfigWithTerminalColors atomically updates config, agents, and all
// live/future embedded PTY theme colors in a single pass, preventing double
// DEC Mode 2031 polarity flips when the TUI has already resolved overrides,
// auto mode, transparent reference BG, or NO_COLOR.
func (m *WorkspaceManager) UpdateConfigWithTerminalColors(cfg config.Config, tc TerminalThemeColors) {
	m.updateConfig(cfg, false, &tc)
}

// ReloadConfigWithTerminalColors combines ReloadConfig with atomic terminal
// theme synchronization.
func (m *WorkspaceManager) ReloadConfigWithTerminalColors(cfg config.Config, tc TerminalThemeColors) {
	m.updateConfig(cfg, true, &tc)
}

func (m *WorkspaceManager) updateConfig(cfg config.Config, forceMCPReconcile bool, explicitTC *TerminalThemeColors) {
	if m.backend != nil {
		if r := m.backend.ToolResolver(); r != nil {
			r.Configure(cfg.ToolResolverConfig(m.skipTermPTY))
		}
	}
	var agents []*AgentController
	m.mu.Lock()
	m.configWatchError = ""
	scrollbackChanged := cfg.TerminalScrollback > 0 && cfg.TerminalScrollback != m.cfg.TerminalScrollback
	syncTerminals := false
	var tc TerminalThemeColors
	if explicitTC != nil {
		tc = *explicitTC
		if tc.Palette != nil {
			cp := *tc.Palette
			tc.Palette = &cp
		}
		m.cfg = cfg
		m.customTermTheme = true
		m.customTermColors = tc
		syncTerminals = true
	} else {
		themeChanged := !m.cfg.Theme.Equal(cfg.Theme)
		m.cfg = cfg
		if themeChanged {
			name := strings.ToLower(strings.TrimSpace(cfg.Theme.Name))
			if !cfg.Theme.IsAuto() && name != "terminal-default" && !cfg.Theme.IsTransparent() {
				m.customTermTheme = false
				m.customTermColors = TerminalThemeColors{}
			}
			tc = m.effectiveTerminalColorsLocked()
			syncTerminals = true
		}
	}
	for _, ws := range m.workspaces {
		for _, p := range ws.Panes {
			if p.Agent != nil {
				agents = append(agents, p.Agent)
			}
			if !syncTerminals && !scrollbackChanged {
				continue
			}
			for _, tab := range p.Terms {
				tab.VTMu.Lock()
				if tab.Session != nil {
					if syncTerminals {
						tab.Session.ApplyThemeColors(tc)
					}
					if scrollbackChanged {
						tab.Session.SetScrollbackSize(cfg.TerminalScrollback)
						if tab.Session.VT != nil {
							if sbLen := tab.Session.VT.ScrollbackLen(); tab.Scroll > sbLen {
								tab.Scroll = sbLen
							}
						}
					}
				}
				tab.VTMu.Unlock()
			}
		}
	}
	m.mu.Unlock()
	for _, ag := range agents {
		if forceMCPReconcile {
			ag.ReloadConfig(cfg)
		} else {
			ag.UpdateConfig(cfg)
		}
	}
	m.emitChange()
	if forceMCPReconcile {
		m.publishEvent(events.Event{Type: "config.updated", Detail: "reloaded"})
	}
}

// UpdateClientToolEnv forwards an attaching daemon client's toolchain
// environment snapshot (PATH, VIRTUAL_ENV, GOPATH, NVM_DIR, etc.) into the
// workspace backend's layered toolpath resolver.
func (m *WorkspaceManager) UpdateClientToolEnv(env map[string]string) bool {
	if m == nil || m.backend == nil || len(env) == 0 {
		return false
	}
	if r := m.backend.ToolResolver(); r != nil {
		return r.SetClientEnv(env)
	}
	return false
}

// SetWorkspaceBranch records the branch a workspace now has checked out.
func (m *WorkspaceManager) SetWorkspaceBranch(wsID int, branch string) {
	m.mu.Lock()
	for _, ws := range m.workspaces {
		if ws.ID == wsID {
			ws.Branch = branch
		}
	}
	m.mu.Unlock()
	m.emitChange()
}

// ErrSwitchInProgress is returned when a checkout already has a branch switch running.
var ErrSwitchInProgress = errors.New("a branch switch is already running for this checkout")

// ErrReviewRebuild wraps a failure that happened after the checkout itself
// succeeded: the branch changed, but the Diff review could not be rebuilt.
var ErrReviewRebuild = errors.New("switched branch, but the Diff review could not be rebuilt")

// ErrSwitchIncomplete wraps a `git switch` error reported after the checkout
// had already changed (e.g. a failing post-checkout hook) or when the
// resulting HEAD could not be confirmed. The tasks were updated and their
// review baselines rebuilt for the new HEAD anyway.
var ErrSwitchIncomplete = errors.New("git switch reported an error, but the checkout changed")

// ErrCheckoutUnconfirmed accompanies ErrSwitchIncomplete when the branch
// after the failed switch could not be read; task branch labels are left as
// they were.
var ErrCheckoutUnconfirmed = errors.New("the resulting branch could not be confirmed")

// BeginBranchSwitch freezes the Diff review of every task whose checkout is
// root, so no Accept/Reject can write an old baseline while HEAD moves. Call
// it on the UI loop; the returned function runs `git switch` (blocking), then
// updates the branch of all those tasks and rebuilds their review baselines
// from the new HEAD. On failure the reviews are unfrozen unchanged.
//
// Switches are serialized per checkout: while one is running, another call
// for the same root returns ErrSwitchInProgress. The returned function must be
// called exactly once.
func (m *WorkspaceManager) BeginBranchSwitch(root string) (func(ctx context.Context, name string) error, error) {
	runOp, err := m.BeginCheckoutOp(root)
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context, name string) error {
		return runOp(ctx, name, func(ctx context.Context) error {
			return m.backend.GitSwitchBranch(ctx, root, name)
		})
	}, nil
}

// BeginCheckoutOp freezes every workspace review sharing root before running an
// operation that may move HEAD or rewrite the working tree (branch switch,
// create+switch, PR checkout, merge, pull, commit, stash pop). The returned
// function must be called exactly once.
func (m *WorkspaceManager) BeginCheckoutOp(root string) (func(ctx context.Context, fallbackBranch string, op func(context.Context) error) error, error) {
	root = filepath.Clean(root)
	m.mu.Lock()
	if m.switching[root] {
		m.mu.Unlock()
		return nil, ErrSwitchInProgress
	}
	if m.switching == nil {
		m.switching = map[string]bool{}
	}
	m.switching[root] = true
	var targets []*Workspace
	for _, ws := range m.workspaces {
		if filepath.Clean(ws.Root) == root {
			targets = append(targets, ws)
		}
	}
	m.mu.Unlock()
	for _, ws := range targets {
		ws.Review.BeginRebase()
	}
	return func(ctx context.Context, fallbackBranch string, op func(context.Context) error) error {
		released := false
		defer func() {
			if !released {
				for _, ws := range targets {
					_ = ws.Review.EndRebase(context.Background(), false)
				}
			}
			m.mu.Lock()
			delete(m.switching, root)
			m.mu.Unlock()
			m.emitChange()
		}()
		before, beforeErr := m.backend.GitReadStatus(ctx, root)
		opErr := op(ctx)
		after, afterErr := m.backend.GitReadStatus(ctx, root)
		if opErr != nil {
			// git exits non-zero for failures after the worktree was updated
			// too (post-checkout hooks), so only an unchanged, confirmed HEAD
			// proves the old baselines are still valid.
			unchanged := beforeErr == nil && afterErr == nil && sameCheckout(before, after)
			if unchanged {
				for _, ws := range targets {
					_ = ws.Review.EndRebase(ctx, false)
				}
				released = true
				return opErr
			}
		}
		if afterErr == nil && after.Branch != "" {
			m.mu.Lock()
			for _, ws := range targets {
				ws.Branch = after.Branch
			}
			m.mu.Unlock()
		} else if opErr == nil && fallbackBranch != "" {
			m.mu.Lock()
			for _, ws := range targets {
				ws.Branch = fallbackBranch
			}
			m.mu.Unlock()
		}
		// Rebuild (or, if git cannot be read, clear) every baseline.
		var rebuildErr error
		for _, ws := range targets {
			if err := ws.Review.EndRebase(ctx, true); err != nil && rebuildErr == nil {
				rebuildErr = err
			}
		}
		released = true
		var errs []error
		if opErr != nil {
			errs = append(errs, fmt.Errorf("%w: %v", ErrSwitchIncomplete, opErr))
			if afterErr != nil {
				errs = append(errs, fmt.Errorf("%w: %v", ErrCheckoutUnconfirmed, afterErr))
			}
		}
		if rebuildErr != nil {
			errs = append(errs, fmt.Errorf("%w: %v", ErrReviewRebuild, rebuildErr))
		}
		return errors.Join(errs...)
	}, nil
}

// syncCheckoutBranch records the branch a status read found for root on every
// task using that checkout, e.g. after a terminal `git switch` or once git can
// be read again after an unconfirmed switch. Branch-keyed PR details follow
// the label automatically. Must not be called with m.mu held.
func (m *WorkspaceManager) syncCheckoutBranch(root, branch string) {
	if branch == "" {
		return
	}
	root = filepath.Clean(root)
	changed := false
	m.mu.Lock()
	for _, ws := range m.workspaces {
		if filepath.Clean(ws.Root) == root && ws.Branch != branch {
			ws.Branch = branch
			changed = true
		}
	}
	m.mu.Unlock()
	if changed {
		m.emitChange()
	}
}

// syncCheckoutBranchIfIdle updates ws.Branch only when no checkout op is
// actively running for root, preventing TOCTOU races with BeginCheckoutOp.
func (m *WorkspaceManager) syncCheckoutBranchIfIdle(root, branch string) bool {
	if branch == "" {
		return false
	}
	root = filepath.Clean(root)
	changed := false
	m.mu.Lock()
	if m.switching[root] {
		m.mu.Unlock()
		return false
	}
	for _, ws := range m.workspaces {
		if filepath.Clean(ws.Root) == root && ws.Branch != branch {
			ws.Branch = branch
			changed = true
		}
	}
	m.mu.Unlock()
	if changed {
		m.emitChange()
	}
	return changed
}

// sameCheckout reports whether two status reads show the same HEAD commit and branch.
func sameCheckout(a, b gitservice.Status) bool {
	return a.Head == b.Head && a.Branch == b.Branch && a.Detached == b.Detached && a.HasCommits == b.HasCommits
}

// WorkspaceBranch returns the branch recorded for a workspace under the manager lock.
func (m *WorkspaceManager) WorkspaceBranch(ws *Workspace) string {
	if ws == nil {
		return ""
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return ws.Branch
}
