package tui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"dodo/internal/core"
	"dodo/internal/daemon"
	"dodo/internal/workspace"
	"github.com/gdamore/tcell/v3"
)

type projectPanel struct {
	names                               map[string]string
	rows                                []daemon.Project
	collapsed, loading, again, remember bool
	lastError                           string
}

// Resolve names outside the render loop, keeping paths as switch targets.
func (p *projectPanel) name(root string) string {
	if name := p.names[root]; name != "" {
		return name
	}
	return filepath.Base(root)
}

func (a *App) projectClient() *attachedClient {
	if a.daemon == nil || a.mirror == nil {
		return nil
	}
	if a.activeClientID != 0 {
		c := a.mirror.find(a.activeClientID)
		if c != nil && c.projectSwitch {
			return c
		}
		return nil
	}
	for _, c := range a.mirror.clients {
		if c.projectSwitch {
			return c
		}
	}
	return nil
}

func (a *App) refreshProjects(remember bool) {
	if a.projectClient() == nil {
		return
	}
	p := &a.projects
	p.remember = p.remember || remember
	if p.loading {
		p.again = true
		return
	}
	p.loading = true
	remember, p.remember = p.remember, false
	cfg, root := a.daemon.ConfigPath(), a.mgr.Root()
	previous := p.names // immutable snapshot, replaced on the UI thread
	a.spawnBG(func(ctx context.Context) {
		var saveErr error
		if remember {
			saveErr = daemon.UpdateRecentProject(cfg, root, false)
		}
		rows, err := daemon.Projects(cfg)
		names := make(map[string]string, len(rows))
		for _, row := range rows {
			name := previous[row.Root]
			if name == "" || remember {
				name = workspace.ProjectName(row.Root)
			}
			names[row.Root] = name
		}
		if err == nil {
			err = saveErr
		}
		// Stable cycle order across daemons, independent of the last visited project.
		slices.SortStableFunc(rows, func(a, b daemon.Project) int {
			if a.Socket == "" && b.Socket == "" {
				return 0
			}
			if a.Socket == "" {
				return 1
			}
			if b.Socket == "" {
				return -1
			}
			return strings.Compare(a.Root, b.Root)
		})
		if ctx.Err() != nil {
			return
		}
		a.Post(func() {
			p.loading = false
			if err != nil {
				if p.lastError != err.Error() {
					a.Toast("Projects: " + err.Error())
				}
				p.lastError = err.Error()
			} else {
				p.lastError = ""
			}
			if rows != nil || err == nil {
				p.rows = rows
				p.names = names
			}
			if p.again {
				p.again = false
				a.refreshProjects(false)
			}
		})
	})
}

func (a *App) switchProject(root string) {
	c := a.projectClient()
	if c == nil || c.id != a.activeClientID {
		a.Toast("Project switching needs a local Dodo client")
		return
	}
	if root == a.mgr.Root() {
		return
	}
	for _, p := range a.projects.rows {
		if p.Root == root && !p.Switchable() {
			a.Toast("Project unavailable or requires a daemon upgrade")
			return
		}
	}
	if st, err := os.Stat(root); err != nil || !st.IsDir() {
		a.Toast("Invalid directory: " + root)
		return
	}
	c.switchRoot = root
	a.detachReq = true
}

func (a *App) cycleProject(delta int) bool {
	if a.projectClient() == nil {
		return false
	}
	var roots []string
	for _, p := range a.projects.rows {
		if p.Running() && p.Switchable() {
			roots = append(roots, p.Root)
		}
	}
	i := slices.Index(roots, a.mgr.Root())
	if i < 0 || len(roots) < 2 {
		a.Toast("No other running project")
		return true
	}
	a.switchProject(roots[(i+len(roots)+delta)%len(roots)])
	return true
}

func (a *App) openProject() {
	a.openModal(&Modal{Title: "Open Project", Placeholder: "Directory path…", Hint: "Enter open · relative to project root · Esc cancel", OnSubmit: func(s string) {
		s = strings.TrimSpace(s)
		if s == "" {
			return
		}
		if s == "~" || strings.HasPrefix(s, "~/") {
			home, err := os.UserHomeDir()
			if err != nil {
				a.Toast(err.Error())
				return
			}
			s = filepath.Join(home, s[1:])
		}
		if !filepath.IsAbs(s) {
			s = filepath.Join(a.mgr.Root(), s)
		}
		root := daemon.CanonicalPath(s)
		a.switchProject(root)
	}})
}

