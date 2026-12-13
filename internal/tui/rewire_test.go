package tui

import (
	"bytes"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"dodo/internal/clipboard"
	"dodo/internal/config"
	"dodo/internal/core"
	"dodo/internal/terminal"
	"github.com/gdamore/tcell/v3"
	"github.com/gdamore/tcell/v3/tty"
	"github.com/gdamore/tcell/v3/vt"
)

func newMockScreen(t *testing.T, w, h int) tcell.Screen {
	t.Helper()
	mt := vt.NewMockTerm(vt.MockOptSize{X: vt.Col(w), Y: vt.Row(h)})
	scr, err := tcell.NewTerminfoScreenFromTty(mt)
	if err != nil {
		t.Fatal(err)
	}
	if err := scr.Init(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { scr.Fini() })
	return scr
}

type fakeColorSource struct {
	mu       sync.Mutex
	colors   terminal.DefaultColors
	requests int
}

func (f *fakeColorSource) DefaultColors() terminal.DefaultColors {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.colors
}

func (f *fakeColorSource) RequestColors() {
	f.mu.Lock()
	f.requests++
	f.mu.Unlock()
}

func (f *fakeColorSource) setColors(c terminal.DefaultColors) {
	f.mu.Lock()
	f.colors = c
	f.mu.Unlock()
}

func (f *fakeColorSource) requestCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.requests
}

func TestColorTtyAutoThemeAdaptsLightAndDarkAndFocusReprobes(t *testing.T) {
	t.Setenv("COLORFGBG", "")
	cfg := config.Default()
	autoPreset, ok := config.FindTheme("auto")
	if !ok {
		t.Fatal("expected auto theme preset")
	}
	cfg.Theme = autoPreset.Theme

	mgr := core.NewWorkspaceManager(core.ManagerOptions{
		Root:        t.TempDir(),
		Config:      cfg,
		SkipTermPTY: true,
	})
	defer mgr.Close()

	scr := newMockScreen(t, 100, 30)

	app := New(AppOptions{Manager: mgr, Config: cfg, Screen: scr})
	src := &fakeColorSource{}
	app.colorSource = src

	// Without OSC 11 reply, auto falls back to terminal-default palette (ColorDefault).
	app.terminalColors = terminal.DefaultColors{}
	app.palette, app.styles = buildThemeWithColors(cfg.Theme, app.terminalColors)
	if app.palette.BG != tcell.ColorDefault {
		t.Fatalf("expected auto theme without OSC 11 reply to use ColorDefault, got %v", app.palette.BG)
	}

	// Dark OSC 10/11 reply adapts to dark RGB palette.
	darkBG := tcell.NewRGBColor(0x16, 0x18, 0x1E)
	darkFG := tcell.NewRGBColor(0xE6, 0xEC, 0xF5)
	src.setColors(terminal.DefaultColors{Background: darkBG, Foreground: darkFG})
	app.Draw()
	if app.palette.IsLight || app.palette.BG != darkBG || app.palette.FG != darkFG {
		t.Fatalf("expected dark adapted palette, got light=%v bg=%v fg=%v", app.palette.IsLight, app.palette.BG, app.palette.FG)
	}

	// Switching outer terminal to light theme (e.g. macOS appearance switch) adapts live on focus + draw.
	lightBG := tcell.NewRGBColor(0xFA, 0xF7, 0xF2)
	lightFG := tcell.NewRGBColor(0x1F, 0x1D, 0x1A)
	src.setColors(terminal.DefaultColors{Background: lightBG, Foreground: lightFG})
	app.HandleEvent(tcell.NewEventFocus(true))
	if src.requestCount() < 1 {
		t.Fatal("expected EventFocus(true) to re-probe OSC 10/11 via RequestColors")
	}
	if !app.palette.IsLight || app.palette.BG != lightBG || app.palette.FG != lightFG {
		t.Fatalf("expected light adapted palette, got light=%v bg=%v fg=%v", app.palette.IsLight, app.palette.BG, app.palette.FG)
	}
}

type mockTermBackend struct {
	mu     sync.Mutex
	buf    bytes.Buffer
	wrote  chan struct{}
	closed chan struct{}
	once   sync.Once
}

func newMockTermBackend() *mockTermBackend {
	return &mockTermBackend{
		wrote:  make(chan struct{}, 32),
		closed: make(chan struct{}),
	}
}

