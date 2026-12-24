package attach

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"sync"
	"sync/atomic"
	"time"

	"dodo/internal/clipboard"
	"dodo/internal/daemon"
	"github.com/charmbracelet/x/ansi"
	"github.com/gdamore/tcell/v3"
)

// AttachOptions configures optional per-attach overrides forwarded to the daemon.
type AttachOptions struct {
	ProjectSwitch bool
	ProjectView   *daemon.ProjectView
	ViewWorkspace int
	ViewTab       int
	Notice        string
	OnAttached    func()
	WorkspaceMode string // optional: "ide" or "ade"
}

// AttachWithOptions connects to a running daemon socket with optional per-attach
// overrides (such as WorkspaceMode) and proxies devTty I/O and resize events
// until the daemon detaches or exits. It always restores devTty before returning.
func AttachWithOptions(sockPath, targetDir, targetFile string, devTty tcell.Tty, opts AttachOptions) (daemon.DetachPayload, error) {
	conn, err := daemon.DialEndpoint(context.Background(), sockPath, 5*time.Second)
	if err != nil {
		return daemon.DetachPayload{}, err
	}
	ws, wsErr := devTty.WindowSize()
	if wsErr != nil || ws.Width <= 0 || ws.Height <= 0 {
		ws.Width, ws.Height = 80, 24
	}
	hello := daemon.HelloRequest{
		ProjectSwitch:   opts.ProjectSwitch,
		ProjectView:     opts.ProjectView,
		ViewWorkspace:   opts.ViewWorkspace,
		ViewTab:         opts.ViewTab,
		Notice:          opts.Notice,
		ProtocolVersion: daemon.ProtocolVersion,
		Mode:            daemon.ModeAttach,
		TargetDir:       daemon.CanonicalPath(targetDir),
		TargetFile:      daemon.CanonicalPath(targetFile),
		WorkspaceMode:   daemon.NormalizeWorkspaceMode(opts.WorkspaceMode),
		Width:           ws.Width,
		Height:          ws.Height,
		PixelWidth:      ws.PixelWidth,
		PixelHeight:     ws.PixelHeight,
		Env:             daemon.CollectClientEnv(),
		ToolEnv:         daemon.CollectClientToolEnv(),
		Multiplexer:     string(clipboard.DetectMultiplexer(os.Getenv)),
	}
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	if err := daemon.WriteJSONFrame(conn, daemon.FrameHello, hello); err != nil {
		_ = conn.Close()
		return daemon.DetachPayload{}, err
	}
	typ, payload, err := daemon.ReadFrame(conn)
	if err != nil {
		_ = conn.Close()
		return daemon.DetachPayload{}, fmt.Errorf("daemon handshake failed: %w", err)
	}
	if typ != daemon.FrameWelcome {
		_ = conn.Close()
		return daemon.DetachPayload{}, fmt.Errorf("unexpected handshake frame %d", typ)
	}
	var welcome daemon.WelcomeResponse
	if err := daemon.DecodeJSONFrame(payload, &welcome); err != nil {
		_ = conn.Close()
		return daemon.DetachPayload{}, err
	}
	if !welcome.OK {
		_ = conn.Close()
		if welcome.Error != "" {
			return daemon.DetachPayload{}, errors.New(welcome.Error)
		}
		return daemon.DetachPayload{}, errors.New("daemon refused attach")
	}
	_ = conn.SetDeadline(time.Time{})

	if err := devTty.Start(); err != nil {
		_ = conn.Close()
		return daemon.DetachPayload{}, err
	}
	if opts.OnAttached != nil {
		opts.OnAttached()
	}

	var connWriteMu sync.Mutex
	sendFrame := func(frameType byte, data []byte) error {
		connWriteMu.Lock()
		defer connWriteMu.Unlock()
		return daemon.WriteFrame(conn, frameType, data)
	}
	sendJSON := func(frameType byte, v any) error {
		connWriteMu.Lock()
		defer connWriteMu.Unlock()
		return daemon.WriteJSONFrame(conn, frameType, v)
	}

	var localExit atomic.Bool
	stopCh := make(chan struct{})
	stdinDone := make(chan struct{})
	ctrlDone := make(chan struct{})

	resizeCh := make(chan bool, 1)
	devTty.NotifyResize(resizeCh)

	sigCh := make(chan os.Signal, 2)
	notifyClientSignals(sigCh)

	go func() {
		defer close(stdinDone)
		buf := make([]byte, 4096)
		for {
			n, readErr := devTty.Read(buf)
			if n > 0 {
				if err := sendFrame(daemon.FrameStdin, buf[:n]); err != nil {
					return
				}
			}
			if readErr != nil {
				select {
				case <-stopCh:
				default:
					localExit.Store(true)
					// Local TTY vanished (e.g. PTY master closed); notify daemon so it
					// immediately detaches into background and let this client exit.
					_ = sendFrame(daemon.FrameClientBye, nil)
					_ = conn.Close()
				}
				return
			}
			select {
			case <-stopCh:
				return
			default:
			}
		}
	}()

	go func() {
		defer close(ctrlDone)
		for {
			select {
			case <-stopCh:
				return
			case <-resizeCh:
				if nextWS, err := devTty.WindowSize(); err == nil && nextWS.Width > 0 && nextWS.Height > 0 {
					_ = sendJSON(daemon.FrameResize, daemon.ResizePayload{
						Width:       nextWS.Width,
						Height:      nextWS.Height,
						PixelWidth:  nextWS.PixelWidth,
						PixelHeight: nextWS.PixelHeight,
					})
				}
			case <-sigCh:
				localExit.Store(true)
				_ = sendFrame(daemon.FrameClientBye, nil)
				_ = conn.Close()
				return
			}
		}
	}()

	var notice daemon.DetachPayload
	var readErr error
	for {
		typ, payload, err := daemon.ReadFrame(conn)
		if err != nil {
			if opts.ProjectSwitch && !localExit.Load() && errors.Is(err, io.EOF) {
				readErr = io.ErrUnexpectedEOF
			} else if !errors.Is(err, io.EOF) && !errors.Is(err, net.ErrClosed) {
				readErr = err
			}
			break
		}
		switch typ {
		case daemon.FrameStdout:
			if len(payload) > 0 {
				_ = daemon.WriteAll(devTty, payload)
			}
		case daemon.FrameDetach:
			_ = daemon.DecodeJSONFrame(payload, &notice)
			readErr = nil
			goto done
		}
	}

done:
	close(stopCh)
	devTty.NotifyResize(nil)
	signal.Stop(sigCh)
	// Always disable DEC Mode 2031 notifications before closing the outer TTY
	// so abnormal daemon disconnects or signals never leave DSR 997 reports active.
	_ = daemon.WriteAll(devTty, []byte(ansi.ResetModeLightDark))
	_ = devTty.Drain()
	select {
	case <-stdinDone:
	case <-time.After(250 * time.Millisecond):
	}
	select {
	case <-ctrlDone:
	case <-time.After(250 * time.Millisecond):
	}
	_ = devTty.Stop()
	_ = devTty.Close()
	_ = conn.Close()
	return notice, readErr
}
