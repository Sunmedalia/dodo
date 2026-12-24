package session

import (
	"encoding/json"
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

// FileRepository persists workbench snapshots on disk using atomic temp-file +
// fsync + rename with 0600 permissions.
type FileRepository struct{}

// Load reads and validates a workbench snapshot from path.
func (FileRepository) Load(path string) (daemon.WorkbenchSnapshot, error) {
	var snap daemon.WorkbenchSnapshot
	data, err := os.ReadFile(path)
	if err != nil {
		return snap, err
	}
	if err := json.Unmarshal(data, &snap); err != nil {
		return snap, fmt.Errorf("decode session snapshot: %w", err)
	}
	if len(snap.Workspaces) == 0 {
		return snap, fmt.Errorf("session snapshot contains no workspaces")
	}
	return snap, nil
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

// MemoryRepository is a thread-safe in-memory Repository for fast unit tests.
type MemoryRepository struct {
	mu      sync.RWMutex
	snaps   map[string]daemon.WorkbenchSnapshot
	backups map[string]string
	LoadErr error
	SaveErr error
}

// NewMemoryRepository returns an empty MemoryRepository.
func NewMemoryRepository() *MemoryRepository {
	return &MemoryRepository{
		snaps:   make(map[string]daemon.WorkbenchSnapshot),
		backups: make(map[string]string),
	}
}

// Load implements Repository.
func (r *MemoryRepository) Load(path string) (daemon.WorkbenchSnapshot, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.LoadErr != nil {
		return daemon.WorkbenchSnapshot{}, r.LoadErr
	}
	snap, ok := r.snaps[path]
	if !ok {
		return daemon.WorkbenchSnapshot{}, os.ErrNotExist
	}
	if len(snap.Workspaces) == 0 {
		return daemon.WorkbenchSnapshot{}, fmt.Errorf("session snapshot contains no workspaces")
	}
	return snap, nil
}

// Save implements Repository.
func (r *MemoryRepository) Save(path string, snap daemon.WorkbenchSnapshot) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.SaveErr != nil {
		return r.SaveErr
	}
	r.snaps[path] = snap
	return nil
}

// Remove implements Repository.
func (r *MemoryRepository) Remove(path string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.snaps, path)
	return nil
}

// BackupCorrupt implements Repository.
func (r *MemoryRepository) BackupCorrupt(path string, now time.Time) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	backupPath := fmt.Sprintf("%s.corrupt.%d", path, now.Unix())
	r.backups[path] = backupPath
	delete(r.snaps, path)
	return backupPath, nil
}

// Count returns the number of stored snapshots.
func (r *MemoryRepository) Count() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.snaps)
}