func (b *mockTermBackend) Read([]byte) (int, error) {
	<-b.closed
	return 0, os.ErrClosed
}

func (b *mockTermBackend) Write(p []byte) (int, error) {
	b.mu.Lock()
	b.buf.Write(p)
	b.mu.Unlock()
	select {
	case b.wrote <- struct{}{}:
	default:
	}
	return len(p), nil
}

func (b *mockTermBackend) output() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func (b *mockTermBackend) reset() {
	b.mu.Lock()
	b.buf.Reset()
	b.mu.Unlock()
}

func (b *mockTermBackend) waitContains(t *testing.T, substr string) {
	t.Helper()
	deadline := time.After(2 * time.Second)
	for {
		if strings.Contains(b.output(), substr) {
			return
		}
		select {
		case <-b.wrote:
		case <-deadline:
			t.Fatalf("timed out waiting for PTY input containing %q; got %q", substr, b.output())
		}
	}
}

func (b *mockTermBackend) Close() error {
	b.once.Do(func() { close(b.closed) })
	return nil
}

func (b *mockTermBackend) Resize(_, _ int) error { return nil }
func (b *mockTermBackend) Wait() error           { <-b.closed; return nil }
func (b *mockTermBackend) Inspect(_, _ string) (terminal.Inspection, bool) {
	return terminal.Inspection{}, false
}

func TestTerminalMousePasteAndFocusForwarding(t *testing.T) {
	app, scr, _, _ := newTestApp(t, 110, 30)
	tp := app.mgr.FocusKind(core.PaneTerminal)
	tab := tp.ActiveTerminal()
	be := newMockTermBackend()
	sess, err := terminal.StartBackendWithOptions(be, terminal.StartOptions{Width: 60, Height: 20})
	if err != nil {
		t.Fatalf("StartBackendWithOptions: %v", err)
	}
	tab.VTMu.Lock()
	tab.Session = sess
	tab.Exited = false
	// Enable DEC mouse reporting (normal + button motion + SGR), bracketed paste (?2004), and focus reporting (?1004).
	sess.Feed([]byte("\x1b[?1000h\x1b[?1002h\x1b[?1006h\x1b[?2004h\x1b[?1004h"))
	tab.VTMu.Unlock()

	app.SyncFocusWithActivePane()
	app.Draw()
	_ = scr

	// 1. Focus reporting: opening modal sends Blur (\x1b[O), closing modal sends Focus (\x1b[I).
	be.waitContains(t, "\x1b[I")
	be.reset()
	app.HandleEvent(tcell.NewEventKey(tcell.KeyCtrlK, "", tcell.ModCtrl))
	be.waitContains(t, "\x1b[O")
	be.reset()
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEsc, "", tcell.ModNone))
	be.waitContains(t, "\x1b[I")

	// Window focus loss / regain also emits Blur / Focus.
	be.reset()
	app.HandleEvent(tcell.NewEventFocus(false))
	be.waitContains(t, "\x1b[O")
	be.reset()
	app.HandleEvent(tcell.NewEventFocus(true))
	be.waitContains(t, "\x1b[I")

	// 2. Bracketed paste into Terminal forwards via Session.Paste wrapped in \x1b[200~..\x1b[201~.
	be.reset()
	app.HandleEvent(tcell.NewEventPaste(true))
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "echo one", tcell.ModNone))
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "echo two", tcell.ModNone))
	app.HandleEvent(tcell.NewEventPaste(false))
	be.waitContains(t, "\x1b[200~echo one\recho two\x1b[201~")

	// 3. Mouse click, drag, release, and wheel inside terminal body forward SGR mouse reports.
	be.reset()
	body := tp.BodyRect
	if body.W <= 0 || body.H <= 0 {
		t.Fatalf("expected non-empty terminal BodyRect after Draw, got %+v", body)
	}
	app.HandleEvent(tcell.NewEventMouse(body.X+2, body.Y+1, tcell.Button1, tcell.ModNone))
	be.waitContains(t, "\x1b[<0;3;2M")
	be.reset()
	app.HandleEvent(tcell.NewEventMouse(body.X+4, body.Y+2, tcell.Button1, tcell.ModNone))
	be.waitContains(t, "\x1b[<32;5;3M")
	be.reset()
	app.HandleEvent(tcell.NewEventMouse(body.X+4, body.Y+2, tcell.ButtonNone, tcell.ModNone))
	be.waitContains(t, "\x1b[<0;5;3m")
	be.reset()
	app.HandleEvent(tcell.NewEventMouse(body.X+2, body.Y+1, tcell.WheelUp, tcell.ModNone))
	be.waitContains(t, "\x1b[<64;3;2M")

	// 4. Multiline bracketed paste into Agent composer inserts newlines without submitting!
	app.mgr.FocusKind(core.PaneAgent)
	app.SyncFocusWithActivePane()
	agPane := app.mgr.ActiveWorkspace().ActivePane()
	app.HandleEvent(tcell.NewEventPaste(true))
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "line 1", tcell.ModNone))
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "line 2", tcell.ModNone))
	app.HandleEvent(tcell.NewEventPaste(false))
	v := app.agentView(agPane.ID)
	if got := string(v.input); got != "line 1\nline 2" {
		t.Fatalf("expected multiline paste in agent composer without submitting, got %q", got)
	}
}

