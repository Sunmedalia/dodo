package termctrl

import (
	"sync"
	"sync/atomic"
	"time"

	"dodo/internal/terminal"
)

const (
	// DefaultDrainBytes bounds each coalesced PTY drain slice so bursty
	// terminal output cannot starve UI input or rendering.
	DefaultDrainBytes = 64 * 1024

	// DrainBudgetBytes bounds how much PTY output is fed into a single
	// terminal VT per frame or background drain slice so heavy output bursts
	// cannot starve UI rendering or lock other consumers out of tab.VTMu.
	DrainBudgetBytes = 64 * 1024

	// MaxFlushChunks caps on-demand synchronous drains (for mux capture /
	// wait / info) at 1 MiB per call.
	MaxFlushChunks = 16

	// MaxRPCPreReadDrainBatches bounds synchronous RPC pre-read draining
	// (2 * 64 KiB = 128 KiB max per pane) so high-throughput PTY floods cannot
	// starve WorkspaceManager.mu or stutter TUI rendering.
	MaxRPCPreReadDrainBatches = 2

	// MaxStartupPendingInputs bounds queued startup keystrokes/pastes while a
	// terminal session is launching asynchronously.
	MaxStartupPendingInputs = 128

	// MaxStartupPendingBytes bounds total buffered startup input bytes (1 MiB).
	MaxStartupPendingBytes = 1 << 20
)

// StartupInput buffers a single key or paste event received while an
// interactive terminal session is still starting.
type StartupInput struct {
	Key   terminal.Key
	Paste string
}

// Send delivers the buffered startup input to s.
func (i StartupInput) Send(s *terminal.Session) {
	SendStartupInput(s, i.Key, i.Paste)
}

// SendStartupInput forwards a paste (if non-empty) or key event to s.
func SendStartupInput(s *terminal.Session, key terminal.Key, paste string) {
	if s == nil {
		return
	}
	if paste != "" {
		s.Paste(paste)
	} else {
		s.Key(key)
	}
}

// DrainSessionOutputLocked consumes up to maxBytes of buffered PTY output from
// sess and feeds it into sess.VT. When DEC ?2026 synchronized output is active
// and additional chunks are already buffered, it drains up to 8 bounded chunks
// so large atomic TUI redraws finish their ?2026l end marker in one pass.
// The caller MUST hold the owning tab's VTMu.
func DrainSessionOutputLocked(sess *terminal.Session, maxBytes int) (drained int, more bool) {
	if sess == nil {
		return 0, false
	}
	if maxBytes <= 0 {
		maxBytes = DrainBudgetBytes
	}
	const maxSyncDrainChunks = 8
	for i := 0; i < maxSyncDrainChunks; i++ {
		chunk, hasMore := sess.DrainOutput(maxBytes)
		more = hasMore
		if len(chunk) > 0 {
			sess.Feed(chunk)
			drained += len(chunk)
		}
		if !more || len(chunk) == 0 {
			break
		}
		if syncActive, _ := sess.SyncOutputState(); !syncActive {
			break
		}
	}
	return drained, more
}

// FlushSessionOutputLocked drains pending PTY output up to maxChunks * chunkBytes
// into sess.VT. The caller MUST hold the owning tab's VTMu.
func FlushSessionOutputLocked(sess *terminal.Session, chunkBytes, maxChunks int) (total int, more bool) {
	if sess == nil || !sess.HasPendingOutput() {
		return 0, false
	}
	if chunkBytes <= 0 {
		chunkBytes = DrainBudgetBytes
	}
	if maxChunks <= 0 {
		maxChunks = MaxFlushChunks
	}
	for i := 0; i < maxChunks; i++ {
		n, m := DrainSessionOutputLocked(sess, chunkBytes)
		total += n
		more = m
		if !m || n == 0 {
			break
		}
	}
	return total, more
}

// Tab represents one live PTY session inside a Terminal pane.
// All mutable fields guarded by VTMu follow strict lock ordering: callers MUST
// never acquire WorkspaceManager.mu (or invoke DrainHost methods that acquire it)
// while holding Tab.VTMu.
type Tab struct {
	ID              int
	Title           string
	CustomTitle     bool
	Dir             string
	VTMu            sync.Mutex
	Session         *terminal.Session
	Exited          bool
	ExitCode        int
	ExitErr         error
	Scroll          int // lines scrolled up into scrollback (0 = live bottom)
	UnreadAlert     atomic.Bool
	startingAt      time.Time // protected by VTMu
	pendingInput    []StartupInput
	pendingBytes    int
	inputOverflow   bool
	clientViewports map[string]clientViewport
	viewportOrder   uint64

	wsID    int
	wsTabID int
	paneID  int
}

// SetScope records the workspace, workspace-tab, and pane IDs owning this tab.
func (t *Tab) SetScope(wsID, wsTabID, paneID int) {
	if t == nil {
		return
	}
	t.wsID = wsID
	t.wsTabID = wsTabID
	t.paneID = paneID
}

// TabScope returns the workspace, workspace-tab, and pane IDs owning this tab.
func (t *Tab) TabScope() (wsID, wsTabID, paneID int) {
	if t == nil {
		return 0, 0, 0
	}
	return t.wsID, t.wsTabID, t.paneID
}

// BeginStartup marks the tab as asynchronously starting at timestamp at.
func (t *Tab) BeginStartup(at time.Time) {
	if t == nil {
		return
	}
	t.VTMu.Lock()
	t.startingAt = at
	t.VTMu.Unlock()
}

