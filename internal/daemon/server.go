package daemon

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"time"
)

// AttachHandler owns authenticated ModeAttach connections accepted by Server.
// HandleAttach takes ownership of conn and must close it when done.
// Close is invoked by Server.Close after accept/handler goroutines exit
// to drain any queued unconsumed attach connections.
type AttachHandler interface {
	HandleAttach(conn net.Conn, hello HelloRequest)
	Close()
}

// StateSnapshot holds live workspace metadata reported by App to the daemon server.
type StateSnapshot struct {
	AgentErrors        int
	UnreadDone         int
	Root               string
	Attached           bool
	AttachedClients    int
	OpenDocs           int
	DirtyDocs          int
	Terminals          int
	ForwardedPorts     int
	ActiveAgents       int
	PendingPermissions int
	PendingReviews     int
	WorkspaceMode      string
	ActiveLanes        int
	RunningLanes       int
	SessionProtected   bool
}

// ShutdownOptions carries parameters for ModeShutdown RPC requests.
type ShutdownOptions struct {
	Force       bool
	IdleOnly    bool
	KeepSession bool
	Timeout     time.Duration
}

// Server listens on a Unix domain socket and brokers client attach, ping, and
// shutdown requests for a single Dodo workspace daemon.
type Server struct {
	id         string
	sockPath   string
	metaPath   string
	configPath string
	version    string
	buildID    string
	binaryHash string
	startedAt  time.Time

	listener net.Listener

	reloadCh          chan struct{}
	shutdownCh        chan struct{}
	shutOnce          sync.Once
	beginShutdownOnce sync.Once
	closeOnce         sync.Once

	firstAttachCh   chan struct{}
	firstAttachOnce sync.Once

	stateMu                sync.RWMutex
	state                  StateSnapshot
	stateMetaVer           uint64
	cachedRawRoot          string
	cachedCanonRoot        string
	lastAttachedAt         time.Time
	attachHandler          AttachHandler
	shutdownHandler        func(force bool, timeout time.Duration) error
	idleShutdownHandler    func(force, idleOnly bool, timeout time.Duration) error
	shutdownOptionsHandler func(opts ShutdownOptions) error
	controlHandler         func(ctx context.Context, action string, payload json.RawMessage) (json.RawMessage, error)
	subscribeHandler       func(ctx context.Context, payload json.RawMessage, emit func(json.RawMessage) error) error

	// Lock order invariant: never hold stateMu while acquiring metaWriteMu or
	// metaMu; acquire metaWriteMu before metaMu when both are needed.
	metaMu           sync.Mutex
	metaWriteMu      sync.Mutex
	metaClosed       bool
	metaPending      *Metadata
	metaQueuedVer    uint64
	metaLastSnapshot *Metadata
	metaReqSeq       uint64
	metaDoneSeq      uint64
	metaFlushedSeq   uint64
	metaLastErr      error
	metaDirty        atomic.Bool
	metaNotifyCh     chan struct{}
	metaFlushCond    *sync.Cond
	metaStopCh       chan struct{}
	metaDoneCh       chan struct{}
	metaStopOnce     sync.Once

	wg sync.WaitGroup
}

func NewServer(id, sockPath, metaPath, configPath, version, initialRoot string) (*Server, error) {
	if !Supported() {
		return nil, ErrUnsupported
	}
	ln, err := ListenDaemon(sockPath)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	s := &Server{
		id:            id,
		sockPath:      sockPath,
		metaPath:      metaPath,
		configPath:    CanonicalPath(configPath),
		version:       version,
		binaryHash:    CurrentBinaryHash(),
		startedAt:     now,
		listener:      ln,
		reloadCh:      make(chan struct{}, 1),
		shutdownCh:    make(chan struct{}),
		firstAttachCh: make(chan struct{}),
		state: StateSnapshot{
			Root: CanonicalPath(initialRoot),
		},
		metaNotifyCh: make(chan struct{}, 1),
		metaStopCh:   make(chan struct{}),
		metaDoneCh:   make(chan struct{}),
	}
	s.metaFlushCond = sync.NewCond(&s.metaMu)
	if err := WriteMetadata(s.metaPath, s.snapshotMetadataLocked()); err != nil {
		_ = ln.Close()
		RemoveFiles(sockPath, metaPath)
		return nil, err
	}
	go s.runMetadataWriter()
	return s, nil
}