type stubOSC52TTY struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (s *stubOSC52TTY) Start() error             { return nil }
func (s *stubOSC52TTY) Stop() error              { return nil }
func (s *stubOSC52TTY) Drain() error             { return nil }
func (s *stubOSC52TTY) NotifyResize(chan<- bool) {}
func (s *stubOSC52TTY) WindowSize() (tty.WindowSize, error) {
	return tty.WindowSize{Width: 80, Height: 24}, nil
}
func (s *stubOSC52TTY) Read([]byte) (int, error) { return 0, os.ErrClosed }
func (s *stubOSC52TTY) Close() error             { return nil }
func (s *stubOSC52TTY) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.Write(p)
}
func (s *stubOSC52TTY) written() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.String()
}

type osc52TestScreen struct {
	tcell.Screen
	hasClip bool
	tty     tcell.Tty
	clips   []string
}

func (s *osc52TestScreen) HasClipboard() bool     { return s.hasClip }
func (s *osc52TestScreen) SetClipboard(b []byte)  { s.clips = append(s.clips, string(b)) }
func (s *osc52TestScreen) Tty() (tcell.Tty, bool) { return s.tty, s.tty != nil }

func TestClipboardOSC52ConfirmedTmuxAndScreenPassthrough(t *testing.T) {
	sim := newMockScreen(t, 80, 24)

	mgr := core.NewWorkspaceManager(core.ManagerOptions{
		Root:        t.TempDir(),
		Config:      config.Default(),
		SkipTermPTY: true,
	})
	defer mgr.Close()

	// 1. Confirmed OSC 52 over SSH uses Screen.SetClipboard directly.
	t.Setenv("SSH_CONNECTION", "1.2.3.4 1234 5.6.7.8 22")
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("TMUX", "")
	t.Setenv("STY", "")
	rawTTY := &stubOSC52TTY{}
	scr := &osc52TestScreen{Screen: sim, hasClip: true, tty: rawTTY}
	app := New(AppOptions{Manager: mgr, Config: config.Default(), Screen: scr})
	app.clipWriteFn = func(string) bool { return false }

	app.writeClipboard("hello ssh", "snippet")
	if len(scr.clips) != 1 || scr.clips[0] != "hello ssh" {
		t.Fatalf("expected confirmed OSC 52 SetClipboard, got %#v", scr.clips)
	}
	if !strings.Contains(app.toast, "terminal clipboard") {
		t.Fatalf("expected terminal clipboard toast, got %q", app.toast)
	}

	// 2. Best-effort tmux over SSH emits both SetClipboard and tmux DCS passthrough.
	scr.hasClip = false
	scr.clips = nil
	rawTTY.buf.Reset()
	t.Setenv("TMUX", "/tmp/tmux-1000/default,123,0")
	app.writeClipboard("tmux text", "snippet")
	if len(scr.clips) != 1 || scr.clips[0] != "tmux text" {
		t.Fatalf("expected tmux SetClipboard, got %#v", scr.clips)
	}
	wantTmux := clipboard.EncodeOSC52Passthrough("tmux text", clipboard.MultiplexerTmux)
	if rawTTY.written() != wantTmux {
		t.Fatalf("expected tmux DCS passthrough %q, got %q", wantTmux, rawTTY.written())
	}

	// 3. Best-effort GNU screen emits chunked DCS passthrough without raw SetClipboard.
	scr.clips = nil
	rawTTY.buf.Reset()
	t.Setenv("TMUX", "")
	t.Setenv("STY", "12345.pts-0.host")
	app.writeClipboard("screen text", "snippet")
	if len(scr.clips) != 0 {
		t.Fatalf("GNU screen should not emit raw SetClipboard, got %#v", scr.clips)
	}
	wantScreen := clipboard.EncodeOSC52Passthrough("screen text", clipboard.MultiplexerScreen)
	if rawTTY.written() != wantScreen {
		t.Fatalf("expected screen DCS passthrough %q, got %q", wantScreen, rawTTY.written())
	}
	if !strings.Contains(rawTTY.written(), base64.StdEncoding.EncodeToString([]byte("screen text"))) {
		t.Fatalf("expected base64 payload inside screen passthrough: %q", rawTTY.written())
	}
}

