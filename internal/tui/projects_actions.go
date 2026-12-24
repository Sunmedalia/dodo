package tui

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"dodo/internal/core"
	"dodo/internal/daemon"
	"github.com/gdamore/tcell/v3"
)

func (a *App) confirmStopProject(p daemon.Project) {
	name := a.projects.name(p.Root)
	lines := []string{
		shortenHomePath(p.Root),
		"All terminals and agents in this project will stop.",
		fmt.Sprintf("%d attached client(s) · %d running · %d pending", p.Status.AttachedClients, p.Status.RunningLanes, p.Status.PendingPermissions),
	}
	if p.Root == a.workspaceQueryPort().Root() {
		lines = append([]string{"This is the current project. Stopping it will detach this terminal."}, lines...)
	}
	a.openConfirmDetailsModal("Stop Project · "+name, lines, "Stop", func() { a.projectAction(p, false) })
}

func (a *App) confirmRemoveMissingProject(p daemon.Project) {
	a.openConfirmDetailsModal(
		"Directory Not Found",
		[]string{shortenHomePath(p.Root), "This directory no longer exists on disk."},
		"Remove",
		func() { a.projectAction(p, true) },
	)
}

func (a *App) projectAction(p daemon.Project, remove bool) {
	cfg := a.daemon.ConfigPath()
	clientID := a.activeClientID
	name := a.projects.name(p.Root)
	isCurrent := p.Root == a.workspaceQueryPort().Root()
	a.spawnBG(func(ctx context.Context) {
		var err error
		stopped := false
		if remove {
			err = daemon.UpdateRecentProject(cfg, p.Root, true)
		} else {
			err = daemon.RequestShutdownWithOptions(p.Socket, daemon.ShutdownOptions{KeepSession: true, Timeout: 3 * time.Second})
			if err == nil && !isCurrent && p.Socket != "" {
				for i := 0; i < 10; i++ {
					if ctx.Err() != nil {
						return
					}
					if _, pingErr := daemon.Ping(p.Socket, 100*time.Millisecond); pingErr != nil {
						stopped = true
						break
					}
					select {
					case <-ctx.Done():
						return
					case <-time.After(100 * time.Millisecond):
					}
				}
			}
		}
		if ctx.Err() != nil {
			return
		}
		a.Post(func() {
			if err != nil {
				a.toastForClient(clientID, err.Error())
			} else if remove {
				a.toastForClient(clientID, "Removed "+name+" from recent")
			} else if stopped {
				a.toastForClient(clientID, "Stopped "+name)
			} else {
				a.toastForClient(clientID, "Stopping "+name)
			}
			a.refreshProjects(false)
		})
	})
}

const (
	switchProjects = "Switch Project"
	stopProjects   = "Stop Project"
	forgetProjects = "Remove from Recent"
)

func projectActionPriority(p daemon.Project) int {
	switch {
	case p.Status.PendingPermissions > 0:
		return 0
	case p.Status.AgentErrors > 0:
		return 1
	case p.Status.RunningLanes > 0:
		return 2
	case p.Status.UnreadDone > 0:
		return 3
	default:
		return 4
	}
}

func sortedProjectsForPicker(rows []daemon.Project, currentRoot string) []daemon.Project {
	sorted := slices.Clone(rows)
	rank := func(p daemon.Project) int {
		switch {
		case p.Root == currentRoot:
			return 0
		case p.Running():
			return 1
		case !p.Missing:
			return 2
		default:
			return 3
		}
	}
	recentRank := func(p daemon.Project) int {
		if p.Recent && p.RecentIndex >= 0 {
			return p.RecentIndex
		}
		return 1 << 30
	}
	slices.SortStableFunc(sorted, func(x, y daemon.Project) int {
		if rx, ry := rank(x), rank(y); rx != ry {
			return rx - ry
		}
		if rank(x) == 1 {
			if px, py := projectActionPriority(x), projectActionPriority(y); px != py {
				return px - py
			}
		}
		if mx, my := recentRank(x), recentRank(y); mx != my {
			return mx - my
		}
		return strings.Compare(x.Root, y.Root)
	})
	return sorted
}

func (a *App) otherProjectsAttention() (string, badgeTone) {
	var pending, errs, done, running int
	current := a.workspaceQueryPort().Root()
	for _, p := range a.projects.rows {
		if p.Root == current || !p.Running() {
			continue
		}
		pending += p.Status.PendingPermissions
		errs += p.Status.AgentErrors
		done += p.Status.UnreadDone
		running += p.Status.RunningLanes
	}
	pick := func(u, v string) string {
		if a.ascii {
			return v
		}
		return u
	}
	switch {
	case pending > 0:
		return fmt.Sprintf("!%d", pending), toneWarning
	case errs > 0:
		return fmt.Sprintf("%s%d", pick("×", "x"), errs), toneDanger
	case done > 0:
		return fmt.Sprintf("%s%d", pick("✓", "+"), done), toneSuccess
	case running > 0:
		return fmt.Sprintf("%s%d", pick("●", "*"), running), toneInfo
	default:
		return "", toneDefault
	}
}

