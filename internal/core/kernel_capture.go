package core

import (
	"strings"

	"dodo/internal/appport"
	"dodo/internal/core/termctrl"
	"dodo/internal/review"
	"dodo/internal/terminal"
)

// KernelCaptureRequest configures a lock-safe pane capture read.
type KernelCaptureRequest struct {
	Target          string
	ScrollbackLines int
	ANSI            bool
	Raw             bool
	JoinWrapped     bool
	LastCommand     bool
	FullDiff        bool
	SinceSeq        uint64
}

// KernelCursorInfo snapshots terminal cursor state.
type KernelCursorInfo struct {
	X       int
	Y       int
	Visible bool
}

// KernelPaneCapture holds a complete lock-free capture of a pane's state and
// content, ready for post-lock inspection and formatting by higher layers.
type KernelPaneCapture struct {
	DaemonID       string
	Info           KernelPaneInfo
	UnchangedBySeq bool
	Text           string
	Cursor         *KernelCursorInfo
	ScrollbackLen  int
	AltScreen      bool
	BracketedPaste bool
	FeedSeq        uint64
	CmdSeq         uint64
	ShellState     string
	LastExitCode   *int
	AgentSnapshot  *AgentSnapshot
	DiffFiles      []*review.File
	CaptureInbox   bool
	CaptureGroup   bool
	CaptureGroupID string
}

// KernelWorkspacePSInfo aggregates per-workspace live counters for `mux ps`.
type KernelWorkspacePSInfo struct {
	DaemonID           string
	Ref                string
	UID                string
	ID                 int
	Title              string
	Active             bool
	Worktree           bool
	Root               string
	Branch             string
	BaseRef            string
	AgentState         string
	TabCount           int
	PaneCount          int
	ActiveAgents       int
	RunningAgents      int
	PendingPermissions int
	PendingReviews     int
	SetupState         string
	LastActivityMs     int64
	BlockedPaneRef     string
	BlockSource        string
	BlockSummary       string
}

// KernelPSSnapshot holds the lock-free snapshot used to build `mux ps`.
type KernelPSSnapshot struct {
	DaemonID   string
	RepoRoot   string
	Workspaces []KernelWorkspacePSInfo
}

// KernelTerminalPIDEntry pairs a live terminal pane with its shell PID for
// lock-free port-tree discovery outside WorkspaceManager.mu.
type KernelTerminalPIDEntry struct {
	WorkspaceID    int
	WorkspaceRef   string
	WorkspaceTitle string
	PaneID         int
	PaneRef        string
	PaneUID        string
	PaneTitle      string
	ShellPID       int
}

