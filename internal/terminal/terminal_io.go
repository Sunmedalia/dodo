package terminal

import (
	"context"
	"errors"
	"io"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"
)

func (s *Session) enqueueOutput(data []byte, onReady func()) {
	notify := false
	s.outMu.Lock()
	for len(s.outBuf) >= maxPendingOutputBytes && !s.outClosed {
		s.outCond.Wait()
	}
	if !s.outClosed {
		s.outBuf = append(s.outBuf, data...)
		if !s.outPending {
			s.outPending = true
			notify = true
		}
	}
	s.outMu.Unlock()
	if notify && onReady != nil {
		onReady()
	}
}

// DrainOutput returns up to maxBytes of coalesced PTY output waiting to be fed
// into the VT emulator, along with whether additional buffered bytes remain.
func (s *Session) DrainOutput(maxBytes int) ([]byte, bool) {
	if s == nil {
		return nil, false
	}
	if maxBytes <= 0 {
		maxBytes = maxPendingOutputBytes
	}
	s.outMu.Lock()
	if len(s.outBuf) == 0 {
		s.outPending = false
		s.outMu.Unlock()
		return nil, false
	}
	var chunk []byte
	var more bool
	if len(s.outBuf) <= maxBytes {
		chunk = s.outBuf
		s.outBuf = nil
		s.outPending = false
	} else {
		cut := findSafeDrainCut(s.outBuf, maxBytes)
		// Hand off the prefix without shifting the entire backlog. Limit its
		// capacity so an append by the consumer cannot overwrite pending data.
		chunk = s.outBuf[:cut:cut]
		s.outBuf = s.outBuf[cut:]
		s.outPending = true
		more = true
	}
	s.outCond.Broadcast()
	s.outMu.Unlock()
	return chunk, more
}

// HasPendingOutput reports whether coalesced PTY output bytes are currently queued.
func (s *Session) HasPendingOutput() bool {
	if s == nil {
		return false
	}
	s.outMu.Lock()
	has := len(s.outBuf) > 0
	s.outMu.Unlock()
	return has
}

func jobCancelled(ctx context.Context) error {
	if ctx != nil {
		return ctx.Err()
	}
	return nil
}

func finishJobErr(job inputJob, err error) {
	if job.result == nil {
		return
	}
	select {
	case job.result <- err:
	default:
	}
}

func (s *Session) runSendLoop(w io.Writer) {
	defer close(s.sendDone)
	for {
		select {
		case <-s.sendStop:
			return
		case <-s.done:
			return
		case job := <-s.sendCh:
			if err := jobCancelled(job.ctx); err != nil {
				finishJobErr(job, err)
				continue
			}
			if !job.allowed() {
				continue
			}
			ok, written, ctxErr := s.writeChunkedCtx(job.ctx, w, job.payload)
			if !ok {
				return
			}
			if ctxErr != nil {
				if job.bracketedPaste && written > 0 {
					if !s.writeChunked(w, []byte(ansi.BracketedPasteEnd)) {
						return
					}
				}
				finishJobErr(job, ctxErr)
				continue
			}
			if job.submit {
				if job.submitDelay > 0 {
					var ctxDone <-chan struct{}
					if job.ctx != nil {
						ctxDone = job.ctx.Done()
					}
					timer := time.NewTimer(job.submitDelay)
					select {
					case <-s.sendStop:
						timer.Stop()
						return
					case <-s.done:
						timer.Stop()
						return
					case <-ctxDone:
						timer.Stop()
						finishJobErr(job, job.ctx.Err())
						continue
					case <-timer.C:
					}
				}
				if err := jobCancelled(job.ctx); err != nil {
					finishJobErr(job, err)
					continue
				}
				if !job.allowed() {
					continue
				}
				ok, _, ctxErr = s.writeChunkedCtx(job.ctx, w, []byte{'\r'})
				if !ok {
					return
				}
				if ctxErr != nil {
					finishJobErr(job, ctxErr)
					continue
				}
				if job.guard != nil {
					s.NoteSubmit()
				}
			}
			finishJobErr(job, nil)
		}
	}
}

