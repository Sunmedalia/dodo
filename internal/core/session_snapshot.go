package core

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"dodo/internal/daemon"
)

const (
	WorkbenchSnapshotVersion = 3

	defaultSessionDebounce = 5 * time.Second
	defaultSessionPeriodic = 60 * time.Second
)

// WorkbenchUIState carries optional TUI-level view state persisted alongside
// the core workspace/tab/pane layout snapshot.
type WorkbenchUIState struct {
	SidebarOpen  *bool
	SidebarWidth int
}

// WorkbenchRestoreResult summarizes what RestoreWorkbenchSnapshot reconstructed.
type WorkbenchRestoreResult struct {
	Workspaces   int
	Tabs         int
	Panes        int
	HiddenPanes  int
	ResumedAgent int
	SidebarOpen  *bool
	SidebarWidth int
	Warnings     []string
}

// DefaultSessionSnapshotPath returns the per-project session snapshot file path
// under the user's Dodo config directory (leaving the repository clean).
func DefaultSessionSnapshotPath(cfgDir, projectRoot string) string {
	base := strings.TrimSpace(cfgDir)
	if base == "" {
		if uc, err := os.UserConfigDir(); err == nil && uc != "" {
			base = filepath.Join(uc, "dodo")
		} else {
			base = ".dodo"
		}
	}
	canon := daemon.CanonicalPath(projectRoot)
	sum := sha256.Sum256([]byte(canon))
	key := hex.EncodeToString(sum[:8])
	return filepath.Join(base, "sessions", key+".json")
}

// SessionSnapshotPath returns the configured snapshot file path for this manager.
func (m *WorkspaceManager) SessionSnapshotPath() string {
	m.mu.RLock()
	p := m.sessionPath
	cfgFile := m.cfg.FilePath
	root := m.root
	m.mu.RUnlock()
	if p != "" {
		return p
	}
	cfgDir := ""
	if cfgFile != "" {
		cfgDir = filepath.Dir(cfgFile)
	}
	return DefaultSessionSnapshotPath(cfgDir, root)
}

// SetSessionSnapshotPath overrides where session snapshots are persisted.
func (m *WorkspaceManager) SetSessionSnapshotPath(path string) {
	m.mu.Lock()
	m.sessionPath = strings.TrimSpace(path)
	m.mu.Unlock()
}