// SetBuildIdentity records the daemon binary's build ID (and optional override
// binary hash) so attaching clients can detect binary upgrades smoothly.
func (s *Server) SetBuildIdentity(buildID, binaryHash string) {
	s.stateMu.Lock()
	s.buildID = buildID
	if binaryHash != "" {
		s.binaryHash = binaryHash
	}
	shutdown := false
	select {
	case <-s.shutdownCh:
		shutdown = true
	default:
	}
	var meta Metadata
	var ver uint64
	if !shutdown {
		s.stateMetaVer++
		ver = s.stateMetaVer
		meta = s.snapshotMetadataLocked()
	}
	s.stateMu.Unlock()
	if !shutdown {
		s.enqueueMetadataWrite(ver, meta)
		_ = s.FlushMetadata()
	}
}

func (s *Server) ConfigPath() string { return s.configPath }

func (s *Server) ID() string { return s.id }

func (s *Server) SocketPath() string { return s.sockPath }

func (s *Server) MetaPath() string { return s.metaPath }

func (s *Server) ReloadCh() <-chan struct{} { return s.reloadCh }

func (s *Server) ShutdownCh() <-chan struct{} { return s.shutdownCh }

// SetAttachHandler installs the handler that owns interactive ModeAttach connections.
func (s *Server) SetAttachHandler(h AttachHandler) {
	s.stateMu.Lock()
	s.attachHandler = h
	s.stateMu.Unlock()
}

// MarkFirstAttach cancels the initial-attach idle watchdog once a client or
// control RPC has reached the server.
func (s *Server) MarkFirstAttach() {
	s.firstAttachOnce.Do(func() { close(s.firstAttachCh) })
}

// WriteWelcome encodes and sends a FrameWelcome handshake response on conn.
func (s *Server) WriteWelcome(conn net.Conn, ok bool, errMsg string) error {
	return WriteJSONFrame(conn, FrameWelcome, s.currentWelcome(ok, errMsg))
}

func (s *Server) RequestShutdown() {
	s.shutOnce.Do(func() { close(s.shutdownCh) })
}

// BeginShutdown stops accepting new connections and removes socket/metadata
// files immediately (without waiting for in-flight RPC handlers) so new
// clients never discover or attach to a daemon that is already shutting down.
func (s *Server) BeginShutdown() {
	s.beginShutdownOnce.Do(func() {
		s.RequestShutdown()
		_ = s.listener.Close()
		s.metaWriteMu.Lock()
		s.metaMu.Lock()
		s.metaClosed = true
		s.metaPending = nil
		if s.metaFlushCond != nil {
			s.metaFlushCond.Broadcast()
		}
		s.metaMu.Unlock()
		RemoveFiles(s.sockPath, s.metaPath)
		s.metaWriteMu.Unlock()
		s.metaStopOnce.Do(func() {
			if s.metaStopCh != nil {
				close(s.metaStopCh)
			}
		})
	})
}

// SetShutdownHandler installs a synchronous callback invoked when a client
// sends ModeShutdown. Returning ErrUnsavedChanges (or any error) rejects the
// shutdown request and keeps the daemon running.
func (s *Server) SetShutdownHandler(fn func(force bool, timeout time.Duration) error) {
	s.stateMu.Lock()
	s.shutdownHandler = fn
	s.stateMu.Unlock()
}

// SetShutdownHandlerWithOptions installs a shutdown callback that receives
// both force and idleOnly flags so idle-only batch shutdowns can atomically
// refuse attached sessions or running terminals before committing exit.
func (s *Server) SetShutdownHandlerWithOptions(fn func(force, idleOnly bool, timeout time.Duration) error) {
	s.stateMu.Lock()
	s.idleShutdownHandler = fn
	s.stateMu.Unlock()
}

// SetShutdownOptionsHandler installs a shutdown callback receiving full ShutdownOptions
// including Force, IdleOnly, KeepSession, and Timeout.
func (s *Server) SetShutdownOptionsHandler(fn func(opts ShutdownOptions) error) {
	s.stateMu.Lock()
	s.shutdownOptionsHandler = fn
	s.stateMu.Unlock()
}

// SetControlHandler installs the handler invoked for ModeControl RPC requests
// (such as `dodo mux list/capture/send/wait/exec/split`).
func (s *Server) SetControlHandler(fn func(ctx context.Context, action string, payload json.RawMessage) (json.RawMessage, error)) {
	s.stateMu.Lock()
	s.controlHandler = fn
	s.stateMu.Unlock()
}

