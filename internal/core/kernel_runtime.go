package core

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"dodo/internal/appport"
	"dodo/internal/core/events"
	"dodo/internal/group"
	"dodo/internal/inbox"
	"dodo/internal/terminal"
)

// KernelAgentPane pairs a pane's workspace/pane identity with its thread-safe AgentController.
type KernelAgentPane struct {
	WorkspaceID int
	PaneID      int
	Agent       *AgentController
}

// --- Terminal Drain, Environment, Live Safe Handles ---

// FlushAllTerminals synchronously drains pending PTY output for wsTarget (or all
// workspaces when wsTarget is empty). Must not be called with WorkspaceManager.mu held.
func (k *Kernel) FlushAllTerminals(wsTarget string) {
	if k == nil || k.m == nil || k.m.termDrain == nil {
		return
	}
	k.m.termDrain.FlushAll(wsTarget)
}

// FlushTargetTerminal synchronously drains pending PTY output for target.
// Must not be called with WorkspaceManager.mu held.
func (k *Kernel) FlushTargetTerminal(target string) {
	if k == nil || k.m == nil || k.m.termDrain == nil {
		return
	}
	k.m.termDrain.FlushTarget(target)
}

// FlushTerminalTab drains all currently buffered PTY output for tab.
func (k *Kernel) FlushTerminalTab(tab *TerminalTab) {
	if k == nil || k.m == nil {
		return
	}
	k.m.FlushTerminalTab(tab)
}

// PaneMuxEnv returns a defensive slice of DODO_* environment variables scoped
// to (wsID, paneID).
func (k *Kernel) PaneMuxEnv(wsID, paneID int) []string {
	if k == nil || k.m == nil {
		return nil
	}
	k.m.mu.RLock()
	env := k.m.paneMuxEnvLocked(wsID, paneID)
	k.m.mu.RUnlock()
	return append([]string(nil), env...)
}

// PaneCurrentSeq returns the current feed sequence (for terminal panes,
// flushing buffered PTY output outside WorkspaceManager.mu) or transcript
// revision (for native agent panes).
func (k *Kernel) PaneCurrentSeq(paneID int) uint64 {
	if k == nil || k.m == nil || paneID <= 0 {
		return 0
	}
	m := k.m
	m.mu.RLock()
	var termTab *TerminalTab
	var agentSeq uint64
	for _, ws := range m.workspaces {
		if p := ws.Panes[paneID]; p != nil {
			switch p.Kind {
			case PaneTerminal:
				if t := p.ActiveTerminal(); t != nil && t.ActiveSession() != nil {
					termTab = t
				}
			case PaneAgent:
				if p.Agent != nil {
					agentSeq = p.Agent.Revision()
				}
			}
			break
		}
	}
	m.mu.RUnlock()
	if termTab != nil {
		if sess := termTab.ActiveSession(); sess != nil {
			if sess.HasPendingOutput() {
				termTab.VTMu.Lock()
				termTab.FlushOutputLocked(TermDrainBudgetBytes, MaxTermFlushChunks)
				termTab.VTMu.Unlock()
			}
			return sess.CurrentFeedSeq()
		}
	}
	return agentSeq
}

// PaneExternalAgentStale reports whether a terminal pane's cached external
// agent hook status is contradicted by live terminal state (exited, idle shell
// prompt, or another foreground command). OS process inspection runs outside
// WorkspaceManager.mu.
func (k *Kernel) PaneExternalAgentStale(paneID int, extAgent string) bool {
	if k == nil || k.m == nil || paneID <= 0 || strings.TrimSpace(extAgent) == "" {
		return false
	}
	m := k.m
	m.mu.RLock()
	var p *Pane
	for _, ws := range m.workspaces {
		if cand := ws.Panes[paneID]; cand != nil {
			p = cand
			break
		}
	}
	if p == nil || p.Kind != PaneTerminal {
		m.mu.RUnlock()
		return false
	}
	det := p.DetectedAgentStatus()
	t := p.ActiveTerminal()
	if t == nil {
		m.mu.RUnlock()
		return kernelExternalAgentStaleFromInspection(extAgent, terminal.Inspection{}, det)
	}
	t.VTMu.Lock()
	sess := t.Session
	exited := t.Exited
	var snap terminal.MetadataSnapshot
	if sess != nil && !exited && !sess.IsShellIdle() {
		snap = sess.SnapshotMetadata("")
	}
	t.VTMu.Unlock()
	m.mu.RUnlock()

	if sess == nil {
		return kernelExternalAgentStaleFromInspection(extAgent, terminal.Inspection{}, det)
	}
	if exited || sess.IsShellIdle() {
		return true
	}
	return kernelExternalAgentStaleFromInspection(extAgent, terminal.InspectSnapshot(snap), det)
}

