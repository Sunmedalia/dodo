package tui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"dodo/internal/daemon"
	gitservice "dodo/internal/git"
	"dodo/internal/workspace"
	"github.com/gdamore/tcell/v3"
)

type projectPanel struct {
	qualifiers               map[string]string
	names                    map[string]string
	rows                     []daemon.Project
	loading, again, remember bool
	lastError                string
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

func (ctrl *projectsController) projectClient() *attachedClient {
	a := ctrl.a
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

func (ctrl *projectsController) toastForClient(clientID uint64, msg string) {
	a := ctrl.a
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

func (c *projectsController) projectPickerItemKey(it ModalItem) string {
	if it.Value != "" {
		return it.Value
	}
	if it.Detail != "" {
		return it.Detail
	}
	return it.Label
}

func (ctrl *projectsController) syncOpenProjectPickers(updateItems bool) {
	a := ctrl.a
	refreshModal := func(m *Modal) {
		if m == nil || m.projectMode == "" {
			return
		}
		wasLoading := m.Loading
		prevCount := len(m.Items)
		m.Loading = false
		if !updateItems {
			return
		}
		var selectedKey string
		if m.Selected >= 0 && m.Selected < len(m.Visible) {
			selectedKey = ctrl.projectPickerItemKey(m.Visible[m.Selected])
		}
		m.Items = ctrl.buildProjectPickerItems(m.projectMode)
		m.refilter()
		if wasLoading && m.Input == "" && prevCount <= 1 {
			m.Selected = ctrl.initialProjectSelection(m.projectMode, m.Visible)
			return
		}
		if selectedKey != "" {
			for i, it := range m.Visible {
				if ctrl.projectPickerItemKey(it) == selectedKey {
					m.Selected = i
					break
				}
			}
		}
	}
	refreshView := func() {
		refreshModal(a.modal)
		for _, m := range a.modalStack {
			refreshModal(m)
		}
	}
	if a.isIndependentMultiClient() && a.mirror != nil {
		for _, c := range a.mirror.clients {
			if c.view != nil && (len(c.view.modalStack) > 0 || (c.view.modal != nil && c.view.modal.projectMode != "")) {
				a.withClientView(c, refreshView)
			}
		}
		return
	}
	refreshView()
}

func (c *projectsController) refreshProjects(remember bool) {
	a := c.a
	if c.projectClient() == nil || a.daemon.ConfigPath() == "" {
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
	cfg, root := a.daemon.ConfigPath(), a.workspaceQueryPort().Root()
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
					c.toastForClient(0, "Projects: "+err.Error())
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
			c.syncOpenProjectPickers(updated)
			if p.again {
				p.again = false
				c.refreshProjects(false)
			}
		})
	})
}

func (ctrl *projectsController) switchProject(root string) {
	a := ctrl.a
	c := ctrl.projectClient()
	if c == nil || c.id != a.activeClientID {
		a.Toast("Project switching needs a local Dodo client")
		return
	}
	root = daemon.CanonicalPath(root)
	if root == a.workspaceQueryPort().Root() {
		return
	}
	// The directory may have been restored since the last registry refresh.
	st, err := os.Stat(root)
	if err != nil && !os.IsNotExist(err) {
		a.Toast(err.Error())
		return
	}
	missing := err != nil || !st.IsDir()
	for _, p := range a.projects.rows {
		if p.Root != root {
			continue
		}
		if missing && p.Recent {
			ctrl.confirmRemoveMissingProject(p)
			return
		}
		if !p.Switchable() {
			a.Toast("Project unavailable or requires a daemon upgrade")
			return
		}
		break
	}
	if missing {
		a.Toast("Invalid directory: " + root)
		return
	}
	c.switchRoot = root
	a.detachReq = true
}

func (c *projectsController) cycleProject(delta int) bool {
	a := c.a
	if c.projectClient() == nil {
		return false
	}
	if len(a.projects.rows) == 0 {
		c.refreshProjects(false)
		a.Toast("Loading projects…")
		return true
	}
	var roots []string
	for _, p := range a.projects.rows {
		if p.Running() && p.Switchable() {
			roots = append(roots, p.Root)
		}
	}
	i := slices.Index(roots, a.workspaceQueryPort().Root())
	if i < 0 || len(roots) < 2 {
		a.Toast("No other running project")
		return true
	}
	c.switchProject(roots[(i+len(roots)+delta)%len(roots)])
	return true
}