// CapturePane flushes pending terminal output for req.Target and captures the
// pane's metadata and live content under proper lock order (WorkspaceManager.mu -> VTMu).
func (k *Kernel) CapturePane(req KernelCaptureRequest) (KernelPaneCapture, error) {
	if err := k.requireManager(); err != nil {
		return KernelPaneCapture{}, err
	}
	target := k.PreResolveAgentTarget(req.Target)
	k.FlushTargetTerminal(target)

	m := k.m
	m.mu.RLock()
	ws, p, err := k.resolveTargetRLocked(target)
	if err != nil {
		m.mu.RUnlock()
		return KernelPaneCapture{}, err
	}
	info := k.paneInfoRLocked(ws, p, true)
	out := KernelPaneCapture{
		DaemonID: m.daemonID,
		Info:     info,
	}
	if req.SinceSeq > 0 && info.FeedSeq > 0 && info.FeedSeq == req.SinceSeq {
		out.UnchangedBySeq = true
		out.FeedSeq = info.FeedSeq
		out.AltScreen = info.AltScreen
		out.ShellState = info.ShellState
		out.LastExitCode = info.LastExitCode
		m.mu.RUnlock()
		return out, nil
	}

	switch p.Kind {
	case PaneTerminal:
		if t := p.ActiveTerminal(); t != nil {
			t.VTMu.Lock()
			if t.Session != nil {
				cap := t.Session.CaptureScreen(terminal.CaptureOptions{
					ScrollbackLines: req.ScrollbackLines,
					ANSI:            req.ANSI,
					Raw:             req.Raw,
					JoinWrapped:     req.JoinWrapped,
					LastCommand:     req.LastCommand,
				})
				out.Text = cap.Text
				out.Cursor = &KernelCursorInfo{X: cap.CursorX, Y: cap.CursorY, Visible: cap.CursorVisible}
				out.ScrollbackLen = cap.ScrollbackLen
				out.AltScreen = cap.AltScreen
				out.BracketedPaste = cap.BracketedPaste
				out.FeedSeq = cap.FeedSeq
				out.ShellState = cap.ShellState
				out.CmdSeq = cap.CmdSeq
				out.LastExitCode = cap.LastExitCode
				out.Info.Width = cap.Width
				out.Info.Height = cap.Height
				if cap.CWD != "" {
					out.Info.CWD = cap.CWD
				}
			}
			t.VTMu.Unlock()
		}
	case PaneAgent:
		if p.Agent != nil {
			out.Text = p.Agent.RenderPlainText()
			out.FeedSeq = p.Agent.Revision()
			snap := p.Agent.Snapshot()
			out.AgentSnapshot = &snap
		}
	case PaneDiff:
		if ws.Review != nil {
			out.DiffFiles = ws.Review.Files()
		}
	case PaneFiles:
		fc := p.Files
		if fc == nil {
			fc = ws.Files
		}
		if fc != nil {
			snap := fc.Snapshot()
			out.Text = strings.Join(snap.Lines, "\n")
		}
	case PaneConfig:
		out.Text = "Native Agent Settings"
	case PaneInbox:
		out.CaptureInbox = true
	case PaneGroup:
		out.CaptureGroup = true
		out.CaptureGroupID = p.GroupID
	}
	m.mu.RUnlock()
	return out, nil
}