func (job inputJob) allowed() bool {
	if job.guard == nil {
		return true
	}
	if err := job.guard(); err != nil {
		finishJobErr(job, err)
		return false
	}
	return true
}

// SubmitGuardedContext checks the target on the input writer before both paste and
// Enter, including after queueing and the submit delay, aborting promptly if
// ctx is cancelled before enqueue, during the submit delay, or between write chunks.
// Never fall back to unbracketed raw input for an automated multi-line prompt.
func (s *Session) SubmitGuardedContext(ctx context.Context, text string, guard func() bool) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if s == nil || guard == nil || !s.BracketedPasteEnabled() {
		return errors.New("guarded submit requires bracketed paste")
	}
	s.promptMu.Lock()
	revision, pending := s.promptRevision, s.promptPending
	s.promptMu.Unlock()
	if pending {
		return ErrPendingInput
	}
	beforePaste := true
	check := func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !s.BracketedPasteEnabled() {
			return errors.New("terminal no longer accepts this input")
		}
		s.promptMu.Lock()
		changed, pendingNow := revision != s.promptRevision, s.promptPending
		s.promptMu.Unlock()
		if changed {
			if pendingNow {
				return ErrPendingInput
			}
			return errors.New("terminal no longer accepts this input")
		}
		if !guard() || !s.BracketedPasteEnabled() {
			return errors.New("terminal no longer accepts this input")
		}
		s.promptMu.Lock()
		defer s.promptMu.Unlock()
		if revision != s.promptRevision {
			if s.promptPending {
				return ErrPendingInput
			}
			return errors.New("terminal no longer accepts this input")
		}
		// Reserve the prompt until Enter is approved. A rejected Enter
		// leaves the paste in the editor, so retries must respect it.
		s.promptPending = beforePaste
		s.promptRevision++
		revision = s.promptRevision
		beforePaste = false
		return nil
	}
	payload := []byte(ansi.BracketedPasteStart + SanitizeInput(text) + ansi.BracketedPasteEnd)
	done := make(chan error, 1)
	if err := s.enqueueJob(inputJob{ctx: ctx, payload: payload, bracketedPaste: true, submit: true, submitDelay: 300 * time.Millisecond, guard: check, result: done}); err != nil {
		return err
	}
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	case <-s.sendDone:
		return errors.New("terminal input closed")
	}
}

func (s *Session) writeChunked(w io.Writer, data []byte) bool {
	ok, _, _ := s.writeChunkedCtx(nil, w, data)
	return ok
}

func (s *Session) writeChunkedCtx(ctx context.Context, w io.Writer, data []byte) (bool, int, error) {
	written := 0
	for len(data) > 0 {
		select {
		case <-s.sendStop:
			return false, written, nil
		case <-s.done:
			return false, written, nil
		default:
		}
		if err := jobCancelled(ctx); err != nil {
			return true, written, err
		}
		n := min(len(data), inputChunkSize)
		nw, err := w.Write(data[:n])
		written += nw
		if err != nil {
			return false, written, nil
		}
		data = data[n:]
	}
	return true, written, nil
}

// enqueuePrompt records accepted input in queue order. A typed Enter is
// already encoded in the payload, unlike a programmatic submit.
func (s *Session) enqueuePrompt(job inputJob, enter bool) error {
	s.promptMu.Lock()
	defer s.promptMu.Unlock()
	if err := s.enqueueJob(job); err != nil {
		return err
	}
	s.promptRevision++
	if enter {
		s.NoteSubmit()
	}
	if enter || job.submit || isCtrlCKey(job.payload) {
		s.promptPending = false
	} else if !isEscapeKey(job.payload) {
		s.promptPending = true
	}
	return nil
}

