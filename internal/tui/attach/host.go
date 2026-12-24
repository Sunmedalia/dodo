package attach

import (
	"net"
	"time"

	"dodo/internal/clipboard"
	"dodo/internal/daemon"
	"dodo/internal/toolpath"
	"dodo/internal/tui/tty"
	"github.com/gdamore/tcell/v3"
	tcelltty "github.com/gdamore/tcell/v3/tty"
)

// AttachConnection carries an initialized remote screen ready to be installed
// into the UI event loop.
type AttachConnection struct {
	ProjectSwitch bool
	ProjectView   *daemon.ProjectView
	ViewWorkspace int
	ViewTab       int
	Notice        string
	Screen        tcell.Screen
	ColorTTY      *tty.ColorTty
	RemoteTTY     *RemoteTty
	TargetDir     string
	TargetFile    string
	WorkspaceMode string
	ClientEnv     map[string]string
	IconCaps      toolpath.IconCapabilities
	ToolEnv       map[string]string
	Multiplexer   string
	Term          string
	ColorFGBG     string
	NoColor       bool
	SSH           bool
}

// Host implements daemon.AttachHandler to adapt authenticated ModeAttach
// connections into tcell screens for the TUI event loop.
type Host struct {
	srv      *daemon.Server
	attachCh chan AttachConnection
}

var _ daemon.AttachHandler = (*Host)(nil)

// NewHost creates an attach Host and registers it with srv when non-nil.
func NewHost(srv *daemon.Server) *Host {
	h := &Host{
		srv:      srv,
		attachCh: make(chan AttachConnection, 4),
	}
	if srv != nil {
		srv.SetAttachHandler(h)
	}
	return h
}

// AttachCh delivers initialized interactive client attachments to the TUI loop.
func (h *Host) AttachCh() <-chan AttachConnection {
	if h == nil {
		return nil
	}
	return h.attachCh
}

// HandleAttach takes ownership of an authenticated ModeAttach connection,
// negotiates the remote tcell screen, and queues it for the TUI loop.
func (h *Host) HandleAttach(conn net.Conn, hello daemon.HelloRequest) {
	if h == nil || h.srv == nil {
		_ = conn.Close()
		return
	}
	_ = conn.SetReadDeadline(time.Time{})
	// Send Welcome BEFORE Screen.Init so the client enters raw mode and starts
	// proxying terminal capability probe replies back to tcell.
	if err := h.srv.WriteWelcome(conn, true, ""); err != nil {
		_ = conn.Close()
		return
	}
	rt := NewRemoteTty(conn, tcelltty.WindowSize{
		Width:       hello.Width,
		Height:      hello.Height,
		PixelWidth:  hello.PixelWidth,
		PixelHeight: hello.PixelHeight,
	})
	clientEnv := daemon.FilterClientEnv(hello.Env)
	_ = rt.SetWriteDeadline(time.Now().Add(3 * time.Second))
	screen, colorTTY, err := InitRemoteScreen(rt, clientEnv)
	_ = rt.SetWriteDeadline(time.Time{})
	if err != nil {
		rt.SetDetachNotice(daemon.DetachError, "failed to initialize terminal screen: "+err.Error(), 1)
		_ = rt.SetWriteDeadline(time.Now().Add(300 * time.Millisecond))
		_ = rt.Close()
		return
	}
	ac := AttachConnection{
		ProjectSwitch: hello.ProjectSwitch,
		ProjectView:   hello.ProjectView,
		ViewWorkspace: hello.ViewWorkspace,
		ViewTab:       hello.ViewTab,
		Notice:        hello.Notice,
		Screen:        screen,
		ColorTTY:      colorTTY,
		RemoteTTY:     rt,
		TargetDir:     daemon.CanonicalPath(hello.TargetDir),
		TargetFile:    daemon.CanonicalPath(hello.TargetFile),
		WorkspaceMode: daemon.NormalizeWorkspaceMode(hello.WorkspaceMode),
		ClientEnv:     clientEnv,
		IconCaps:      DetectClientIconCapabilities(clientEnv),
		ToolEnv:       daemon.FilterToolEnv(hello.ToolEnv),
		Multiplexer:   string(clipboard.ParseMultiplexer(hello.Multiplexer)),
		Term:          hello.Env["TERM"],
		ColorFGBG:     hello.Env["COLORFGBG"],
		NoColor:       hello.Env["NO_COLOR"] != "",
		SSH:           hello.Env["SSH_CONNECTION"] != "" || hello.Env["SSH_TTY"] != "" || hello.Env["SSH_CLIENT"] != "",
	}
	select {
	case h.attachCh <- ac:
		h.srv.MarkFirstAttach()
	case <-h.srv.ShutdownCh():
		rt.SetDetachNotice(daemon.DetachShutdown, "Dodo daemon is shutting down", 0)
		_ = rt.SetWriteDeadline(time.Now().Add(300 * time.Millisecond))
		screen.Fini()
	case <-rt.Disconnected():
		_ = rt.SetWriteDeadline(time.Now().Add(200 * time.Millisecond))
		screen.Fini()
	}
}

// Close drains any queued but unconsumed attach connections so no client hangs.
func (h *Host) Close() {
	if h == nil {
		return
	}
	for {
		select {
		case ac := <-h.attachCh:
			ac.RemoteTTY.SetDetachNotice(daemon.DetachShutdown, "Dodo daemon stopped", 0)
			_ = ac.RemoteTTY.SetWriteDeadline(time.Now().Add(200 * time.Millisecond))
			ac.Screen.Fini()
		default:
			return
		}
	}
}
