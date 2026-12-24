package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"dodo/internal/clipboard"
	"github.com/gdamore/tcell/v3/tty"
)

func (s *Server) acceptLoop() {
	for {
		conn, err := s.listener.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			select {
			case <-s.shutdownCh:
				return
			default:
				time.Sleep(10 * time.Millisecond)
				continue
			}
		}
		s.wg.Add(1)
		go func(c net.Conn) {
			defer s.wg.Done()
			s.handleConn(c)
		}(conn)
	}
}

func (s *Server) handleConn(conn net.Conn) {
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	typ, payload, err := ReadFrame(conn)
	if err != nil || typ != FrameHello {
		_ = conn.Close()
		return
	}
	var hello HelloRequest
	if err := DecodeJSONFrame(payload, &hello); err != nil {
		_ = WriteJSONFrame(conn, FrameWelcome, s.currentWelcome(false, "invalid handshake payload"))
		_ = conn.Close()
		return
	}
	if hello.ProtocolVersion != ProtocolVersion {
		_ = WriteJSONFrame(conn, FrameWelcome, s.currentWelcome(false, fmt.Sprintf("protocol version mismatch: client=%d daemon=%d", hello.ProtocolVersion, ProtocolVersion)))
		_ = conn.Close()
		return
	}

	switch hello.Mode {
	case ModePing:
		_ = WriteJSONFrame(conn, FrameWelcome, s.currentWelcome(true, ""))
		_ = conn.Close()
		return
	case ModeShutdown:
		s.handleShutdown(conn, hello)
		return
	case ModeReloadConfig:
		s.handleReloadConfig(conn)
		return
	case ModeControl:
		s.handleControl(conn, hello)
		return
	case ModeSubscribe:
		s.handleSubscribe(conn, hello)
		return
	case ModeAttach:
		s.handleAttach(conn, hello)
	default:
		_ = WriteJSONFrame(conn, FrameWelcome, s.currentWelcome(false, "unknown mode: "+hello.Mode))
		_ = conn.Close()
	}
}

func (s *Server) handleShutdown(conn net.Conn, hello HelloRequest) {
	defer conn.Close()
	s.stateMu.RLock()
	fullOptHandler := s.shutdownOptionsHandler
	optHandler := s.idleShutdownHandler
	handler := s.shutdownHandler
	st := s.state
	s.stateMu.RUnlock()

	checkTimeout := 1500 * time.Millisecond
	if hello.TimeoutMs > 0 {
		checkTimeout = time.Duration(hello.TimeoutMs) * time.Millisecond
	}

	var err error
	if fullOptHandler != nil {
		err = fullOptHandler(ShutdownOptions{
			Force:       hello.Force,
			IdleOnly:    hello.IdleOnly,
			KeepSession: hello.KeepSession,
			Timeout:     checkTimeout,
		})
	} else if optHandler != nil {
		err = optHandler(hello.Force, hello.IdleOnly, checkTimeout)
	} else {
		if !hello.Force && hello.IdleOnly {
			if st.Attached || st.AttachedClients > 0 {
				err = &ShutdownRefusedError{
					Message: attachedRefusalMessage(st.Root, st.AttachedClients),
				}
			} else if st.Terminals > 0 {
				err = &ShutdownRefusedError{
					Message: fmt.Sprintf("cannot stop active daemon for %s: %d running terminal(s)", st.Root, st.Terminals),
				}
			} else if st.ForwardedPorts > 0 {
				err = &ShutdownRefusedError{
					Message: fmt.Sprintf("cannot stop active daemon for %s: %d forwarded port(s)", st.Root, st.ForwardedPorts),
				}
			} else if st.ActiveAgents > 0 || st.PendingPermissions > 0 || st.RunningLanes > 0 {
				err = &ShutdownRefusedError{
					Message: activeWorkRefusalMessage(st.Root, st.ActiveAgents, st.PendingPermissions, st.RunningLanes),
				}
			}
		}
		if err == nil {
			if handler != nil {
				err = handler(hello.Force, checkTimeout)
			} else if !hello.Force && st.DirtyDocs > 0 {
				err = &UnsavedChangesError{
					Root:      st.Root,
					DirtyDocs: st.DirtyDocs,
				}
			}
		}
	}
	if err != nil {
		resp := s.currentWelcome(false, err.Error())
		switch {
		case errors.Is(err, ErrUnsavedChanges):
			resp.Code = CodeUnsavedChanges
			var ue *UnsavedChangesError
			if errors.As(err, &ue) && ue.DirtyDocs > 0 {
				resp.DirtyDocs = ue.DirtyDocs
			}
		case errors.Is(err, ErrShutdownInProgress):
			resp.Code = CodeShutdownInProgress
		case errors.Is(err, ErrShutdownTimeout):
			resp.Code = CodeShutdownTimeout
		default:
			resp.Code = CodeShutdownRefused
		}
		_ = WriteJSONFrame(conn, FrameWelcome, resp)
		return
	}
	_ = WriteJSONFrame(conn, FrameWelcome, s.currentWelcome(true, ""))
	s.RequestShutdown()
}