func (a *App) projectAction(p daemon.Project, remove bool) {
	cfg := a.daemon.ConfigPath()
	a.spawnBG(func(ctx context.Context) {
		var err error
		if remove {
			err = daemon.UpdateRecentProject(cfg, p.Root, true)
		} else {
			err = daemon.RequestShutdownWithOptions(p.Socket, daemon.ShutdownOptions{KeepSession: true, Timeout: 3 * time.Second})
		}
		if ctx.Err() != nil {
			return
		}
		a.Post(func() {
			if err != nil {
				a.Toast(err.Error())
			} else if remove {
				a.Toast("Removed from recent projects")
			} else {
				a.Toast("Stopping " + p.Root)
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

func (a *App) projectPicker(mode string) {
	if a.projectClient() == nil {
		return
	}
	var items []ModalItem
	for _, p := range a.projects.rows {
		if mode == stopProjects && !p.Running() || mode == forgetProjects && !p.Recent {
			continue
		}
		current := p.Root == a.mgr.Root()
		_, badge, _ := a.projectBadge(p)
		if current {
			badge = "Current · " + badge
		}
		items = append(items, ModalItem{Label: a.projects.name(p.Root), Detail: p.Root, Badge: badge, Active: current, Action: func() {
			switch mode {
			case stopProjects:
				a.openConfirmDetailsModal("Stop Project", []string{p.Root, "All terminals and agents in this project will stop.", fmt.Sprintf("%d attached client(s) · %d running · %d pending", p.Status.AttachedClients, p.Status.RunningLanes, p.Status.PendingPermissions)}, "Stop", func() { a.projectAction(p, false) })
			case forgetProjects:
				a.projectAction(p, true)
			default:
				a.switchProject(p.Root)
			}
		}})
	}
	if mode == switchProjects {
		items = append(items, ModalItem{Label: "+ Open Project…", Action: a.openProject})
	}
	if len(items) == 0 {
		a.Toast("No matching projects")
		return
	}
	a.openModal(&Modal{Title: mode, Filterable: true, Placeholder: "Search projects…", Hint: "↑/↓ navigate · Enter select · Esc cancel", Items: items})
}

func (a *App) projectBadge(p daemon.Project) (string, string, tcell.Color) {
	s := p.Status
	pick := func(u, v string) string {
		if a.ascii {
			return v
		}
		return u
	}
	switch {
	case p.Unavailable:
		return "?", "Unavailable", a.palette.Warning
	case !p.Running():
		return pick("○", "-"), "Stopped", a.palette.Muted
	case !p.Switchable():
		return "?", "Upgrade daemon", a.palette.Warning
	case s.PendingPermissions > 0:
		return fmt.Sprintf("!%d", s.PendingPermissions), fmt.Sprintf("%d pending", s.PendingPermissions), a.palette.Warning
	case s.AgentErrors > 0:
		return fmt.Sprintf("%s%d", pick("×", "x"), s.AgentErrors), fmt.Sprintf("%d errors", s.AgentErrors), a.palette.Danger
	case s.RunningLanes > 0:
		return fmt.Sprintf("%s%d", pick("●", "*"), s.RunningLanes), fmt.Sprintf("%d active", s.RunningLanes), a.palette.Success
	case s.UnreadDone > 0:
		return fmt.Sprintf("%s%d", pick("✓", "+"), s.UnreadDone), fmt.Sprintf("%d done", s.UnreadDone), a.palette.Accent
	default:
		return pick("·", "."), "Idle", a.palette.Muted
	}
}

func (a *App) drawProjectList(r core.Rect) core.Rect {
	if len(a.projects.rows) < 2 || r.H < 10 || a.projectClient() == nil {
		return r
	}
	n := min(5, len(a.projects.rows), r.H-9)
	if a.projects.collapsed {
		n = 0
	}
	h := 1
	if n > 0 {
		h += n + 1
	}
	r.H -= h
	row := core.Rect{X: r.X + 1, Y: r.Y + r.H, W: r.W - 2, H: 1}
	arrow := ">"
	if n > 0 {
		arrow = "v"
	}
	label := fmt.Sprintf("%s Projects %d", arrow, len(a.projects.rows))
	a.fill(row, a.styles.Raised)
	a.put(row.X, row.Y, row.W, a.fit(label, row.W), a.styles.Raised.Bold(true))
	a.registerClick(row, func() { a.projects.collapsed = !a.projects.collapsed })
	if n == 0 {
		return r
	}
	rows := slices.Clone(a.projects.rows)
	// Surface actionable projects even if the list is truncated.
	priority := func(p daemon.Project) int {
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
	slices.SortStableFunc(rows, func(x, y daemon.Project) int { return priority(x) - priority(y) })
	// Keep the current project visible even when the list is truncated.
	if i := slices.IndexFunc(rows, func(p daemon.Project) bool { return p.Root == a.mgr.Root() }); i > 0 {
		cur := rows[i]
		copy(rows[1:i+1], rows[:i])
		rows[0] = cur
	}
	for _, p := range rows[:n] {
		row.Y++
		st := a.styles.Surface
		prefix := "  "
		if p.Root == a.mgr.Root() {
			st = st.Foreground(a.palette.Accent).Bold(true)
			prefix = "◆ "
			if a.ascii {
				prefix = "> "
			}
		}
		badge, _, color := a.projectBadge(p)
		w := min(row.W/2, displayWidth(badge))
		a.put(row.X, row.Y, row.W-w-1, a.fit(prefix+a.projects.name(p.Root), row.W-w-1), st)
		a.put(row.X+row.W-w, row.Y, w, badge, a.styles.Surface.Foreground(color))
		a.registerClick(row, func() { a.switchProject(p.Root) })
	}
	row.Y++
	a.put(row.X, row.Y, row.W, a.fit("+ Open project", row.W), a.styles.Surface.Foreground(a.palette.Accent))
	a.registerClick(row, a.openProject)
	return r
}