// SnapshotWorkspacePS collects per-workspace agent, review, blocked, and
// activity counters under a single RLock so Git/port probes can run lock-free.
func (k *Kernel) SnapshotWorkspacePS(wsFilter string) (KernelPSSnapshot, error) {
	if err := k.requireManager(); err != nil {
		return KernelPSSnapshot{}, err
	}
	m := k.m
	m.mu.RLock()
	defer m.mu.RUnlock()

	var filterWS *Workspace
	if strings.TrimSpace(wsFilter) != "" {
		var err error
		filterWS, err = k.resolveWorkspaceTargetRLocked(wsFilter)
		if err != nil {
			return KernelPSSnapshot{}, err
		}
	}
	out := KernelPSSnapshot{
		DaemonID:   m.daemonID,
		RepoRoot:   m.root,
		Workspaces: make([]KernelWorkspacePSInfo, 0, len(m.workspaces)),
	}
	for _, ws := range m.workspaces {
		if filterWS != nil && ws != filterWS {
			continue
		}
		item := KernelWorkspacePSInfo{
			DaemonID:   m.daemonID,
			Ref:        ws.ScopeRef(),
			UID:        ws.UID,
			ID:         ws.ID,
			Title:      ws.DisplayTitle(),
			Active:     ws.ID == m.activeWSID,
			Worktree:   ws.IsWorktree,
			Root:       ws.Root,
			Branch:     ws.Branch,
			BaseRef:    ws.BaseRef,
			AgentState: "idle",
			TabCount:   len(ws.tabs),
			PaneCount:  len(ws.Panes),
		}
		if ws.Review != nil {
			item.PendingReviews = ws.Review.Summary().PendingFiles
		}
		if st := ws.SetupStatus(); st != nil {
			item.SetupState = st.State
			if ms := st.UpdatedAt.UnixMilli(); ms > item.LastActivityMs {
				item.LastActivityMs = ms
			}
		}
		hasError := false
		for _, tab := range ws.tabs {
			for _, id := range tab.allPaneIDs() {
				p := ws.Panes[id]
				if p == nil {
					continue
				}
				if p.Agent != nil {
					item.ActiveAgents++
					as := p.Agent.Summary()
					if as.TurnActive {
						item.RunningAgents++
					}
					if len(as.Permissions) > 0 {
						item.PendingPermissions += len(as.Permissions)
					}
					if strings.TrimSpace(as.LastError) != "" && !as.TurnActive {
						hasError = true
					}
				}
				if p.Kind == PaneTerminal {
					if ext := p.ExternalAgentStatus(); ext != nil {
						item.ActiveAgents++
						if ms := ext.UpdatedAt.UnixMilli(); ms > item.LastActivityMs {
							item.LastActivityMs = ms
						}
						switch ext.State {
						case "running":
							item.RunningAgents++
						case "permission":
							item.PendingPermissions++
						case "error":
							hasError = true
						}
					} else if det := p.DetectedAgentStatus(); det != nil && det.Agent != "" {
						item.ActiveAgents++
						if ms := det.UpdatedAt.UnixMilli(); ms > item.LastActivityMs {
							item.LastActivityMs = ms
						}
						if det.IsScreenBlocked() {
							item.PendingPermissions++
						} else if det.Running {
							item.RunningAgents++
						}
					} else if det := p.DetectedAgentStatus(); det.IsScreenBlocked() {
						item.PendingPermissions++
					}
					if sess := p.ActiveTerminal().ActiveSession(); sess != nil {
						if lastOut := sess.LastOutputAt(); !lastOut.IsZero() {
							if ms := lastOut.UnixMilli(); ms > item.LastActivityMs {
								item.LastActivityMs = ms
							}
						}
					}
				}
				if blocked, src, _, summary, _, _ := paneBlockStatus(p); blocked && item.BlockedPaneRef == "" {
					item.BlockedPaneRef = p.ScopeRef(ws.ID)
					item.BlockSource = src
					item.BlockSummary = summary
				}
			}
		}
		switch {
		case item.PendingPermissions > 0 || item.BlockedPaneRef != "":
			item.AgentState = "blocked"
		case hasError:
			item.AgentState = "error"
		case item.RunningAgents > 0:
			item.AgentState = "running"
		default:
			item.AgentState = "idle"
		}
		out.Workspaces = append(out.Workspaces, item)
	}
	return out, nil
}

// TerminalShellPIDs snapshots live terminal shell PIDs across wsFilter (or all
// workspaces when empty) so port-tree inspection can run outside WorkspaceManager.mu.
func (k *Kernel) TerminalShellPIDs(wsFilter string) (daemonID, root string, entries []KernelTerminalPIDEntry, err error) {
	if err := k.requireManager(); err != nil {
		return "", "", nil, err
	}
	m := k.m
	m.mu.RLock()
	defer m.mu.RUnlock()

	var filterWS *Workspace
	if strings.TrimSpace(wsFilter) != "" {
		filterWS, err = k.resolveWorkspaceTargetRLocked(wsFilter)
		if err != nil {
			return "", "", nil, err
		}
	}
	for _, ws := range m.workspaces {
		if filterWS != nil && ws != filterWS {
			continue
		}
		for _, tab := range ws.tabs {
			for _, id := range tab.allPaneIDs() {
				p := ws.Panes[id]
				if p == nil || p.Kind != PaneTerminal {
					continue
				}
				info := k.paneInfoRLocked(ws, p, false)
				for _, termTab := range p.Terms {
					if termTab == nil {
						continue
					}
					termTab.VTMu.Lock()
					sess := termTab.Session
					exited := termTab.Exited
					termTab.VTMu.Unlock()
					if sess == nil || exited {
						continue
					}
					if pid := sess.ShellPID(); pid > 0 {
						entries = append(entries, KernelTerminalPIDEntry{
							WorkspaceID:    ws.ID,
							WorkspaceRef:   ws.ScopeRef(),
							WorkspaceTitle: ws.DisplayTitle(),
							PaneID:         p.ID,
							PaneRef:        info.Ref,
							PaneUID:        p.UID,
							PaneTitle:      info.Title,
							ShellPID:       pid,
						})
					}
				}
			}
		}
	}
	return m.daemonID, m.root, entries, nil
}

