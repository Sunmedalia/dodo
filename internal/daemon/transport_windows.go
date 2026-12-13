//go:build windows

package daemon

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	winPipeBufSize      = 64 * 1024
	winPipeRejectRemote = 0x00000008 // PIPE_REJECT_REMOTE_CLIENTS
	winSDDLCurrentOwner = "D:P(A;;GA;;;OW)"
)

var (
	modKernel32        = windows.NewLazySystemDLL("kernel32.dll")
	procWaitNamedPipeW = modKernel32.NewProc("WaitNamedPipeW")
)

func waitNamedPipe(pathUTF16 *uint16, timeoutMs uint32) error {
	r1, _, err := procWaitNamedPipeW.Call(uintptr(unsafe.Pointer(pathUTF16)), uintptr(timeoutMs))
	if r1 == 0 {
		return err
	}
	return nil
}

// DaemonEndpoint returns a per-user Windows Named Pipe endpoint scoped to
// configPath and daemon id: \\.\pipe\dodo-<cfgKey>-<id>.
func DaemonEndpoint(_ string, configPath, id string) string {
	return fmt.Sprintf(`\\.\pipe\dodo-%s-%s`, configNamespaceKey(configPath), id)
}

// RemoveEndpoint is a no-op for Windows Named Pipes (the kernel destroys a
// pipe automatically once all server/client handles are closed).
func RemoveEndpoint(string) {}

// IsRetryableAttachError reports whether err indicates a stale, missing, or
// shutting-down Windows Named Pipe daemon that should be retried once.
func IsRetryableAttachError(err error) bool {
	if err == nil {
		return false
	}
	return errors.Is(err, windows.ERROR_FILE_NOT_FOUND) ||
		errors.Is(err, windows.ERROR_PIPE_BUSY) ||
		errors.Is(err, windows.ERROR_BROKEN_PIPE) ||
		errors.Is(err, windows.ERROR_NO_DATA) ||
		os.IsNotExist(err) ||
		strings.Contains(err.Error(), "shutting down")
}

type winPipeAddr string

func (a winPipeAddr) Network() string { return "pipe" }
func (a winPipeAddr) String() string  { return string(a) }

type winTimeoutError struct{}

func (winTimeoutError) Error() string   { return "i/o timeout" }
func (winTimeoutError) Timeout() bool   { return true }
func (winTimeoutError) Temporary() bool { return true }

type winPipeListener struct {
	path      string
	pathUTF16 *uint16
	sd        *windows.SECURITY_DESCRIPTOR
	closed    atomic.Bool
	closeCh   chan struct{}
	closeOnce sync.Once

	curMu sync.Mutex
	curH  windows.Handle
}

