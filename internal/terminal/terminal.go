package terminal

import (
	"context"
	"errors"
	"fmt"
	"image/color"
	"io"
	"os"
	"os/exec"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/vt"
)

const (
	defaultSubmitDelay    = 60 * time.Millisecond
	inputChunkSize        = 1024
	defaultScrollbackSize = 10000
	maxPendingOutputBytes = 512 * 1024
	maxOSC52DecodedBytes  = 1024 * 1024
	decModeAltScroll      = ansi.DECMode(1007)
)

// ErrUnbracketedMultiline is returned when SendInput is asked to insert
// multi-line text without submitting into a terminal that has not enabled
// DEC ?2004 bracketed paste mode, unless AllowUnbracketedMultiline is set.
var ErrUnbracketedMultiline = errors.New("target terminal does not have bracketed paste enabled; multi-line input would execute immediately")

// ErrPendingInput is returned by SubmitGuarded when the terminal already has
// unsubmitted prompt input (or received new prompt input before submitting)
// so automated delivery will not overwrite or submit a user's draft.
var ErrPendingInput = errors.New("terminal has pending input; review the terminal before retrying")

// ExitInfo captures a terminal shell's exit code and wait error.
type ExitInfo struct {
	Code int
	Err  error
}

// StartOptions configures a new PTY-backed terminal session.
type StartOptions struct {
	Shell           string
	Args            []string
	Env             []string
	Dir             string
	Width, Height   int
	ScrollbackLines int
	DefaultFG       color.Color
	DefaultBG       color.Color
	Palette         *[16]color.Color
	IsLight         *bool
	// TargetOS identifies the operating system hosting the PTY (e.g. "linux",
	// "darwin", "windows") so OSC 7 working directory paths are parsed using
	// the remote host's path rules. Empty defaults to runtime.GOOS.
	TargetOS string
	// TargetHost optionally names the remote SSH host hosting the PTY so OSC 7
	// URIs carrying that hostname are accepted.
	TargetHost string
	// DisableShellIntegration opts out of zero-config OSC 133 + OSC 7 injection.
	DisableShellIntegration bool
	// DirectProgram means the PTY leader is the command itself, not an idle shell.
	DirectProgram bool
	// OnDataReady is invoked at most once per coalesced output batch when bytes
	// are buffered and waiting for DrainOutput. Mutually exclusive with OnOutput.
	OnDataReady func()
	// OnOutput delivers raw output chunks directly (legacy callback mode).
	OnOutput          func([]byte)
	OnExited          func(ExitInfo)
	OnBell            func()
	OnClipboard       func(string)
	OnCommandFinished func(exitCode int, hasCode bool)
	OnProgress        func(ProgressInfo)
	OnNotification    func(Notification)
}

// InputOptions controls how programmatic text (such as plugin output) is
// delivered to a running PTY session.
type InputOptions struct {
	// BracketedPaste overrides DEC mode ?2004 detection when non-nil.
	// Nil (default) brackets the payload only when the terminal has enabled ?2004.
	BracketedPaste *bool
	// Submit presses Enter (\r) after delivering the text.
	Submit bool
	// SubmitDelay pauses between BracketedPasteEnd and Enter so TUI input boxes
	// finish committing pasted text before receiving submit. Zero uses defaultSubmitDelay.
	SubmitDelay time.Duration
	// Sanitize strips raw ESC sequences and unsafe C0/C1 control characters while
	// keeping tabs, newlines, and valid Unicode text.
	Sanitize bool
	// AllowUnbracketedMultiline permits sending multi-line text when Submit is
	// false and bracketed paste is disabled (only after explicit user confirmation).
	AllowUnbracketedMultiline bool
}

type inputJob struct {
	ctx            context.Context
	guard          func() error
	result         chan error
	payload        []byte
	bracketedPaste bool
	submit         bool
	submitDelay    time.Duration
}

type lockedWriter struct {
	mu *sync.Mutex
	w  io.Writer
}