func (s *Server) handleReloadConfig(conn net.Conn) {
	defer conn.Close()
	select {
	case <-s.shutdownCh:
		_ = WriteJSONFrame(conn, FrameWelcome, s.currentWelcome(false, "Dodo daemon is shutting down"))
		return
	default:
	}
	select {
	case s.reloadCh <- struct{}{}:
	default:
	}
	_ = WriteJSONFrame(conn, FrameWelcome, s.currentWelcome(true, ""))
}

func setControlWriteDeadline(conn net.Conn, shutdown *atomic.Bool) error {
	if shutdown != nil && shutdown.Load() {
		_ = conn.SetDeadline(time.Now())
		return context.Canceled
	}
	_ = conn.SetWriteDeadline(time.Now().Add(controlWriteTimeout))
	if shutdown != nil && shutdown.Load() {
		_ = conn.SetDeadline(time.Now())
		return context.Canceled
	}
	return nil
}

func writeControlFrame(conn net.Conn, shutdown *atomic.Bool, typ byte, payload []byte) error {
	if err := setControlWriteDeadline(conn, shutdown); err != nil {
		return err
	}
	return WriteFrame(conn, typ, payload)
}

func writeControlJSON(conn net.Conn, shutdown *atomic.Bool, typ byte, v any) error {
	if err := setControlWriteDeadline(conn, shutdown); err != nil {
		return err
	}
	return WriteJSONFrame(conn, typ, v)
}

func (s *Server) handleControl(conn net.Conn, hello HelloRequest) {
	defer conn.Close()
	select {
	case <-s.shutdownCh:
		_ = conn.SetWriteDeadline(time.Now().Add(controlShutdownWriteTimeout))
		_ = WriteJSONFrame(conn, FrameWelcome, s.currentWelcome(false, "Dodo daemon is shutting down"))
		return
	default:
	}
	// Receiving a control request keeps a freshly spawned daemon alive even if
	// no interactive TUI has attached yet.
	s.firstAttachOnce.Do(func() { close(s.firstAttachCh) })

	s.stateMu.RLock()
	handler := s.controlHandler
	s.stateMu.RUnlock()
	if handler == nil {
		resp := s.currentWelcome(false, "daemon does not support mux control RPC")
		resp.Code = CodeControlUnsupported
		_ = writeControlJSON(conn, nil, FrameWelcome, resp)
		return
	}

	_ = conn.SetReadDeadline(time.Time{})
	ctx, cancel := context.WithCancel(WithControlPeerPID(context.Background(), connPeerPID(conn)))
	defer cancel()

	// Cancel ctx when the daemon shuts down or client disconnects mid-request.
	var shuttingDown atomic.Bool
	stopWatch := make(chan struct{})
	defer close(stopWatch)
	go func() {
		select {
		case <-s.shutdownCh:
			shuttingDown.Store(true)
			cancel()
			_ = conn.SetDeadline(time.Now())
		case <-stopWatch:
		}
	}()
	go func() {
		var buf [1]byte
		_, err := conn.Read(buf[:])
		if err != nil {
			cancel()
		}
	}()

	result, err := handler(ctx, hello.ControlAction, hello.ControlPayload)
	if err != nil {
		resp := s.currentWelcome(false, err.Error())
		var ce *ControlError
		if errors.As(err, &ce) {
			resp.Code = ce.Code
			resp.ControlResult = ce.Payload
		}
		_ = writeControlJSON(conn, &shuttingDown, FrameWelcome, resp)
		return
	}
	resp := s.currentWelcome(true, "")
	resp.ControlResult = result
	_ = writeControlJSON(conn, &shuttingDown, FrameWelcome, resp)
}