func kernelExternalAgentStaleFromInspection(extAgent string, insp terminal.Inspection, det *DetectedTerminalAgent) bool {
	if insp.Agent != "" {
		return !(strings.EqualFold(insp.Agent, extAgent) || strings.EqualFold(extAgent, "external"))
	}
	if insp.ShellPID > 0 || insp.ForegroundPGID > 0 {
		return true
	}
	if det != nil {
		if det.Agent != "" {
			return !(strings.EqualFold(det.Agent, extAgent) || strings.EqualFold(extAgent, "external"))
		}
		if det.Foreground != "" {
			return true
		}
	}
	return false
}

// PaneAgent returns the thread-safe AgentController for paneID, if present.
func (k *Kernel) PaneAgent(paneID int) (*AgentController, bool) {
	if k == nil || k.m == nil || paneID <= 0 {
		return nil, false
	}
	k.m.mu.RLock()
	defer k.m.mu.RUnlock()
	for _, ws := range k.m.workspaces {
		if p := ws.Panes[paneID]; p != nil && p.Agent != nil {
			return p.Agent, true
		}
	}
	return nil, false
}

// PaneTerminalSession returns the active live terminal.Session for paneID, if any.
func (k *Kernel) PaneTerminalSession(paneID int) (*terminal.Session, bool) {
	if k == nil || k.m == nil || paneID <= 0 {
		return nil, false
	}
	k.m.mu.RLock()
	defer k.m.mu.RUnlock()
	for _, ws := range k.m.workspaces {
		if p := ws.Panes[paneID]; p != nil && p.Kind == PaneTerminal {
			if sess := p.ActiveTerminal().ActiveSession(); sess != nil {
				return sess, true
			}
			return nil, false
		}
	}
	return nil, false
}

// WorkspacePrimaryAgent returns the primary AgentController for wsID, if any.
func (k *Kernel) WorkspacePrimaryAgent(wsID int) (*AgentController, bool) {
	if k == nil || k.m == nil || wsID <= 0 {
		return nil, false
	}
	k.m.mu.RLock()
	defer k.m.mu.RUnlock()
	for _, ws := range k.m.workspaces {
		if ws.ID == wsID {
			if ag := ws.PrimaryAgent(); ag != nil {
				return ag, true
			}
			return nil, false
		}
	}
	return nil, false
}

// AgentPanes returns a lock-free snapshot of all live native AgentController panes.
func (k *Kernel) AgentPanes() []KernelAgentPane {
	if k == nil || k.m == nil {
		return nil
	}
	k.m.mu.RLock()
	defer k.m.mu.RUnlock()
	var out []KernelAgentPane
	for _, ws := range k.m.workspaces {
		for _, tab := range ws.tabs {
			for _, id := range tab.allPaneIDs() {
				if p := ws.Panes[id]; p != nil && p.Agent != nil {
					out = append(out, KernelAgentPane{
						WorkspaceID: ws.ID,
						PaneID:      p.ID,
						Agent:       p.Agent,
					})
				}
			}
		}
	}
	return out
}

