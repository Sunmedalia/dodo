package clientapp

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"

	"dodo/internal/appport"
	"github.com/gdamore/tcell/v3"
)

const (
	settingsSecGeneral = "settings"
	settingsSecModels  = "models"
)

// settingsView is a cohesive, independently testable sub-view for Settings,
// Themes, and Models that depends strictly on appport.ConfigPort.
type settingsView struct {
	mu              sync.RWMutex
	port            appport.ConfigPort
	cb              viewCallbacks
	onThemeMode     func(ThemeName)
	onModelSelected func(ctx context.Context, provider, model string)
	snapshot        appport.ConfigSnapshot
	loaded          bool
	section         string
	selectedIdx     int
}

func newSettingsView(port appport.ConfigPort, cb viewCallbacks, onThemeMode func(ThemeName), onModelSelected func(ctx context.Context, provider, model string)) *settingsView {
	return &settingsView{
		port:            port,
		cb:              cb,
		onThemeMode:     onThemeMode,
		onModelSelected: onModelSelected,
	}
}

func (v *settingsView) activeSectionLocked() string {
	if v.section == settingsSecModels {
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

// Snapshot returns the latest cached ConfigSnapshot.
func (v *settingsView) Snapshot() appport.ConfigSnapshot {
	v.mu.RLock()
	defer v.mu.RUnlock()
	cp := v.snapshot
	cp.AvailableThemes = append([]string(nil), cp.AvailableThemes...)
	cp.Providers = append([]appport.ProviderSummary(nil), cp.Providers...)
	cp.Models = append([]appport.ModelSummary(nil), cp.Models...)
	return cp
}

// Refresh fetches the redacted configuration and model catalog via appport.ConfigPort.
func (v *settingsView) Refresh(ctx context.Context) error {
	if v.port == nil {
		return nil
	}
	snap, err := v.port.GetConfig(ctx)
	if err != nil {
		v.cb.err(err)
		return err
	}
	v.mu.Lock()
	v.snapshot = snap
	v.loaded = true
	v.clampSelectionLocked()
	v.mu.Unlock()
	v.cb.clearErr()
	return nil
}

// Update patches workbench settings via appport.ConfigPort and notifies theme changes.
func (v *settingsView) Update(ctx context.Context, req appport.ConfigUpdateRequest) (appport.ConfigSnapshot, error) {
	if v.port == nil {
		return appport.ConfigSnapshot{}, appport.NewError(appport.CodeUnavailable, "config port unavailable")
	}
	snap, err := v.port.UpdateConfig(ctx, req)
	if err != nil {
		v.cb.err(err)
		return appport.ConfigSnapshot{}, err
	}
	v.mu.Lock()
	v.snapshot = snap
	v.loaded = true
	v.clampSelectionLocked()
	v.mu.Unlock()
	v.cb.clearErr()

	if req.ThemeMode != nil && v.onThemeMode != nil {
		if strings.EqualFold(*req.ThemeMode, "light") {
			v.onThemeMode(ThemeLight)
		} else if strings.EqualFold(*req.ThemeMode, "dark") {
			v.onThemeMode(ThemeDark)
		}
	}
	v.cb.notice("Updated settings")
	return snap, nil
}

// Reload triggers a config reload from disk via appport.ConfigPort.
func (v *settingsView) Reload(ctx context.Context) (appport.ConfigSnapshot, error) {
	if v.port == nil {
		return appport.ConfigSnapshot{}, appport.NewError(appport.CodeUnavailable, "config port unavailable")
	}
	snap, err := v.port.ReloadConfig(ctx)
	if err != nil {
		v.cb.err(err)
		return appport.ConfigSnapshot{}, err
	}
	v.mu.Lock()
	v.snapshot = snap
	v.loaded = true
	v.clampSelectionLocked()
	v.mu.Unlock()
	v.cb.clearErr()
	v.cb.notice("Reloaded configuration")
	return snap, nil
}

func (v *settingsView) clampSelectionLocked() {
	var n int
	if v.activeSectionLocked() == settingsSecModels {
		n = len(v.snapshot.Models)
	} else {
		n = len(settingsRowsFor(v.snapshot))
	}
	if n == 0 {
		v.selectedIdx = 0
	} else if v.selectedIdx >= n {
		v.selectedIdx = n - 1
	}
}

// ToggleSection switches between General Settings and Models sections.
func (v *settingsView) ToggleSection() {
	v.mu.Lock()
	if v.activeSectionLocked() == settingsSecModels {
		v.section = settingsSecGeneral
	} else {
		v.section = settingsSecModels
	}
	v.selectedIdx = 0
	v.clampSelectionLocked()
	v.mu.Unlock()
}

// ActivateSelected toggles/cycles the selected setting or applies the selected default model.
func (v *settingsView) ActivateSelected(ctx context.Context) error {
	if v.port == nil {
		return appport.NewError(appport.CodeUnavailable, "config port unavailable")
	}
	v.mu.RLock()
	sec := v.activeSectionLocked()
	idx := v.selectedIdx
	snap := v.snapshot
	v.mu.RUnlock()

	if sec == settingsSecModels {
		if idx < 0 || idx >= len(snap.Models) {
			return nil
		}
		m := snap.Models[idx]
		prov := m.ProviderID
		mod := m.ModelID
		if _, err := v.Update(ctx, appport.ConfigUpdateRequest{
			DefaultProvider: &prov,
			DefaultModel:    &mod,
			Persist:         true,
		}); err != nil {
			return err
		}
		if v.onModelSelected != nil {
			v.onModelSelected(ctx, prov, mod)
		}
		v.cb.notice(fmt.Sprintf("Default model: %s/%s", prov, mod))
		return nil
	}

	rows := settingsRowsFor(snap)
	if idx < 0 || idx >= len(rows) {
		return nil
	}
	switch rows[idx].Key {
	case "themeName":
		if len(snap.AvailableThemes) == 0 {
			return nil
		}
		next := nextCycleValue(snap.AvailableThemes, snap.ThemeName)
		_, err := v.Update(ctx, appport.ConfigUpdateRequest{ThemeName: &next, Persist: true})
		return err
	case "themeMode":
		next := nextCycleValue([]string{"auto", "dark", "light"}, snap.ThemeMode)
		_, err := v.Update(ctx, appport.ConfigUpdateRequest{ThemeMode: &next, Persist: true})
		return err
	case "defaultMode":
		next := nextCycleValue([]string{"auto", "plan", "ask", "bypass"}, snap.DefaultMode)
		_, err := v.Update(ctx, appport.ConfigUpdateRequest{DefaultMode: &next, Persist: true})
		return err
	case "reasoningEffort":
		next := nextCycleValue([]string{"", "low", "medium", "high", "max", "off"}, snap.ReasoningEffort)
		_, err := v.Update(ctx, appport.ConfigUpdateRequest{ReasoningEffort: &next, Persist: true})
		return err
	case "userName":
		v.cb.prompt("settings_username", "User Display Name", promptBinding{})
		return nil
	case "mouseCapture":
		val := !snap.MouseCapture
		_, err := v.Update(ctx, appport.ConfigUpdateRequest{MouseCapture: &val, Persist: true})
		return err
	case "sidebarShowPanes":
		val := !snap.SidebarShowPanes
		_, err := v.Update(ctx, appport.ConfigUpdateRequest{SidebarShowPanes: &val, Persist: true})
		return err
	case "activityIcons":
		next := nextCycleValue([]string{"auto", "nerd", "unicode", "ascii"}, snap.ActivityIcons)
		_, err := v.Update(ctx, appport.ConfigUpdateRequest{ActivityIcons: &next, Persist: true})
		return err
	case "desktopNotifications":
		next := nextCycleValue([]string{"auto", "always", "off"}, snap.DesktopNotifications)
		_, err := v.Update(ctx, appport.ConfigUpdateRequest{DesktopNotifications: &next, Persist: true})
		return err
	case "terminalScrollback":
		v.cb.prompt("settings_scrollback", "Terminal Scrollback Lines (500-100000)", promptBinding{})
		return nil
	case "trustWorkspace":
		val := !snap.WorkspaceTrusted
		_, err := v.Update(ctx, appport.ConfigUpdateRequest{TrustWorkspace: &val, Persist: true})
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

// HandleKey processes single-rune shortcuts for the Settings view.
func (v *settingsView) HandleKey(ctx context.Context, str string) bool {
	switch str {
	case " ", "e":
		_ = v.ActivateSelected(ctx)
		return true
	case "m":
		v.ToggleSection()
		return true
	case "r":
		_, _ = v.Reload(ctx)
		return true
	}
	return false
}

// MoveSelection moves the highlighted row within Settings or Models.
func (v *settingsView) MoveSelection(delta int) {
	v.mu.Lock()
	var n int
	if v.activeSectionLocked() == settingsSecModels {
		n = len(v.snapshot.Models)
	} else {
		n = len(settingsRowsFor(v.snapshot))
	}
	if n > 0 {
		v.selectedIdx = max(0, min(n-1, v.selectedIdx+delta))
	}
	v.mu.Unlock()
}

// ApplyPrompt handles modal prompt submissions owned by Settings.
func (v *settingsView) ApplyPrompt(ctx context.Context, action, val string) bool {
	switch action {
	case "settings_username":
		if val != "" {
			_, _ = v.Update(ctx, appport.ConfigUpdateRequest{UserName: &val, Persist: true})
		}
		return true
	case "settings_scrollback":
		if val != "" {
			n, err := strconv.Atoi(strings.TrimSpace(val))
			if err != nil {
				v.cb.err(appport.NewError(appport.CodeInvalidArgument, "invalid scrollback integer"))
				return true
			}
			_, _ = v.Update(ctx, appport.ConfigUpdateRequest{TerminalScrollback: &n, Persist: true})
		}
		return true
	}
	return false
}

// Draw renders Settings & Models and provider summary into r.
func (v *settingsView) Draw(scr tcell.Screen, r Rect, th Theme) {
	if scr == nil || r.H <= 0 || r.W <= 0 {
		return
	}
	v.mu.RLock()
	sec := v.activeSectionLocked()
	snap := v.snapshot
	sel := v.selectedIdx
	v.mu.RUnlock()
	if th.Name == "" {
		th = DarkTheme()
	}

	secBadge := "[Settings] Models"
	if sec == settingsSecModels {
		secBadge = "Settings [Models]"
	}
	hdr := fmt.Sprintf("Settings & Models · %s — ↑/↓:select  Enter/Space:toggle/apply  Tab/m:section  r:reload", secBadge)
	drawClippedText(scr, r.X, r.Y, r.W, hdr, th.TitleActive)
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
		start := listWindow(len(rows), sel, bodyH)
		for i := start; i < len(rows) && y < r.Y+r.H; i++ {
			row := rows[i]
			mark, st := "  ", th.Base
			if i == sel {
				mark, st = "> ", th.Selected
			}
			drawClippedText(scr, r.X, y, leftW, fmt.Sprintf("%s%-22s %s", mark, row.Label+":", row.Value), st)
			y++
		}
	} else {
		if len(snap.Models) == 0 {
			drawClippedText(scr, r.X, y, leftW, "(no models configured)", th.Muted)
		} else {
			start := listWindow(len(snap.Models), sel, bodyH)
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
				drawClippedText(scr, r.X, y, leftW, fmt.Sprintf("%s%s %s/%s%s", mark, star, m.ProviderID, m.ModelID, ctxInfo), st)
				y++
			}
		}
	}

	if r.W < 60 {
		return
	}
	for sepY := r.Y + 1; sepY < r.Y+r.H; sepY++ {
		scr.Put(r.X+leftW, sepY, "│", th.Divider)
	}
	px := r.X + leftW + 1
	pw := r.W - leftW - 1
	py := r.Y + 1
	drawClippedText(scr, px, py, pw, fmt.Sprintf("Providers (%d) · Active: %s/%s", len(snap.Providers), snap.DefaultProvider, snap.DefaultModel), th.TitleActive)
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
		drawClippedText(scr, px, py, pw, fmt.Sprintf("• %s (%s) %s · %d models", p.ID, p.Kind, keyTag, p.ModelCount), st)
		py++
	}
	if py+1 < r.Y+r.H && snap.ConfigPath != "" {
		py++
		drawClippedText(scr, px, py, pw, "Config: "+snap.ConfigPath, th.Muted)
	}
}