func (s *Server) handleSubscribe(conn net.Conn, hello HelloRequest) {
	defer conn.Close()
	select {
	case <-s.shutdownCh:
		_ = conn.SetWriteDeadline(time.Now().Add(controlShutdownWriteTimeout))
		_ = WriteJSONFrame(conn, FrameWelcome, s.currentWelcome(false, "Dodo daemon is shutting down"))
		return
	default:
	}
	s.firstAttachOnce.Do(func() { close(s.firstAttachCh) })

	s.stateMu.RLock()
	handler := s.subscribeHandler
	s.stateMu.RUnlock()
	if handler == nil {
		resp := s.currentWelcome(false, "daemon does not support mux event streaming")
		resp.Code = CodeControlUnsupported
		_ = writeControlJSON(conn, nil, FrameWelcome, resp)
		return
	}

	_ = conn.SetReadDeadline(time.Time{})
	ctx, cancel := context.WithCancel(WithControlPeerPID(context.Background(), connPeerPID(conn)))
	defer cancel()

	var shuttingDown atomic.Bool
	stopWatch := make(chan struct{})
	defer close(stopWatch)
	go func() {
		select {
		case <-s.shutdownCh:
			shuttingDown.Store(true)
			cancel()
			_ = conn.SetDeadline(time.Now())
		case <-stopWatch:
		}
	}()
	go func() {
		var buf [1]byte
		_, err := conn.Read(buf[:])
		if err != nil {
			cancel()
		}
	}()

	var writeMu sync.Mutex
	sentWelcome := false
	ensureWelcome := func() error {
		writeMu.Lock()
		defer writeMu.Unlock()
		if sentWelcome {
			return nil
		}
		sentWelcome = true
		return writeControlJSON(conn, &shuttingDown, FrameWelcome, s.currentWelcome(true, ""))
	}
	emit := func(raw json.RawMessage) error {
		if err := ensureWelcome(); err != nil {
			return err
		}
		if len(raw) == 0 {
			return nil
		}
		writeMu.Lock()
		defer writeMu.Unlock()
		return writeControlFrame(conn, &shuttingDown, FrameEvent, raw)
	}

	wasWelcomeSent := func() bool {
		writeMu.Lock()
		defer writeMu.Unlock()
		return sentWelcome
	}

	// Send Welcome immediately after validation when handler emits or finishes cleanly,
	// or allow handler to return an upfront validation error before Welcome is sent.
	err := handler(ctx, hello.ControlPayload, emit)
	if err != nil && !wasWelcomeSent() {
		resp := s.currentWelcome(false, err.Error())
		var ce *ControlError
		if errors.As(err, &ce) {
			resp.Code = ce.Code
			resp.ControlResult = ce.Payload
		}
		writeMu.Lock()
		_ = writeControlJSON(conn, &shuttingDown, FrameWelcome, resp)
		writeMu.Unlock()
		return
	}
	if !wasWelcomeSent() {
		_ = ensureWelcome()
	}
	writeMu.Lock()
	_ = writeControlJSON(conn, &shuttingDown, FrameDetach, DetachPayload{Reason: DetachShutdown})
	writeMu.Unlock()
}

func (s *Server) handleAttach(conn net.Conn, hello HelloRequest) {
	select {
	case <-s.shutdownCh:
		_ = WriteJSONFrame(conn, FrameWelcome, s.currentWelcome(false, "Dodo daemon is shutting down"))
		_ = conn.Close()
		return
	default:
	}
	_ = conn.SetReadDeadline(time.Time{})
	// Send Welcome BEFORE Screen.Init so the client enters raw mode and starts
	// proxying terminal capability probe replies back to tcell.
	if err := WriteJSONFrame(conn, FrameWelcome, s.currentWelcome(true, "")); err != nil {
		_ = conn.Close()
		return
	}
	rt := NewRemoteTty(conn, tty.WindowSize{
		Width:       hello.Width,
		Height:      hello.Height,
		PixelWidth:  hello.PixelWidth,
		PixelHeight: hello.PixelHeight,
	})
	clientEnv := FilterClientEnv(hello.Env)
	_ = rt.SetWriteDeadline(time.Now().Add(3 * time.Second))
	screen, colorTTY, err := InitRemoteScreen(rt, clientEnv)
	_ = rt.SetWriteDeadline(time.Time{})
	if err != nil {
		rt.SetDetachNotice(DetachError, "failed to initialize terminal screen: "+err.Error(), 1)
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
		TargetDir:     CanonicalPath(hello.TargetDir),
		TargetFile:    CanonicalPath(hello.TargetFile),
		WorkspaceMode: NormalizeWorkspaceMode(hello.WorkspaceMode),
		ClientEnv:     clientEnv,
		IconCaps:      DetectClientIconCapabilities(clientEnv),
		ToolEnv:       FilterToolEnv(hello.ToolEnv),
		Multiplexer:   string(clipboard.ParseMultiplexer(hello.Multiplexer)),
		Term:          hello.Env["TERM"],
		ColorFGBG:     hello.Env["COLORFGBG"],
		NoColor:       hello.Env["NO_COLOR"] != "",
		SSH:           hello.Env["SSH_CONNECTION"] != "" || hello.Env["SSH_TTY"] != "" || hello.Env["SSH_CLIENT"] != "",
	}
	select {
	case s.attachCh <- ac:
		s.firstAttachOnce.Do(func() { close(s.firstAttachCh) })
	case <-s.shutdownCh:
		rt.SetDetachNotice(DetachShutdown, "Dodo daemon is shutting down", 0)
		_ = rt.SetWriteDeadline(time.Now().Add(300 * time.Millisecond))
		screen.Fini()
	case <-rt.Disconnected():
		_ = rt.SetWriteDeadline(time.Now().Add(200 * time.Millisecond))
		screen.Fini()
	}
}