// WorkspaceReview resolves wsID (or the active workspace when wsID <= 0) and
// returns its ID, root path, and thread-safe ReviewController.
func (k *Kernel) WorkspaceReview(wsID int) (int, string, *ReviewController, error) {
	if err := k.requireManager(); err != nil {
		return 0, "", nil, err
	}
	k.m.mu.RLock()
	defer k.m.mu.RUnlock()
	var ws *Workspace
	if wsID > 0 {
		ws = k.findWorkspaceByIDRLocked(wsID)
		if ws == nil {
			return 0, "", nil, appport.NewError(appport.CodeNotFound, fmt.Sprintf("workspace %d not found", wsID))
		}
	} else {
		ws = k.activeWorkspaceRLocked()
		if ws == nil {
			return 0, "", nil, appport.NewError(appport.CodeNotFound, "no active workspace")
		}
	}
	return ws.ID, ws.Root, ws.Review, nil
}

// SetInjectCooldown configures the minimum cooldown between hook inbox context
// injections (used by tests to verify injection cadence without sleeping).
func (k *Kernel) SetInjectCooldown(d time.Duration) {
	if k == nil || k.m == nil {
		return
	}
	k.m.mu.Lock()
	k.m.injectCooldown = d
	k.m.mu.Unlock()
}

// WorkspaceRootMap returns a snapshot mapping cleaned (and symlink-resolved)
// workspace roots to their immutable workspace identity.
func (k *Kernel) WorkspaceRootMap() map[string]KernelWorkspaceRef {
	if k == nil || k.m == nil {
		return map[string]KernelWorkspaceRef{}
	}
	k.m.mu.RLock()
	out := make(map[string]KernelWorkspaceRef, len(k.m.workspaces))
	for _, ws := range k.m.workspaces {
		if ws == nil {
			continue
		}
		clean := filepath.Clean(ws.Root)
		ref := KernelWorkspaceRef{
			ID:         ws.ID,
			Ref:        ws.ScopeRef(),
			UID:        ws.UID,
			Title:      ws.DisplayTitle(),
			Root:       clean,
			Branch:     ws.Branch,
			IsWorktree: ws.IsWorktree,
		}
		out[clean] = ref
		if resolved, err := filepath.EvalSymlinks(clean); err == nil {
			out[filepath.Clean(resolved)] = ref
		}
	}
	k.m.mu.RUnlock()
	return out
}

// FindWorkspaceByRoot locates a workspace matching rootPath (cleaned).
func (k *Kernel) FindWorkspaceByRoot(rootPath string) (KernelWorkspaceRef, bool) {
	if k == nil || k.m == nil || strings.TrimSpace(rootPath) == "" {
		return KernelWorkspaceRef{}, false
	}
	cleanTarget := filepath.Clean(rootPath)
	k.m.mu.RLock()
	defer k.m.mu.RUnlock()
	for _, ws := range k.m.workspaces {
		if ws != nil && filepath.Clean(ws.Root) == cleanTarget {
			return KernelWorkspaceRef{
				ID:         ws.ID,
				Ref:        ws.ScopeRef(),
				UID:        ws.UID,
				Title:      ws.DisplayTitle(),
				Root:       filepath.Clean(ws.Root),
				Branch:     ws.Branch,
				IsWorktree: ws.IsWorktree,
			}, true
		}
	}
	return KernelWorkspaceRef{}, false
}

// --- Inbox, Group Capture & Event Authorization Helpers ---

// RenderInboxCapture renders a human-readable summary of recent inbox messages.
func (k *Kernel) RenderInboxCapture() string {
	if k == nil || k.m == nil {
		return "Agent Inbox (empty)"
	}
	m := k.m
	msgs := m.ListInbox(inbox.Filter{Limit: 50})
	if len(msgs) == 0 {
		return "Agent Inbox (empty)"
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "Agent Inbox (%d messages, %d unread)\n", len(msgs), m.UnreadInboxCount("human", 0))
	for i := len(msgs) - 1; i >= 0; i-- {
		msg := msgs[i]
		mark := " "
		if !msg.IsReadBy("human") {
			mark = "*"
		}
		fmt.Fprintf(&sb, "%s %s [%s] (%s) %s\n", mark, msg.DisplayID(), msg.From, msg.Kind, msg.Summary())
	}
	return strings.TrimRight(sb.String(), "\n")
}