func (a *App) projectDropdownOpenAt(x, y int) bool {
	return a.modal != nil && a.modal.Dropdown && a.modal.projectMode == switchProjects && a.modal.Anchor != nil && a.modal.Anchor.X == x && a.modal.Anchor.Y == y
}

func (a *App) drawTopBarProjectButton(x, y, maxW int) int {
	if maxW < 4 {
		return 0
	}
	open := a.projectDropdownOpenAt(x, y)
	arrow := " ▾"
	if open {
		arrow = " ▴"
	}
	if a.ascii {
		if open {
			arrow = " ^"
		} else {
			arrow = " v"
		}
	}
	arrowW := displayWidth(arrow)

	attnText, attnTone := a.otherProjectsAttention()
	badgeW := 0
	if attnText != "" && maxW >= displayWidth(attnText)+arrowW+5 {
		badgeW = 1 + displayWidth(attnText)
	} else {
		attnText = ""
	}
	nameAvail := max(2, maxW-badgeW-arrowW)
	name := a.fit(a.projects.name(a.workspaceQueryPort().Root()), nameAvail)
	nameW := displayWidth(name)
	rectW := maxW
	rect := core.Rect{X: x, Y: y, W: rectW, H: 1}
	baseSt := a.styles.Chrome.Foreground(a.palette.Accent).Bold(true)
	if open {
		baseSt = a.styles.Raised.Foreground(a.palette.Accent).Bold(true)
		a.fill(rect, baseSt)
	}
	cx := x
	cx += a.put(cx, y, nameW, name, baseSt)
	if attnText != "" {
		cx += a.put(cx, y, 1, " ", baseSt)
		cx += a.put(cx, y, displayWidth(attnText), attnText, a.badgeToneStyle(baseSt, attnTone))
	}
	a.put(cx, y, arrowW, arrow, baseSt)
	a.registerClick(rect, func() { a.openProjectDropdown(rect) })
	a.registerRightClick(rect, func() { a.openCurrentProjectContextMenu(rect) })
	return rectW
}

func (a *App) openCurrentProjectContextMenu(anchor core.Rect) {
	anchorCopy := anchor
	root := a.workspaceQueryPort().Root()
	items := []ModalItem{
		{
			Label:  "Open Project…",
			Detail: "Browse or enter another directory",
			Action: a.openProject,
		},
		{
			Label:  "Switch Project…",
			Detail: "Search running and recent projects",
			Badge:  a.shortcutBadge("project.switch", ""),
			Action: func() { a.projectPicker(switchProjects) },
		},
		{
			Label:  "Copy Project Path",
			Detail: shortenHomePath(root),
			Action: func() { a.copyToClipboard(root, "project path") },
		},
		{
			Label:   "Stop Current Project",
			warning: true,
			Detail:  "Stop daemon and detach this terminal",
			Action: func() {
				for _, p := range a.projects.rows {
					if p.Root == root && p.Running() {
						a.confirmStopProject(p)
						return
					}
				}
				a.RequestQuit()
			},
		},
	}
	a.openModal(&Modal{
		Title:       a.projects.name(root),
		Dropdown:    true,
		Anchor:      &anchorCopy,
		mouseSelect: true,
		Items:       items,
	})
}

func (a *App) openProjectItemContextMenu(anchor core.Rect, p daemon.Project) {
	anchorCopy := anchor
	current := p.Root == a.workspaceQueryPort().Root()
	var items []ModalItem
	if !current && !p.Missing {
		items = append(items, ModalItem{
			Label:  "Switch to Project",
			Detail: shortenHomePath(p.Root),
			Action: func() { a.switchProject(p.Root) },
		})
	}
	if p.Running() {
		items = append(items, ModalItem{
			Label:   "Stop Project…",
			warning: true,
			Detail:  "Stop daemon, terminals, and agents",
			Action:  func() { a.confirmStopProject(p) },
		})
	}
	if p.Recent {
		items = append(items, ModalItem{
			Label:  "Remove from Recent",
			Detail: "Forget this entry from history",
			Action: func() { a.projectAction(p, true) },
		})
	}
	items = append(items, ModalItem{
		Label:  "Copy Path",
		Detail: shortenHomePath(p.Root),
		Action: func() { a.copyToClipboard(p.Root, "project path") },
	})
	a.openModal(&Modal{
		Title:       a.projects.name(p.Root),
		Dropdown:    true,
		Anchor:      &anchorCopy,
		mouseSelect: true,
		Items:       items,
	})
}

func (a *App) initialProjectSelection(mode string, items []ModalItem) int {
	if mode != switchProjects || len(items) == 0 {
		return 0
	}
	byRoot := make(map[string]daemon.Project, len(a.projects.rows))
	for _, p := range a.projects.rows {
		byRoot[p.Root] = p
	}
	for i, it := range items {
		if it.Active || it.Value == "" {
			continue
		}
		if p, ok := byRoot[it.Value]; ok && !p.Missing && p.Switchable() {
			return i
		}
	}
	for i, it := range items {
		if it.Value == "" {
			return i
		}
	}
	return 0
}