func stripOuterQuotes(s string) string {
	if len(s) >= 2 {
		if (s[0] == '\'' && s[len(s)-1] == '\'') || (s[0] == '"' && s[len(s)-1] == '"') {
			return s[1 : len(s)-1]
		}
	}
	return s
}

func resolveProjectInputPath(raw, baseRoot string) (string, error) {
	s := stripOuterQuotes(strings.TrimSpace(raw))
	if s == "" {
		return "", fmt.Errorf("empty directory path")
	}
	if s == "~" || strings.HasPrefix(filepath.ToSlash(s), "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		s = filepath.Join(home, s[1:])
	}
	if !filepath.IsAbs(s) {
		s = filepath.Join(baseRoot, s)
	}
	return filepath.Clean(s), nil
}

func longestCommonPrefix(strs []string) string {
	if len(strs) == 0 {
		return ""
	}
	prefix := []rune(strs[0])
	for _, s := range strs[1:] {
		rs := []rune(s)
		n := min(len(prefix), len(rs))
		i := 0
		for i < n && prefix[i] == rs[i] {
			i++
		}
		prefix = prefix[:i]
		if len(prefix) == 0 {
			return ""
		}
	}
	return string(prefix)
}

func (c *projectsController) projectDirSuggestions(raw, baseRoot string, rows []daemon.Project) ([]ModalItem, string) {
	byRoot := make(map[string]daemon.Project, len(rows))
	for _, p := range rows {
		byRoot[p.Root] = p
	}
	trimmed := stripOuterQuotes(strings.TrimSpace(raw))
	var scanDir, prefix string
	if trimmed == "" {
		scanDir = filepath.Dir(baseRoot)
	} else {
		hasTrailingSep := strings.HasSuffix(trimmed, "/") || strings.HasSuffix(trimmed, string(filepath.Separator))
		resolved, err := resolveProjectInputPath(trimmed, baseRoot)
		if err != nil {
			return nil, ""
		}
		if hasTrailingSep {
			scanDir = resolved
			prefix = ""
		} else {
			scanDir = filepath.Dir(resolved)
			prefix = filepath.Base(resolved)
		}
	}
	entries, err := os.ReadDir(scanDir)
	if err != nil {
		return nil, ""
	}
	prefixLower := strings.ToLower(prefix)
	showHidden := strings.HasPrefix(prefix, ".")
	cleanBase := filepath.Clean(baseRoot)
	var canonBase string
	if trimmed == "" {
		canonBase = daemon.CanonicalPath(baseRoot)
	}
	var names []string
	for _, ent := range entries {
		name := ent.Name()
		if !showHidden && strings.HasPrefix(name, ".") {
			continue
		}
		if prefix != "" && !strings.HasPrefix(strings.ToLower(name), prefixLower) {
			continue
		}
		isSymlink := ent.Type()&os.ModeSymlink != 0
		full := filepath.Join(scanDir, name)
		if !ent.IsDir() {
			if !isSymlink {
				continue
			}
			st, statErr := os.Stat(full)
			if statErr != nil || !st.IsDir() {
				continue
			}
		}
		if trimmed == "" {
			cleanFull := filepath.Clean(full)
			if cleanFull == cleanBase {
				continue
			}
			if (isSymlink || canonBase != cleanBase) && daemon.CanonicalPath(full) == canonBase {
				continue
			}
		}
		names = append(names, name)
	}
	// os.ReadDir sorts by name. The first and last matches determine the
	// common prefix even when only the first 50 rows are displayed.
	var common string
	if len(names) > 1 {
		common = longestCommonPrefix([]string{
			filepath.Join(scanDir, names[0]),
			filepath.Join(scanDir, names[len(names)-1]),
		})
	}
	if len(names) > 50 {
		names = names[:50]
	}
	items := make([]ModalItem, 0, len(names))
	for _, name := range names {
		full := filepath.Join(scanDir, name)
		canon := daemon.CanonicalPath(full)
		badge := "dir"
		tone := toneMuted
		if p, ok := byRoot[canon]; ok {
			badge, tone = c.projectBadge(p)
		}
		target := full
		items = append(items, ModalItem{
			Label:     name + "/",
			Detail:    shortenHomePath(full),
			Value:     full,
			Badge:     badge,
			BadgeTone: tone,
			Action:    func() { c.switchProject(target) },
		})
	}
	return items, common
}

