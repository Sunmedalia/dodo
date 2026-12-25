package clientapp

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"dodo/internal/appport"
)

const (
	settingsSecGeneral = "settings"
	settingsSecModels  = "models"
)

// settingsViewController holds client-isolated state for Settings, Themes & Models.
type settingsViewController struct {
	snapshot    appport.ConfigSnapshot
	loaded      bool
	section     string
	selectedIdx int
}

func (s *settingsViewController) activeSection() string {
	if s.section == settingsSecModels {
		return settingsSecModels
	}
	return settingsSecGeneral
}

type settingRow struct {
	Key   string
	Label string
	Value string
}

func settingsRowsFor(cfg appport.ConfigSnapshot) []settingRow {
	themeMode := cfg.ThemeMode
	if themeMode == "" {
		themeMode = "auto"
	}
	effort := cfg.ReasoningEffort
	if effort == "" {
		effort = "default"
	}
	return []settingRow{
		{Key: "themeName", Label: "Theme Preset", Value: cfg.ThemeName},
		{Key: "themeMode", Label: "Theme Mode", Value: themeMode},
		{Key: "defaultMode", Label: "Default Agent Mode", Value: cfg.DefaultMode},
		{Key: "reasoningEffort", Label: "Reasoning Effort", Value: effort},
		{Key: "userName", Label: "User Name", Value: cfg.UserName},
		{Key: "mouseCapture", Label: "Mouse Capture", Value: fmt.Sprintf("%v", cfg.MouseCapture)},
		{Key: "sidebarShowPanes", Label: "Sidebar Show Panes", Value: fmt.Sprintf("%v", cfg.SidebarShowPanes)},
		{Key: "activityIcons", Label: "Activity Icons", Value: cfg.ActivityIcons},
		{Key: "desktopNotifications", Label: "Desktop Notifications", Value: cfg.DesktopNotifications},
		{Key: "terminalScrollback", Label: "Terminal Scrollback", Value: fmt.Sprintf("%d", cfg.TerminalScrollback)},
		{Key: "trustWorkspace", Label: "Trust Workspace", Value: fmt.Sprintf("%v", cfg.WorkspaceTrusted)},
	}
}

// ConfigSnapshot returns the latest cached ConfigSnapshot.
func (a *App) ConfigSnapshot() appport.ConfigSnapshot {
	a.mu.RLock()
	defer a.mu.RUnlock()
	cp := a.settings.snapshot
	cp.AvailableThemes = append([]string(nil), cp.AvailableThemes...)
	cp.Providers = append([]appport.ProviderSummary(nil), cp.Providers...)
	cp.Models = append([]appport.ModelSummary(nil), cp.Models...)
	return cp
}

// RefreshConfig fetches the redacted configuration and model catalog via appport.ConfigPort.
func (a *App) RefreshConfig(ctx context.Context) error {
	if a.client.Config == nil {
		return nil
	}
	snap, err := a.client.Config.GetConfig(ctx)
	if err != nil {
		a.setError(err)
		return err
	}
	a.mu.Lock()
	a.settings.snapshot = snap
	a.settings.loaded = true
	a.clampSettingsSelectionLocked()
	a.lastErr = ""
	a.mu.Unlock()
	return nil
}

// UpdateSetting patches workbench settings via appport.ConfigPort and updates local client theme if applicable.
func (a *App) UpdateSetting(ctx context.Context, req appport.ConfigUpdateRequest) (appport.ConfigSnapshot, error) {
	if a.client.Config == nil {
		return appport.ConfigSnapshot{}, appport.NewError(appport.CodeUnavailable, "config port unavailable")
	}
	snap, err := a.client.Config.UpdateConfig(ctx, req)
	if err != nil {
		a.setError(err)
		return appport.ConfigSnapshot{}, err
	}
	a.mu.Lock()
	a.settings.snapshot = snap
	a.settings.loaded = true
	a.clampSettingsSelectionLocked()
	a.lastErr = ""
	a.mu.Unlock()

	if req.ThemeMode != nil {
		if strings.EqualFold(*req.ThemeMode, "light") {
			a.SetTheme(ThemeLight)
		} else if strings.EqualFold(*req.ThemeMode, "dark") {
			a.SetTheme(ThemeDark)
		}
	}
	a.setNotice("Updated settings")
	return snap, nil
}