func (a *App) buildProjectPickerItems(mode string) []ModalItem {
	rows := sortedProjectsForPicker(a.projects.rows, a.workspaceQueryPort().Root())
	var items []ModalItem
	for _, p := range rows {
		if mode == stopProjects && !p.Running() || mode == forgetProjects && !p.Recent {
			continue
		}
		current := p.Root == a.workspaceQueryPort().Root()
		badge, tone := a.projectBadge(p)
		if current {
			switch tone {
			case toneWarning, toneDanger:
				badge = "Current · " + badge
			case toneMuted:
				badge = "Current"
				tone = toneSuccess
			default:
				badge = "Current · " + badge
			}
		}
		label := a.projects.name(p.Root)
		if q := a.projects.qualifiers[p.Root]; q != "" {
			label += a.dotSep() + q
		}
		proj := p
		var onRightClick func(core.Rect)
		if mode == switchProjects {
			onRightClick = func(anchor core.Rect) {
				a.openProjectItemContextMenu(anchor, proj)
			}
		}
		items = append(items, ModalItem{
			Label:        label,
			Detail:       shortenHomePath(proj.Root),
			Value:        proj.Root,
			Badge:        badge,
			BadgeTone:    tone,
			Active:       current,
			OnRightClick: onRightClick,
			Action: func() {
				switch mode {
				case stopProjects:
					a.confirmStopProject(proj)
				case forgetProjects:
					a.projectAction(proj, true)
				default:
					a.switchProject(proj.Root)
				}
			},
		})
	}
	if mode == switchProjects {
		items = append(items, ModalItem{Label: "+ Open Project…", BadgeTone: toneAccent, Action: a.openProject})
	}
	return items
}

func (a *App) projectPicker(mode string) {
	a.openProjectPicker(mode, nil)
}

func (a *App) openProjectDropdown(anchor core.Rect) {
	a.openProjectPicker(switchProjects, &anchor)
}

func (a *App) openProjectPicker(mode string, anchor *core.Rect) {
	if a.projectClient() == nil {
		return
	}
	a.refreshProjects(false)
	items := a.buildProjectPickerItems(mode)
	if len(items) == 0 && !a.projects.loading {
		a.Toast("No matching projects")
		return
	}
	selected := a.initialProjectSelection(mode, items)
	var anchorCopy *core.Rect
	if anchor != nil {
		c := *anchor
		anchorCopy = &c
	}
	hint := "↑/↓ navigate · Enter select · Esc cancel"
	var onKey func(*tcell.EventKey, string) bool
	if mode == switchProjects {
		if anchorCopy != nil {
			hint = "Enter switch · Ctrl+X stop/remove · Esc close"
		} else {
			hint = "↑/↓ navigate · Enter switch · Ctrl+X stop/remove · Esc cancel"
		}
		onKey = func(_ *tcell.EventKey, name string) bool {
			if name != "ctrl+x" || a.modal == nil {
				return false
			}
			m := a.modal
			if m.Selected < 0 || m.Selected >= len(m.Visible) {
				return true
			}
			root := m.Visible[m.Selected].Value
			if root == "" {
				return true
			}
			for _, p := range a.projects.rows {
				if p.Root != root {
					continue
				}
				if p.Running() {
					a.inModalAction = true
					a.confirmStopProject(p)
					a.inModalAction = false
					if a.modal != nil && a.modal != m {
						a.modalStack = append(a.modalStack, m)
					}
				} else if p.Recent {
					a.projectAction(p, true)
				}
				return true
			}
			return true
		}
	}
	a.openModal(&Modal{
		projectMode: mode,
		Title:       mode,
		Filterable:  true,
		Loading:     len(a.projects.rows) == 0 && a.projects.loading,
		Placeholder: "Search projects…",
		Hint:        hint,
		Dropdown:    anchorCopy != nil,
		Anchor:      anchorCopy,
		mouseSelect: true,
		Selected:    selected,
		OnKey:       onKey,
		Items:       items,
	})
}

func (a *App) projectBadge(p daemon.Project) (string, badgeTone) {
	s := p.Status
	pick := func(u, v string) string {
		if a.ascii {
			return v
		}
		return u
	}
	switch {
	case p.Missing:
		return "? Missing", toneWarning
	case p.Unavailable:
		return "? Unavailable", toneWarning
	case !p.Running():
		return pick("○", "-") + " Stopped", toneMuted
	case !p.Switchable():
		return "? Upgrade", toneWarning
	case s.PendingPermissions > 0:
		return fmt.Sprintf("!%d pending", s.PendingPermissions), toneWarning
	case s.AgentErrors > 0:
		unit := "errors"
		if s.AgentErrors == 1 {
			unit = "error"
		}
		return fmt.Sprintf("%s%d %s", pick("×", "x"), s.AgentErrors, unit), toneDanger
	case s.RunningLanes > 0:
		return fmt.Sprintf("%s%d active", pick("●", "*"), s.RunningLanes), toneInfo
	case s.UnreadDone > 0:
		return fmt.Sprintf("%s%d done", pick("✓", "+"), s.UnreadDone), toneSuccess
	default:
		return pick("●", "*") + " Idle", toneMuted
	}
}
