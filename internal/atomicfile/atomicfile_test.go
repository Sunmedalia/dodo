package atomicfile

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestWriteFileAndRename(t *testing.T) {
	dir := t.TempDir()
	dst := filepath.Join(dir, "sub", "data.txt")
	if err := WriteFile(dst, []byte("hello"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	got, err := os.ReadFile(dst)
	if err != nil || string(got) != "hello" {
		t.Fatalf("ReadFile = (%q, %v), want hello", got, err)
	}
	if err := WriteFile(dst, []byte("world"), 0o644); err != nil {
		t.Fatalf("overwrite WriteFile: %v", err)
	}
	got, err = os.ReadFile(dst)
	if err != nil || string(got) != "world" {
		t.Fatalf("ReadFile after overwrite = (%q, %v), want world", got, err)
	}
}

func TestRenameWithBackoff(t *testing.T) {
	transient := errors.New("busy")
	fatal := errors.New("perm")

	attempts := 0
	var sleeps []time.Duration
	err := RenameWithBackoff("a", "b", func(_, _ string) error {
		attempts++
		if attempts < 3 {
			return transient
		}
		return nil
	}, func(e error) bool { return errors.Is(e, transient) }, []time.Duration{time.Millisecond, 2 * time.Millisecond, 3 * time.Millisecond}, func(d time.Duration) {
		sleeps = append(sleeps, d)
	})
	if err != nil || attempts != 3 || len(sleeps) != 2 {
		t.Fatalf("transient retry failed: err=%v attempts=%d sleeps=%v", err, attempts, sleeps)
	}

	attempts = 0
	err = RenameWithBackoff("a", "b", func(_, _ string) error {
		attempts++
		return fatal
	}, func(e error) bool { return errors.Is(e, transient) }, []time.Duration{time.Millisecond}, nil)
	if !errors.Is(err, fatal) || attempts != 1 {
		t.Fatalf("non-retryable should fail fast: err=%v attempts=%d", err, attempts)
	}

	attempts = 0
	err = RenameWithBackoff("a", "b", func(_, _ string) error {
		attempts++
		return transient
	}, nil, []time.Duration{time.Millisecond}, nil)
	if !errors.Is(err, transient) || attempts != 1 {
		t.Fatalf("nil retryable should fail fast without panic: err=%v attempts=%d", err, attempts)
	}
}
