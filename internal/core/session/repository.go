package session

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"dodo/internal/daemon"
)

// Repository abstracts workbench snapshot persistence so core session logic
// can run against atomic files in production or in-memory fakes in unit tests.
type Repository interface {
	Load(path string) (daemon.WorkbenchSnapshot, error)
	Save(path string, snap daemon.WorkbenchSnapshot) error
	Remove(path string) error
	BackupCorrupt(path string, now time.Time) (string, error)
}

// ErrInvalidSnapshot distinguishes corrupt data from transient read failures.
var ErrInvalidSnapshot = errors.New("invalid session snapshot")

func decodeSnapshotBytes(data []byte) (daemon.WorkbenchSnapshot, error) {
	var snap daemon.WorkbenchSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return snap, fmt.Errorf("%w: decode session snapshot: %w", ErrInvalidSnapshot, err)
	}
	if len(snap.Workspaces) == 0 {
		return snap, fmt.Errorf("%w: session snapshot contains no workspaces", ErrInvalidSnapshot)
	}
	return snap, nil
}

// FileRepository persists workbench snapshots on disk using atomic temp-file +
// fsync + rename with 0600 permissions.
type FileRepository struct{}

// Load reads and validates a workbench snapshot from path.
func (FileRepository) Load(path string) (daemon.WorkbenchSnapshot, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return daemon.WorkbenchSnapshot{}, err
	}
	return decodeSnapshotBytes(data)
}

// Save atomically writes snap to path with 0600 permissions.
func (FileRepository) Save(path string, snap daemon.WorkbenchSnapshot) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(dir, ".session-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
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
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// Remove deletes the snapshot at path, ignoring missing files.
func (FileRepository) Remove(path string) error {
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// BackupCorrupt renames a corrupt snapshot file aside using a Unix timestamp suffix.
func (FileRepository) BackupCorrupt(path string, now time.Time) (string, error) {
	backupPath := fmt.Sprintf("%s.corrupt.%d", path, now.Unix())
	if err := os.Rename(path, backupPath); err != nil {
		return "", err
	}
	return backupPath, nil
}

// MemoryRepository is a thread-safe in-memory Repository that serializes snapshots
// as JSON bytes to guarantee deep-copy isolation and BackupCorrupt readability
// matching FileRepository semantics.
type MemoryRepository struct {
	mu      sync.RWMutex
	raw     map[string][]byte
	LoadErr error
	SaveErr error
}

// NewMemoryRepository returns an empty MemoryRepository.
func NewMemoryRepository() *MemoryRepository {
	return &MemoryRepository{
		raw: make(map[string][]byte),
	}
}

// SeedRaw stores raw bytes (including intentionally corrupt JSON) at path for tests.
func (r *MemoryRepository) SeedRaw(path string, data []byte) {
	r.mu.Lock()
	r.raw[path] = append([]byte(nil), data...)
	r.mu.Unlock()
}

// ReadRaw returns a defensive copy of the raw bytes stored at path.
func (r *MemoryRepository) ReadRaw(path string) ([]byte, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	data, ok := r.raw[path]
	if !ok {
		return nil, os.ErrNotExist
	}
	return append([]byte(nil), data...), nil
}

// Load implements Repository with full deep-copy isolation via JSON decode.
func (r *MemoryRepository) Load(path string) (daemon.WorkbenchSnapshot, error) {
	r.mu.RLock()
	loadErr := r.LoadErr
	data, ok := r.raw[path]
	if ok {
		data = append([]byte(nil), data...)
	}
	r.mu.RUnlock()
	if loadErr != nil {
		return daemon.WorkbenchSnapshot{}, loadErr
	}
	if !ok {
		return daemon.WorkbenchSnapshot{}, os.ErrNotExist
	}
	return decodeSnapshotBytes(data)
}

// Save implements Repository with full deep-copy isolation via JSON encode.
func (r *MemoryRepository) Save(path string, snap daemon.WorkbenchSnapshot) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.SaveErr != nil {
		return r.SaveErr
	}
	data, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	r.raw[path] = data
	return nil
}

// Remove implements Repository.
func (r *MemoryRepository) Remove(path string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.raw, path)
	return nil
}

// BackupCorrupt moves the raw entry at path to its timestamped backup path so
// callers can read the backed-up data via Load(backupPath) or ReadRaw(backupPath).
func (r *MemoryRepository) BackupCorrupt(path string, now time.Time) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	data, ok := r.raw[path]
	if !ok {
		return "", os.ErrNotExist
	}
	backupPath := fmt.Sprintf("%s.corrupt.%d", path, now.Unix())
	r.raw[backupPath] = data
	delete(r.raw, path)
	return backupPath, nil
}

// Count returns the number of stored entries.
func (r *MemoryRepository) Count() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.raw)
}
