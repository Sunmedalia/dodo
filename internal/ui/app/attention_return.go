package app

import (
	"context"
	"fmt"
	"strings"
	"time"

	"dodo/internal/ui/kit"
	"dodo/internal/ui/runtime"
)

type paneReturnState struct {
	fromUID     string
	fromLabel   string
	fromWSID    int
	fromTabID   int
	fromZoomUID string
	toUID       string
}

type projectsPolledMsg struct {
	projects []ProjectEntry
}

// jumpFromNotification jumps to targetUID (unhiding collapsed panes via
// focusPaneByTarget) while recording the caller's previous pane so StatusBar
// offers a one-click / shortcut "← Back to ..." return pill.
func (m *WorkbenchModel) jumpFromNotification(targetUID string) runtime.Cmd {
	targetUID = strings.TrimSpace(targetUID)
	if targetUID == "" {
		return nil
	}
	if fp := m.store.FocusedPane(); fp != nil && fp.UID != "" && fp.UID != targetUID {
		lbl := displayPaneTitle(*fp, m.panes[fp.UID])
		if lbl == "" && fp.PaneID > 0 {
			lbl = fmt.Sprintf("p%d", fp.PaneID)
		}
		if len(lbl) > 16 {
			lbl = lbl[:15] + "…"
		}
		m.attention.paneReturn = &paneReturnState{
			fromUID:     fp.UID,
			fromLabel:   lbl,
			fromWSID:    fp.WorkspaceID,
			fromTabID:   fp.TabID,
			fromZoomUID: m.store.EffectiveZoomPaneUID(),
			toUID:       targetUID,
		}
	}
	m.clearTerminalProgressOnFocusChange()
	return m.focusPaneByTarget(targetUID)
}

// returnFromNotification restores the pane (and zoom state) active prior to a
// notification/inbox jump.
func (m *WorkbenchModel) returnFromNotification() runtime.Cmd {
	ret := m.attention.paneReturn
	if ret == nil || ret.fromUID == "" {
		return m.pushToast(kit.ToastInfo, "Jump Back", "No previous pane to return to")
	}
	m.attention.paneReturn = nil
	if m.lookupPaneInfo(ret.fromUID) == nil {
		return m.pushToast(kit.ToastWarning, "Jump Back", "Previous pane is no longer open")
	}
	var cmds []runtime.Cmd
	if cmd := m.focusPaneByTarget(ret.fromUID); cmd != nil {
		cmds = append(cmds, cmd)
	}
	if ret.fromZoomUID != "" && m.store.EffectiveZoomPaneUID() != ret.fromZoomUID {
		if cmd := m.toggleZoomPane(ret.fromZoomUID); cmd != nil {
			cmds = append(cmds, cmd)
		}
	}
	return runtime.Batch(cmds...)
}

func (m *WorkbenchModel) prunePaneReturn() {
	ret := m.attention.paneReturn
	if ret == nil {
		return
	}
	if m.lookupPaneInfo(ret.fromUID) == nil || m.store.FocusedPaneUID == ret.fromUID {
		m.attention.paneReturn = nil
	}
}

func (m *WorkbenchModel) paneReturnLabel() string {
	ret := m.attention.paneReturn
	if ret == nil || ret.fromUID == "" {
		return ""
	}
	return fmt.Sprintf("%s Back to %s", m.asciiGlyph("←", "<-"), ret.fromLabel)
}

func (m *WorkbenchModel) refreshProjectsCmd() runtime.Cmd {
	if m.opts.ListProjects == nil {
		return nil
	}
	fn := m.opts.ListProjects
	return func(context.Context) runtime.Msg {
		return projectsPolledMsg{projects: fn()}
	}
}

func (m *WorkbenchModel) maybeRefreshProjectsOnTick(now time.Time) runtime.Cmd {
	if m.opts.ListProjects == nil {
		return nil
	}
	if !m.attention.lastProjectsPoll.IsZero() && now.Sub(m.attention.lastProjectsPoll) < 10*time.Second {
		return nil
	}
	m.attention.lastProjectsPoll = now
	return m.refreshProjectsCmd()
}

// otherProjectsAttentionBadge returns a compact badge summarizing attention
// counts across OTHER running Dodo projects (excluding the active project).
func (m *WorkbenchModel) otherProjectsAttentionBadge() (string, kit.BadgeTone) {
	perms, errs, done, active := 0, 0, 0, 0
	for _, p := range m.attention.otherProjects {
		if p.Active || !p.Running {
			continue
		}
		perms += p.PendingPermissions
		errs += p.AgentErrors
		done += p.UnreadDone
		active += p.ActiveAgents + p.RunningLanes
	}
	switch {
	case perms > 0:
		return fmt.Sprintf("%s%d", m.asciiGlyph("!", "!"), perms), kit.ToneWarning
	case errs > 0:
		return fmt.Sprintf("%s%d", m.asciiGlyph("×", "x"), errs), kit.ToneError
	case done > 0:
		return fmt.Sprintf("%s%d", m.asciiGlyph("✓", "+"), done), kit.ToneSuccess
	case active > 0:
		return fmt.Sprintf("%s%d", m.asciiGlyph("●", "*"), active), kit.ToneInfo
	default:
		return "", kit.ToneNeutral
	}
}
