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
	gitservice "dodo/internal/git"
	"dodo/internal/workspace"
	"github.com/gdamore/tcell/v3"
)

type projectPanel struct {
	qualifiers                          map[string]string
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

// Only duplicate names need a second line. Refresh HEAD outside the draw
// loop so branch changes show up without restarting a project.
func projectQualifiers(rows []daemon.Project, names map[string]string) map[string]string {
	counts := map[string]int{}
	for _, row := range rows {
		counts[names[row.Root]]++
	}
	result := map[string]string{}
	type key struct{ name, branch string }
	branches := map[key]int{}
	for _, row := range rows {
		name := names[row.Root]
		if counts[name] < 2 {
			continue
		}
		branch, _ := gitservice.ReadHeadBranch(row.Root)
		result[row.Root] = branch
		branches[key{name, branch}]++
	}
	for root, branch := range result {
		if branch == "" || branches[key{names[root], branch}] > 1 {
			// Detached worktrees can share a commit. Use the shortest unique
			// trailing directory path instead of showing identical labels.
			suffix := filepath.Base(root)
			for parent := filepath.Dir(root); parent != filepath.Dir(parent); parent = filepath.Dir(parent) {
				duplicate := false
				for other := range result {
					if other != root && names[other] == names[root] && strings.HasSuffix(other, string(filepath.Separator)+suffix) {
						duplicate = true
						break
					}
				}
				if !duplicate {
					break
				}
				suffix = filepath.Join(filepath.Base(parent), suffix)
			}
			result[root] = suffix
		}
	}
	return result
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

func (a *App) toastForClient(clientID uint64, msg string) {
	if !a.isIndependentMultiClient() || a.mirror == nil {
		a.Toast(msg)
		return
	}
	if clientID != 0 {
		if c := a.mirror.find(clientID); c != nil {
			a.withClientView(c, func() {
				a.Toast(msg)
			})
		}
		return
	}
	for _, c := range a.mirror.clients {
		if c.projectSwitch {
			a.withClientView(c, func() {
				a.Toast(msg)
			})
		}
	}
}

func (a *App) syncOpenProjectPickers(updateItems bool) {
	refreshModal := func(m *Modal) {
		if m == nil || m.projectMode == "" {
			return
		}
		m.Loading = false
		if !updateItems {
			return
		}
		var selectedKey string
		if m.Selected >= 0 && m.Selected < len(m.Visible) {
			it := m.Visible[m.Selected]
			selectedKey = it.Detail
			if selectedKey == "" {
				selectedKey = it.Label
			}
		}
		m.Items = a.buildProjectPickerItems(m.projectMode)
		m.refilter()
		if selectedKey != "" {
			for i, it := range m.Visible {
				key := it.Detail
				if key == "" {
					key = it.Label
				}
				if key == selectedKey {
					m.Selected = i
					break
				}
			}
		}
	}
	if a.isIndependentMultiClient() && a.mirror != nil {
		for _, c := range a.mirror.clients {
			if c.view != nil && c.view.modal != nil && c.view.modal.projectMode != "" {
				a.withClientView(c, func() {
					refreshModal(a.modal)
				})
			}
		}
		return
	}
	refreshModal(a.modal)
}

func (a *App) refreshProjects(remember bool) {
	if a.projectClient() == nil || a.daemon.ConfigPath() == "" {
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
		qualifiers := projectQualifiers(rows, names)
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
					a.toastForClient(0, "Projects: "+err.Error())
				}
				p.lastError = err.Error()
			} else {
				p.lastError = ""
			}
			updated := rows != nil || err == nil
			if updated {
				p.rows = rows
				p.names = names
				p.qualifiers = qualifiers
			}
			a.syncOpenProjectPickers(updated)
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
	root = daemon.CanonicalPath(root)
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
	if len(a.projects.rows) == 0 {
		a.refreshProjects(false)
		a.Toast("Loading projects…")
		return true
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
	if a.projectClient() == nil {
		a.Toast("Project switching needs a local Dodo client")
		return
	}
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
		a.switchProject(s)
	}})
}

func (a *App) projectAction(p daemon.Project, remove bool) {
	cfg := a.daemon.ConfigPath()
	clientID := a.activeClientID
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
				a.toastForClient(clientID, err.Error())
			} else if remove {
				a.toastForClient(clientID, "Removed from recent projects")
			} else {
				a.toastForClient(clientID, "Stopping "+p.Root)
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

func (a *App) buildProjectPickerItems(mode string) []ModalItem {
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
		label := a.projects.name(p.Root)
		if q := a.projects.qualifiers[p.Root]; q != "" {
			label += a.dotSep() + q
		}
		items = append(items, ModalItem{Label: label, Detail: p.Root, Badge: badge, Active: current, Action: func() {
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
	return items
}

func (a *App) projectPicker(mode string) {
	if a.projectClient() == nil {
		return
	}
	a.refreshProjects(false)
	items := a.buildProjectPickerItems(mode)
	if len(items) == 0 && !a.projects.loading {
		a.Toast("No matching projects")
		return
	}
	a.openModal(&Modal{
		projectMode: mode,
		Title:       mode,
		Filterable:  true,
		Loading:     len(a.projects.rows) == 0 && a.projects.loading,
		Placeholder: "Search projects…",
		Hint:        "↑/↓ navigate · Enter select · Esc cancel",
		Items:       items,
	})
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
	n, h := 0, 1
	if !a.projects.collapsed {
		for _, p := range rows[:min(5, len(rows))] {
			cost := 1
			if a.projects.qualifiers[p.Root] != "" {
				cost++
			}
			if h+cost+1 > r.H-7 {
				break
			}
			n++
			h += cost
		}
	}
	if n > 0 {
		h++
	}
	r.H -= h
	row := core.Rect{X: r.X + 1, Y: r.Y + r.H, W: r.W - 2, H: 1}
	arrow := a.caretRight()
	if n > 0 {
		arrow = a.caretDown()
	}
	label := fmt.Sprintf("%s Projects %d", arrow, len(rows))
	a.fill(row, a.styles.Raised)
	a.put(row.X, row.Y, row.W, a.fit(label, row.W), a.styles.Raised.Bold(true))
	if !a.projects.collapsed && n == 0 {
		a.registerClick(row, func() { a.projectPicker(switchProjects) })
	} else {
		a.registerClick(row, func() { a.projects.collapsed = !a.projects.collapsed })
	}
	if n == 0 {
		return r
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
		target := row
		if q := a.projects.qualifiers[p.Root]; q != "" {
			mark := "  └ "
			if a.ascii {
				mark = "  - "
			}
			row.Y++
			a.put(row.X, row.Y, row.W, a.fit(mark+q, row.W), a.styles.Surface.Foreground(a.palette.Muted))
			target.H++
		}
		a.registerClick(target, func() { a.switchProject(p.Root) })
	}
	row.Y++
	if len(rows) > n {
		a.put(row.X, row.Y, row.W, a.fit(fmt.Sprintf("All %d projects…", len(rows)), row.W), a.styles.Surface.Foreground(a.palette.Accent))
		a.registerClick(row, func() { a.projectPicker(switchProjects) })
	} else {
		a.put(row.X, row.Y, row.W, a.fit("+ Open project", row.W), a.styles.Surface.Foreground(a.palette.Accent))
		a.registerClick(row, a.openProject)
	}
	return r
}
