package session

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"dodo/internal/daemon"
)

// WorkbenchSnapshot aliases the persisted workbench snapshot schema so core
// session services do not import daemon transport packages directly.
type WorkbenchSnapshot = daemon.WorkbenchSnapshot

// Repository abstracts workbench snapshot persistence so core session logic
// can run against atomic files in production or in-memory fakes in unit tests.
type Repository interface {
	Load(path string) (daemon.WorkbenchSnapshot, error)
	Save(path string, snap daemon.WorkbenchSnapshot) error
	Remove(path string) error
	BackupCorrupt(path string, now time.Time) (string, error)
}

// CurrentVersion is the latest workbench snapshot schema version understood by
// this build.
const CurrentVersion = 3

// ErrInvalidSnapshot distinguishes corrupt JSON / empty snapshots from
// transient read failures.
var ErrInvalidSnapshot = errors.New("invalid session snapshot")

// ErrFutureSnapshotVersion indicates a snapshot written by a newer Dodo build
// whose schema must not be overwritten or blindly downgraded.
var ErrFutureSnapshotVersion = errors.New("unsupported future session snapshot version")

// ErrUnsupportedSnapshotLayout indicates a structurally unsupported layout
// (half-split node or unknown pane kind) that must be preserved untouched.
var ErrUnsupportedSnapshotLayout = errors.New("unsupported session snapshot layout")

// LoadMetadata reports optional schema migration details produced while loading.
type LoadMetadata struct {
	OriginalVersion int
	MigratedFrom    int
	MigrationBackup string
}

// MigrationBackuper is an optional Repository capability that copies the
// original snapshot bytes aside before upgrading an older schema version.
type MigrationBackuper interface {
	BackupCopy(path, label string, now time.Time) (string, error)
}

func normalizeLegacyPaneKind(raw string) (string, bool) {
	k := strings.ToLower(strings.TrimSpace(raw))
	switch k {
	case "", "agent", "terminal", "files", "diff", "config", "inbox", "group":
		return k, true
	case "shell", "term":
		return "terminal", true
	case "chat":
		return "agent", true
	case "review":
		return "diff", true
	default:
		return "", false
	}
}

func validateAndNormalizeLayoutNode(n *daemon.MuxLayoutNodeSpec, migrate bool) error {
	if n == nil {
		return nil
	}
	if n.Left != nil || n.Right != nil {
		if n.Left == nil || n.Right == nil {
			return fmt.Errorf("%w: split node missing child", ErrUnsupportedSnapshotLayout)
		}
		if err := validateAndNormalizeLayoutNode(n.Left, migrate); err != nil {
			return err
		}
		return validateAndNormalizeLayoutNode(n.Right, migrate)
	}
	norm, ok := normalizeLegacyPaneKind(n.Kind)
	if !ok {
		return fmt.Errorf("%w: unrecognized pane kind %q", ErrUnsupportedSnapshotLayout, n.Kind)
	}
	if migrate && norm != "" {
		n.Kind = norm
	}
	return nil
}