// RenderGroupCapture renders a human-readable summary of a group room for pane capture.
func (k *Kernel) RenderGroupCapture(groupID string) string {
	if k == nil || k.m == nil {
		return ""
	}
	eng, _, gerr := k.m.Groups().groupEngine()
	if gerr != nil {
		return ""
	}
	g, err := eng.Store().EnsureDefaultGroup(0)
	if strings.TrimSpace(groupID) != "" {
		if g2, e2 := eng.Store().GetGroup(groupID); e2 == nil {
			g, err = g2, nil
		}
	}
	if err != nil {
		return ""
	}
	members, _ := eng.Store().ListMembers(g.ID)
	msgs, _ := eng.Store().ListMessages(g.ID, 0, 30)
	var sb strings.Builder
	fmt.Fprintf(&sb, "Group #%s (%d members, %d messages)\n", g.Name, len(members), len(msgs))
	for _, msg := range msgs {
		fmt.Fprintf(&sb, "%s [@%s] %s\n", msg.Code, msg.SenderAlias, msg.Body)
	}
	return strings.TrimRight(sb.String(), "\n")
}

// VerifiedCallerPaneUID resolves a Unix-socket peer PID back to a managed pane UID.
func (k *Kernel) VerifiedCallerPaneUID(peerPID int) string {
	if k == nil || k.m == nil {
		return ""
	}
	return k.m.Groups().verifiedCallerPaneUID(peerPID)
}

// CanDeliverGroupEvent enforces group room visibility and blind-dispatch
// isolation for event stream subscribers without exposing internal group engine
// details. Must not be called with WorkspaceManager.mu held.
func (k *Kernel) CanDeliverGroupEvent(ev events.Event, verifiedCallerUID, callerPaneUID, callerPaneRef string) bool {
	if !strings.HasPrefix(ev.Type, "group.") {
		return true
	}
	callerUIDHint := callerPaneUID
	callerRefHint := callerPaneRef
	if verifiedCallerUID != "" {
		callerUIDHint = verifiedCallerUID
		callerRefHint = ""
	}
	if strings.TrimSpace(callerUIDHint) == "" && strings.TrimSpace(callerRefHint) == "" {
		return true
	}
	if k == nil || k.m == nil {
		return false
	}
	eng, _, gerr := k.m.Groups().groupEngine()
	if gerr != nil {
		return false
	}
	memberships, callerUID, operator, cerr := k.m.Groups().groupCallerInfo(eng.Store(), group.Request{
		CallerPaneUID: callerUIDHint,
		CallerPaneRef: callerRefHint,
	})
	if cerr != nil {
		return false
	}
	if operator {
		return true
	}
	if ev.GroupID == "" {
		return false
	}
	ownAlias := ""
	joined := false
	for _, mem := range memberships {
		if mem.GroupID == ev.GroupID {
			joined = true
			ownAlias = mem.Alias
			break
		}
	}
	if !joined {
		return false
	}
	if blind, berr := eng.Store().HasBlindActiveDispatchForPane(ev.GroupID, callerUID); berr != nil || blind {
		return false
	}
	if ev.Type == "group.dispatch" && ev.GroupAlias != ownAlias {
		return false
	}
	return true
}

// --- Terminal Sub-Tab Lifecycle & Agent Stream Helpers ---

func terminalTabInfoSnapshot(t *TerminalTab, idx int, active bool) appport.TerminalTabInfo {
	if t == nil {
		return appport.TerminalTabInfo{Index: idx, Active: active}
	}
	t.VTMu.Lock()
	title := t.Title
	custom := t.CustomTitle
	exited := t.Exited
	exitCode := t.ExitCode
	sess := t.Session
	t.VTMu.Unlock()
	if !custom && sess != nil {
		if st := strings.TrimSpace(sess.TitleString()); st != "" {
			title = st
		}
	}
	return appport.TerminalTabInfo{
		ID:          t.ID,
		Index:       idx,
		Title:       title,
		CustomTitle: custom,
		Active:      active,
		Exited:      exited,
		ExitCode:    exitCode,
		UnreadAlert: t.UnreadAlert.Load(),
	}
}