// ReloadServerConfig triggers a config reload from disk via appport.ConfigPort.
func (a *App) ReloadServerConfig(ctx context.Context) (appport.ConfigSnapshot, error) {
	if a.client.Config == nil {
		return appport.ConfigSnapshot{}, appport.NewError(appport.CodeUnavailable, "config port unavailable")
	}
	snap, err := a.client.Config.ReloadConfig(ctx)
	if err != nil {
		a.setError(err)
		return appport.ConfigSnapshot{}, err
	}
	a.mu.Lock()
	a.settings.snapshot = snap
	a.settings.loaded = true
	a.clampSettingsSelectionLocked()
	a.lastErr = ""
	a.setToastLocked("Reloaded configuration")
	a.mu.Unlock()
	return snap, nil
}

func (a *App) clampSettingsSelectionLocked() {
	var n int
	if a.settings.activeSection() == settingsSecModels {
		n = len(a.settings.snapshot.Models)
	} else {
		n = len(settingsRowsFor(a.settings.snapshot))
	}
	if n == 0 {
		a.settings.selectedIdx = 0
	} else if a.settings.selectedIdx >= n {
		a.settings.selectedIdx = n - 1
	}
}

func (a *App) toggleSettingsSection() {
	a.mu.Lock()
	if a.settings.activeSection() == settingsSecModels {
		a.settings.section = settingsSecGeneral
	} else {
		a.settings.section = settingsSecModels
	}
	a.settings.selectedIdx = 0
	a.clampSettingsSelectionLocked()
	a.mu.Unlock()
}

// ActivateSelectedSetting toggles/cycles the selected setting or applies the selected default model.
func (a *App) ActivateSelectedSetting(ctx context.Context) error {
	if a.client.Config == nil {
		return appport.NewError(appport.CodeUnavailable, "config port unavailable")
	}
	a.mu.RLock()
	sec := a.settings.activeSection()
	idx := a.settings.selectedIdx
	snap := a.settings.snapshot
	paneUID := a.view.FocusedPaneUID
	a.mu.RUnlock()

	if sec == settingsSecModels {
		if idx < 0 || idx >= len(snap.Models) {
			return nil
		}
		m := snap.Models[idx]
		prov := m.ProviderID
		mod := m.ModelID
		if _, err := a.UpdateSetting(ctx, appport.ConfigUpdateRequest{
			DefaultProvider: &prov,
			DefaultModel:    &mod,
			Persist:         true,
		}); err != nil {
			return err
		}
		if a.client.Agent != nil && paneUID != "" {
			_, _ = a.client.Agent.SetAgentModel(ctx, paneUID, prov, mod)
		}
		a.setNotice(fmt.Sprintf("Default model: %s/%s", prov, mod))
		return nil
	}

	rows := settingsRowsFor(snap)
	if idx < 0 || idx >= len(rows) {
		return nil
	}
	row := rows[idx]
	switch row.Key {
	case "themeName":
		if len(snap.AvailableThemes) == 0 {
			return nil
		}
		next := nextCycleValue(snap.AvailableThemes, snap.ThemeName)
		_, err := a.UpdateSetting(ctx, appport.ConfigUpdateRequest{ThemeName: &next, Persist: true})
		return err
	case "themeMode":
		next := nextCycleValue([]string{"auto", "dark", "light"}, snap.ThemeMode)
		_, err := a.UpdateSetting(ctx, appport.ConfigUpdateRequest{ThemeMode: &next, Persist: true})
		return err
	case "defaultMode":
		next := nextCycleValue([]string{"auto", "plan", "ask", "bypass"}, snap.DefaultMode)
		_, err := a.UpdateSetting(ctx, appport.ConfigUpdateRequest{DefaultMode: &next, Persist: true})
		return err
	case "reasoningEffort":
		next := nextCycleValue([]string{"", "low", "medium", "high", "max", "off"}, snap.ReasoningEffort)
		_, err := a.UpdateSetting(ctx, appport.ConfigUpdateRequest{ReasoningEffort: &next, Persist: true})
		return err
	case "userName":
		a.openPrompt("settings_username", "User Display Name", promptBinding{})
		return nil
	case "mouseCapture":
		v := !snap.MouseCapture
		_, err := a.UpdateSetting(ctx, appport.ConfigUpdateRequest{MouseCapture: &v, Persist: true})
		return err
	case "sidebarShowPanes":
		v := !snap.SidebarShowPanes
		_, err := a.UpdateSetting(ctx, appport.ConfigUpdateRequest{SidebarShowPanes: &v, Persist: true})
		return err
	case "activityIcons":
		next := nextCycleValue([]string{"auto", "nerd", "unicode", "ascii"}, snap.ActivityIcons)
		_, err := a.UpdateSetting(ctx, appport.ConfigUpdateRequest{ActivityIcons: &next, Persist: true})
		return err
	case "desktopNotifications":
		next := nextCycleValue([]string{"auto", "always", "off"}, snap.DesktopNotifications)
		_, err := a.UpdateSetting(ctx, appport.ConfigUpdateRequest{DesktopNotifications: &next, Persist: true})
		return err
	case "terminalScrollback":
		a.openPrompt("settings_scrollback", "Terminal Scrollback Lines (500-100000)", promptBinding{})
		return nil
	case "trustWorkspace":
		v := !snap.WorkspaceTrusted
		_, err := a.UpdateSetting(ctx, appport.ConfigUpdateRequest{TrustWorkspace: &v, Persist: true})
		return err
	}
	return nil
}