func (l lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

// Backend abstracts the underlying PTY stream so local PTYs and remote SSH
// server PTYs share the exact same VT emulator and UI session behavior.
type Backend interface {
	io.ReadWriteCloser
	Resize(w, h int) error
	Wait() error
	// Inspect returns foreground process metadata for remote backends; local
	// backends return ok=false and use the local OS process table instead.
	Inspect(shell, title string) (Inspection, bool)
}

// Session owns the PTY and emulator. The UI applies output through Feed or
// DrainOutput, so rendering and emulator mutations stay serialized on the UI loop.
type Session struct {
	directProgram                bool
	VT                           *vt.Emulator
	file                         *os.File
	cmd                          *exec.Cmd
	local                        *localPTY
	backend                      Backend
	done                         chan struct{}
	inputDone                    chan struct{}
	sendCh                       chan inputJob
	sendStop                     chan struct{}
	sendDone                     chan struct{}
	reapDone                     chan struct{}
	once                         sync.Once
	reapOnce                     sync.Once
	writeMu                      sync.Mutex
	fdMu                         sync.RWMutex
	fdClosed                     bool
	closeFGPGID                  int
	closeStart                   time.Time
	closeAlive                   bool
	closeReapSession             bool
	exitSurvivors                map[int]int64
	exitTTYDev                   int64
	outMu                        sync.Mutex
	outCond                      *sync.Cond
	outBuf                       []byte
	outPending                   bool
	outClosed                    bool
	stateMu                      sync.RWMutex
	vtLifeMu                     sync.Mutex
	vtClosed                     bool
	vtParserState                vtGroundTracker
	Width, Height                int
	scrollbackSize               int
	FeedSeq                      uint64
	feedSeqAtomic                atomic.Uint64
	lastOutputUnixNano           atomic.Int64
	lastInterruptUnixNano        atomic.Int64
	lastInteractionUnixNano      atomic.Int64
	lastSubmitUnixNano           atomic.Int64
	lastAutonomousOutputUnixNano atomic.Int64
	progressUpdatedUnixNano      atomic.Int64
	visEscState                  uint8
	autoWindowStartNS            int64
	autoWindowLastNS             int64
	autoWindowBytes              int
	autoWindowChunks             int
	MouseReporting               bool
	MouseSGR                     bool
	BracketedPaste               bool
	AltScreen                    bool
	AltScroll                    bool
	AppCursorKeys                bool
	FocusReporting               bool
	ColorSchemeReporting         bool
	autoWrap                     bool
	SyncOutput                   bool
	syncOutputSince              time.Time
	widePendingWrap              bool
	wideWrapX                    int
	wideWrapY                    int
	wideUTF8Carry                []byte
	cursorHidden                 bool
	cursorStyleSet               bool
	cursorStyle                  vt.CursorStyle
	cursorBlink                  bool
	isLight                      bool
	themePalette                 [16]color.Color
	hasThemePalette              bool
	osc4Override                 [256]bool
	Title                        string
	CWD                          string
	osc7Seen                     bool
	targetOS                     string
	targetHost                   string
	mouseModes                   map[ansi.Mode]bool
	kittyStacks                  [2]kittyStack
	modifyOtherKeys              int
	osc133                       osc133Tracker
	osc99                        osc99Tracker
	progress                     ProgressInfo
	lastClipboardSeq             uint64
	lastClipboardText            string
	lastNotifySeq                uint64
	lastNotifyTitle              string
	lastNotifyBody               string
	onBell                       func()
	onClipboard                  func(string)
	onCommandFinished            func(exitCode int, hasCode bool)
	onProgress                   func(ProgressInfo)
	onNotification               func(Notification)

	// Prompt edits are independent of UI activity and idle hook resets.
	promptMu       sync.Mutex
	promptRevision uint64
	promptPending  bool
}

// Start launches a shell session using the legacy streaming output callback.
func Start(shell, dir string, w, h int, output func([]byte), exited func(error)) (*Session, error) {
	return StartWithOptions(StartOptions{
		Shell:    shell,
		Dir:      dir,
		Width:    w,
		Height:   h,
		OnOutput: output,
		OnExited: func(info ExitInfo) {
			if exited != nil {
				exited(info.Err)
			}
		},
	})
}

// NewPipeSession creates an in-process terminal Session backed by an arbitrary
// io.Writer (no child OS process) for deterministic testing of VT emulation,
// key encoding, bracketed paste, mouse reporting, focus reporting, and OSC 52.
func NewPipeSession(w io.Writer, width, height int, onClipboard func(string)) *Session {
	if width <= 0 {
		width = 80
	}
	if height <= 0 {
		height = 24
	}
	if w == nil {
		w = io.Discard
	}
	done := make(chan struct{})
	pb := &pipeTermBackend{w: w, done: done}
	s := &Session{
		VT:             vt.NewEmulator(width, height),
		backend:        pb,
		done:           done,
		inputDone:      make(chan struct{}),
		sendCh:         make(chan inputJob, 256),
		sendStop:       make(chan struct{}),
		sendDone:       make(chan struct{}),
		reapDone:       make(chan struct{}),
		Width:          width,
		Height:         height,
		scrollbackSize: defaultScrollbackSize,
		AltScroll:      true,
		autoWrap:       true,
		mouseModes:     map[ansi.Mode]bool{},
		onClipboard:    onClipboard,
	}
	s.outCond = sync.NewCond(&s.outMu)
	s.VT.SetScrollbackSize(defaultScrollbackSize)
	s.registerHandlers()
	writer := lockedWriter{mu: &s.writeMu, w: w}
	go func() { defer close(s.inputDone); _, _ = io.Copy(writer, s.VT) }()
	go s.runSendLoop(writer)
	return s
}

type pipeTermBackend struct {
	w         io.Writer
	done      chan struct{}
	closeOnce sync.Once
}

func (b *pipeTermBackend) Read([]byte) (int, error) { return 0, io.EOF }

func (b *pipeTermBackend) Write(p []byte) (int, error) { return b.w.Write(p) }

func (b *pipeTermBackend) Resize(int, int) error { return nil }

func (b *pipeTermBackend) Wait() error { return nil }

func (b *pipeTermBackend) Inspect(string, string) (Inspection, bool) { return Inspection{}, false }

func (b *pipeTermBackend) Close() error {
	b.closeOnce.Do(func() { close(b.done) })
	return nil
}

// StartWithOptions launches a PTY-backed terminal session with full configuration.
func StartWithOptions(opts StartOptions) (*Session, error) {
	w := max(1, opts.Width)
	h := max(1, opts.Height)
	if w > 65535 {
		w = 65535
	}
	if h > 65535 {
		h = 65535
	}
	shell := opts.Shell
	if shell == "" {
		shell = DefaultShell()
	}
	scrollback := opts.ScrollbackLines
	if scrollback <= 0 {
		scrollback = defaultScrollbackSize
	}

	var env []string
	hasPiOSC52 := false
	for _, v := range os.Environ() {
		key, _, _ := strings.Cut(v, "=")
		if strings.EqualFold(key, "TERM") || strings.EqualFold(key, "COLORTERM") || strings.EqualFold(key, "TERM_PROGRAM") {
			continue
		}
		if (opts.DefaultBG != nil || opts.IsLight != nil) && strings.EqualFold(key, "COLORFGBG") {
			continue
		}
		if strings.EqualFold(key, "PI_CLIPBOARD_OSC52") {
			hasPiOSC52 = true
		}
		env = append(env, v)
	}
	env = append(env, "TERM=xterm-256color", "COLORTERM=truecolor", "TERM_PROGRAM=Dodo")
	if opts.IsLight != nil {
		if *opts.IsLight {
			env = append(env, "COLORFGBG=0;15")
		} else {
			env = append(env, "COLORFGBG=15;0")
		}
	} else if opts.DefaultBG != nil {
		if stdColorIsLight(opts.DefaultBG) {
			env = append(env, "COLORFGBG=0;15")
		} else {
			env = append(env, "COLORFGBG=15;0")
		}
	}
	if !hasPiOSC52 {
		// Dodo intercepts child OSC 52 writes and syncs them to the active
		// local/host clipboard (including daemon and web-terminal sessions).
		env = append(env, "PI_CLIPBOARD_OSC52=1")
	}
	for _, kv := range opts.Env {
		if kv != "" && strings.Contains(kv, "=") && !strings.ContainsRune(kv, 0) {
			env = append(env, kv)
		}
	}

	args, env := prepareShellIntegration(shell, opts.Args, env, !opts.DisableShellIntegration)
	rw, f, cmd, local, err := startLocalPTY(shell, args, opts.Dir, env, w, h)
	if err != nil {
		return nil, err
	}
	return startSession(rw, f, cmd, local, nil, opts), nil
}

// StartBackendWithOptions attaches a Session to a custom PTY Backend with full configuration.
func StartBackendWithOptions(b Backend, opts StartOptions) (*Session, error) {
	if b == nil {
		return nil, errors.New("terminal backend is nil")
	}
	return startSession(b, nil, nil, nil, b, opts), nil
}

func startSession(rw io.ReadWriter, f *os.File, cmd *exec.Cmd, local *localPTY, backend Backend, opts StartOptions) *Session {
	w := max(1, opts.Width)
	h := max(1, opts.Height)
	if w > 65535 {
		w = 65535
	}
	if h > 65535 {
		h = 65535
	}
	scrollback := opts.ScrollbackLines
	if scrollback <= 0 {
		scrollback = defaultScrollbackSize
	}

	targetOS := opts.TargetOS
	if targetOS == "" {
		targetOS = runtime.GOOS
	}

	s := &Session{
		directProgram:     opts.DirectProgram,
		VT:                vt.NewEmulator(w, h),
		file:              f,
		cmd:               cmd,
		local:             local,
		backend:           backend,
		done:              make(chan struct{}),
		inputDone:         make(chan struct{}),
		sendCh:            make(chan inputJob, 256),
		sendStop:          make(chan struct{}),
		sendDone:          make(chan struct{}),
		reapDone:          make(chan struct{}),
		Width:             w,
		Height:            h,
		scrollbackSize:    scrollback,
		AltScroll:         true,
		autoWrap:          true,
		CWD:               opts.Dir,
		targetOS:          targetOS,
		targetHost:        opts.TargetHost,
		mouseModes:        map[ansi.Mode]bool{},
		onBell:            opts.OnBell,
		onClipboard:       opts.OnClipboard,
		onCommandFinished: opts.OnCommandFinished,
		onProgress:        opts.OnProgress,
		onNotification:    opts.OnNotification,
	}
	s.outCond = sync.NewCond(&s.outMu)
	s.VT.SetScrollbackSize(scrollback)
	initLight := false
	if opts.IsLight != nil {
		initLight = *opts.IsLight
	} else if opts.DefaultBG != nil {
		initLight = stdColorIsLight(opts.DefaultBG)
	}
	s.isLight = initLight
	if opts.DefaultFG != nil || opts.DefaultBG != nil || opts.Palette != nil {
		s.SetThemeColors(opts.DefaultFG, opts.DefaultBG, opts.Palette, initLight)
	}
	s.registerHandlers()

	writer := lockedWriter{mu: &s.writeMu, w: rw}
	// Replies, mouse reports, and VT responses are emitted by the VT through Read.
	go func() { defer close(s.inputDone); _, _ = io.Copy(writer, s.VT) }()
	go s.runSendLoop(writer)
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		buf := make([]byte, 32768)
		for {
			n, e := rw.Read(buf)
			if n > 0 {
				if opts.OnOutput != nil {
					opts.OnOutput(append([]byte(nil), buf[:n]...))
				} else {
					s.enqueueOutput(buf[:n], opts.OnDataReady)
				}
			}
			if e != nil {
				break
			}
		}
	}()
	go func() {
		var code int
		var waitErr error
		if backend != nil {
			<-readDone
			waitErr = backend.Wait()
			if waitErr != nil {
				var exitErr *exec.ExitError
				if errors.As(waitErr, &exitErr) {
					code = exitErr.ExitCode()
				} else {
					code = -1
				}
			}
		} else {
			code, waitErr = s.waitLocalPTY(readDone)
		}
		close(s.done)
		if opts.OnExited != nil {
			opts.OnExited(ExitInfo{Code: code, Err: waitErr})
		}
	}()
	return s
}