func decodeAndMigrateSnapshotBytes(data []byte) (daemon.WorkbenchSnapshot, int, error) {
	var snap daemon.WorkbenchSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return snap, 0, fmt.Errorf("%w: decode session snapshot: %w", ErrInvalidSnapshot, err)
	}
	if snap.Version > CurrentVersion {
		return snap, 0, fmt.Errorf("%w: version %d exceeds supported version %d", ErrFutureSnapshotVersion, snap.Version, CurrentVersion)
	}
	if len(snap.Workspaces) == 0 {
		return snap, 0, fmt.Errorf("%w: session snapshot contains no workspaces", ErrInvalidSnapshot)
	}
	migratedFrom := 0
	if snap.Version < CurrentVersion {
		if snap.Version <= 0 {
			migratedFrom = 1
		} else {
			migratedFrom = snap.Version
		}
	}
	migrate := migratedFrom > 0
	for wi := range snap.Workspaces {
		ws := &snap.Workspaces[wi]
		if migrate && len(ws.Tabs) == 0 {
			ws.Tabs = []daemon.MuxTabLayoutSpec{{
				TabID:  1,
				Active: true,
				Layout: &daemon.MuxLayoutNodeSpec{Kind: "agent", Focused: true},
			}}
		}
		for ti := range ws.Tabs {
			tab := &ws.Tabs[ti]
			if err := validateAndNormalizeLayoutNode(tab.Layout, migrate); err != nil {
				return daemon.WorkbenchSnapshot{}, 0, err
			}
			for hi := range tab.HiddenPanes {
				if err := validateAndNormalizeLayoutNode(&tab.HiddenPanes[hi].Pane, migrate); err != nil {
					return daemon.WorkbenchSnapshot{}, 0, err
				}
			}
		}
		if migrate {
			ws.Version = CurrentVersion
		}
	}
	if migrate {
		snap.Version = CurrentVersion
		if snap.NextWSID <= 0 {
			snap.NextWSID = len(snap.Workspaces) + 1
		}
		if snap.NextPaneID <= 0 {
			snap.NextPaneID = 1
		}
	}
	return snap, migratedFrom, nil
}

func decodeSnapshotBytes(data []byte) (daemon.WorkbenchSnapshot, error) {
	snap, _, err := decodeAndMigrateSnapshotBytes(data)
	return snap, err
}

// LoadWithMigration loads path from repo, validating schema version & layout
// and preserving a readable pre-migration copy before upgrading v1/v2 snapshots.
func LoadWithMigration(repo Repository, path string, now time.Time) (daemon.WorkbenchSnapshot, LoadMetadata, error) {
	var meta LoadMetadata
	var raw []byte
	var readErr error
	switch r := repo.(type) {
	case FileRepository:
		raw, readErr = os.ReadFile(path)
	case *MemoryRepository:
		if r.LoadErr != nil {
			readErr = r.LoadErr
		} else {
			raw, readErr = r.ReadRaw(path)
		}
	default:
		snap, err := repo.Load(path)
		meta.OriginalVersion = snap.Version
		return snap, meta, err
	}
	if readErr != nil {
		return daemon.WorkbenchSnapshot{}, meta, readErr
	}
	snap, migratedFrom, err := decodeAndMigrateSnapshotBytes(raw)
	if err != nil {
		return daemon.WorkbenchSnapshot{}, meta, err
	}
	if migratedFrom > 0 {
		meta.OriginalVersion = migratedFrom
		meta.MigratedFrom = migratedFrom
		if mb, ok := repo.(MigrationBackuper); ok {
			backupPath, berr := mb.BackupCopy(path, fmt.Sprintf("v%d", migratedFrom), now)
			if berr != nil {
				return daemon.WorkbenchSnapshot{}, meta, fmt.Errorf("backup pre-migration v%d snapshot: %w", migratedFrom, berr)
			}
			meta.MigrationBackup = backupPath
		}
	} else {
		meta.OriginalVersion = snap.Version
	}
	return snap, meta, nil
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

// BackupCopy writes a readable 0600 backup copy of path before migrating an older format.
func (FileRepository) BackupCopy(path, label string, now time.Time) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	backupPath := fmt.Sprintf("%s.%s.bak.%d", path, label, now.Unix())
	dir := filepath.Dir(backupPath)
	tmp, err := os.CreateTemp(dir, ".session-bak-*.tmp")
	if err != nil {
		return "", err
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
		return "", err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	if err := os.Rename(tmpPath, backupPath); err != nil {
		return "", err
	}
	cleanup = false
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

// BackupCopy stores a readable copy of path under a versioned backup key while
// preserving the original entry.
func (r *MemoryRepository) BackupCopy(path, label string, now time.Time) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	data, ok := r.raw[path]
	if !ok {
		return "", os.ErrNotExist
	}
	backupPath := fmt.Sprintf("%s.%s.bak.%d", path, label, now.Unix())
	r.raw[backupPath] = append([]byte(nil), data...)
	return backupPath, nil
}

// Count returns the number of stored entries.
func (r *MemoryRepository) Count() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.raw)
}