// KernelTerminalFrameSnapshot pairs a captured TerminalFrame with pane routing
// identity and monotonic sideband counters for deduplicated 60fps streaming.
type KernelTerminalFrameSnapshot struct {
	PaneID        int
	Frame         appport.TerminalFrame
	ClipboardSeq  uint64
	ClipboardText string
	NotifySeq     uint64
	NotifyTitle   string
	NotifyBody    string
}

// SnapshotTerminalFrame captures a full run-length encoded viewport frame for
// target (optionally resizing when width > 0 && height > 0).
func (k *Kernel) SnapshotTerminalFrame(target string, width, height int) (appport.TerminalFrame, error) {
	snap, err := k.SnapshotTerminalFrameWithSideband(target, width, height)
	if err != nil {
		return appport.TerminalFrame{}, err
	}
	return snap.Frame, nil
}

// SnapshotTerminalFrameWithSideband captures a full TerminalFrame together with
// pane routing metadata and OSC 52 / desktop-notification sideband sequence IDs.
func (k *Kernel) SnapshotTerminalFrameWithSideband(target string, width, height int) (KernelTerminalFrameSnapshot, error) {
	if err := k.requireManager(); err != nil {
		return KernelTerminalFrameSnapshot{}, err
	}
	target = k.PreResolveAgentTarget(target)
	k.FlushTargetTerminal(target)

	m := k.m
	m.mu.RLock()
	_, p, err := k.resolveTargetRLocked(target)
	if err != nil {
		m.mu.RUnlock()
		return KernelTerminalFrameSnapshot{}, err
	}
	if p.Kind != PaneTerminal {
		m.mu.RUnlock()
		return KernelTerminalFrameSnapshot{}, appport.NewError(appport.CodeInvalidArgument, "target pane is not a terminal pane")
	}
	paneID := p.ID
	paneUID := p.UID
	paneCustomTitle := strings.TrimSpace(p.CustomTitle)
	paneRectW, paneRectH := p.Rect.W, p.Rect.H
	t := p.ActiveTerminal()
	m.mu.RUnlock()

	if t == nil {
		w, h := width, height
		if w <= 0 {
			w = max(1, paneRectW)
		}
		if h <= 0 {
			h = max(1, paneRectH)
		}
		return KernelTerminalFrameSnapshot{
			PaneID: paneID,
			Frame: appport.TerminalFrame{
				PaneUID: paneUID,
				Width:   w,
				Height:  h,
				Full:    true,
				Title:   paneCustomTitle,
				Exited:  true,
			},
		}, nil
	}

	t.VTMu.Lock()
	tabID := t.ID
	tabTitle := t.Title
	tabCustom := t.CustomTitle
	exited := t.Exited
	exitCode := t.ExitCode
	exitErrStr := ""
	if t.ExitErr != nil {
		exitErrStr = t.ExitErr.Error()
	}
	sess := t.Session
	if sess == nil {
		t.VTMu.Unlock()
		w, h := width, height
		if w <= 0 {
			w = max(1, paneRectW)
		}
		if h <= 0 {
			h = max(1, paneRectH)
		}
		title := paneCustomTitle
		if title == "" {
			title = tabTitle
		}
		return KernelTerminalFrameSnapshot{
			PaneID: paneID,
			Frame: appport.TerminalFrame{
				PaneUID:  paneUID,
				TabID:    tabID,
				Width:    w,
				Height:   h,
				Full:     true,
				Title:    title,
				Exited:   exited,
				ExitCode: exitCode,
				ExitErr:  exitErrStr,
			},
		}, nil
	}

	w, h, allowResize := width, height, true
	if w <= 0 || h <= 0 {
		allowResize = false
		_, vtW, vtH, _, _ := sess.VTGeometry()
		w, h = vtW, vtH
		if w <= 0 {
			w = max(1, sess.Width)
		}
		if h <= 0 {
			h = max(1, sess.Height)
		}
	}
	vp, _ := sess.SnapshotViewport(w, h, 0, allowResize, nil)
	modes := sess.ModeSnapshot()
	prog := sess.ProgressState()
	sideband := sess.SidebandState()
	sessTitle := sess.TitleString()
	t.VTMu.Unlock()

	title := paneCustomTitle
	if title == "" {
		if tabCustom && strings.TrimSpace(tabTitle) != "" {
			title = tabTitle
		} else if strings.TrimSpace(sessTitle) != "" {
			title = sessTitle
		} else {
			title = tabTitle
		}
	}
	encodedModes := termctrl.EncodeTerminalModes(modes)
	encodedModes.AltScreen = vp.AltScreen
	encodedModes.CursorHidden = vp.CursorHidden
	encodedModes.CursorBlink = vp.CursorBlink
	encodedModes.CursorColor = termctrl.EncodeCellColor(vp.CursorColor)
	if !vp.CursorHidden {
		encodedModes.CursorShape = uint8(vp.CursorShape)
	}

	rows := termctrl.EncodeViewportRows(vp.Cells, vp.Width, vp.Height, 0)
	return KernelTerminalFrameSnapshot{
		PaneID: paneID,
		Frame: appport.TerminalFrame{
			PaneUID:       paneUID,
			TabID:         tabID,
			FeedSeq:       vp.FeedSeq,
			Width:         vp.Width,
			Height:        vp.Height,
			Full:          true,
			Rows:          rows,
			CursorX:       vp.CursorX,
			CursorY:       vp.CursorY,
			ScrollbackLen: vp.ScrollbackLen,
			Title:         title,
			Exited:        exited,
			ExitCode:      exitCode,
			ExitErr:       exitErrStr,
			Modes:         encodedModes,
			ProgressState: uint8(prog.State),
			ProgressValue: prog.Percent,
		},
		ClipboardSeq:  sideband.ClipboardSeq,
		ClipboardText: sideband.ClipboardText,
		NotifySeq:     sideband.NotifySeq,
		NotifyTitle:   sideband.NotifyTitle,
		NotifyBody:    sideband.NotifyBody,
	}, nil
}