// SetSubscribeHandler installs the handler invoked for streaming ModeSubscribe
// requests (such as `dodo mux events` and `dodo mux follow`).
func (s *Server) SetSubscribeHandler(fn func(ctx context.Context, payload json.RawMessage, emit func(json.RawMessage) error) error) {
	s.stateMu.Lock()
	s.subscribeHandler = fn
	s.stateMu.Unlock()
}

func (s *Server) UpdateState(st StateSnapshot) {
	s.stateMu.Lock()
	wasAttached := s.state.Attached
	prevClients := s.state.AttachedClients
	if st.Root != "" {
		if st.Root == s.cachedRawRoot && s.cachedCanonRoot != "" {
			st.Root = s.cachedCanonRoot
		} else {
			canon := CanonicalPath(st.Root)
			s.cachedRawRoot = st.Root
			s.cachedCanonRoot = canon
			st.Root = canon
		}
	} else {
		st.Root = s.state.Root
	}
	if st.AttachedClients < 0 {
		st.AttachedClients = 0
	}
	if st.AttachedClients > 0 {
		st.Attached = true
	} else if st.Attached {
		st.AttachedClients = 1
	}
	st.WorkspaceMode = NormalizeWorkspaceMode(st.WorkspaceMode)
	if st.ActiveLanes < 0 {
		st.ActiveLanes = 0
	}
	if st.RunningLanes < 0 {
		st.RunningLanes = 0
	}
	if st == s.state && !s.metaDirty.Load() {
		s.stateMu.Unlock()
		return
	}
	s.state = st
	if (st.Attached && !wasAttached) || st.AttachedClients > prevClients {
		s.lastAttachedAt = time.Now().UTC()
	}
	shutdown := false
	select {
	case <-s.shutdownCh:
		shutdown = true
	default:
	}
	var meta Metadata
	var ver uint64
	if !shutdown {
		s.stateMetaVer++
		ver = s.stateMetaVer
		meta = s.snapshotMetadataLocked()
	}
	s.stateMu.Unlock()
	if !shutdown {
		s.enqueueMetadataWrite(ver, meta)
	}
}

func (s *Server) enqueueMetadataWrite(ver uint64, meta Metadata) {
	if s.metaNotifyCh == nil {
		return
	}
	cp := meta
	s.metaMu.Lock()
	if s.metaClosed || ver <= s.metaQueuedVer {
		s.metaMu.Unlock()
		return
	}
	s.metaQueuedVer = ver
	s.metaPending = &cp
	s.metaLastSnapshot = &cp
	s.metaReqSeq++
	s.metaMu.Unlock()
	select {
	case s.metaNotifyCh <- struct{}{}:
	default:
	}
}

func (s *Server) flushPendingMetadataStep() bool {
	s.metaWriteMu.Lock()
	defer s.metaWriteMu.Unlock()

	s.metaMu.Lock()
	if s.metaClosed || s.metaPending == nil {
		s.metaMu.Unlock()
		return false
	}
	meta := *s.metaPending
	seq := s.metaReqSeq
	s.metaPending = nil
	s.metaMu.Unlock()

	err := WriteMetadata(s.metaPath, meta)

	s.metaMu.Lock()
	if err != nil {
		s.metaLastErr = err
		s.metaDirty.Store(true)
	} else {
		s.metaLastErr = nil
		s.metaDirty.Store(false)
		if seq > s.metaFlushedSeq {
			s.metaFlushedSeq = seq
		}
	}
	if seq > s.metaDoneSeq {
		s.metaDoneSeq = seq
	}
	if s.metaFlushCond != nil {
		s.metaFlushCond.Broadcast()
	}
	more := !s.metaClosed && s.metaPending != nil
	s.metaMu.Unlock()
	return more
}

func (s *Server) runMetadataWriter() {
	defer close(s.metaDoneCh)
	for {
		select {
		case <-s.metaStopCh:
			return
		case <-s.metaNotifyCh:
			for s.flushPendingMetadataStep() {
				select {
				case <-s.metaStopCh:
					return
				default:
				}
			}
		}
	}
}

