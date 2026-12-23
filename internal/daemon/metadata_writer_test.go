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

	s.FlushMetadata()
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
