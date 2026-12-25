package daemon

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Ping probes a daemon socket and returns its live status.
func Ping(sockPath string, timeout time.Duration) (WelcomeResponse, error) {
	if timeout <= 0 {
		timeout = pingTimeout
	}
	conn, err := DialDaemonContext(context.Background(), sockPath, timeout)
	if err != nil {
		return WelcomeResponse{}, err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(timeout))
	req := HelloRequest{
		ProtocolVersion: ProtocolVersion,
		Mode:            ModePing,
	}
	if err := WriteJSONFrame(conn, FrameHello, req); err != nil {
		return WelcomeResponse{}, err
	}
	typ, payload, err := ReadFrame(conn)
	if err != nil {
		return WelcomeResponse{}, err
	}
	if typ != FrameWelcome {
		return WelcomeResponse{}, fmt.Errorf("unexpected response frame %d", typ)
	}
	var resp WelcomeResponse
	if err := DecodeJSONFrame(payload, &resp); err != nil {
		return WelcomeResponse{}, err
	}
	if !resp.OK {
		if resp.Error != "" {
			return resp, errors.New(resp.Error)
		}
		return resp, errors.New("daemon ping rejected")
	}
	return resp, nil
}

// RequestReloadConfig notifies a running daemon that shared configuration on
// disk has changed and should be synchronized into its live UI state.
func RequestReloadConfig(ctx context.Context, sockPath string, timeout time.Duration) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if timeout <= 0 {
		timeout = pingTimeout
	}
	conn, err := DialDaemonContext(ctx, sockPath, timeout)
	if err != nil {
		return err
	}
	defer conn.Close()
	deadline := time.Now().Add(timeout)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	_ = conn.SetDeadline(deadline)
	stopCancel := context.AfterFunc(ctx, func() {
		_ = conn.SetDeadline(time.Now())
	})
	defer stopCancel()

	req := HelloRequest{
		ProtocolVersion: ProtocolVersion,
		Mode:            ModeReloadConfig,
	}
	if err := WriteJSONFrame(conn, FrameHello, req); err != nil {
		return err
	}
	typ, payload, err := ReadFrame(conn)
	if err != nil {
		return err
	}
	if typ != FrameWelcome {
		return fmt.Errorf("unexpected reload response frame %d", typ)
	}
	var resp WelcomeResponse
	if err := DecodeJSONFrame(payload, &resp); err != nil {
		return err
	}
	if !resp.OK {
		if resp.Error != "" {
			return errors.New(resp.Error)
		}
		return errors.New("daemon rejected config reload")
	}
	return nil
}

// NotifyConfigChanged best-effort notifies all sibling running daemons sharing
// configPath (excluding excludeID) so global settings such as mouseCapture
// apply immediately across every Dodo workspace.
func NotifyConfigChanged(ctx context.Context, configPath, excludeID string) {
	if !Supported() || configPath == "" {
		return
	}
	dir, err := RuntimeDir(configPath)
	if err != nil {
		return
	}
	NotifyConfigChangedInDir(ctx, dir, configPath, excludeID)
}

// NotifyConfigChangedInDir broadcasts ModeReloadConfig to sibling daemons
// registered inside dir whose configPath matches.
func NotifyConfigChangedInDir(ctx context.Context, dir, configPath, excludeID string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	wantCfg := CanonicalPath(configPath)
	var sockets []string
	seen := map[string]bool{}
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasSuffix(name, ".json") || strings.HasPrefix(name, ".") {
			continue
		}
		meta, err := ReadMetadata(filepath.Join(dir, name))
		if err != nil {
			continue
		}
		if excludeID != "" && meta.ID == excludeID {
			continue
		}
		if wantCfg != "" && meta.ConfigPath != "" && CanonicalPath(meta.ConfigPath) != wantCfg {
			continue
		}
		sockPath := meta.SocketPath
		if sockPath == "" {
			sockPath = DaemonEndpoint(dir, meta.ConfigPath, strings.TrimSuffix(name, ".json"))
		}
		if seen[sockPath] {
			continue
		}
		seen[sockPath] = true
		sockets = append(sockets, sockPath)
	}
	if len(sockets) == 0 {
		return
	}
	var wg sync.WaitGroup
	for _, sockPath := range sockets {
		wg.Add(1)
		go func(sock string) {
			defer wg.Done()
			_ = RequestReloadConfig(ctx, sock, pingTimeout)
		}(sockPath)
	}
	wg.Wait()
}

// RequestShutdown asks a live daemon to save its session and exit cleanly.
// When force is false, it first verifies via Ping that the daemon advertises
// SafeShutdown so older daemons lacking unsaved-change checks cannot lose drafts.
func RequestShutdown(sockPath string, force bool, timeout time.Duration) error {
	return RequestShutdownWithOptions(sockPath, ShutdownOptions{Force: force, Timeout: timeout})
}