const (
	visStateGround uint8 = iota
	visStateESC
	visStateCSI
	visStateOSC
	visStateOSCESC
	visStateSTString // DCS / SOS / PM / APC terminated by ST (ESC \)
	visStateSTESC
	visStateCharset
)

func (s *Session) Resize(w, h int) error {
	w = max(1, w)
	h = max(1, h)
	if w == s.Width && h == s.Height {
		return nil
	}
	if w > 65535 || h > 65535 {
		return fmt.Errorf("terminal dimensions too large")
	}
	s.Width = w
	s.Height = h
	s.NoteInteraction()
	s.vtLifeMu.Lock()
	if !s.vtClosed && s.VT != nil {
		s.widePendingWrap = false
		// Bytes held before VT decoding still belong to the next Feed after resize.
		oldW, oldH := s.VT.Width(), s.VT.Height()
		if oldW > 0 && oldH > 0 && oldW != w && !s.AltScreenActive() {
			s.reflowPrimaryScreen(oldW, oldH, w, h)
		} else {
			s.VT.Resize(w, h)
		}
	}
	s.vtLifeMu.Unlock()
	s.bumpFeedSeq()
	s.fdMu.RLock()
	closed := s.fdClosed
	backend := s.backend
	s.fdMu.RUnlock()
	if closed {
		return nil
	}
	if backend != nil {
		return backend.Resize(w, h)
	}
	return s.resizeLocalPTY(w, h)
}

