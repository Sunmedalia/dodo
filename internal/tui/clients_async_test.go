package tui

import (
	"net"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"dodo/internal/config"
	"dodo/internal/core"
	"dodo/internal/daemon"
	"github.com/gdamore/tcell/v3"
	"github.com/gdamore/tcell/v3/tty"
	"github.com/gdamore/tcell/v3/vt"
)

type blockingShowScreen struct {
	tcell.Screen
	mu         sync.Mutex
	blockFirst atomic.Bool
	entered    chan struct{}
	release    chan struct{}
	showCount  atomic.Int64
	lastCell00 string
}

func (s *blockingShowScreen) Show() {
	if s.blockFirst.CompareAndSwap(true, false) {
		close(s.entered)
		<-s.release
	}
	s.Screen.Show()
	str, _, _ := s.Screen.Get(0, 0)
	s.mu.Lock()
	s.lastCell00 = str
	s.mu.Unlock()
	s.showCount.Add(1)
}

func (s *blockingShowScreen) LastCell00() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastCell00
}

func TestSlowClientDoesNotBlockHealthyClientOrCorruptLatestFrame(t *testing.T) {
	newMock := func(w, h int) tcell.Screen {
		mt := vt.NewMockTerm(vt.MockOptSize{X: vt.Col(w), Y: vt.Row(h)})
		scr, err := tcell.NewTerminfoScreenFromTty(mt)
		if err != nil {
			t.Fatal(err)
		}
		if err := scr.Init(); err != nil {
			t.Fatal(err)
		}
		return scr
	}

	rawFast := newMock(80, 24)
	rawSlow := newMock(80, 24)
	fastScr := &blockingShowScreen{Screen: rawFast}
	slowScr := &blockingShowScreen{
		Screen:  rawSlow,
		entered: make(chan struct{}),
		release: make(chan struct{}),
	}
	slowScr.blockFirst.Store(true)

	fastClient := &attachedClient{id: 1, screen: fastScr}
	slowClient := &attachedClient{id: 2, screen: slowScr}
	fastClient.startRenderLoop()
	slowClient.startRenderLoop()
	t.Cleanup(func() {
		fastClient.stopRenderLoop()
		slowClient.stopRenderLoop()
		rawFast.Fini()
		rawSlow.Fini()
	})

	m := newMirrorScreen()
	m.add(fastClient)
	m.add(slowClient)

	// Frame 0 triggers the slow client's blocking Show().
	m.Fill(' ', tcell.StyleDefault)
	m.Put(0, 0, "A", tcell.StyleDefault)
	m.Show()

	select {
	case <-slowScr.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("slow client never entered Show()")
	}

	// Rapidly push 20 newer frames while slowClient is completely stalled.
	start := time.Now()
	for i := 0; i < 20; i++ {
		ch := string(rune('B' + i))
		m.Fill(' ', tcell.StyleDefault)
		m.Put(0, 0, ch, tcell.StyleDefault)
		m.Show()
	}
	elapsed := time.Since(start)
	if elapsed > 200*time.Millisecond {
		t.Fatalf("mirrorScreen.Show() blocked on stalled client: took %v", elapsed)
	}

	// Healthy client must receive the latest frame ("U" = 'B'+19) promptly while slow client is still blocked.
	waitUntil(t, 2*time.Second, "fast client latest frame", func() bool {
		return fastScr.LastCell00() == "U"
	})

	// Unblock slow client -> it must coalesce/drop old frames and converge to "U".
	close(slowScr.release)
	waitUntil(t, 2*time.Second, "slow client converged to latest frame", func() bool {
		return slowScr.LastCell00() == "U"
	})
	if got := slowScr.showCount.Load(); got >= 10 {
		t.Fatalf("expected slow client to coalesce dropped intermediate frames, got %d Show() calls", got)
	}
}