func TestConfigKeybindingsRemapUnbindAndPaletteBadges(t *testing.T) {
	cfg := config.Default()
	cfg.Keybindings = map[string]string{
		"alt+t":      "",              // unbind default Toggle Terminal
		"ctrl+alt+t": "pane.terminal", // remap Toggle Terminal
		"f9":         "app.settings",  // bind new key to Settings
	}
	mgr := core.NewWorkspaceManager(core.ManagerOptions{
		Root:        t.TempDir(),
		Config:      cfg,
		SkipTermPTY: true,
	})
	defer mgr.Close()
	scr := newMockScreen(t, 110, 30)
	app := New(AppOptions{Manager: mgr, Config: cfg, Screen: scr})
	app.Draw()

	// Unbound alt+t must NOT open Terminal.
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "t", tcell.ModAlt))
	if app.mgr.ActiveWorkspace().FindPaneByKind(core.PaneTerminal) != nil {
		t.Fatal("expected unbound alt+t to NOT open terminal pane")
	}

	// Remapped ctrl+alt+t toggles Terminal.
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "t", tcell.ModCtrl|tcell.ModAlt))
	if app.mgr.ActiveWorkspace().FindPaneByKind(core.PaneTerminal) == nil {
		t.Fatal("expected remapped ctrl+alt+t to open terminal pane")
	}

	// Ctrl+Space t prefix chord still works even though alt+t was unbound.
	app.HandleEvent(tcell.NewEventKey(tcell.KeyNUL, "", tcell.ModCtrl))
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "t", tcell.ModNone))
	if app.mgr.ActiveWorkspace().FindPaneByKind(core.PaneTerminal) != nil {
		t.Fatal("expected Ctrl+Space t prefix chord to hide terminal pane")
	}

	// Custom f9 opens Settings pane.
	app.HandleEvent(tcell.NewEventKey(tcell.KeyF9, "", tcell.ModNone))
	if app.focus != FocusConfig {
		t.Fatalf("expected f9 to focus Settings, got %v", app.focus)
	}

	// Command Palette badge reflects the remapped shortcut.
	app.openCommandPalette()
	foundTerm := false
	for _, it := range app.modal.Items {
		if it.Label == "Toggle Terminal" {
			foundTerm = true
			if it.Badge != "Ctrl+Alt+T" {
				t.Fatalf("expected Toggle Terminal palette badge 'Ctrl+Alt+T', got %q", it.Badge)
			}
		}
	}
	if !foundTerm {
		t.Fatal("Toggle Terminal missing from command palette")
	}
}