func (s *Session) beginDetachIO() {
	s.once.Do(func() {
		close(s.sendStop)
		s.outMu.Lock()
		s.outClosed = true
		s.outBuf = nil
		s.outPending = false
		s.outCond.Broadcast()
		s.outMu.Unlock()

		if s.backend != nil {
			s.fdMu.Lock()
			s.fdClosed = true
			s.fdMu.Unlock()
			_ = s.backend.Close()
		} else {
			s.detachLocalPTY()
		}

		// Close the VT input pipe so inputLoop's vt.Read unblocks promptly;
		// waiting on inputDone/sendDone and closing s.VT happens in reapProcess
		// after process teardown begins so CloseAsync never blocks the UI thread
		// on a pending PTY Write.
		if pipe, ok := s.VT.InputPipe().(io.Closer); ok {
			_ = pipe.Close()
		}
	})
}

type sessionMember struct {
	pid       int
	ppid      int
	pgrp      int
	startTime int64 // opaque per-OS kernel creation timestamp (0 if unavailable)
	ttyDev    int64 // controlling terminal device ID (<=0 if none/unavailable)
}

// filterConfirmedSessionMembers verifies that current members of session sid
// still belong to the original terminal session after its shell leader already
// exited. It rejects the session if pid==sid reappeared (leader PID recycled)
// or if no member matches either a recorded (pid, startTime) survivor or the
// original PTY controlling terminal device.
func filterConfirmedSessionMembers(sid int, members []sessionMember, knownSurvivors map[int]int64, knownTTYDev int64) []sessionMember {
	if sid <= 0 || len(members) == 0 || len(knownSurvivors) == 0 {
		return nil
	}
	confirmed := false
	for _, m := range members {
		if m.pid == sid {
			return nil
		}
		if wantStart, ok := knownSurvivors[m.pid]; ok && wantStart > 0 && m.startTime == wantStart {
			confirmed = true
		} else if knownTTYDev > 0 && m.ttyDev == knownTTYDev {
			confirmed = true
		}
	}
	if !confirmed {
		return nil
	}
	return members
}