// FetchTerminalScrollback returns a styled range of scrollback/viewport rows
// together with geometry and working-directory metadata for Copy Mode & scrolling.
func (k *Kernel) FetchTerminalScrollback(req appport.TerminalScrollbackRequest) (appport.TerminalScrollbackPage, error) {
	if err := k.requireManager(); err != nil {
		return appport.TerminalScrollbackPage{}, err
	}
	target := k.PreResolveAgentTarget(req.Target)
	k.FlushTargetTerminal(target)

	m := k.m
	m.mu.RLock()
	ws, p, err := k.resolveTargetRLocked(target)
	if err != nil {
		m.mu.RUnlock()
		return appport.TerminalScrollbackPage{}, err
	}
	if p.Kind != PaneTerminal {
		m.mu.RUnlock()
		return appport.TerminalScrollbackPage{}, appport.NewError(appport.CodeInvalidArgument, "target pane is not a terminal pane")
	}
	paneUID := p.UID
	wsRoot := ws.Root
	t := p.ActiveTerminal()
	m.mu.RUnlock()

	if t == nil {
		return appport.TerminalScrollbackPage{
			PaneUID: paneUID,
			CWD:     wsRoot,
		}, nil
	}

	t.VTMu.Lock()
	sess := t.Session
	dir := t.Dir
	if sess == nil {
		t.VTMu.Unlock()
		cwd := dir
		if cwd == "" {
			cwd = wsRoot
		}
		return appport.TerminalScrollbackPage{
			PaneUID: paneUID,
			CWD:     cwd,
		}, nil
	}
	w, h, sbLen, totalRows, startRow, numRows, cells := sess.SnapshotScrollbackRange(req.Offset, req.Limit)
	promptRows := sess.PromptRows()
	cwd := sess.CWDString()
	t.VTMu.Unlock()

	if cwd == "" {
		cwd = sess.EffectiveCWD()
	}
	if cwd == "" {
		cwd = dir
	}
	if cwd == "" {
		cwd = wsRoot
	}
	rows := termctrl.EncodeViewportRows(cells, w, numRows, startRow)
	return appport.TerminalScrollbackPage{
		PaneUID:       paneUID,
		Width:         w,
		Height:        h,
		ScrollbackLen: sbLen,
		TotalRows:     totalRows,
		StartRow:      startRow,
		CWD:           cwd,
		Rows:          rows,
		PromptRows:    promptRows,
	}, nil
}