func TestSettingsBoundMCPSecretsAndToolsOverridesUI(t *testing.T) {
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "config.json")
	cfg := config.Default()
	cfg.FilePath = cfgPath
	cfg.NativeAgent.MCPServers = map[string]config.MCPServerConfig{
		"github": {
			Transport: "http",
			URL:       "https://mcp.example.com/github",
		},
	}

	mgr := core.NewWorkspaceManager(core.ManagerOptions{
		Root:        tmp,
		Config:      cfg,
		SkipTermPTY: true,
	})
	defer mgr.Close()
	scr := newMockScreen(t, 120, 36)
	app := New(AppOptions{Manager: mgr, Config: cfg, Screen: scr})
	app.openConfigPane()
	p := app.mgr.ActiveWorkspace().ActivePane()
	cv := app.configView(p.ID)

	// 1. Open MCP Servers -> select github -> Set Bound Secret / Token.
	cv.push(configPageFrame{kind: configPageMCP})
	items := app.buildConfigItems(cv, p.ID)
	if len(items) == 0 || !strings.Contains(items[0].label, "github") {
		t.Fatalf("expected github MCP item, got %+v", items)
	}
	items[0].action() // opens MCP Server modal
	if app.modal == nil {
		t.Fatal("expected MCP server modal to open")
	}
	var setSecretAction func()
	for _, mi := range app.modal.Items {
		if strings.Contains(mi.Label, "Set Bound Secret") {
			setSecretAction = mi.Action
			break
		}
	}
	if setSecretAction == nil {
		t.Fatal("expected Set Bound Secret action in MCP modal")
	}
	app.modal = nil
	setSecretAction()
	if cv.edit == nil || !cv.edit.secret {
		t.Fatalf("expected masked inline edit for MCP secret, got %+v", cv.edit)
	}
	if !cv.edit.onSubmit("Bearer ghp_super_secret_123") {
		t.Fatal("expected MCP secret submit to succeed")
	}
	cv.edit = nil

	// Verify persisted in 0600 secrets file and bound strictly to github global entry.
	reloaded, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	entry := config.DiscoveredMCPServer{ID: "github", Source: "global", Config: cfg.NativeAgent.MCPServers["github"]}
	resolved, rebind := config.ResolveBoundMCPSecrets(entry, reloaded.AgentMCPSecrets)
	if rebind || resolved["Authorization"] != "Bearer ghp_super_secret_123" {
		t.Fatalf("expected bound MCP secret persisted, got resolved=%v rebind=%v", resolved, rebind)
	}

	// Verify UI shows key name / count, never raw secret value.
	itemsAfter := app.buildConfigItems(cv, p.ID)
	if !strings.Contains(itemsAfter[0].detail, "1 secret") || strings.Contains(itemsAfter[0].detail, "ghp_super_secret_123") {
		t.Fatalf("unexpected MCP item detail after secret bind: %q", itemsAfter[0].detail)
	}
	itemsAfter[0].action()
	bodyText := strings.Join(app.modal.BodyLines, "\n")
	if !strings.Contains(bodyText, "Authorization") || strings.Contains(bodyText, "ghp_super_secret_123") {
		t.Fatalf("expected secret key name without leaking value, got %q", bodyText)
	}

	// Clear bound secrets via modal action.
	var clearAction func()
	for _, mi := range app.modal.Items {
		if strings.Contains(mi.Label, "Clear Bound Secrets") {
			clearAction = mi.Action
			break
		}
	}
	if clearAction == nil {
		t.Fatal("expected Clear Bound Secrets action in MCP modal")
	}
	app.modal = nil
	clearAction()
	reloaded2, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("config.Load after clear: %v", err)
	}
	if sec, _ := config.ResolveBoundMCPSecrets(entry, reloaded2.AgentMCPSecrets); len(sec) != 0 {
		t.Fatalf("expected bound MCP secrets cleared, got %v", sec)
	}

	// 2. Navigate to Tool Path Overrides and add an override.
	cv.push(configPageFrame{kind: configPageTools})
	toolItems := app.buildConfigItems(cv, p.ID)
	toolItems[len(toolItems)-1].action()
	if cv.edit == nil {
		t.Fatal("expected inline edit for tool override")
	}
	if !cv.edit.onSubmit("git /usr/bin/git") {
		t.Fatal("expected valid tool override submit to succeed")
	}
	if app.cfg.Tools["git"] != "/usr/bin/git" {
		t.Fatalf("expected cfg.Tools[git] = /usr/bin/git, got %+v", app.cfg.Tools)
	}
	reloaded3, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("config.Load after tools save: %v", err)
	}
	if reloaded3.Tools["git"] != "/usr/bin/git" {
		t.Fatalf("expected persisted tools.git = /usr/bin/git, got %+v", reloaded3.Tools)
	}

	// Verify parseMCPSecretInput distinguishes KEY=VALUE from raw base64 tokens ending in ==.
	if k, v, ok := parseMCPSecretInput("dGVzdA==", "MCP_API_TOKEN"); !ok || k != "MCP_API_TOKEN" || v != "dGVzdA==" {
		t.Fatalf("base64 token misparsed: k=%q v=%q ok=%v", k, v, ok)
	}
	if k, v, ok := parseMCPSecretInput("X-API-Key=sk-abc==", "Authorization"); !ok || k != "X-API-Key" || v != "sk-abc==" {
		t.Fatalf("KEY=VALUE misparsed: k=%q v=%q ok=%v", k, v, ok)
	}
}