// ClearSessionSnapshot removes the saved workbench session snapshot file for
// this manager (ignoring non-existence), used when a daemon is explicitly stopped.
func (m *WorkspaceManager) ClearSessionSnapshot() error {
	if m == nil {
		return nil
	}
	path := m.SessionSnapshotPath()
	if strings.TrimSpace(path) == "" {
		return nil
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// SetUIStateProvider registers an optional TUI callback supplying sidebar state
// when snapshots are saved via RPC (e.g. `dodo mux save-session` / `restart`).
func (m *WorkspaceManager) SetUIStateProvider(fn func() *WorkbenchUIState) {
	m.mu.Lock()
	m.uiStateFn = fn
	m.mu.Unlock()
}

// DumpWorkbenchSnapshot captures the full multi-workspace state including
// tabs, BSP split ratios, hidden keep-alive panes (with sibling restoration
// targets), zoomed pane, sync-input state, terminal sub-tabs & live CWDs,
// open files, and Agent session IDs.
func (m *WorkspaceManager) DumpWorkbenchSnapshot(ui *WorkbenchUIState) daemon.WorkbenchSnapshot {
	m.flushAllPendingTerminals("")
	m.mu.RLock()
	defer m.mu.RUnlock()

	snap := daemon.WorkbenchSnapshot{
		Version:     WorkbenchSnapshotVersion,
		SavedAt:     time.Now().UTC(),
		ProjectRoot: m.root,
		NextWSID:    m.nextWSID,
		NextPaneID:  m.nextPaneID,
		Workspaces:  make([]daemon.MuxLayoutSpec, 0, len(m.workspaces)),
	}
	if ui != nil {
		snap.SidebarOpen = ui.SidebarOpen
		snap.SidebarWidth = ui.SidebarWidth
	}
	for i, ws := range m.workspaces {
		if ws.ID == m.activeWSID {
			snap.ActiveWorkspace = i
		}
		snap.Workspaces = append(snap.Workspaces, dumpWorkspaceSpecLocked(ws))
	}
	return snap
}

func dumpWorkspaceSpecLocked(ws *Workspace) daemon.MuxLayoutSpec {
	spec := daemon.MuxLayoutSpec{
		Version:     WorkbenchSnapshotVersion,
		WorkspaceID: ws.ID,
		UID:         ws.UID,
		NextTabID:   ws.nextTabID,
		Workspace:   ws.Title,
		Root:        ws.Root,
		IsWorktree:  ws.IsWorktree,
		BaseRef:     ws.BaseRef,
		Tabs:        make([]daemon.MuxTabLayoutSpec, 0, len(ws.tabs)),
	}
	if ws.IsWorktree {
		spec.Worktree = ws.Branch
	}
	for _, tab := range ws.tabs {
		paneToNode := map[int]int{}
		nextNodeID := 1
		ts := daemon.MuxTabLayoutSpec{
			TabID:     tab.ID,
			UID:       tab.UID,
			Title:     tab.Title,
			Active:    tab == ws.WorkspaceTab,
			SyncInput: tab.SyncInput,
			Layout:    dumpNodeWithIDsLocked(ws, tab, tab.Layout, paneToNode, &nextNodeID),
		}
		if tab.ZoomedPaneID > 0 {
			if nid, ok := paneToNode[tab.ZoomedPaneID]; ok {
				ts.ZoomedNode = nid
			}
		}
		for _, h := range tab.Hidden {
			if h == nil {
				continue
			}
			p := ws.Panes[h.PaneID]
			if p == nil {
				continue
			}
			leaf := dumpLeafPaneLocked(ws, tab, p, nextNodeID, false)
			nextNodeID++
			leaf.Hidden = true
			sibNodes := make([]int, 0, len(h.Siblings))
			for _, sid := range h.Siblings {
				if nid, ok := paneToNode[sid]; ok {
					sibNodes = append(sibNodes, nid)
				}
			}
			axis := "horizontal"
			if h.Axis == SplitVertical {
				axis = "vertical"
			}
			ts.HiddenPanes = append(ts.HiddenPanes, daemon.MuxHiddenPaneSpec{
				GroupManaged: h.GroupManaged,
				Pane:         leaf,
				Siblings:     sibNodes,
				Axis:         axis,
				Ratio:        h.Ratio,
				First:        h.First,
			})
		}
		spec.Tabs = append(spec.Tabs, ts)
	}
	return spec
}

func dumpNodeWithIDsLocked(ws *Workspace, tab *WorkspaceTab, n *LayoutNode, paneToNode map[int]int, nextNodeID *int) *daemon.MuxLayoutNodeSpec {
	if n == nil {
		return nil
	}
	if n.IsLeaf() {
		nid := *nextNodeID
		*nextNodeID++
		paneToNode[n.PaneID] = nid
		p := ws.Panes[n.PaneID]
		if p == nil {
			return &daemon.MuxLayoutNodeSpec{NodeID: nid, Kind: string(PaneTerminal)}
		}
		leaf := dumpLeafPaneLocked(ws, tab, p, nid, tab.ActivePaneID == n.PaneID)
		return &leaf
	}
	axis := "horizontal"
	if n.Axis == SplitVertical {
		axis = "vertical"
	}
	return &daemon.MuxLayoutNodeSpec{
		Axis:  axis,
		Ratio: n.Ratio,
		Left:  dumpNodeWithIDsLocked(ws, tab, n.Left, paneToNode, nextNodeID),
		Right: dumpNodeWithIDsLocked(ws, tab, n.Right, paneToNode, nextNodeID),
	}
}

func dumpLeafPaneLocked(ws *Workspace, tab *WorkspaceTab, p *Pane, nodeID int, focused bool) daemon.MuxLayoutNodeSpec {
	leaf := daemon.MuxLayoutNodeSpec{
		NodeID:  nodeID,
		PaneID:  p.ID,
		UID:     p.UID,
		Kind:    string(p.Kind),
		Focused: focused,
	}
	switch p.Kind {
	case PaneTerminal:
		if len(p.Terms) > 0 {
			activeIdx := p.ActiveTab
			if activeIdx < 0 || activeIdx >= len(p.Terms) {
				activeIdx = 0
			}
			terms := make([]daemon.MuxTerminalTabSpec, 0, len(p.Terms))
			for i, t := range p.Terms {
				if t == nil {
					continue
				}
				cwd := t.Dir
				if t.Session != nil {
					if ecwd := t.Session.EffectiveCWD(); ecwd != "" {
						cwd = ecwd
					}
				}
				tTitle, tCustom := t.TitleSnapshot()
				ts := daemon.MuxTerminalTabSpec{
					CustomTitle: tCustom,
					Dir:         cwd,
					Active:      i == activeIdx,
				}
				if tCustom {
					ts.Title = tTitle
				}
				terms = append(terms, ts)
				if i == activeIdx {
					if tCustom && len(p.Terms) == 1 {
						leaf.Title = tTitle
					}
					if cwd != "" {
						leaf.TerminalCWD = cwd
						if cwd != ws.Root {
							leaf.Dir = cwd
						}
					}
				}
			}
			if len(terms) > 1 {
				leaf.Terms = terms
			}
		}
	case PaneAgent:
		if p.Agent != nil {
			snap := p.Agent.Snapshot()
			leaf.AgentID = snap.AgentID
			leaf.AgentSessionID = snap.SessionID
			leaf.ProviderID = snap.ProviderID
			leaf.Model = snap.Model
			leaf.Mode = snap.Mode
		}
	case PaneFiles:
		fc := p.Files
		if fc == nil {
			fc = ws.Files
		}
		if fc != nil {
			if rel := fc.Snapshot().RelPath; rel != "" {
				leaf.File = rel
			}
		}
	case PaneGroup:
		leaf.GroupID = p.GroupID
	}
	if leaf.Title == "" && strings.TrimSpace(p.CustomTitle) != "" {
		leaf.Title = strings.TrimSpace(p.CustomTitle)
	}
	return leaf
}

// SaveWorkbenchSnapshot atomically writes the full workbench snapshot to path
// (or the default per-project snapshot path when path is empty).
func (m *WorkspaceManager) SaveWorkbenchSnapshot(path string, ui *WorkbenchUIState) (string, daemon.WorkbenchSnapshot, error) {
	m.snapshotSaveMu.Lock()
	defer m.snapshotSaveMu.Unlock()
	if strings.TrimSpace(path) == "" {
		path = m.SessionSnapshotPath()
	}
	if ui == nil {
		m.mu.RLock()
		fn := m.uiStateFn
		m.mu.RUnlock()
		if fn != nil {
			ui = fn()
		}
	}
	snap := m.DumpWorkbenchSnapshot(ui)
	if err := WriteWorkbenchSnapshotAtomic(path, snap); err != nil {
		return path, snap, err
	}
	return path, snap, nil
}

// WriteWorkbenchSnapshotAtomic persists snap to path with 0600 permissions via
// temp-file + fsync + rename.
func WriteWorkbenchSnapshotAtomic(path string, snap daemon.WorkbenchSnapshot) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(dir, ".session-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// LoadWorkbenchSnapshot reads a persisted workbench snapshot from disk.
func LoadWorkbenchSnapshot(path string) (daemon.WorkbenchSnapshot, error) {
	var snap daemon.WorkbenchSnapshot
	data, err := os.ReadFile(path)
	if err != nil {
		return snap, err
	}
	if err := json.Unmarshal(data, &snap); err != nil {
		return snap, fmt.Errorf("decode session snapshot: %w", err)
	}
	if len(snap.Workspaces) == 0 {
		return snap, fmt.Errorf("session snapshot contains no workspaces")
	}
	return snap, nil
}