func TestInitRemoteScreenDoesNotMutateDaemonProcessEnv(t *testing.T) {
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("NO_COLOR", "")
	t.Setenv("TCELL_ALTSCREEN", "")
	t.Setenv("DISPLAY", ":99")
	t.Setenv("DODO_ICONS", "")

	c1, c2 := net.Pipe()
	t.Cleanup(func() {
		_ = c1.Close()
		_ = c2.Close()
	})
	rt := daemon.NewRemoteTty(c1, tty.WindowSize{Width: 80, Height: 24})
	t.Cleanup(func() { _ = rt.Close() })

	// Drain peer side so Init probes don't block.
	go func() {
		buf := make([]byte, 4096)
		for {
			if _, err := c2.Read(buf); err != nil {
				return
			}
		}
	}()

	clientEnv := map[string]string{
		"TERM":                    "xterm-256color",
		"NO_COLOR":                "1",
		"TCELL_ALTSCREEN":         "disable",
		"TCELL_NEGOTIATE":         "disable",
		"TCELL_KEYBOARD_PROTOCOL": "legacy",
		"TCELL_ESCDELAY":          "25",
		"DODO_ICONS":              "ascii",
		"SSH_TTY":                 "/dev/pts/1",
	}
	scr, _, err := daemon.InitRemoteScreen(rt, clientEnv)
	if err != nil {
		t.Fatalf("InitRemoteScreen failed: %v", err)
	}
	scr.Fini()

	// Process-global daemon env must remain completely untouched.
	if got := os.Getenv("NO_COLOR"); got != "" {
		t.Fatalf("daemon NO_COLOR mutated to %q", got)
	}
	if got := os.Getenv("TCELL_ALTSCREEN"); got != "" {
		t.Fatalf("daemon TCELL_ALTSCREEN mutated to %q", got)
	}
	if got := os.Getenv("DISPLAY"); got != ":99" {
		t.Fatalf("daemon DISPLAY mutated to %q", got)
	}
	if got := os.Getenv("DODO_ICONS"); got != "" {
		t.Fatalf("daemon DODO_ICONS mutated to %q", got)
	}
	if got := os.Getenv("SSH_TTY"); got != "" {
		t.Fatalf("daemon SSH_TTY mutated to %q", got)
	}

	caps := daemon.DetectClientIconCapabilities(clientEnv)
	if caps.ActivityIcons != "ascii" {
		t.Fatalf("expected per-client icon caps ascii, got %+v", caps)
	}
}

func TestPerClientASCIIIsolationAndRecovery(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Default()
	cfg.ActivityIcons = "auto"
	mgr := core.NewWorkspaceManager(core.ManagerOptions{
		Root:        dir,
		Config:      cfg,
		SkipTermPTY: true,
	})
	t.Cleanup(func() { mgr.Close() })

	app := New(AppOptions{Manager: mgr, Config: cfg, Version: "test"})
	app.mirror = newMirrorScreen()

	unicodeClient := &attachedClient{
		id:       1,
		iconCaps: daemon.DetectClientIconCapabilities(map[string]string{"TERM": "xterm-256color", "LANG": "en_US.UTF-8"}),
	}
	asciiClient := &attachedClient{
		id:       2,
		iconCaps: daemon.DetectClientIconCapabilities(map[string]string{"TERM": "dumb"}),
	}

	app.mirror.add(unicodeClient)
	app.syncEffectiveASCII()
	if app.ascii {
		t.Fatalf("expected Unicode client alone to keep ascii=false")
	}

	app.mirror.add(asciiClient)
	app.syncEffectiveASCII()
	if !app.ascii {
		t.Fatalf("expected attached TERM=dumb client to switch shared mirror to ascii=true")
	}

	app.mirror.remove(2)
	app.syncEffectiveASCII()
	if app.ascii {
		t.Fatalf("expected ascii=false once TERM=dumb client detaches")
	}
	_ = strings.TrimSpace("")
}