// ListenDaemon creates a current-owner-only overlapped Windows Named Pipe
// listener rejecting remote SMB connections.
func ListenDaemon(endpoint string) (net.Listener, error) {
	if !strings.HasPrefix(endpoint, `\\.\pipe\`) {
		return nil, fmt.Errorf("invalid Windows named pipe endpoint %q", endpoint)
	}
	pathPtr, err := windows.UTF16PtrFromString(endpoint)
	if err != nil {
		return nil, err
	}
	sd, err := windows.SecurityDescriptorFromString(winSDDLCurrentOwner)
	if err != nil {
		return nil, fmt.Errorf("build named pipe security descriptor: %w", err)
	}
	ln := &winPipeListener{
		path:      endpoint,
		pathUTF16: pathPtr,
		sd:        sd,
		closeCh:   make(chan struct{}),
	}
	// Pre-create the first pipe instance immediately so concurrent dials never
	// race with ListenDaemon returning.
	h, err := ln.createInstance(true)
	if err != nil {
		return nil, err
	}
	ln.curH = h
	return ln, nil
}

func (l *winPipeListener) createInstance(first bool) (windows.Handle, error) {
	openMode := uint32(windows.PIPE_ACCESS_DUPLEX | windows.FILE_FLAG_OVERLAPPED)
	if first {
		openMode |= windows.FILE_FLAG_FIRST_PIPE_INSTANCE
	}
	pipeMode := uint32(windows.PIPE_TYPE_BYTE | windows.PIPE_READMODE_BYTE | windows.PIPE_WAIT | winPipeRejectRemote)
	sa := windows.SecurityAttributes{
		Length:             uint32(unsafe.Sizeof(windows.SecurityAttributes{})),
		SecurityDescriptor: l.sd,
	}
	h, err := windows.CreateNamedPipe(
		l.pathUTF16,
		openMode,
		pipeMode,
		windows.PIPE_UNLIMITED_INSTANCES,
		winPipeBufSize,
		winPipeBufSize,
		0,
		&sa,
	)
	if err != nil {
		return windows.InvalidHandle, err
	}
	return h, nil
}

func (l *winPipeListener) Accept() (net.Conn, error) {
	for {
		if l.closed.Load() {
			return nil, net.ErrClosed
		}
		l.curMu.Lock()
		h := l.curH
		l.curH = 0
		l.curMu.Unlock()

		var err error
		if h == 0 || h == windows.InvalidHandle {
			h, err = l.createInstance(false)
			if err != nil {
				if l.closed.Load() {
					return nil, net.ErrClosed
				}
				return nil, err
			}
		}

		// Keep next pipe instance immediately available for clients.
		if nextH, nerr := l.createInstance(false); nerr == nil {
			l.curMu.Lock()
			if l.closed.Load() {
				l.curMu.Unlock()
				_ = windows.CloseHandle(nextH)
				_ = windows.CloseHandle(h)
				return nil, net.ErrClosed
			}
			l.curH = nextH
			l.curMu.Unlock()
		}

		ev, err := windows.CreateEvent(nil, 1, 0, nil)
		if err != nil {
			_ = windows.CloseHandle(h)
			return nil, err
		}
		var ov windows.Overlapped
		ov.HEvent = ev

		err = windows.ConnectNamedPipe(h, &ov)
		if err == windows.ERROR_PIPE_CONNECTED {
			_ = windows.CloseHandle(ev)
			return newWinPipeConn(h, l.path), nil
		}
		if err == windows.ERROR_IO_PENDING {
			// Wait for either client connect or listener Close().
			doneCh := make(chan error, 1)
			go func() {
				_, werr := windows.WaitForSingleObject(ev, windows.INFINITE)
				if werr != nil {
					doneCh <- werr
					return
				}
				var transferred uint32
				doneCh <- windows.GetOverlappedResult(h, &ov, &transferred, false)
			}()
			select {
			case err = <-doneCh:
			case <-l.closeCh:
				_ = windows.CancelIoEx(h, &ov)
				<-doneCh
				_ = windows.CloseHandle(ev)
				_ = windows.CloseHandle(h)
				return nil, net.ErrClosed
			}
		}
		_ = windows.CloseHandle(ev)
		if err != nil {
			_ = windows.CloseHandle(h)
			if l.closed.Load() {
				return nil, net.ErrClosed
			}
			if errors.Is(err, windows.ERROR_NO_DATA) {
				continue
			}
			return nil, err
		}
		return newWinPipeConn(h, l.path), nil
	}
}

func (l *winPipeListener) Close() error {
	l.closeOnce.Do(func() {
		l.closed.Store(true)
		close(l.closeCh)
		l.curMu.Lock()
		if l.curH != 0 && l.curH != windows.InvalidHandle {
			_ = windows.CloseHandle(l.curH)
			l.curH = 0
		}
		l.curMu.Unlock()
	})
	return nil
}

func (l *winPipeListener) Addr() net.Addr { return winPipeAddr(l.path) }

// DialDaemonContext connects to a Windows Named Pipe endpoint with timeout and
// context cancellation support.
func DialDaemonContext(ctx context.Context, endpoint string, timeout time.Duration) (net.Conn, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	deadline := time.Time{}
	if timeout > 0 {
		deadline = time.Now().Add(timeout)
	}
	if dl, ok := ctx.Deadline(); ok && (deadline.IsZero() || dl.Before(deadline)) {
		deadline = dl
	}
	pathPtr, err := windows.UTF16PtrFromString(endpoint)
	if err != nil {
		return nil, err
	}
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		h, err := windows.CreateFile(
			pathPtr,
			windows.GENERIC_READ|windows.GENERIC_WRITE,
			0,
			nil,
			windows.OPEN_EXISTING,
			windows.FILE_FLAG_OVERLAPPED|windows.SECURITY_SQOS_PRESENT|windows.SECURITY_IDENTIFICATION,
			0,
		)
		if err == nil {
			return newWinPipeConn(h, endpoint), nil
		}
		if !errors.Is(err, windows.ERROR_PIPE_BUSY) {
			return nil, err
		}
		if !deadline.IsZero() && !time.Now().Before(deadline) {
			return nil, winTimeoutError{}
		}
		waitMs := uint32(50)
		if !deadline.IsZero() {
			if rem := time.Until(deadline); rem < 50*time.Millisecond {
				if rem <= 0 {
					return nil, winTimeoutError{}
				}
				waitMs = max(uint32(1), uint32(rem/time.Millisecond))
			}
		}
		_ = waitNamedPipe(pathPtr, waitMs)
	}
}

type winPipeConn struct {
	h      windows.Handle
	path   string
	closed atomic.Bool

	dlMu          sync.Mutex
	readDeadline  time.Time
	writeDeadline time.Time
	readWake      chan struct{}
	writeWake     chan struct{}

	readMu    sync.Mutex
	writeMu   sync.Mutex
	closeOnce sync.Once
}

func newWinPipeConn(h windows.Handle, path string) *winPipeConn {
	return &winPipeConn{
		h:         h,
		path:      path,
		readWake:  make(chan struct{}),
		writeWake: make(chan struct{}),
	}
}

func (c *winPipeConn) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	c.readMu.Lock()
	defer c.readMu.Unlock()
	return c.overlappedIO(p, true)
}

func (c *winPipeConn) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	return c.overlappedIO(p, false)
}

func (c *winPipeConn) overlappedIO(buf []byte, isRead bool) (int, error) {
	if c.closed.Load() {
		return 0, net.ErrClosed
	}
	c.dlMu.Lock()
	var dl time.Time
	var wakeCh chan struct{}
	if isRead {
		dl = c.readDeadline
		wakeCh = c.readWake
	} else {
		dl = c.writeDeadline
		wakeCh = c.writeWake
	}
	c.dlMu.Unlock()

	if !dl.IsZero() && !time.Now().Before(dl) {
		return 0, winTimeoutError{}
	}

	ev, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return 0, err
	}
	defer windows.CloseHandle(ev)

	var ov windows.Overlapped
	ov.HEvent = ev
	var done uint32

	if isRead {
		err = windows.ReadFile(c.h, buf, &done, &ov)
	} else {
		err = windows.WriteFile(c.h, buf, &done, &ov)
	}
	if err == nil {
		return int(done), nil
	}
	if !errors.Is(err, windows.ERROR_IO_PENDING) {
		if isRead && (errors.Is(err, windows.ERROR_BROKEN_PIPE) || errors.Is(err, windows.ERROR_PIPE_NOT_CONNECTED)) {
			return 0, io.EOF
		}
		return 0, err
	}

	// Wait for overlapped completion, deadline expiry, or deadline update/Close().
	ioDone := make(chan struct{})
	go func() {
		_, _ = windows.WaitForSingleObject(ev, windows.INFINITE)
		close(ioDone)
	}()

	var timer *time.Timer
	var timerC <-chan time.Time
	if !dl.IsZero() {
		timer = time.NewTimer(time.Until(dl))
		timerC = timer.C
		defer timer.Stop()
	}

	timedOut := false
	for {
		select {
		case <-ioDone:
			goto finish
		case <-timerC:
			timedOut = true
			_ = windows.CancelIoEx(c.h, &ov)
			<-ioDone
			goto finish
		case <-wakeCh:
			if c.closed.Load() {
				_ = windows.CancelIoEx(c.h, &ov)
				<-ioDone
				return 0, net.ErrClosed
			}
			c.dlMu.Lock()
			if isRead {
				dl = c.readDeadline
				wakeCh = c.readWake
			} else {
				dl = c.writeDeadline
				wakeCh = c.writeWake
			}
			c.dlMu.Unlock()
			if timer != nil {
				timer.Stop()
				timer = nil
				timerC = nil
			}
			if !dl.IsZero() {
				rem := time.Until(dl)
				if rem <= 0 {
					timedOut = true
					_ = windows.CancelIoEx(c.h, &ov)
					<-ioDone
					goto finish
				}
				timer = time.NewTimer(rem)
				timerC = timer.C
			}
		}
	}

finish:
	var n uint32
	gerr := windows.GetOverlappedResult(c.h, &ov, &n, false)
	if gerr == nil {
		return int(n), nil
	}
	if timedOut && errors.Is(gerr, windows.ERROR_OPERATION_ABORTED) {
		return 0, winTimeoutError{}
	}
	if c.closed.Load() {
		return 0, net.ErrClosed
	}
	if isRead && (errors.Is(gerr, windows.ERROR_BROKEN_PIPE) || errors.Is(gerr, windows.ERROR_PIPE_NOT_CONNECTED)) {
		return 0, io.EOF
	}
	return int(n), gerr
}

func (c *winPipeConn) Close() error {
	var err error
	c.closeOnce.Do(func() {
		c.closed.Store(true)
		c.dlMu.Lock()
		close(c.readWake)
		close(c.writeWake)
		c.readWake = make(chan struct{})
		c.writeWake = make(chan struct{})
		c.dlMu.Unlock()
		_ = windows.CancelIoEx(c.h, nil)
		err = windows.CloseHandle(c.h)
	})
	return err
}

func (c *winPipeConn) LocalAddr() net.Addr  { return winPipeAddr(c.path) }
func (c *winPipeConn) RemoteAddr() net.Addr { return winPipeAddr(c.path) }

func (c *winPipeConn) SetDeadline(t time.Time) error {
	c.dlMu.Lock()
	c.readDeadline = t
	c.writeDeadline = t
	close(c.readWake)
	close(c.writeWake)
	c.readWake = make(chan struct{})
	c.writeWake = make(chan struct{})
	c.dlMu.Unlock()
	return nil
}

func (c *winPipeConn) SetReadDeadline(t time.Time) error {
	c.dlMu.Lock()
	c.readDeadline = t
	close(c.readWake)
	c.readWake = make(chan struct{})
	c.dlMu.Unlock()
	return nil
}

func (c *winPipeConn) SetWriteDeadline(t time.Time) error {
	c.dlMu.Lock()
	c.writeDeadline = t
	close(c.writeWake)
	c.writeWake = make(chan struct{})
	c.dlMu.Unlock()
	return nil
}