func nextCycleValue(options []string, current string) string {
	if len(options) == 0 {
		return current
	}
	for i, opt := range options {
		if strings.EqualFold(opt, current) {
			return options[(i+1)%len(options)]
		}
	}
	return options[0]
}

func (a *App) handleSettingsKey(ctx context.Context, str string) bool {
	switch str {
	case " ", "e":
		_ = a.ActivateSelectedSetting(ctx)
		return true
	case "m":
		a.toggleSettingsSection()
		return true
	case "r":
		_, _ = a.ReloadServerConfig(ctx)
		return true
	}
	return false
}

func (a *App) moveSettingsSelection(delta int) {
	a.mu.Lock()
	var n int
	if a.settings.activeSection() == settingsSecModels {
		n = len(a.settings.snapshot.Models)
	} else {
		n = len(settingsRowsFor(a.settings.snapshot))
	}
	if n > 0 {
		a.settings.selectedIdx = max(0, min(n-1, a.settings.selectedIdx+delta))
	}
	a.mu.Unlock()
}

func (a *App) applySettingsPrompt(ctx context.Context, action, val string) bool {
	switch action {
	case "settings_username":
		if val != "" {
			_, _ = a.UpdateSetting(ctx, appport.ConfigUpdateRequest{UserName: &val, Persist: true})
		}
		return true
	case "settings_scrollback":
		if val != "" {
			n, err := strconv.Atoi(strings.TrimSpace(val))
			if err != nil {
				a.setError(appport.NewError(appport.CodeInvalidArgument, "invalid scrollback integer"))
				return true
			}
			_, _ = a.UpdateSetting(ctx, appport.ConfigUpdateRequest{TerminalScrollback: &n, Persist: true})
		}
		return true
	}
	return false
}