// RequestShutdownWithOptions sends a ModeShutdown RPC carrying explicit ShutdownOptions.
func RequestShutdownWithOptions(sockPath string, opts ShutdownOptions) error {
	return requestShutdownWithOptions(sockPath, opts)
}

func requestShutdownWithOptions(sockPath string, opts ShutdownOptions) error {
	force, idleOnly, keepSession, timeout := opts.Force, opts.IdleOnly, opts.KeepSession, opts.Timeout
	if timeout <= 0 {
		timeout = shutdownTimeout
	}
	deadline := time.Now().Add(timeout)
	if !force {
		pingResp, err := Ping(sockPath, time.Until(deadline))
		if err != nil {
			return err
		}
		if !pingResp.SafeShutdown {
			if pingResp.DirtyDocs > 0 {
				return &UnsavedChangesError{
					Root:      pingResp.Root,
					DirtyDocs: pingResp.DirtyDocs,
					Message:   fmt.Sprintf("cannot safely stop older daemon for %s (%d unsaved file(s)): daemon does not support unsaved-change checks; reattach to save or retry with --force", pingResp.Root, pingResp.DirtyDocs),
				}
			}
			return &ShutdownRefusedError{
				Message: fmt.Sprintf("cannot safely stop older daemon for %s: daemon does not support unsaved-change checks; reattach to save or retry with --force", pingResp.Root),
			}
		}
		if idleOnly {
			if !pingResp.IdleShutdown {
				return &ShutdownRefusedError{
					Message: fmt.Sprintf("cannot safely idle-stop older daemon for %s: daemon does not support atomic idle-shutdown checks; stop manually with 'dodo --kill-daemon'", pingResp.Root),
				}
			}
			if pingResp.DirtyDocs > 0 {
				return &UnsavedChangesError{
					Root:      pingResp.Root,
					DirtyDocs: pingResp.DirtyDocs,
				}
			}
			if pingResp.Attached || pingResp.AttachedClients > 0 {
				return &ShutdownRefusedError{
					Message: attachedRefusalMessage(pingResp.Root, pingResp.AttachedClients),
				}
			}
			if pingResp.Terminals > 0 {
				return &ShutdownRefusedError{
					Message: fmt.Sprintf("cannot stop active daemon for %s: %d running terminal(s)", pingResp.Root, pingResp.Terminals),
				}
			}
			if pingResp.ForwardedPorts > 0 {
				return &ShutdownRefusedError{
					Message: fmt.Sprintf("cannot stop active daemon for %s: %d forwarded port(s)", pingResp.Root, pingResp.ForwardedPorts),
				}
			}
			if pingResp.ActiveAgents > 0 || pingResp.PendingPermissions > 0 || pingResp.RunningLanes > 0 {
				return &ShutdownRefusedError{
					Message: activeWorkRefusalMessage(pingResp.Root, pingResp.ActiveAgents, pingResp.PendingPermissions, pingResp.RunningLanes),
				}
			}
		}
	}
	remaining := time.Until(deadline)
	if remaining <= 0 {
		return &ShutdownTimeoutError{}
	}
	conn, err := DialDaemonContext(context.Background(), sockPath, remaining)
	if err != nil {
		return err
	}
	defer conn.Close()
	_ = conn.SetDeadline(deadline)
	// Leave headroom so the server's structured timeout/status frame always
	// arrives before this socket's read deadline expires.
	serverBudget := time.Until(deadline) - 300*time.Millisecond
	if serverBudget <= 0 {
		serverBudget = time.Until(deadline) / 2
	}
	if serverBudget < 20*time.Millisecond {
		serverBudget = 20 * time.Millisecond
	}
	req := HelloRequest{
		ProtocolVersion: ProtocolVersion,
		Mode:            ModeShutdown,
		Force:           force,
		IdleOnly:        idleOnly,
		KeepSession:     keepSession,
		TimeoutMs:       int(serverBudget / time.Millisecond),
	}
	if err := WriteJSONFrame(conn, FrameHello, req); err != nil {
		return err
	}
	typ, payload, err := ReadFrame(conn)
	if err != nil {
		return err
	}
	if typ != FrameWelcome {
		return fmt.Errorf("unexpected shutdown response frame %d", typ)
	}
	var resp WelcomeResponse
	if err := DecodeJSONFrame(payload, &resp); err != nil {
		return err
	}
	if !resp.OK {
		switch resp.Code {
		case CodeUnsavedChanges:
			return &UnsavedChangesError{
				Root:      resp.Root,
				DirtyDocs: resp.DirtyDocs,
				Message:   resp.Error,
			}
		case CodeShutdownInProgress:
			return &ShutdownInProgressError{Message: resp.Error}
		case CodeShutdownTimeout:
			return &ShutdownTimeoutError{Message: resp.Error}
		default:
			return &ShutdownRefusedError{Message: resp.Error}
		}
	}
	return nil
}

