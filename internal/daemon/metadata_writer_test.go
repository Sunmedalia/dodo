package daemon

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

type noopListener struct {
	once sync.Once
	ch   chan struct{}
}

func newNoopListener() *noopListener {
	return &noopListener{ch: make(chan struct{})}
}

func (l *noopListener) Accept() (net.Conn, error) {
	<-l.ch
	return nil, errors.New("closed")
}

func (l *noopListener) Close() error {
	l.once.Do(func() { close(l.ch) })
	return nil
}

func (l *noopListener) Addr() net.Addr { return &net.UnixAddr{Name: "noop", Net: "unix"} }

func TestUpdateStateCoalescesMetadataWithoutHoldingStateLock(t *testing.T) {
	dir := t.TempDir()
	metaPath := filepath.Join(dir, "meta0001.json")
	sockPath := filepath.Join(dir, "meta0001.sock")
	root := t.TempDir()

	s := &Server{
		id:           "meta0001",
		sockPath:     sockPath,
		metaPath:     metaPath,
		configPath:   filepath.Join(dir, "config.json"),
		version:      "test",
		startedAt:    time.Now().UTC(),
		listener:     newNoopListener(),
		shutdownCh:   make(chan struct{}),
		metaNotifyCh: make(chan struct{}, 1),
		metaStopCh:   make(chan struct{}),
		metaDoneCh:   make(chan struct{}),
		state:        StateSnapshot{Root: CanonicalPath(root)},
	}
	s.metaFlushCond = sync.NewCond(&s.metaMu)
	if err := WriteMetadata(metaPath, s.snapshotMetadataLocked()); err != nil {
		t.Fatalf("initial WriteMetadata failed: %v", err)
	}
	go s.runMetadataWriter()

	var wg sync.WaitGroup
	done := make(chan struct{})
	// Concurrent readers of stateMu must never be blocked by disk I/O.
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-done:
					return
				default:
					_ = s.currentWelcome(true, "")
				}
			}
		}()
	}

	const finalTerminals = 200
	for i := 1; i <= finalTerminals; i++ {
		s.UpdateState(StateSnapshot{
			Root:      root,
			OpenDocs:  i % 7,
			Terminals: i,
		})
	}
	close(done)
	wg.Wait()

	if err := s.FlushMetadata(); err != nil {
		t.Fatalf("FlushMetadata failed: %v", err)
	}
	meta, err := ReadMetadata(metaPath)
	if err != nil {
		t.Fatalf("ReadMetadata failed: %v", err)
	}
	if meta.Terminals != finalTerminals {
		t.Fatalf("on-disk Terminals = %d, want %d", meta.Terminals, finalTerminals)
	}

	// Enqueue one more update right before Close; Close must remove metaPath and
	// wait for the writer goroutine so no late write recreates the file.
	s.UpdateState(StateSnapshot{Root: root, Terminals: finalTerminals + 1})
	s.Close()
	if _, err := os.Stat(metaPath); !os.IsNotExist(err) {
		t.Fatalf("expected metadata file removed after Close, err=%v", err)
	}
}

func newTestMetadataServer(dir, metaPath, root string) *Server {
	s := &Server{
		id:           "meta0002",
		sockPath:     filepath.Join(dir, "meta0002.sock"),
		metaPath:     metaPath,
		configPath:   filepath.Join(dir, "config.json"),
		version:      "test",
		startedAt:    time.Now().UTC(),
		listener:     newNoopListener(),
		shutdownCh:   make(chan struct{}),
		metaNotifyCh: make(chan struct{}, 1),
		metaStopCh:   make(chan struct{}),
		metaDoneCh:   make(chan struct{}),
		state:        StateSnapshot{Root: CanonicalPath(root)},
	}
	s.metaFlushCond = sync.NewCond(&s.metaMu)
	go s.runMetadataWriter()
	return s
}

func TestEnqueueMetadataWriteDropsStaleOutOfOrderVersion(t *testing.T) {
	dir := t.TempDir()
	metaPath := filepath.Join(dir, "meta0002.json")
	root := t.TempDir()
	s := newTestMetadataServer(dir, metaPath, root)
	defer s.Close()

	mNew := s.snapshotMetadataLocked()
	mNew.Terminals = 20
	mOld := s.snapshotMetadataLocked()
	mOld.Terminals = 10

	s.enqueueMetadataWrite(2, mNew)
	s.enqueueMetadataWrite(1, mOld)

	if err := s.FlushMetadata(); err != nil {
		t.Fatalf("FlushMetadata failed: %v", err)
	}
	got, err := ReadMetadata(metaPath)
	if err != nil {
		t.Fatalf("ReadMetadata failed: %v", err)
	}
	if got.Terminals != 20 {
		t.Fatalf("stale out-of-order snapshot overwrote newer metadata: got Terminals=%d, want 20", got.Terminals)
	}
}

func TestMetadataWriteFailurePropagatesAndRetries(t *testing.T) {
	dir := t.TempDir()
	parent := filepath.Join(dir, "meta-parent")
	metaPath := filepath.Join(parent, "meta0002.json")
	root := t.TempDir()

	// Create a regular file where the metadata directory should be so WriteMetadata fails portably.
	if err := os.WriteFile(parent, []byte("blocker"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := newTestMetadataServer(dir, metaPath, root)
	defer s.Close()

	st := StateSnapshot{Root: root, Terminals: 7}
	s.UpdateState(st)
	if err := s.FlushMetadata(); err == nil {
		t.Fatal("expected FlushMetadata error when metadata path parent is a regular file")
	}

	// Restore parent directory and retry with identical StateSnapshot.
	if err := os.Remove(parent); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(parent, 0o700); err != nil {
		t.Fatal(err)
	}
	s.UpdateState(st)
	if err := s.FlushMetadata(); err != nil {
		t.Fatalf("expected retry with identical state to succeed, got %v", err)
	}
	got, err := ReadMetadata(metaPath)
	if err != nil {
		t.Fatalf("ReadMetadata after retry failed: %v", err)
	}
	if got.Terminals != 7 {
		t.Fatalf("got Terminals=%d after retry, want 7", got.Terminals)
	}

	// Break path again, verify FlushMetadata directly retries latest snapshot once restored.
	if err := os.RemoveAll(parent); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(parent, []byte("blocker2"), 0o600); err != nil {
		t.Fatal(err)
	}
	st2 := StateSnapshot{Root: root, Terminals: 9}
	s.UpdateState(st2)
	if err := s.FlushMetadata(); err == nil {
		t.Fatal("expected FlushMetadata error on second failure")
	}
	if err := os.Remove(parent); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(parent, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := s.FlushMetadata(); err != nil {
		t.Fatalf("expected direct FlushMetadata retry to succeed, got %v", err)
	}
	got, err = ReadMetadata(metaPath)
	if err != nil {
		t.Fatalf("ReadMetadata after direct retry failed: %v", err)
	}
	if got.Terminals != 9 {
		t.Fatalf("got Terminals=%d after direct retry, want 9", got.Terminals)
	}
}