func (a *App) drawSettingsInRect(r Rect) {
	if r.H <= 0 || r.W <= 0 {
		return
	}
	a.mu.RLock()
	sec := a.settings.activeSection()
	snap := a.settings.snapshot
	sel := a.settings.selectedIdx
	th := a.theme
	a.mu.RUnlock()
	if th.Name == "" {
		th = DarkTheme()
	}

	secBadge := "[Settings] Models"
	if sec == settingsSecModels {
		secBadge = "Settings [Models]"
	}
	hdr := fmt.Sprintf("Settings & Models · %s — ↑/↓:select  Enter/Space:toggle/apply  Tab/m:section  r:reload", secBadge)
	drawClippedText(a.screen, r.X, r.Y, r.W, hdr, th.TitleActive)
	if r.H < 2 {
		return
	}

	leftW := max(30, r.W*58/100)
	if r.W < 60 {
		leftW = r.W
	}
	bodyH := r.H - 1
	y := r.Y + 1

	if sec == settingsSecGeneral {
		rows := settingsRowsFor(snap)
		start := max(0, sel-bodyH/2)
		if start+bodyH > len(rows) {
			start = max(0, len(rows)-bodyH)
		}
		for i := start; i < len(rows) && y < r.Y+r.H; i++ {
			row := rows[i]
			mark, st := "  ", th.Base
			if i == sel {
				mark, st = "> ", th.Selected
			}
			drawClippedText(a.screen, r.X, y, leftW, fmt.Sprintf("%s%-22s %s", mark, row.Label+":", row.Value), st)
			y++
		}
	} else {
		if len(snap.Models) == 0 {
			drawClippedText(a.screen, r.X, y, leftW, "(no models configured)", th.Muted)
		} else {
			start := max(0, sel-bodyH/2)
			if start+bodyH > len(snap.Models) {
				start = max(0, len(snap.Models)-bodyH)
			}
			for i := start; i < len(snap.Models) && y < r.Y+r.H; i++ {
				m := snap.Models[i]
				mark, st := "  ", th.Base
				if i == sel {
					mark, st = "> ", th.Selected
				} else if m.IsDefault {
					st = th.Success
				}
				star := " "
				if m.IsDefault {
					star = "*"
				}
				ctxInfo := ""
				if m.ContextWindow > 0 {
					ctxInfo = fmt.Sprintf(" (%dk)", m.ContextWindow/1000)
				}
				drawClippedText(a.screen, r.X, y, leftW, fmt.Sprintf("%s%s %s/%s%s", mark, star, m.ProviderID, m.ModelID, ctxInfo), st)
				y++
			}
		}
	}

	if r.W < 60 {
		return
	}
	for sepY := r.Y + 1; sepY < r.Y+r.H; sepY++ {
		a.screen.Put(r.X+leftW, sepY, "│", th.Divider)
	}
	px := r.X + leftW + 1
	pw := r.W - leftW - 1
	py := r.Y + 1
	drawClippedText(a.screen, px, py, pw, fmt.Sprintf("Providers (%d) · Active: %s/%s", len(snap.Providers), snap.DefaultProvider, snap.DefaultModel), th.TitleActive)
	py++
	for _, p := range snap.Providers {
		if py >= r.Y+r.H {
			break
		}
		keyTag := "[no-key]"
		st := th.Muted
		if p.HasAPIKey {
			keyTag = "[key]"
			st = th.Success
		}
		drawClippedText(a.screen, px, py, pw, fmt.Sprintf("• %s (%s) %s · %d models", p.ID, p.Kind, keyTag, p.ModelCount), st)
		py++
	}
	if py+1 < r.Y+r.H && snap.ConfigPath != "" {
		py++
		drawClippedText(a.screen, px, py, pw, "Config: "+snap.ConfigPath, th.Muted)
	}
}

func (a *App) refreshActiveDomainView(ctx context.Context, activeView ViewMode) {
	switch activeView {
	case ViewFiles:
		_ = a.RefreshFiles(ctx)
	case ViewGit:
		_ = a.RefreshGit(ctx)
	case ViewSettings:
		_ = a.RefreshConfig(ctx)
	case ViewGroups:
		_ = a.RefreshGroups(ctx)
	case ViewInbox:
		_ = a.RefreshInbox(ctx)
	}
}

func (a *App) executeDomainPromptAction(ctx context.Context, action, val string) {
	if a.applySettingsPrompt(ctx, action, val) {
		return
	}
	switch action {
	case "files_filter":
		_ = a.FilterFiles(ctx, val)
	case "files_search":
		_ = a.SearchWorkspaceFiles(ctx, val)
	case "git_commit":
		if val != "" {
			_ = a.CommitGitChanges(ctx, val)
		}
	case "git_create_branch":
		if val != "" {
			_ = a.CreateGitBranch(ctx, val, true)
		}
	case "git_create_worktree":
		if val != "" {
			_, _ = a.CreateWorktreeWorkspace(ctx, val)
		}
	case "group_topic":
		_ = a.UpdateSelectedGroupTopic(ctx, val)
	case "group_add_member":
		if val != "" {
			alias, agentID := "", val
			if left, right, ok := strings.Cut(val, "="); ok {
				alias = strings.TrimSpace(left)
				agentID = strings.TrimSpace(right)
			}
			_, _ = a.AddMemberToSelectedGroup(ctx, appport.GroupAddMemberRequest{
				AgentID:         agentID,
				Alias:           alias,
				AutoSuffixAlias: true,
			})
		}
	}
}