func (c *projectsController) openProject() {
	a := c.a
	if c.projectClient() == nil {
		a.Toast("Project switching needs a local Dodo client")
		return
	}
	root := a.workspaceQueryPort().Root()
	userNavigated := false
	var common string
	openTarget := func(target string) {
		a.modal = nil
		a.modalStack = nil
		c.switchProject(target)
	}
	m := &Modal{
		Title:       "Open Project",
		Placeholder: "Directory path (Tab completes)…",
		Hint:        "Tab complete · ↑/↓ pick · Enter open · Esc cancel",
		mouseSelect: true,
		OnHighlight: func(_ ModalItem, idx int) {
			if idx > 0 {
				userNavigated = true
			}
		},
		OnSubmit: func(s string) {
			s = strings.TrimSpace(s)
			if s == "" {
				return
			}
			target, err := resolveProjectInputPath(s, root)
			if err != nil {
				a.Toast(err.Error())
				return
			}
			c.switchProject(target)
		},
	}
	m.OnInputChange = func(input string) {
		userNavigated = false
		m.Items, common = c.projectDirSuggestions(input, root, a.projects.rows)
		m.Visible = m.Items
		m.Selected = 0
	}
	m.OnInputChange("")
	m.OnKey = func(_ *tcell.EventKey, name string) bool {
		switch name {
		case "up", "down", "pageup", "pagedown", "ctrl+p", "ctrl+n":
			userNavigated = true
			return false
		case "tab":
			if len(m.Visible) == 0 {
				return true
			}
			var nextInput string
			if len(m.Visible) == 1 {
				nextInput = shortenHomePath(m.Visible[0].Value) + string(filepath.Separator)
			} else {
				sep := string(filepath.Separator)
				trimmed := stripOuterQuotes(strings.TrimSpace(m.Input))
				var compareBase string
				if trimmed == "" {
					compareBase = filepath.Dir(root)
					if compareBase != "" && !strings.HasSuffix(compareBase, sep) {
						compareBase += sep
					}
				} else {
					compareBase, _ = resolveProjectInputPath(m.Input, root)
					hasTrailingSep := strings.HasSuffix(trimmed, "/") || strings.HasSuffix(trimmed, sep)
					if hasTrailingSep && compareBase != "" && !strings.HasSuffix(compareBase, sep) {
						compareBase += sep
					}
				}
				if len(common) > len(compareBase) && strings.HasPrefix(common, compareBase) {
					nextInput = shortenHomePath(common)
				} else {
					idx := m.Selected
					if idx < 0 || idx >= len(m.Visible) {
						idx = 0
					}
					nextInput = shortenHomePath(m.Visible[idx].Value) + sep
				}
			}
			m.Input = nextInput
			m.textInput.SetValue(nextInput)
			m.OnInputChange(m.Input)
			return true
		case "enter":
			if userNavigated && m.Selected >= 0 && m.Selected < len(m.Visible) {
				openTarget(m.Visible[m.Selected].Value)
				return true
			}
			if strings.TrimSpace(m.Input) == "" {
				if m.Selected >= 0 && m.Selected < len(m.Visible) {
					openTarget(m.Visible[m.Selected].Value)
				}
				return true
			}
			target, err := resolveProjectInputPath(m.Input, root)
			if err != nil {
				a.Toast(err.Error())
				return true
			}
			if st, statErr := os.Stat(target); statErr != nil || !st.IsDir() {
				a.Toast("Invalid directory: " + shortenHomePath(target))
				return true
			}
			openTarget(target)
			return true
		}
		return false
	}
	a.modalCtrl.openModal(m)
}