func orderSessionMembersParentsFirst(members []sessionMember) []sessionMember {
	if len(members) <= 1 {
		return members
	}
	byPID := make(map[int]sessionMember, len(members))
	for _, m := range members {
		byPID[m.pid] = m
	}
	depth := func(pid int) int {
		d := 0
		cur := pid
		for d < len(members) {
			m, ok := byPID[cur]
			if !ok || m.ppid <= 0 || m.ppid == cur {
				break
			}
			if _, parentInSession := byPID[m.ppid]; !parentInSession {
				break
			}
			cur = m.ppid
			d++
		}
		return d
	}
	ordered := append([]sessionMember(nil), members...)
	sort.Slice(ordered, func(i, j int) bool {
		di, dj := depth(ordered[i].pid), depth(ordered[j].pid)
		if di != dj {
			return di < dj
		}
		return ordered[i].pid < ordered[j].pid
	})
	return ordered
}

func activeSessionMembers(sid int, shellExited bool) []sessionMember {
	members := listSessionMembers(sid)
	if len(members) == 0 {
		return nil
	}
	if shellExited {
		for _, m := range members {
			if m.pid == sid {
				return nil
			}
		}
	}
	return members
}

func (s *Session) reapProcess() {
	s.reapOnce.Do(func() {
		defer close(s.reapDone)
		if s.backend != nil {
			select {
			case <-s.done:
			case <-time.After(time.Second):
			}
		} else {
			s.reapLocalPTY()
		}
		<-s.inputDone
		<-s.sendDone
		s.vtLifeMu.Lock()
		if !s.vtClosed && s.VT != nil {
			s.vtClosed = true
			_ = s.VT.Close()
		}
		s.vtLifeMu.Unlock()
	})
}

// Close detaches I/O, closes the VT emulator, and synchronously waits for the
// shell process group to exit (escalating to SIGKILL/Job termination after 500ms).
func (s *Session) Close() {
	if s == nil {
		return
	}
	s.beginDetachIO()
	s.reapProcess()
}