func (s *Session) enqueueJob(job inputJob) error {
	if s == nil {
		return errors.New("terminal session is unavailable")
	}
	if err := jobCancelled(job.ctx); err != nil {
		return err
	}
	select {
	case <-s.sendStop:
		return errors.New("terminal session is closed")
	case <-s.done:
		return errors.New("terminal session has exited")
	case <-s.sendDone:
		return errors.New("terminal input stream is closed")
	default:
	}
	select {
	case <-s.sendStop:
		return errors.New("terminal session is closed")
	case <-s.done:
		return errors.New("terminal session has exited")
	case <-s.sendDone:
		return errors.New("terminal input stream is closed")
	case s.sendCh <- job:
		if isInterruptInput(job.payload) {
			s.lastInterruptUnixNano.Store(time.Now().UnixNano())
			s.lastSubmitUnixNano.Store(0)
			s.NoteInteraction()
		}
		if job.submit && job.guard == nil {
			s.NoteSubmit()
		}
		return nil
	default:
		return errors.New("terminal input queue is full")
	}
}

// SendLiteral enqueues raw typed text directly to the PTY without bracketed
// paste wrapping or newline trimming. Interactive keystrokes and non-paste
// send-keys literal segments use this path so applications with DEC ?2004
// enabled (such as Pi, Claude Code, and modern shells) process typed
// characters as regular keyboard input rather than pasted blobs.
func (s *Session) SendLiteral(text string) error {
	if s == nil {
		return errors.New("terminal session is unavailable")
	}
	if text == "" {
		return nil
	}
	enter := strings.HasSuffix(text, "\r") || strings.HasSuffix(text, "\n")
	if !enter {
		s.NoteInteraction()
	}
	return s.enqueuePrompt(inputJob{payload: []byte(text)}, enter)
}

// SendInput safely delivers text to the running PTY without blocking the UI
// event loop. When bracketed paste is active on the terminal (as in TUI coding
// agents and modern shells), multi-line content is wrapped in \x1b[200~..\x1b[201~
// so it lands in the input box without premature Enter submission.
func (s *Session) SendInput(text string, opts InputOptions) error {
	if s == nil {
		return errors.New("terminal session is unavailable")
	}
	select {
	case <-s.sendStop:
		return errors.New("terminal session is closed")
	case <-s.done:
		return errors.New("terminal session has exited")
	case <-s.sendDone:
		return errors.New("terminal input stream is closed")
	default:
	}

	useBracketed := s.BracketedPasteEnabled()
	if opts.BracketedPaste != nil {
		useBracketed = *opts.BracketedPaste
	}

	if opts.Sanitize {
		text = SanitizeInput(text)
	} else {
		text = strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
		if useBracketed {
			text = stripBracketedPasteMarkers(text)
		}
	}
	if opts.Submit {
		text = strings.TrimRight(text, "\n")
	} else if !useBracketed {
		// Prevent trailing newlines from executing a command in a non-bracketed shell.
		text = strings.TrimRight(text, "\n")
		if !opts.AllowUnbracketedMultiline && strings.Contains(text, "\n") {
			return ErrUnbracketedMultiline
		}
	}
	if text == "" && !opts.Submit {
		return errors.New("nothing to send after sanitizing input")
	}

	var payload []byte
	if text != "" {
		if useBracketed {
			payload = make([]byte, 0, len(ansi.BracketedPasteStart)+len(text)+len(ansi.BracketedPasteEnd))
			payload = append(payload, ansi.BracketedPasteStart...)
			payload = append(payload, text...)
			payload = append(payload, ansi.BracketedPasteEnd...)
		} else {
			payload = []byte(text)
		}
	}

	delay := opts.SubmitDelay
	if opts.Submit && useBracketed && delay == 0 {
		delay = defaultSubmitDelay
	}

	if !opts.Submit {
		s.NoteInteraction()
	}
	return s.enqueuePrompt(inputJob{
		payload:     payload,
		submit:      opts.Submit,
		submitDelay: delay,
	}, false)
}
