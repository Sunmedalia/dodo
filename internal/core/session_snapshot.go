package core

import (
	"strings"
	"time"

	"dodo/internal/core/session"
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

// RestoreReportItem classifies one restored, skipped, failed, or verification-
// required element across layout, agent session, restarted PTY, and worker boundaries.
type RestoreReportItem struct {
	Category    string `json:"category"` // "layout" | "session" | "pty" | "worker"
	ID          string `json:"id"`
	Label       string `json:"label"`
	Status      string `json:"status"` // "succeeded" | "skipped" | "failed" | "needs_verify"
	Detail      string `json:"detail,omitempty"`
	Retryable   bool   `json:"retryable,omitempty"`
	WorkspaceID int    `json:"workspaceId,omitempty"`
	PaneID      int    `json:"paneId,omitempty"`
	SessionID   string `json:"sessionId,omitempty"`
	FilePath    string `json:"filePath,omitempty"`
}

// RestoreReport summarizes restoration boundaries and retryable failures.
type RestoreReport struct {
	Items              []RestoreReportItem `json:"items,omitempty"`
	Succeeded          int                 `json:"succeeded"`
	Skipped            int                 `json:"skipped"`
	Failed             int                 `json:"failed"`
	NeedsVerifyWorkers int                 `json:"needsVerifyWorkers"`
	MigratedFrom       int                 `json:"migratedFrom,omitempty"`
	MigrationBackup    string              `json:"migrationBackup,omitempty"`
}

// Add appends item to the report and updates aggregate status counters.
func (r *RestoreReport) Add(item RestoreReportItem) {
	r.Items = append(r.Items, item)
	switch item.Status {
	case "succeeded":
		r.Succeeded++
	case "skipped":
		r.Skipped++
	case "failed":
		r.Failed++
	case "needs_verify":
		r.NeedsVerifyWorkers++
	}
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
	Report       RestoreReport
}

// DefaultSessionSnapshotPath returns the per-project session snapshot file path
// under the user's Dodo config directory (leaving the repository clean).
func DefaultSessionSnapshotPath(cfgDir, projectRoot string) string {
	return daemon.DefaultSessionSnapshotPath(cfgDir, projectRoot)
}

// SessionRepo returns the configured snapshot repository for this manager.
func (m *WorkspaceManager) SessionRepo() session.Repository {
	return m.Sessions().Repo()
}

// SessionSnapshotPath returns the configured snapshot file path for this manager.
func (m *WorkspaceManager) SessionSnapshotPath() string {
	return m.Sessions().Path()
}

// SetSessionSnapshotPath overrides where session snapshots are persisted.
func (m *WorkspaceManager) SetSessionSnapshotPath(path string) {
	m.Sessions().SetPath(path)
}

// ClearSessionSnapshot removes the saved workbench session snapshot file for
// this manager (ignoring non-existence), used when a daemon is explicitly stopped.
func (m *WorkspaceManager) ClearSessionSnapshot() error {
	return m.Sessions().Clear()
}

// SetUIStateProvider registers an optional TUI callback supplying sidebar state
// when snapshots are saved via RPC (e.g. `dodo mux save-session` / `restart`).
func (m *WorkspaceManager) SetUIStateProvider(fn func() *WorkbenchUIState) {
	m.Sessions().SetUIStateProvider(fn)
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
	return m.Sessions().Save(path, ui)
}

// WriteWorkbenchSnapshotAtomic persists snap to path with 0600 permissions via
// temp-file + fsync + rename.
func WriteWorkbenchSnapshotAtomic(path string, snap daemon.WorkbenchSnapshot) error {
	return (session.FileRepository{}).Save(path, snap)
}

// LoadWorkbenchSnapshot reads a persisted workbench snapshot from disk.
func LoadWorkbenchSnapshot(path string) (daemon.WorkbenchSnapshot, error) {
	return (session.FileRepository{}).Load(path)
}

func dumpLiveLayoutTreeLocked(ws *Workspace, n *LayoutNode) *daemon.MuxLayoutNodeSpec {
	if n == nil {
		return nil
	}
	if n.IsLeaf() {
		spec := &daemon.MuxLayoutNodeSpec{PaneID: n.PaneID}
		if ws != nil {
			if p := ws.Panes[n.PaneID]; p != nil {
				spec.UID = p.UID
				spec.Kind = string(p.Kind)
				spec.Title = p.CustomTitle
			}
		}
		return spec
	}
	axis := "horizontal"
	if n.Axis == SplitVertical {
		axis = "vertical"
	}
	return &daemon.MuxLayoutNodeSpec{
		Axis:  axis,
		Ratio: n.Ratio,
		Left:  dumpLiveLayoutTreeLocked(ws, n.Left),
		Right: dumpLiveLayoutTreeLocked(ws, n.Right),
	}
}
