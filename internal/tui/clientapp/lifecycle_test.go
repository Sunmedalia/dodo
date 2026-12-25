package clientapp

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"dodo/internal/appport"
	"github.com/gdamore/tcell/v3"
)

func TestClientAppDetachVsShutdownLifecycleSemantics(t *testing.T) {
	t.Run("ctrl_q_and_alt_q_detach_without_stopping_backend", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			ev   *tcell.EventKey
		}{
			{"ctrl_q", tcell.NewEventKey(tcell.KeyCtrlQ, "", tcell.ModCtrl)},
			{"alt_q", tcell.NewEventKey(tcell.KeyRune, "q", tcell.ModAlt)},
		} {
			t.Run(tc.name, func(t *testing.T) {
				svc := newFlakyReconnectService()
				client := svc.client()
				client.Queries = svc
				client.Events = svc

				var shutdownCalled atomic.Int32
				scr := newMockScreen(t, 120, 24)
				app := New(Options{
					ClientID:  "detach-test",
					ModeLabel: "structured/headless",
					Client:    client,
					Screen:    scr,
					OnShutdownDaemon: func(context.Context, bool) error {
						shutdownCalled.Add(1)
						return nil
					},
				})

				done := make(chan error, 1)
				go func() { done <- app.Run(context.Background()) }()

				waitForCondition(t, 2*time.Second, "connected", func() bool {
					return app.ConnectionStatus().State == ConnConnected
				})

				scr.EventQ() <- tc.ev
				select {
				case err := <-done:
					if err != nil {
						t.Fatalf("Run returned error on detach: %v", err)
					}
				case <-time.After(2 * time.Second):
					t.Fatal("Run did not exit after detach key")
				}

				if app.ExitReason() != ExitDetach || app.ViewState().ExitReason != ExitDetach {
					t.Fatalf("ExitReason = %q, want %q", app.ExitReason(), ExitDetach)
				}
				if shutdownCalled.Load() != 0 {
					t.Fatalf("detach must never stop backend daemon, got %d shutdown calls", shutdownCalled.Load())
				}
			})
		}
	})

	t.Run("palette_detach_and_shutdown_prompt_refusal_then_force", func(t *testing.T) {
		svc := newFlakyReconnectService()
		client := svc.client()
		client.Queries = svc
		client.Events = svc

		var forceCalls []bool
		scr := newMockScreen(t, 120, 26)
		app := New(Options{
			ClientID:  "shutdown-test",
			ModeLabel: "structured/headless",
			Client:    client,
			Screen:    scr,
			OnShutdownDaemon: func(_ context.Context, force bool) error {
				forceCalls = append(forceCalls, force)
				if !force {
					return errors.New("daemon has active agents or terminals")
				}
				return nil
			},
		})

		done := make(chan error, 1)
		go func() { done <- app.Run(context.Background()) }()

		waitForCondition(t, 2*time.Second, "connected", func() bool {
			return app.ConnectionStatus().State == ConnConnected
		})

		// Open palette, select "Shutdown Daemon & Quit...", submit "yes" -> refused -> stays attached!
		scr.EventQ() <- tcell.NewEventKey(tcell.KeyCtrlP, "", tcell.ModCtrl)
		for _, r := range "shutdown daemon" {
			scr.EventQ() <- tcell.NewEventKey(tcell.KeyRune, string(r), tcell.ModNone)
		}
		scr.EventQ() <- tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone)
		waitForCondition(t, 2*time.Second, "shutdown prompt opened", func() bool {
			vs := app.ViewState()
			return vs.Overlay == OverlayPrompt && vs.PromptAction == "shutdown_daemon"
		})
		for _, r := range "yes" {
			scr.EventQ() <- tcell.NewEventKey(tcell.KeyRune, string(r), tcell.ModNone)
		}
		scr.EventQ() <- tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone)

		waitForCondition(t, 2*time.Second, "shutdown refusal notice rendered", func() bool {
			return strings.Contains(app.ViewState().StatusNotice, "Shutdown failed:") &&
				strings.Contains(app.ViewState().StatusNotice, "force")
		})
		if app.ExitReason() != ExitNone {
			t.Fatalf("client must remain attached on shutdown refusal, got ExitReason=%q", app.ExitReason())
		}

		// Now re-open prompt and submit "force" -> backend stops cleanly -> client exits with ExitShutdown.
		app.overlay.OpenPrompt(120, "shutdown_daemon", "Shutdown Backend Daemon", promptBinding{})
		for _, r := range "force" {
			scr.EventQ() <- tcell.NewEventKey(tcell.KeyRune, string(r), tcell.ModNone)
		}
		scr.EventQ() <- tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone)

		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("Run returned error on forced shutdown: %v", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("Run did not exit after forced backend shutdown")
		}
		if app.ExitReason() != ExitShutdown {
			t.Fatalf("ExitReason = %q, want %q", app.ExitReason(), ExitShutdown)
		}
		if len(forceCalls) != 2 || forceCalls[0] || !forceCalls[1] {
			t.Fatalf("unexpected OnShutdownDaemon calls: %v, want [false true]", forceCalls)
		}
	})

	t.Run("palette_detach_exits_cleanly", func(t *testing.T) {
		svc := newFlakyReconnectService()
		client := svc.client()
		client.Queries = svc

		scr := newMockScreen(t, 120, 24)
		app := New(Options{ClientID: "pal-detach", Client: client, Screen: scr})

		done := make(chan error, 1)
		go func() { done <- app.Run(context.Background()) }()
		waitForCondition(t, 2*time.Second, "connected", func() bool {
			return app.ConnectionStatus().State == ConnConnected
		})

		scr.EventQ() <- tcell.NewEventKey(tcell.KeyCtrlP, "", tcell.ModCtrl)
		for _, r := range "detach client" {
			scr.EventQ() <- tcell.NewEventKey(tcell.KeyRune, string(r), tcell.ModNone)
		}
		scr.EventQ() <- tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone)

		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("Run returned error: %v", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("Run did not exit after palette detach")
		}
		if app.ExitReason() != ExitDetach {
			t.Fatalf("ExitReason = %q, want %q", app.ExitReason(), ExitDetach)
		}
	})

	t.Run("shutdown_unavailable_and_context_signal_and_initial_error", func(t *testing.T) {
		svc := newFlakyReconnectService()
		client := svc.client()
		client.Queries = svc

		app := New(Options{ClientID: "no-sd", Client: client, Screen: newMockScreen(t, 100, 24)})
		if err := app.ShutdownDaemon(context.Background(), false); appport.CodeOf(err) != appport.CodeUnavailable {
			t.Fatalf("ShutdownDaemon with nil callback = %v, want CodeUnavailable", err)
		}
		if app.ExitReason() != ExitNone || !strings.Contains(app.ViewState().StatusNotice, "Ctrl+Q") {
			t.Fatalf("unexpected state after nil shutdown callback: reason=%q notice=%q", app.ExitReason(), app.ViewState().StatusNotice)
		}

		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { done <- app.Run(ctx) }()
		waitForCondition(t, 2*time.Second, "connected", func() bool {
			return app.ConnectionStatus().State == ConnConnected
		})
		cancel()
		if err := <-done; err != nil {
			t.Fatalf("Run on cancel returned %v", err)
		}
		if app.ExitReason() != ExitSignal {
			t.Fatalf("ExitReason on ctx cancel = %q, want %q", app.ExitReason(), ExitSignal)
		}

		// Initial refresh failure sets ExitConnectionError and preserves error wrapping.
		svcFail := newFlakyReconnectService()
		svcFail.failListLeft = 5
		cFail := svcFail.client()
		cFail.Queries = svcFail
		appFail := New(Options{ClientID: "init-fail", Client: cFail, Screen: newMockScreen(t, 100, 24)})
		err := appFail.Run(context.Background())
		if err == nil || appport.CodeOf(err) != appport.CodeUnavailable || appFail.ExitReason() != ExitConnectionError {
			t.Fatalf("initial failure = (err=%v, code=%q, reason=%q)", err, appport.CodeOf(err), appFail.ExitReason())
		}
	})
}