// SendTerminalMouse forwards a structured mouse action into a terminal pane's
// active PTY session.
func (k *Kernel) SendTerminalMouse(req appport.TerminalMouseRequest) error {
	if err := k.requireManager(); err != nil {
		return err
	}
	target := k.PreResolveAgentTarget(req.Target)

	m := k.m
	m.mu.RLock()
	_, p, err := k.resolveTargetRLocked(target)
	if err != nil {
		m.mu.RUnlock()
		return err
	}
	if p.Kind != PaneTerminal {
		m.mu.RUnlock()
		return appport.NewError(appport.CodeInvalidArgument, "target pane is not a terminal pane")
	}
	t := p.ActiveTerminal()
	m.mu.RUnlock()

	if t == nil {
		return appport.NewError(appport.CodeInvalidArgument, "target terminal pane has no running shell")
	}
	var mods terminal.MouseMod
	if req.Shift {
		mods |= terminal.MouseModShift
	}
	if req.Alt {
		mods |= terminal.MouseModAlt
	}
	if req.Ctrl {
		mods |= terminal.MouseModCtrl
	}

	t.VTMu.Lock()
	defer t.VTMu.Unlock()
	if t.Exited || t.Session == nil {
		return appport.NewError(appport.CodeInvalidArgument, "target terminal pane has no running shell")
	}
	if err := t.Session.SendMouseAction(req.Kind, req.Button, req.X, req.Y, mods); err != nil {
		return appport.NewError(appport.CodeInvalidArgument, err.Error())
	}
	return nil
}

// SendTerminalFocus forwards DEC ?1004 focus/blur notifications to target's active terminal session.
func (k *Kernel) SendTerminalFocus(target string, focused bool) error {
	if err := k.requireManager(); err != nil {
		return err
	}
	target = k.PreResolveAgentTarget(target)

	m := k.m
	m.mu.RLock()
	_, p, err := k.resolveTargetRLocked(target)
	if err != nil {
		m.mu.RUnlock()
		return err
	}
	if p.Kind != PaneTerminal {
		m.mu.RUnlock()
		return appport.NewError(appport.CodeInvalidArgument, "target pane is not a terminal pane")
	}
	t := p.ActiveTerminal()
	m.mu.RUnlock()

	if t == nil {
		return appport.NewError(appport.CodeInvalidArgument, "target terminal pane has no running shell")
	}
	if focused {
		t.ClearUnreadAlert()
	}
	t.VTMu.Lock()
	defer t.VTMu.Unlock()
	if t.Session == nil {
		return appport.NewError(appport.CodeInvalidArgument, "target terminal pane has no running shell")
	}
	if focused {
		t.Session.Focus()
	} else {
		t.Session.Blur()
	}
	return nil
}