// CompleteStartupLocked finalizes an asynchronous startup, either recording
// startErr or attaching sess and replaying any buffered startup inputs in order.
// Caller holds VTMu.
func (t *Tab) CompleteStartupLocked(sess *terminal.Session, startErr error) {
	if t == nil {
		return
	}
	t.startingAt = time.Time{}
	if startErr != nil {
		t.Exited = true
		t.ExitErr = startErr
	} else {
		t.Session = sess
		for _, in := range t.pendingInput {
			in.Send(sess)
		}
	}
	t.pendingInput = nil
	t.pendingBytes = 0
}

// PendingInputLenLocked returns the number of queued startup inputs. Caller holds VTMu.
func (t *Tab) PendingInputLenLocked() int {
	if t == nil {
		return 0
	}
	return len(t.pendingInput)
}

// StartingAtLocked returns zero unless the shell is starting. Caller holds VTMu.
func (t *Tab) StartingAtLocked() time.Time {
	if t == nil {
		return time.Time{}
	}
	return t.startingAt
}

// SendInputLocked preserves ordering across startup. Discard the entire pending
// batch on overflow so Enter cannot submit a partially buffered command.
// Caller holds VTMu. A non-empty paste takes precedence over key.
func (t *Tab) SendInputLocked(key terminal.Key, paste string) bool {
	if t == nil || t.Exited {
		return false
	}
	in := StartupInput{Key: key, Paste: paste}
	if t.Session != nil {
		in.Send(t.Session)
		return true
	}
	if t.startingAt.IsZero() || t.inputOverflow {
		return false
	}
	if len(t.pendingInput) >= MaxStartupPendingInputs || t.pendingBytes+len(paste)+len(key.Text) > MaxStartupPendingBytes {
		t.pendingInput = nil
		t.inputOverflow = true
		return false
	}
	t.pendingBytes += len(paste) + len(key.Text)
	t.pendingInput = append(t.pendingInput, in)
	return true
}

// ActiveSession returns a thread-safe snapshot of the tab's terminal session.
func (t *Tab) ActiveSession() *terminal.Session {
	if t == nil {
		return nil
	}
	t.VTMu.Lock()
	sess := t.Session
	t.VTMu.Unlock()
	return sess
}

// IsExited reports whether the terminal tab's process has exited.
func (t *Tab) IsExited() bool {
	if t == nil {
		return true
	}
	t.VTMu.Lock()
	exited := t.Exited
	t.VTMu.Unlock()
	return exited
}

// ExitStatus returns a thread-safe snapshot of the tab's exit state.
func (t *Tab) ExitStatus() (exited bool, code int, err error) {
	if t == nil {
		return true, 0, nil
	}
	t.VTMu.Lock()
	exited, code, err = t.Exited, t.ExitCode, t.ExitErr
	t.VTMu.Unlock()
	return exited, code, err
}

// SetExited records process exit state under VTMu.
func (t *Tab) SetExited(code int, err error) {
	if t == nil {
		return
	}
	t.VTMu.Lock()
	t.Exited = true
	t.ExitCode = code
	t.ExitErr = err
	t.VTMu.Unlock()
}

// TitleSnapshot returns a thread-safe snapshot of the tab's title and whether
// it is a user-assigned custom title.
func (t *Tab) TitleSnapshot() (title string, custom bool) {
	if t == nil {
		return "", false
	}
	t.VTMu.Lock()
	title, custom = t.Title, t.CustomTitle
	t.VTMu.Unlock()
	return title, custom
}

// SetTitleState updates the tab's title and CustomTitle flag under VTMu.
func (t *Tab) SetTitleState(title string, custom bool) {
	if t == nil {
		return
	}
	t.VTMu.Lock()
	t.Title = title
	t.CustomTitle = custom
	t.VTMu.Unlock()
}

// DrainOutputLocked consumes up to maxBytes of buffered PTY output and feeds it
// into tab.Session.VT. The caller MUST hold tab.VTMu.
func (t *Tab) DrainOutputLocked(maxBytes int) (drained int, more bool) {
	if t == nil {
		return 0, false
	}
	return DrainSessionOutputLocked(t.Session, maxBytes)
}

// FlushOutputLocked drains pending PTY output up to maxChunks * chunkBytes into
// tab.Session.VT. The caller MUST hold tab.VTMu.
func (t *Tab) FlushOutputLocked(chunkBytes, maxChunks int) (total int, more bool) {
	if t == nil {
		return 0, false
	}
	return FlushSessionOutputLocked(t.Session, chunkBytes, maxChunks)
}

// DrainOutput acquires VTMu and drains up to maxBytes of buffered PTY output.
func (t *Tab) DrainOutput(maxBytes int) (drained int, more bool) {
	if t == nil {
		return 0, false
	}
	t.VTMu.Lock()
	drained, more = t.DrainOutputLocked(maxBytes)
	t.VTMu.Unlock()
	return drained, more
}

// FlushOutput acquires VTMu and drains up to maxChunks * chunkBytes of buffered PTY output.
func (t *Tab) FlushOutput(chunkBytes, maxChunks int) (total int, more bool) {
	if t == nil {
		return 0, false
	}
	t.VTMu.Lock()
	total, more = t.FlushOutputLocked(chunkBytes, maxChunks)
	t.VTMu.Unlock()
	return total, more
}

// HasPendingOutput reports whether the tab's live session has unread buffered output.
func (t *Tab) HasPendingOutput() bool {
	sess := t.ActiveSession()
	return sess != nil && sess.HasPendingOutput()
}