func terminalTabsSnapshotRLocked(p *Pane) (int, []appport.TerminalTabInfo) {
	if p == nil || p.Kind != PaneTerminal || len(p.Terms) == 0 {
		return 0, nil
	}
	activeIdx := p.ActiveTab
	if activeIdx < 0 || activeIdx >= len(p.Terms) {
		activeIdx = 0
	}
	tabs := make([]appport.TerminalTabInfo, 0, len(p.Terms))
	for i, t := range p.Terms {
		tabs = append(tabs, terminalTabInfoSnapshot(t, i, i == activeIdx))
	}
	return activeIdx, tabs
}

// ListTerminalTabs returns all live terminal sub-tabs inside target.
func (k *Kernel) ListTerminalTabs(target string) ([]appport.TerminalTabInfo, error) {
	if err := k.requireManager(); err != nil {
		return nil, err
	}
	target = k.PreResolveAgentTarget(target)
	m := k.m
	m.mu.RLock()
	_, p, err := k.resolveTargetRLocked(target)
	if err != nil {
		m.mu.RUnlock()
		return nil, err
	}
	if p.Kind != PaneTerminal {
		m.mu.RUnlock()
		return nil, appport.NewError(appport.CodeInvalidArgument, "target pane is not a terminal pane")
	}
	_, tabs := terminalTabsSnapshotRLocked(p)
	m.mu.RUnlock()
	if tabs == nil {
		return []appport.TerminalTabInfo{}, nil
	}
	return tabs, nil
}

// NewTerminalTab spawns and activates a new terminal sub-tab inside target.
func (k *Kernel) NewTerminalTab(target, title string) (appport.TerminalTabInfo, error) {
	if err := k.requireManager(); err != nil {
		return appport.TerminalTabInfo{}, err
	}
	target = k.PreResolveAgentTarget(target)
	m := k.m
	m.mu.Lock()
	ws, p, err := k.resolveTargetRLocked(target)
	if err != nil {
		m.mu.Unlock()
		return appport.TerminalTabInfo{}, err
	}
	if p.Kind != PaneTerminal {
		m.mu.Unlock()
		return appport.TerminalTabInfo{}, appport.NewError(appport.CodeInvalidArgument, "target pane is not a terminal pane")
	}
	dir := ws.Root
	if cur := p.ActiveTerminal(); cur != nil && cur.Dir != "" {
		dir = cur.Dir
	}
	newTab := m.spawnTerminalTabWithOptsLocked(ws, p, terminalSpawnOpts{
		Dir:   dir,
		Title: strings.TrimSpace(title),
	})
	idx := p.ActiveTab
	wsID, paneID := ws.ID, p.ID
	wsTabID := 0
	if p.tab != nil {
		wsTabID = p.tab.ID
	}
	info := terminalTabInfoSnapshot(newTab, idx, true)
	m.mu.Unlock()

	m.PublishPaneOutput(wsID, wsTabID, paneID)
	m.emitChange()
	return info, nil
}

// SwitchTerminalTab switches target's active terminal sub-tab to 0-based tabIndex.
func (k *Kernel) SwitchTerminalTab(target string, tabIndex int) error {
	if err := k.requireManager(); err != nil {
		return err
	}
	target = k.PreResolveAgentTarget(target)
	m := k.m
	m.mu.Lock()
	ws, p, err := k.resolveTargetRLocked(target)
	if err != nil {
		m.mu.Unlock()
		return err
	}
	if p.Kind != PaneTerminal {
		m.mu.Unlock()
		return appport.NewError(appport.CodeInvalidArgument, "target pane is not a terminal pane")
	}
	if tabIndex < 0 || tabIndex >= len(p.Terms) {
		m.mu.Unlock()
		return appport.NewError(appport.CodeInvalidArgument, fmt.Sprintf("terminal tab index %d out of range (0..%d)", tabIndex, max(0, len(p.Terms)-1)))
	}
	changed := p.ActiveTab != tabIndex
	p.ActiveTab = tabIndex
	if t := p.ActiveTerminal(); t != nil {
		t.ClearUnreadAlert()
	}
	wsID, paneID := ws.ID, p.ID
	wsTabID := 0
	if p.tab != nil {
		wsTabID = p.tab.ID
	}
	m.mu.Unlock()

	if changed {
		m.PublishPaneOutput(wsID, wsTabID, paneID)
		m.emitChange()
	}
	return nil
}

