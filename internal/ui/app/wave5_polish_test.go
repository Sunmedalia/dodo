package app

import (
	"context"
	"strings"
	"testing"

	"dodo/internal/appport"
)

func TestDynamicShortcutsCustomPrefixConfigReloadAndSidebarTabExpand(t *testing.T) {
	fb := newFakeBackend()
	m, h, _ := newTestWorkbench(t, fb, func(o *Options) {
		o.Keybindings = map[string]string{
			"ctrl+a":   "app.prefix",
			"ctrl+a>v": "split_right_terminal",
		}
	})
	ctx := context.Background()
	h.DrainCmds(ctx)

	// 1. Dynamic help title, table, palette, and prefix hints reflect custom ^A prefix!
	if !strings.Contains(m.dynamicHelpModalTitle(), "^A") {
		t.Fatalf("expected Help title to reflect ^A prefix, got %q", m.dynamicHelpModalTitle())
	}
	foundCustom := false
	for _, item := range m.commandPaletteItems() {
		if item.ID == "split_right_terminal" && item.Shortcut == "^A v" {
			foundCustom = true
			break
		}
	}
	if !foundCustom {
		t.Fatal("expected Command Palette split_right_terminal shortcut to show '^A v'")
	}

	// 2. Live config reload syncs ASCII, DesktopNotifications, Keybindings, and ConfigWatchError!
	m.applyShellConfigSnapshot(appport.ConfigSnapshot{
		DesktopNotifications: "always",
		ActivityIcons:        "ascii",
		SidebarShowPanes:     false,
		ConfigWatchError:     "invalid json at line 12",
		Keybindings: map[string]string{
			"ctrl+x": "app.prefix",
		},
	})
	if m.opts.DesktopNotifications != "always" || !m.opts.ASCII || m.sidebarShowPanes {
		t.Fatalf("live config reload did not sync shell prefs: notify=%q ascii=%v panes=%v", m.opts.DesktopNotifications, m.opts.ASCII, m.sidebarShowPanes)
	}
	if !strings.Contains(m.dynamicHelpModalTitle(), "^X") {
		t.Fatalf("live config reload did not rebuild keybindings, title=%q", m.dynamicHelpModalTitle())
	}
	h.Draw()
	if !strings.Contains(h.ViewText(), "Config error") {
		t.Fatalf("expected StatusBar to surface ConfigWatchError:\n%s", h.ViewText())
	}

	// 3. Per-tab sidebar pane expansion works independently of global sidebarShowPanes and per-workspace!
	m.sidebarExpanded[1] = true
	if m.isTabExpanded(1, 10) {
		t.Fatal("expected tab 10 in ws 1 collapsed when sidebarShowPanes=false")
	}
	m.toggleTabExpanded(1, 10)
	if !m.isTabExpanded(1, 10) {
		t.Fatal("expected tab 10 in ws 1 expanded after toggleTabExpanded(1, 10)")
	}
	if m.isTabExpanded(2, 10) {
		t.Fatal("expected tab 10 in ws 2 to stay independent from ws 1")
	}
	rows := m.buildSidebarRows()
	paneRows := 0
	for _, r := range rows {
		if r.Kind == sidebarRowPane {
			paneRows++
		}
	}
	if paneRows < 2 {
		t.Fatalf("expected expanded tab 10 to show its panes in sidebar, got %d pane rows", paneRows)
	}
}
