//go:build darwin

package pathcanon

import (
	"net"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

func TestCanonicalDarwinFIFOAndSocketNonBlocking(t *testing.T) {
	base := Canonical(t.TempDir())
	sub := filepath.Join(base, "IPC")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(base, "ipc")); err != nil {
		t.Skipf("temp volume is case-sensitive (%v)", err)
	}

	// FIFO must not block during canonicalization.
	fifo := filepath.Join(sub, "Pipe.fifo")
	if err := unix.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := Canonical(filepath.Join(base, "ipc", "pipe.fifo")); got != fifo {
		t.Fatalf("Canonical(fifo) = %q, want %q", got, fifo)
	}

	// Unix domain socket resolves canonical case without requiring open().
	shortDir, err := os.MkdirTemp("/tmp", "dodo-pc-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(shortDir)
	shortDir = Canonical(shortDir)
	sockSub := filepath.Join(shortDir, "SockDir")
	if err := os.Mkdir(sockSub, 0o755); err != nil {
		t.Fatal(err)
	}
	sock := filepath.Join(sockSub, "Dodo.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if got := Canonical(filepath.Join(shortDir, "sockdir", "dodo.sock")); got != sock {
		t.Fatalf("Canonical(socket) = %q, want %q", got, sock)
	}
}
