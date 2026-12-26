package app

import (
	"context"
	"strings"
	"testing"

	"dodo/internal/appport"
	"dodo/internal/ui/store"
	"github.com/gdamore/tcell/v3"
)

type fakeThemeConfigPort struct {
	snap    appport.ConfigSnapshot
	updates []appport.ConfigUpdateRequest
}

func (f *fakeThemeConfigPort) GetConfig(context.Context) (appport.ConfigSnapshot, error) {
	return f.snap, nil
}
func (f *fakeThemeConfigPort) ReloadConfig(context.Context) (appport.ConfigSnapshot, error) {
	return f.snap, nil
}
func (f *fakeThemeConfigPort) UpdateConfig(_ context.Context, req appport.ConfigUpdateRequest) (appport.ConfigSnapshot, error) {
	f.updates = append(f.updates, req)
	if req.ThemeName != nil {
		f.snap.ThemeName = *req.ThemeName
	}
	if req.ThemeMode != nil {
		f.snap.ThemeMode = *req.ThemeMode
	}
	if req.ThemeBackground != nil {
		f.snap.ThemeBackground = *req.ThemeBackground
	}
	return f.snap, nil
}

func TestThemePickerLivePreviewEscRevertAndEnterPersist(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	fb := newFakeBackend()
	cfgPort := &fakeThemeConfigPort{
		snap: appport.ConfigSnapshot{
			ThemeName: "dodo",
		},
	}
	m, h, _ := newTestWorkbench(t, fb, func(o *Options) {
		o.ThemeName = "dodo"
		o.Client.Config = cfgPort
	})
	ctx := context.Background()
	h.DrainCmds(ctx)

	origFP := m.Theme().Fingerprint
	if m.ThemeName() != "dodo" {
		t.Fatalf("initial theme = %q, want dodo", m.ThemeName())
	}
	if !m.Theme().IsTransparent() {
		t.Fatal("expected transparent canvas by default in v2")
	}

	// Open Theme Picker directly via palette action.
	m.openThemePicker()
	if m.ActiveOverlay() != "theme_picker" {
		t.Fatalf("overlay = %q, want theme_picker", m.ActiveOverlay())
	}

	// Filter to github-light -> triggers live preview without persisting!
	for _, r := range "github-light" {
		h.SendKey(tcell.KeyRune, r, tcell.ModNone)
	}
	if m.Theme().IsDark || m.Theme().Fingerprint == origFP {
		t.Fatalf("expected live preview of github-light (light theme), got isDark=%v name=%q", m.Theme().IsDark, m.Theme().ResolvedName)
	}
	if len(cfgPort.updates) != 0 {
		t.Fatalf("live preview must not persist before Enter, got %d updates", len(cfgPort.updates))
	}

	// Esc reverts live preview back to original theme!
	h.SendKey(tcell.KeyEsc, 0, tcell.ModNone)
	if m.ActiveOverlay() != "" {
		t.Fatalf("Esc should close picker, got %q", m.ActiveOverlay())
	}
	if m.Theme().Fingerprint != origFP || !m.Theme().IsDark {
		t.Fatalf("Esc should restore original theme, got %q (isDark=%v)", m.Theme().ResolvedName, m.Theme().IsDark)
	}

	// Re-open, filter to tokyo-night, Enter persists!
	m.openThemePicker()
	for _, r := range "tokyo-night" {
		h.SendKey(tcell.KeyRune, r, tcell.ModNone)
	}
	h.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	h.DrainCmds(ctx)
	if m.ThemeName() != "tokyo-night" || !m.Theme().IsTransparent() {
		t.Fatalf("after Enter theme = %q (transparent=%v), want tokyo-night transparent", m.ThemeName(), m.Theme().IsTransparent())
	}
	if len(cfgPort.updates) != 1 || cfgPort.updates[0].ThemeName == nil || *cfgPort.updates[0].ThemeName != "tokyo-night" {
		t.Fatalf("expected persisted ThemeName=tokyo-night, got %+v", cfgPort.updates)
	}

	// Toggle transparent OFF -> switches to opaque canvas and persists "opaque".
	h.Send(m.toggleThemeTransparent())
	h.DrainCmds(ctx)
	if m.Theme().IsTransparent() {
		t.Fatal("expected opaque canvas after toggling transparent OFF")
	}

	// External config.updated event hot-reloads theme from ConfigPort.
	cfgPort.snap.ThemeName = "nord"
	cfgPort.snap.ThemeBackground = "transparent"
	h.Send(store.EventEnvelopeMsg{Event: appport.EventEnvelope{Type: "config.updated"}})
	h.DrainCmds(ctx)
	if !strings.EqualFold(m.ThemeName(), "nord") || !m.Theme().IsTransparent() {
		t.Fatalf("config.updated hot-reload failed: theme=%q transparent=%v", m.ThemeName(), m.Theme().IsTransparent())
	}
}

func TestThemeModeCycleAndDarkLightPersist(t *testing.T) {
	fb := newFakeBackend()
	cfgPort := &fakeThemeConfigPort{
		snap: appport.ConfigSnapshot{ThemeName: "auto", ThemeMode: "auto"},
	}
	m, h, _ := newTestWorkbench(t, fb, func(o *Options) {
		o.ThemeName = "auto"
		o.Client.Config = cfgPort
	})
	ctx := context.Background()
	h.DrainCmds(ctx)

	// Cycle via real prefix chord ^B m: auto -> dark -> light -> high-contrast -> auto.
	wantModes := []string{"dark", "light", "high-contrast", "auto"}
	for _, want := range wantModes {
		h.SendKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
		h.SendKey(tcell.KeyRune, 'm', tcell.ModNone)
		h.DrainCmds(ctx)
		if got := m.ThemeName(); !strings.EqualFold(got, want) {
			t.Fatalf("after ^B m: ThemeName() = %q, want %q", got, want)
		}
	}
	if len(cfgPort.updates) < 4 {
		t.Fatalf("expected 4 persisted theme updates, got %d", len(cfgPort.updates))
	}
	// Switching to "dark" or "light" must send ThemeMode without setting ThemeName="dark".
	if cfgPort.updates[0].ThemeMode == nil || *cfgPort.updates[0].ThemeMode != "dark" || cfgPort.updates[0].ThemeName != nil {
		t.Fatalf("dark update = %+v, want ThemeMode=dark ThemeName=nil", cfgPort.updates[0])
	}
	if cfgPort.updates[1].ThemeMode == nil || *cfgPort.updates[1].ThemeMode != "light" || cfgPort.updates[1].ThemeName != nil {
		t.Fatalf("light update = %+v, want ThemeMode=light ThemeName=nil", cfgPort.updates[1])
	}
}
