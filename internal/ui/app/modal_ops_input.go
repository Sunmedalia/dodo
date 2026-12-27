package app

import (
	"fmt"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/render"
	"dodo/internal/ui/runtime"
	"dodo/internal/ui/store"

	"github.com/gdamore/tcell/v3"
)

func (m *WorkbenchModel) handleOpsPaste(clean string) {
	if clean == "" {
		return
	}
	switch m.ops.kind {
	case opsTasks:
		if m.ops.tasksFiltering {
			m.ops.tasksFilter += clean
			m.ops.sel = 0
		}
	case opsProjects:
		if m.ops.projFiltering {
			m.ops.projFilter += clean
			m.ops.sel = 0
		}
	case opsWorktrees:
		if m.ops.wtFiltering {
			m.ops.wtFilter += clean
			m.ops.sel = 0
		}
	case opsTodos:
		if m.ops.todoFiltering {
			m.ops.todoFilter += clean
			m.ops.sel = 0
		}
	case opsToasts:
		if m.ops.toastFiltering {
			m.ops.toastFilter += clean
			m.ops.sel = 0
		}
	}
}

func (m *WorkbenchModel) handleOpsKey(ev *tcell.EventKey) runtime.Cmd {
	name := kit.NormalizeKey(ev)
	if m.ops.kind == opsTasks && m.ops.tasksFiltering {
		return m.handleOpsTasksFilterKey(ev, name)
	}
	if m.ops.kind == opsProjects && m.ops.projFiltering {
		return m.handleOpsProjectsKeyEvent(ev, name)
	}
	if m.ops.kind == opsToasts && m.ops.toastFiltering {
		return m.handleOpsToastsKeyEvent(ev, name)
	}
	if m.ops.kind == opsWorktrees && m.ops.wtFiltering {
		return m.handleOpsWorktreesKeyEvent(ev, name)
	}
	if m.ops.kind == opsTodos && m.ops.todoFiltering {
		return m.handleOpsTodosKeyEvent(ev, name)
	}
	if name == "escape" || name == "q" || (name == "backspace" && m.ops.kind == opsTasks && m.ops.tasksMode != opsTasksModeList) {
		if m.ops.kind == opsTasks && m.handleOpsTasksBack() {
			return nil
		}
		if name != "backspace" {
			m.closeOverlay()
		}
		return nil
	}
	switch m.ops.kind {
	case opsTasks:
		return m.handleOpsTasksKey(name)
	case opsRestore:
		return m.handleOpsRestoreKey(name)
	case opsDiagnostics:
		return m.handleOpsDiagKey(name)
	case opsScripts:
		return m.handleOpsScriptsKey(name)
	case opsProjects:
		return m.handleOpsProjectsKeyEvent(ev, name)
	case opsWorktrees:
		return m.handleOpsWorktreesKeyEvent(ev, name)
	case opsTodos:
		return m.handleOpsTodosKeyEvent(ev, name)
	case opsToasts:
		return m.handleOpsToastsKeyEvent(ev, name)
	}
	return nil
}

func (m *WorkbenchModel) opsListItemCount() (int, bool) {
	switch m.ops.kind {
	case opsTasks:
		if m.ops.tasksMode == opsTasksModeList && !m.ops.showDiff {
			return len(m.flatTaskEntries()), true
		}
		return 0, false
	case opsScripts:
		return len(m.ops.scripts.Scripts) + len(m.ops.ports.Ports), true
	case opsProjects:
		return len(m.opsProjectRows()), true
	case opsWorktrees:
		return len(m.filteredWorktreeRows()), true
	case opsTodos:
		return len(m.filteredTodos()), true
	case opsToasts:
		return len(m.filteredToastRecords()), true
	default:
		return 0, false
	}
}

