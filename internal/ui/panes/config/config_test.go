package config_test

import (
	"context"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"dodo/internal/appport"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/panes/config"
	"dodo/internal/ui/render"
	"dodo/internal/ui/runtime"
	"dodo/internal/ui/theme"
	"github.com/gdamore/tcell/v3"
)

type fakeConfigPort struct {
	mu      sync.Mutex
	snap    appport.ConfigSnapshot
	updates []appport.ConfigUpdateRequest
	reloads int
}

func (f *fakeConfigPort) GetConfig(_ context.Context) (appport.ConfigSnapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.snap, nil
}

func (f *fakeConfigPort) UpdateConfig(_ context.Context, req appport.ConfigUpdateRequest) (appport.ConfigSnapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.updates = append(f.updates, req)
	if req.ThemeName != nil {
		f.snap.ThemeName = *req.ThemeName
	}
	if req.MouseCapture != nil {
		f.snap.MouseCapture = *req.MouseCapture
	}
	if req.DesktopNotifications != nil {
		f.snap.DesktopNotifications = *req.DesktopNotifications
	}
	return f.snap, nil
}

func (f *fakeConfigPort) ReloadConfig(_ context.Context) (appport.ConfigSnapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reloads++
	return f.snap, nil
}

type cfgAdapter struct {
	m            *config.Model
	ctx          pane.Context
	applied      []string
	pickerOpened int
}

func (a *cfgAdapter) Init() runtime.Cmd { return a.m.Init() }
func (a *cfgAdapter) Update(msg runtime.Msg) (runtime.Model, runtime.Cmd) {
	return a, a.m.Update(msg, a.ctx)
}
func (a *cfgAdapter) View(c *render.Canvas, hm *render.HitMap) { a.m.View(c, hm, a.ctx) }
func (a *cfgAdapter) Subs() runtime.SubSet                     { return nil }

func TestConfigSectionsToggleThemePersistAndReload(t *testing.T) {
	fp := &fakeConfigPort{
		snap: appport.ConfigSnapshot{
			ConfigPath:           "/home/u/.config/dodo/config.jsonc",
			UserName:             "alice",
			MouseCapture:         true,
			SidebarShowPanes:     true,
			DesktopNotifications: "auto",
			ThemeName:            "dark",
			AvailableThemes:      []string{"dark", "light", "high-contrast"},
			Bot: appport.BotConfigInfo{
				Enabled:            true,
				Kind:               "openai-chat",
				Model:              "gpt-4o-mini",
				ConfirmDestructive: true,
				MaxSteps:           12,
				TimeoutSec:         90,
			},
		},
	}
	m := config.New("pn-cfg", 1, fp)
	ad := &cfgAdapter{
		m: m,
		ctx: pane.Context{
			PaneUID: "pn-cfg", WorkspaceID: 1, Focused: true, Width: 96, Height: 22, Theme: theme.DarkTheme(),
		},
	}
	ad.ctx.ApplyTheme = func(name string) { ad.applied = append(ad.applied, name) }
	ad.ctx.OpenThemePicker = func() { ad.pickerOpened++ }

	th := runtime.NewTestHarness(ad, 96, 22)
	th.DrainCmds(context.Background())
	view := th.ViewText()
	if !strings.Contains(view, "User Name") || !strings.Contains(view, "alice") {
		t.Fatalf("expected General settings rendered:\n%s", view)
	}

	// Move down to Mouse Capture (index 4 in General) and press Enter -> toggles MouseCapture false with Persist=true.
	for range 4 {
		th.SendKey(tcell.KeyRune, 'j', tcell.ModNone)
	}
	th.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	th.DrainCmds(context.Background())
	fp.mu.Lock()
	if len(fp.updates) != 1 || fp.updates[0].MouseCapture == nil || *fp.updates[0].MouseCapture != false || !fp.updates[0].Persist {
		t.Fatalf("expected MouseCapture=false persist update, got %+v", fp.updates)
	}
	fp.mu.Unlock()

	// Switch to section 3 (Themes): row 0 opens live Theme Picker; navigating past theme controls + "dark" to "light" applies it.
	th.SendKey(tcell.KeyRune, '3', tcell.ModNone)
	th.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	if ad.pickerOpened != 1 {
		t.Fatalf("expected row 0 in Themes section to open Theme Picker, got %d", ad.pickerOpened)
	}
	for range 11 {
		th.SendKey(tcell.KeyRune, 'j', tcell.ModNone)
	}
	th.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	th.DrainCmds(context.Background())
	if len(ad.applied) != 1 || ad.applied[0] != "light" {
		t.Fatalf("expected ApplyTheme('light'), got %v", ad.applied)
	}

	// Main Settings must NOT expose Providers, Models, MCP, Skills, or Safety sections (moved to Agent pane).
	allView := th.ViewText()
	for _, forbidden := range []string{"Providers", "MCP & Skills", "Safety & PATH"} {
		if strings.Contains(allView, forbidden) {
			t.Fatalf("main Settings must not include agent section %q:\n%s", forbidden, allView)
		}
	}

	// Sidebar Layout option appears in General and cycles stacked -> tabs on Enter.
	th.SendKey(tcell.KeyRune, '1', tcell.ModNone)
	if !strings.Contains(th.ViewText(), "Sidebar Layout") {
		t.Fatalf("expected General section to expose Sidebar Layout setting:\n%s", th.ViewText())
	}
	for range 6 {
		th.SendKey(tcell.KeyRune, 'j', tcell.ModNone)
	}
	th.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	th.DrainCmds(context.Background())
	fp.mu.Lock()
	gotSidebarLayout := ""
	for _, u := range fp.updates {
		if u.SidebarLayout != nil {
			gotSidebarLayout = *u.SidebarLayout
		}
	}
	fp.mu.Unlock()
	if gotSidebarLayout != "tabs" {
		t.Fatalf("expected toggling Sidebar Layout from default stacked to emit 'tabs', got %q", gotSidebarLayout)
	}

	// 'r' reloads config from disk.
	th.SendKey(tcell.KeyRune, 'r', tcell.ModNone)
	th.DrainCmds(context.Background())
	fp.mu.Lock()
	if fp.reloads != 1 {
		t.Fatalf("expected ReloadConfig called once, got %d", fp.reloads)
	}
	fp.mu.Unlock()

	// Zero sibling pane imports.
	files, _ := filepath.Glob("*.go")
	fset := token.NewFileSet()
	for _, fn := range files {
		if strings.HasSuffix(fn, "_test.go") {
			continue
		}
		astFile, err := parser.ParseFile(fset, fn, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range astFile.Imports {
			if strings.HasPrefix(strings.Trim(imp.Path.Value, `"`), "dodo/internal/ui/panes/") {
				t.Fatalf("forbidden sibling pane import in %s", fn)
			}
		}
	}
}