func TestClientAppStatusBarModeBadgeAndReconnectErrorReporting(t *testing.T) {
	ctx := context.Background()
	svc := newFlakyReconnectService()
	client := svc.client()
	client.Queries = svc
	client.Events = svc

	scr := newMockScreen(t, 130, 24)
	app := New(Options{
		ClientID:             "badge-tui",
		ModeLabel:            "structured/headless",
		Client:               client,
		Screen:               scr,
		ReconnectBaseDelay:   10 * time.Millisecond,
		ReconnectMaxDelay:    40 * time.Millisecond,
		MaxReconnectAttempts: 2,
	})
	if err := app.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	app.Draw()
	connectedDump := screenDump(scr)
	if !strings.Contains(connectedDump, "[structured/headless] ● connected") {
		t.Fatalf("expected header mode+connection badge in connected state:\n%s", connectedDump)
	}
	if !strings.Contains(connectedDump, "structured/headless ●") {
		t.Fatalf("expected footer mode+connection pill in connected state:\n%s", connectedDump)
	}
	if !strings.Contains(connectedDump, "Ctrl+Q:detach") {
		t.Fatalf("expected Ctrl+Q:detach hint in footer:\n%s", connectedDump)
	}

	// Simulate reconnecting state with multi-line error and retry countdown.
	app.reconnect.setStatusWithRetry(ConnReconnecting, 1, 250*time.Millisecond, formatReconnectError(errors.New("dial socket:\nconnection refused")))
	app.Draw()
	reconnDump := screenDump(scr)
	if !strings.Contains(reconnDump, "[structured/headless] ◐ reconnecting #1/2") {
		t.Fatalf("expected reconnecting #1/2 badge:\n%s", reconnDump)
	}
	if !strings.Contains(reconnDump, "retry in 250ms") || !strings.Contains(reconnDump, "dial socket: connection refused") {
		t.Fatalf("expected sanitized reconnect error and retry countdown in banner:\n%s", reconnDump)
	}

	// Simulate exhausted retries -> disconnected state with clear retry + detach actions.
	app.reconnect.setStatusWithRetry(ConnDisconnected, 2, 0, "socket closed")
	app.Draw()
	discDump := screenDump(scr)
	if !strings.Contains(discDump, "[structured/headless] ○ disconnected") {
		t.Fatalf("expected disconnected mode badge:\n%s", discDump)
	}
	if !strings.Contains(discDump, "after 2 attempt(s)") || !strings.Contains(discDump, "Ctrl+R:retry") || !strings.Contains(discDump, "Ctrl+Q:detach") {
		t.Fatalf("expected graceful disconnected banner with attempt count and actions:\n%s", discDump)
	}

	// Verify live Run loop updates StatusNotice when maxAttempts is exhausted (does not stay stuck on "Reconnecting...").
	scrLive := newMockScreen(t, 120, 24)
	appLive := New(Options{
		ClientID:             "exhaust-tui",
		ModeLabel:            "structured/ssh",
		Client:               client,
		Screen:               scrLive,
		ReconnectBaseDelay:   5 * time.Millisecond,
		ReconnectMaxDelay:    15 * time.Millisecond,
		MaxReconnectAttempts: 1,
	})
	runCtx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- appLive.Run(runCtx) }()
	waitForCondition(t, 2*time.Second, "live connected", func() bool {
		return appLive.ConnectionStatus().State == ConnConnected
	})
	svc.dropConnection(3, 0, "")
	waitForCondition(t, 2*time.Second, "live disconnected after maxAttempts", func() bool {
		return appLive.ConnectionStatus().State == ConnDisconnected
	})
	vs := appLive.ViewState()
	if !strings.Contains(vs.StatusNotice, "Disconnected after 1 attempt") || !strings.Contains(vs.StatusNotice, "Ctrl+Q:detach") {
		t.Fatalf("expected StatusNotice updated on disconnect, got %q", vs.StatusNotice)
	}
	cancel()
	<-done

	// Narrow screen falls back to compact badge cleanly without panicking or losing state.
	scrNarrow := newMockScreen(t, 40, 12)
	appNarrow := New(Options{ClientID: "narrow", ModeLabel: "structured/headless", Client: client, Screen: scrNarrow})
	if err := appNarrow.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	appNarrow.Draw()
	if !strings.Contains(screenDump(scrNarrow), "● connected") {
		t.Fatalf("expected compact connected badge on narrow screen:\n%s", screenDump(scrNarrow))
	}
}
