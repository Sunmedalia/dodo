package clientapp

import (
	"context"
	"fmt"
	"strings"
	"time"

	"dodo/internal/appport"
	"github.com/gdamore/tcell/v3"
)

// ExitReason reports why App.Run terminated so callers (dodo / dodo-tui) can
// distinguish clean client detach from explicit backend daemon shutdown.
type ExitReason string

const (
	ExitNone            ExitReason = ""
	ExitDetach          ExitReason = "detach"           // Client detached; headless backend keeps running
	ExitShutdown        ExitReason = "shutdown"         // User explicitly stopped backend daemon & quit
	ExitSignal          ExitReason = "signal"           // Process context cancelled (SIGINT / SIGTERM)
	ExitScreenClosed    ExitReason = "screen_closed"    // Terminal screen event channel closed
	ExitConnectionError ExitReason = "connection_error" // Initial connection failed
)

func normalizeModeLabel(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "structured"
	}
	return s
}

// formatReconnectError normalizes transport/RPC errors into a concise single-line
// diagnostic suitable for the connection banner and footer bar.
func formatReconnectError(err error) string {
	if err == nil {
		return ""
	}
	msg := strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(err.Error(), "\r\n", " "), "\n", " "))
	for strings.Contains(msg, "  ") {
		msg = strings.ReplaceAll(msg, "  ", " ")
	}
	return msg
}

func formatRetryDelay(d time.Duration) string {
	if d <= 0 {
		return "now"
	}
	if d < time.Second {
		return fmt.Sprintf("%dms", max(1, int(d.Milliseconds())))
	}
	secs := d.Seconds()
	if secs == float64(int(secs)) {
		return fmt.Sprintf("%ds", int(secs))
	}
	return fmt.Sprintf("%.1fs", secs)
}

func statusModeAndConnBadge(modeLabel string, cs ConnectionStatus, th Theme, compact bool) (string, tcell.Style) {
	if compact {
		return connectionBadge(cs, th)
	}
	mode := normalizeModeLabel(modeLabel)
	switch cs.State {
	case ConnReconnecting:
		if cs.RetryAttempt > 0 {
			if cs.MaxAttempts > 0 {
				return fmt.Sprintf(" [%s] ◐ reconnecting #%d/%d ", mode, cs.RetryAttempt, cs.MaxAttempts), th.ConnReconnecting
			}
			return fmt.Sprintf(" [%s] ◐ reconnecting #%d ", mode, cs.RetryAttempt), th.ConnReconnecting
		}
		return fmt.Sprintf(" [%s] ◐ reconnecting ", mode), th.ConnReconnecting
	case ConnDisconnected:
		return fmt.Sprintf(" [%s] ○ disconnected ", mode), th.ConnDisconnected
	default:
		return fmt.Sprintf(" [%s] ● connected ", mode), th.ConnConnected
	}
}

func footerConnPill(modeLabel string, cs ConnectionStatus, th Theme) (string, tcell.Style) {
	mode := normalizeModeLabel(modeLabel)
	switch cs.State {
	case ConnReconnecting:
		if cs.RetryAttempt > 0 {
			return fmt.Sprintf(" %s ◐#%d ", mode, cs.RetryAttempt), th.ConnReconnecting
		}
		return fmt.Sprintf(" %s ◐ ", mode), th.ConnReconnecting
	case ConnDisconnected:
		return fmt.Sprintf(" %s ○ ", mode), th.ConnDisconnected
	default:
		return fmt.Sprintf(" %s ● ", mode), th.ConnConnected
	}
}

// ExitReason returns the thread-safe reason App.Run exited (or ExitNone while running).
func (a *App) ExitReason() ExitReason {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.exitReason
}

// ModeLabel returns the configured structured client/backend mode badge label.
func (a *App) ModeLabel() string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return normalizeModeLabel(a.view.ModeLabel)
}

// RequestDetach cleanly detaches this structured frontend client while leaving
// the connected headless backend daemon running in the background.
func (a *App) RequestDetach() {
	a.requestExit(ExitDetach)
}

// ShutdownDaemon requests a clean shutdown of the connected headless backend
// daemon. If the backend refuses shutdown (for example, due to active agents or
// terminals when force=false) or returns an error, the client stays attached
// and reports the error in the status bar instead of exiting.
func (a *App) ShutdownDaemon(ctx context.Context, force bool) error {
	a.mu.RLock()
	fn := a.onShutdownDaemon
	a.mu.RUnlock()
	if fn == nil {
		msg := "Backend shutdown unavailable from this client; press Ctrl+Q to detach or run 'dodo mux stop'"
		a.mu.Lock()
		a.status.setToast(&a.view, msg)
		a.mu.Unlock()
		return appport.NewError(appport.CodeUnavailable, msg)
	}
	callCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	if err := fn(callCtx, force); err != nil {
		clean := formatReconnectError(err)
		hint := clean
		if !force {
			hint = clean + " (type 'force' to force-stop or Ctrl+Q to detach)"
		}
		a.mu.Lock()
		a.status.lastErr = clean
		a.status.setToast(&a.view, "Shutdown failed: "+hint)
		a.mu.Unlock()
		return err
	}
	a.mu.Lock()
	a.status.lastErr = ""
	a.status.setToast(&a.view, "Backend daemon stopped")
	a.mu.Unlock()
	a.requestExit(ExitShutdown)
	return nil
}

func (a *App) requestExit(reason ExitReason) {
	a.mu.Lock()
	if reason != ExitNone {
		a.exitReason = reason
		a.view.ExitReason = reason
	}
	ch := a.quitCh
	a.mu.Unlock()
	if ch != nil {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

func (a *App) setExitReasonIfUnset(reason ExitReason) {
	if reason == ExitNone {
		return
	}
	a.mu.Lock()
	if a.exitReason == ExitNone {
		a.exitReason = reason
		a.view.ExitReason = reason
	}
	a.mu.Unlock()
}
