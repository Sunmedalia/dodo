package atomicfile

import (
	"os"
	"path/filepath"
	"time"
)

// Rename atomically replaces dst with src, retrying transient file-lock errors
// on Windows.
func Rename(src, dst string) error {
	return renameAtomic(src, dst)
}

// RenameWithBackoff invokes renameFn and retries using backoff delays while
// retryable(err) reports true. Exposed so callers can unit-test retry logic
// deterministically across platforms.
func RenameWithBackoff(
	src, dst string,
	renameFn func(string, string) error,
	retryable func(error) bool,
	backoff []time.Duration,
	sleep func(time.Duration),
) error {
	for attempt := 0; ; attempt++ {
		err := renameFn(src, dst)
		if err == nil || attempt >= len(backoff) || retryable == nil || !retryable(err) {
			return err
		}
		if sleep != nil {
			sleep(backoff[attempt])
		}
	}
}

// WriteFile writes data to path atomically via a temporary file in the same
// directory, chmodding to perm (defaulting to 0o600 when 0), fsyncing, closing,
// and atomically renaming into place.
func WriteFile(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if perm == 0 {
		perm = 0o600
	}
	tmp, err := os.CreateTemp(dir, ".dodo-tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	renamed := false
	defer func() {
		if !renamed {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := Rename(tmpName, path); err != nil {
		return err
	}
	renamed = true
	return nil
}