// FlushMetadata waits until all metadata snapshots enqueued before the call
// have been written to disk (or server shutdown closes the writer), retrying
// the latest snapshot if the previous write failed, and returning the last error.
func (s *Server) FlushMetadata() error {
	if s.metaFlushCond == nil {
		return nil
	}
	s.metaMu.Lock()
	if !s.metaClosed && s.metaPending == nil && s.metaDoneSeq == s.metaReqSeq && s.metaDirty.Load() && s.metaLastSnapshot != nil {
		cp := *s.metaLastSnapshot
		s.metaPending = &cp
		s.metaReqSeq++
		if s.metaNotifyCh != nil {
			select {
			case s.metaNotifyCh <- struct{}{}:
			default:
			}
		}
	}
	target := s.metaReqSeq
	for !s.metaClosed && s.metaDoneSeq < target {
		s.metaFlushCond.Wait()
	}
	err := s.metaLastErr
	s.metaMu.Unlock()
	return err
}

func (s *Server) snapshotMetadataLocked() Metadata {
	return Metadata{
		ProtocolVersion:    ProtocolVersion,
		ID:                 s.id,
		PID:                os.Getpid(),
		Root:               s.state.Root,
		ConfigPath:         s.configPath,
		SocketPath:         s.sockPath,
		Version:            s.version,
		BuildID:            s.buildID,
		BinaryHash:         s.binaryHash,
		StartedAt:          s.startedAt,
		Attached:           s.state.Attached,
		AttachedClients:    s.state.AttachedClients,
		LastAttachedAt:     s.lastAttachedAt,
		OpenDocs:           s.state.OpenDocs,
		DirtyDocs:          s.state.DirtyDocs,
		Terminals:          s.state.Terminals,
		ForwardedPorts:     s.state.ForwardedPorts,
		ActiveAgents:       s.state.ActiveAgents,
		PendingPermissions: s.state.PendingPermissions,
		PendingReviews:     s.state.PendingReviews,
		WorkspaceMode:      s.state.WorkspaceMode,
		ActiveLanes:        s.state.ActiveLanes,
		RunningLanes:       s.state.RunningLanes,
		SessionProtected:   s.state.SessionProtected,
	}
}

func (s *Server) currentWelcome(ok bool, errMsg string) WelcomeResponse {
	s.stateMu.RLock()
	st := s.state
	buildID := s.buildID
	binaryHash := s.binaryHash
	supportsAttach := s.attachHandler != nil
	s.stateMu.RUnlock()
	return WelcomeResponse{
		ProjectSwitch:      supportsAttach,
		AgentErrors:        st.AgentErrors,
		UnreadDone:         st.UnreadDone,
		OK:                 ok,
		Error:              errMsg,
		ProtocolVersion:    ProtocolVersion,
		Version:            s.version,
		BuildID:            buildID,
		BinaryHash:         binaryHash,
		ID:                 s.id,
		PID:                os.Getpid(),
		Root:               st.Root,
		Attached:           st.Attached,
		AttachedClients:    st.AttachedClients,
		OpenDocs:           st.OpenDocs,
		DirtyDocs:          st.DirtyDocs,
		Terminals:          st.Terminals,
		ForwardedPorts:     st.ForwardedPorts,
		ActiveAgents:       st.ActiveAgents,
		PendingPermissions: st.PendingPermissions,
		PendingReviews:     st.PendingReviews,
		WorkspaceMode:      st.WorkspaceMode,
		ActiveLanes:        st.ActiveLanes,
		RunningLanes:       st.RunningLanes,
		SessionProtected:   st.SessionProtected,
		StartedAt:          s.startedAt,
		SafeShutdown:       true,
		IdleShutdown:       true,
	}
}

// Start begins accepting client connections. If initialAttachTimeout > 0, the
// daemon shuts down automatically if no client attaches within that window.
func (s *Server) Start(initialAttachTimeout time.Duration) {
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		s.acceptLoop()
	}()
	if initialAttachTimeout > 0 {
		go func() {
			timer := time.NewTimer(initialAttachTimeout)
			defer timer.Stop()
			select {
			case <-s.firstAttachCh:
			case <-s.shutdownCh:
			case <-timer.C:
				s.RequestShutdown()
			}
		}()
	}
}

const (
	controlWriteTimeout         = 10 * time.Second
	controlShutdownWriteTimeout = 500 * time.Millisecond
)

// Close stops accepting new connections and removes socket and metadata files.
func (s *Server) Close() {
	s.closeOnce.Do(func() {
		s.BeginShutdown()
		if s.metaDoneCh != nil {
			<-s.metaDoneCh
		}
		s.wg.Wait()
		s.stateMu.RLock()
		h := s.attachHandler
		s.stateMu.RUnlock()
		if h != nil {
			h.Close()
		}
		RemoveFiles(s.sockPath, s.metaPath)
	})
}