// StopDaemon gracefully stops a daemon via RPC. When force is false, an explicit
// refusal (e.g. unsaved changes or an older daemon without safe-shutdown support),
// a pre-commit timeout, or an unreachable socket skips SIGTERM fallback so unsaved
// buffers are never silently discarded.
func StopDaemon(info Info, force bool, timeout time.Duration) error {
	return StopDaemonWithOptions(info, ShutdownOptions{Force: force, Timeout: timeout})
}

// StopDaemonWithOptions gracefully stops a daemon via RPC using explicit ShutdownOptions
// and waits for the process to exit before returning.
func StopDaemonWithOptions(info Info, opts ShutdownOptions) error {
	return stopDaemonWithOptions(info, opts)
}

func attachedRefusalMessage(root string, attachedClients int) string {
	if attachedClients > 1 {
		return fmt.Sprintf("cannot stop active daemon for %s: %d client terminals are currently attached", root, attachedClients)
	}
	return fmt.Sprintf("cannot stop active daemon for %s: client terminal is currently attached", root)
}

func activeWorkRefusalMessage(root string, activeAgents, pendingPermissions, runningLanes int) string {
	if runningLanes <= 0 {
		return fmt.Sprintf("cannot stop active daemon for %s: %d active agent(s), %d pending permission(s)", root, activeAgents, pendingPermissions)
	}
	if activeAgents == 0 && pendingPermissions == 0 {
		return fmt.Sprintf("cannot stop active daemon for %s: %d running ADE lane(s)", root, runningLanes)
	}
	return fmt.Sprintf("cannot stop active daemon for %s: %d active agent(s), %d pending permission(s), %d running ADE lane(s)", root, activeAgents, pendingPermissions, runningLanes)
}

func stopDaemonWithOptions(info Info, opts ShutdownOptions) error {
	force, timeout := opts.Force, opts.Timeout
	if timeout <= 0 {
		timeout = shutdownTimeout
	}
	reqOpts := opts
	reqOpts.Timeout = minDuration(timeout, 2500*time.Millisecond)
	reqErr := requestShutdownWithOptions(info.SocketPath, reqOpts)
	if reqErr != nil {
		if errors.Is(reqErr, ErrUnsavedChanges) || errors.Is(reqErr, ErrShutdownRefused) || errors.Is(reqErr, ErrShutdownTimeout) {
			return reqErr
		}
		if errors.Is(reqErr, ErrShutdownInProgress) {
			// Shutdown already committed on the daemon; wait for exit below.
			reqErr = nil
		}
	}
	if reqErr != nil {
		if info.PID <= 0 {
			return reqErr
		}
		if !processAlive(info.PID) {
			RemoveFiles(info.SocketPath, info.MetaPath)
			return nil
		}
		if !force {
			if info.DirtyDocs > 0 {
				return &UnsavedChangesError{
					Root:      info.Root,
					DirtyDocs: info.DirtyDocs,
				}
			}
			return fmt.Errorf("could not gracefully stop daemon %s (pid %d): %w (retry with --force to terminate)", info.ID, info.PID, reqErr)
		}
	} else {
		deadline := time.Now().Add(timeout)
		for time.Now().Before(deadline) {
			if info.PID > 0 {
				if !processAlive(info.PID) {
					RemoveFiles(info.SocketPath, info.MetaPath)
					return nil
				}
			} else {
				if _, perr := Ping(info.SocketPath, 150*time.Millisecond); perr != nil {
					RemoveFiles(info.SocketPath, info.MetaPath)
					return nil
				}
			}
			time.Sleep(25 * time.Millisecond)
		}
	}
	if info.PID <= 0 {
		return fmt.Errorf("daemon %s did not exit within %s", info.ID, timeout)
	}
	if err := terminateProcess(info.PID); err != nil && processAlive(info.PID) {
		return err
	}
	killDeadline := time.Now().Add(time.Second)
	for time.Now().Before(killDeadline) {
		if !processAlive(info.PID) {
			RemoveFiles(info.SocketPath, info.MetaPath)
			return nil
		}
		time.Sleep(25 * time.Millisecond)
	}
	if processAlive(info.PID) {
		return fmt.Errorf("daemon %s (pid %d) did not exit", info.ID, info.PID)
	}
	RemoveFiles(info.SocketPath, info.MetaPath)
	return nil
}

func minDuration(a, b time.Duration) time.Duration {
	if a < b {
		return a
	}
	return b
}