func (m *WorkbenchModel) handleOpsMouse(ev *tcell.EventMouse) runtime.Cmd {
	if m.ops.modal != nil && m.ops.modal.HandleMouse(ev, m.hits) {
		m.closeOverlay()
		return nil
	}
	btns := ev.Buttons()
	if btns&tcell.WheelDown != 0 {
		if count, isList := m.opsListItemCount(); isList {
			if count > 0 {
				m.ops.sel = min(count-1, m.ops.sel+3)
			}
		} else {
			m.ops.scroll += 3
		}
		return nil
	}
	if btns&tcell.WheelUp != 0 {
		if _, isList := m.opsListItemCount(); isList {
			m.ops.sel = max(0, m.ops.sel-3)
		} else {
			m.ops.scroll = max(0, m.ops.scroll-3)
		}
		return nil
	}
	if btns&tcell.ButtonPrimary != 0 && m.hits != nil {
		x, y := ev.Position()
		if tgt, ok := m.hits.Hit(x, y); ok && tgt.Kind == render.HitButton && strings.HasPrefix(tgt.ID, "ops:row:") {
			idx := tgt.Index
			if count, isList := m.opsListItemCount(); isList && idx >= 0 && idx < count {
				wasSel := m.ops.sel == idx
				m.ops.sel = idx
				if wasSel || m.isDoubleClick(tgt.ID) {
					return m.handleOpsKey(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
				}
			}
			return nil
		}
	}
	return nil
}

func (m *WorkbenchModel) handleOpsRestoreKey(name string) runtime.Cmd {
	switch name {
	case "j", "down":
		m.ops.scroll++
	case "k", "up":
		m.ops.scroll = max(0, m.ops.scroll-1)
	case "pagedown":
		m.ops.scroll += 10
	case "pageup":
		m.ops.scroll = max(0, m.ops.scroll-10)
	case "K", "shift+k":
		return m.disposeSessionCmd("keep")
	case "R", "shift+r":
		return m.restoreSessionNowCmd()
	case "r":
		return m.retryRestoreCmd()
	case "b":
		return m.disposeSessionCmd("backup_and_clear")
	case "u":
		return m.disposeSessionCmd("resume_autosave")
	case "t":
		return m.openTasksModal()
	case "ctrl+r":
		m.ops.loading = true
		return m.loadOpsRestoreCmd()
	}
	return nil
}

func (m *WorkbenchModel) handleOpsDiagKey(name string) runtime.Cmd {
	switch name {
	case "j", "down":
		m.ops.scroll++
	case "k", "up":
		m.ops.scroll = max(0, m.ops.scroll-1)
	case "pagedown":
		m.ops.scroll += 10
	case "pageup":
		m.ops.scroll = max(0, m.ops.scroll-10)
	case "y", "c":
		txt := strings.Join(m.formatDiagnosticsLines(), "\n")
		return m.copyText(txt)
	case "r", "ctrl+r":
		m.ops.loading = true
		return m.loadOpsDiagnosticsCmd()
	case "t":
		return m.openTasksModal()
	case "s":
		return m.openRestoreModal()
	}
	return nil
}

func (m *WorkbenchModel) handleOpsScriptsKey(name string) runtime.Cmd {
	nScripts := len(m.ops.scripts.Scripts)
	total := nScripts + len(m.ops.ports.Ports)
	switch name {
	case "j", "down":
		if m.ops.sel < total-1 {
			m.ops.sel++
		}
	case "k", "up":
		if m.ops.sel > 0 {
			m.ops.sel--
		}
	case "pagedown":
		if total > 0 {
			m.ops.sel = min(total-1, m.ops.sel+10)
		}
	case "pageup":
		m.ops.sel = max(0, m.ops.sel-10)
	case "ctrl+r":
		m.ops.loading = true
		return m.loadOpsScriptsCmd()
	case "enter", "p", "r":
		if m.ops.sel >= 0 && m.ops.sel < nScripts {
			sc := m.ops.scripts.Scripts[m.ops.sel]
			popup := name == "p"
			restart := name == "r"
			if !m.ops.scripts.WorkspaceTrusted && !sc.Trusted {
				m.confirmModal.Open(
					"Untrusted Workspace Script",
					fmt.Sprintf("Run %q (%s) in untrusted workspace?", sc.Name, sc.Cmd),
					[]string{"Workspace is not marked trusted in Settings. Confirm to run anyway."},
					confirmPayload{kind: confirmUntrustedScript, wsRef: m.activeWorkspaceRef(), tabRef: sc.Name, isWorktree: popup, wsRoot: boolStr(restart)},
					kit.ConfirmOption{ID: "run", Key: "y", Label: "Run Anyway", Tone: kit.ToneWarning, Primary: true},
					kit.ConfirmOption{ID: "cancel", Key: "n", Label: "Cancel", Tone: kit.ToneNeutral},
				)
				m.overlay = overlayConfirm
				return nil
			}
			return m.runScriptCmd(appport.RunScriptRequest{
				Workspace: m.activeWorkspaceRef(),
				Name:      sc.Name,
				Popup:     popup,
				InPane:    !popup,
				Restart:   restart,
			})
		}
	case "o":
		if m.ops.sel >= nScripts && m.ops.sel < total {
			pt := m.ops.ports.Ports[m.ops.sel-nScripts]
			u := pt.URL
			if u == "" && pt.Port > 0 {
				u = fmt.Sprintf("http://127.0.0.1:%d", pt.Port)
			}
			if u != "" {
				return m.openExternalURL(u)
			}
		}
	}
	return nil
}

func boolStr(b bool) string {
	if b {
		return "true"
	}
	return ""
}

// --- Cross-Pane Navigation & Theme Helpers ---

func (m *WorkbenchModel) findPaneByTarget(target string) *appport.PaneInfo {
	target = strings.TrimSpace(target)
	if target == "" {
		return nil
	}
	for i := range m.store.Snapshot.Panes {
		p := &m.store.Snapshot.Panes[i]
		if p.UID == target || strings.EqualFold(p.Ref, target) ||
			(p.PaneID > 0 && strings.EqualFold(fmt.Sprintf("p%d", p.PaneID), target)) ||
			strings.EqualFold(p.Title, target) {
			return p
		}
	}
	return nil
}

func (m *WorkbenchModel) focusPaneByTarget(target string) runtime.Cmd {
	target = strings.TrimSpace(target)
	if target == "" {
		return nil
	}
	if p := m.findPaneByTarget(target); p != nil {
		if p.Collapsed {
			m.pendingFocusUID = p.UID
			return store.ShowPaneCmd(m.opts.Client, p.UID)
		}
		return m.focusPaneByUID(p.UID)
	}
	return m.focusPaneByUID(target)
}

func (m *WorkbenchModel) applyThemeLive(name string) {
	m.setThemeName(name)
}