// CloseTerminalTab closes the terminal sub-tab at 0-based tabIndex inside target.
func (k *Kernel) CloseTerminalTab(target string, tabIndex int) error {
	if err := k.requireManager(); err != nil {
		return err
	}
	target = k.PreResolveAgentTarget(target)
	m := k.m
	m.mu.Lock()
	ws, p, err := k.resolveTargetRLocked(target)
	if err != nil {
		m.mu.Unlock()
		return err
	}
	if p.Kind != PaneTerminal {
		m.mu.Unlock()
		return appport.NewError(appport.CodeInvalidArgument, "target pane is not a terminal pane")
	}
	if tabIndex < 0 || tabIndex >= len(p.Terms) {
		m.mu.Unlock()
		return appport.NewError(appport.CodeInvalidArgument, fmt.Sprintf("terminal tab index %d out of range (0..%d)", tabIndex, max(0, len(p.Terms)-1)))
	}
	wsID, paneID := ws.ID, p.ID
	wsTabID := 0
	if p.tab != nil {
		wsTabID = p.tab.ID
	}
	termTab := p.Terms[tabIndex]
	_, closeErr := m.closeTerminalTabCascadeLocked(ws, p, termTab)
	stillAlive := ws.Panes[paneID] != nil || (ws.Floating != nil && ws.Floating.Pane != nil && ws.Floating.Pane.ID == paneID)
	m.mu.Unlock()

	if closeErr != nil {
		return appport.NewError(appport.CodeInvalidArgument, closeErr.Error())
	}
	if stillAlive {
		m.PublishPaneOutput(wsID, wsTabID, paneID)
	}
	m.emitChange()
	return nil
}

// RestartTerminalTab replaces target's active terminal sub-tab with a fresh shell,
// preserving its sub-tab slot, working directory, and custom title.
func (k *Kernel) RestartTerminalTab(target string) error {
	if err := k.requireManager(); err != nil {
		return err
	}
	target = k.PreResolveAgentTarget(target)
	m := k.m
	m.mu.Lock()
	ws, p, err := k.resolveTargetRLocked(target)
	if err != nil {
		m.mu.Unlock()
		return err
	}
	if p.Kind != PaneTerminal {
		m.mu.Unlock()
		return appport.NewError(appport.CodeInvalidArgument, "target pane is not a terminal pane")
	}
	var dir, customTitle string
	var oldSess *terminal.Session
	oldIdx := p.ActiveTab
	if oldIdx < 0 || oldIdx >= len(p.Terms) {
		oldIdx = 0
	}
	if old := p.ActiveTerminal(); old != nil {
		dir = old.Dir
		if tTitle, tCustom := old.TitleSnapshot(); tCustom {
			customTitle = tTitle
		}
		old.VTMu.Lock()
		oldSess = old.Session
		old.Session = nil
		old.VTMu.Unlock()
	}
	newTab := m.spawnTerminalTabWithOptsLocked(ws, p, terminalSpawnOpts{
		Dir:   dir,
		Title: customTitle,
	})
	// Place newTab into oldIdx if replacing an existing slot so tab ordering is preserved.
	if len(p.Terms) > 1 && oldIdx < len(p.Terms)-1 {
		p.Terms[oldIdx] = newTab
		p.Terms = p.Terms[:len(p.Terms)-1]
		p.ActiveTab = oldIdx
	}
	wsID, paneID := ws.ID, p.ID
	wsTabID := 0
	if p.tab != nil {
		wsTabID = p.tab.ID
	}
	m.mu.Unlock()

	if oldSess != nil {
		go oldSess.Close()
	}
	m.PublishPaneOutput(wsID, wsTabID, paneID)
	m.emitChange()
	return nil
}

// AgentRevision reports the current monotonic revision and liveness of agent paneID.
func (k *Kernel) AgentRevision(paneID int) (uint64, bool) {
	ag, ok := k.PaneAgent(paneID)
	if !ok || ag == nil {
		return 0, false
	}
	return ag.Revision(), true
}
