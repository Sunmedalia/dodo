package runtime

import (
	"context"
	"time"

	"dodo/internal/term/tty"
	"dodo/internal/ui/render"
	"github.com/gdamore/tcell/v3"
)

// Msg is any message dispatched to Model.Update.
type Msg any

// KeyMsg wraps a terminal key press event.
type KeyMsg struct {
	*tcell.EventKey
}

// MouseMsg wraps a terminal mouse event.
type MouseMsg struct {
	*tcell.EventMouse
}

// PasteMsg delivers the aggregated text of a bracketed paste sequence.
type PasteMsg struct {
	Text string
}

// PasteOverflowMsg notifies the UI when an oversized or overflowed paste burst
// is aborted rather than forwarded truncated, or when queued key input overflows.
type PasteOverflowMsg struct {
	Bytes        int
	InputDropped bool
}

// ResizeMsg reports the new terminal viewport dimensions in cells.
type ResizeMsg struct {
	Width  int
	Height int
}

// FocusMsg reports terminal window focus gain/loss.
type FocusMsg struct {
	Focused bool
}

// MouseCaptureMsg asks the MVU runtime host to enable or disable mouse tracking
// on the active terminal screen at runtime.
type MouseCaptureMsg struct {
	Enabled bool
}

// ColorSchemeMsg reports a live dark/light terminal color scheme update
// (e.g. DEC Mode 2031) and/or probed OSC 10/11 default terminal colors.
type ColorSchemeMsg struct {
	Dark      bool
	Colors    tty.DefaultColors
	HasColors bool
	Scheme    tty.ColorScheme
}

// FrameTickMsg delivers a timer tick timestamp.
type FrameTickMsg struct {
	Now time.Time
}

// QuitMsg requests graceful termination of the MVU runtime loop.
type QuitMsg struct {
	Reason string
}

// ErrMsg wraps an asynchronous command or subscription error.
type ErrMsg struct {
	Err error
}

// Error implements the error interface for ErrMsg.
func (e ErrMsg) Error() string {
	if e.Err == nil {
		return ""
	}
	return e.Err.Error()
}

// Unwrap returns the underlying error.
func (e ErrMsg) Unwrap() error {
	return e.Err
}

// Cmd represents an asynchronous side effect executed off the UI goroutine.
// Returning nil emits no message.
type Cmd func(ctx context.Context) Msg

// BatchMsg carries a set of commands to execute concurrently.
type BatchMsg []Cmd

// SequenceMsg carries a list of commands to execute strictly one after another.
type SequenceMsg []Cmd

// Batch combines multiple commands for concurrent execution. Nil commands are ignored.
func Batch(cmds ...Cmd) Cmd {
	var nonNil []Cmd
	for _, c := range cmds {
		if c != nil {
			nonNil = append(nonNil, c)
		}
	}
	switch len(nonNil) {
	case 0:
		return nil
	case 1:
		return nonNil[0]
	default:
		return func(context.Context) Msg {
			return BatchMsg(nonNil)
		}
	}
}

// Sequence combines multiple commands for strict sequential execution. Nil commands are ignored.
func Sequence(cmds ...Cmd) Cmd {
	var nonNil []Cmd
	for _, c := range cmds {
		if c != nil {
			nonNil = append(nonNil, c)
		}
	}
	switch len(nonNil) {
	case 0:
		return nil
	case 1:
		return nonNil[0]
	default:
		return func(context.Context) Msg {
			return SequenceMsg(nonNil)
		}
	}
}

// After returns a Cmd that waits d (or until ctx is canceled) and emits fn(now).
func After(d time.Duration, fn func(time.Time) Msg) Cmd {
	if fn == nil {
		return nil
	}
	return func(ctx context.Context) Msg {
		if d <= 0 {
			if ctx.Err() != nil {
				return nil
			}
			return fn(time.Now())
		}
		timer := time.NewTimer(d)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return nil
		case now := <-timer.C:
			return fn(now)
		}
	}
}

// Quit returns a Cmd that emits QuitMsg{Reason: reason}.
func Quit(reason string) Cmd {
	return func(context.Context) Msg {
		return QuitMsg{Reason: reason}
	}
}

// SubFunc is a managed long-lived background subscription.
// Implementations must return promptly when ctx is canceled.
type SubFunc func(ctx context.Context, send func(Msg))

// SubSet maps stable subscription keys to their active SubFunc.
type SubSet map[string]SubFunc

// Model is the core 4-method MVU contract executed exclusively on the UI goroutine.
type Model interface {
	Init() Cmd
	Update(Msg) (Model, Cmd)
	View(*render.Canvas, *render.HitMap)
	Subs() SubSet
}
