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

	"dodo/internal/atomicfile"
	"dodo/internal/daemon"
)

// WorkbenchSnapshot and its layout spec aliases expose the persisted workbench
// snapshot schema so core session/layout logic does not import daemon transport
// packages directly.
type (
	WorkbenchSnapshot = daemon.WorkbenchSnapshot
	LayoutSpec        = daemon.MuxLayoutSpec
	TabLayoutSpec     = daemon.MuxTabLayoutSpec
	LayoutNodeSpec    = daemon.MuxLayoutNodeSpec
	HiddenPaneSpec    = daemon.MuxHiddenPaneSpec
	TerminalTabSpec   = daemon.MuxTerminalTabSpec
)

// DefaultSnapshotPath returns the per-project session snapshot file path under
// the user's Dodo config directory (leaving the repository clean).
func DefaultSnapshotPath(cfgDir, projectRoot string) string {
	return daemon.DefaultSessionSnapshotPath(cfgDir, projectRoot)
}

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

// BytesMigrationBackuper is an optional Repository capability that backs up
// the exact raw snapshot bytes already read during migration, avoiding TOCTOU
// double-reads between validation and backup.
type BytesMigrationBackuper interface {
	BackupCopyBytes(path, label string, data []byte, now time.Time) (string, error)
}

// RawReader is an optional Repository capability returning raw serialized
// snapshot bytes so LoadWithMigration can inspect and migrate older schemas
// uniformly without type-switching on concrete repositories.
type RawReader interface {
	ReadRawForLoad(path string) ([]byte, error)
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
		return fmt.Errorf("%w: missing layout node", ErrUnsupportedSnapshotLayout)
	}
	if n.Left != nil || n.Right != nil {
		if n.Left == nil || n.Right == nil {
			return fmt.Errorf("%w: split node missing child", ErrUnsupportedSnapshotLayout)
		}
		switch strings.ToLower(strings.TrimSpace(n.Axis)) {
		case "", "horizontal", "vertical":
		default:
			return fmt.Errorf("%w: unrecognized split axis %q", ErrUnsupportedSnapshotLayout, n.Axis)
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
	if norm != "" {
		n.Kind = norm
	}
	return nil
}

func decodeAndMigrateSnapshotBytes(data []byte) (daemon.WorkbenchSnapshot, int, error) {
	var snap daemon.WorkbenchSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return snap, 0, fmt.Errorf("%w: decode session snapshot: %w", ErrInvalidSnapshot, err)
	}
	if snap.Version < 1 {
		return snap, 0, fmt.Errorf("%w: invalid snapshot version %d", ErrInvalidSnapshot, snap.Version)
	}
	if snap.Version > CurrentVersion {
		return snap, 0, fmt.Errorf("%w: version %d exceeds supported version %d", ErrFutureSnapshotVersion, snap.Version, CurrentVersion)
	}
	if len(snap.Workspaces) == 0 {
		return snap, 0, fmt.Errorf("%w: session snapshot contains no workspaces", ErrInvalidSnapshot)
	}
	migratedFrom := 0
	if snap.Version < CurrentVersion {
		migratedFrom = snap.Version
	}
	migrate := migratedFrom > 0
	maxWSID := 0
	for wi := range snap.Workspaces {
		ws := &snap.Workspaces[wi]
		if ws.WorkspaceID > maxWSID {
			maxWSID = ws.WorkspaceID
		}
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
		wantNextWS := max(maxWSID+1, len(snap.Workspaces)+1)
		if snap.NextWSID < wantNextWS {
			snap.NextWSID = wantNextWS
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

// LoadWithMigrationOptions controls pre-migration backup behavior.
type LoadWithMigrationOptions struct {
	SkipBackup bool
}

// LoadWithMigration loads path from repo, validating schema version & layout
// and preserving a readable pre-migration copy before upgrading v1/v2 snapshots.
func LoadWithMigration(repo Repository, path string, now time.Time) (daemon.WorkbenchSnapshot, LoadMetadata, error) {
	return LoadWithMigrationWithOptions(repo, path, now, LoadWithMigrationOptions{})
}

// LoadWithMigrationWithOptions loads and validates a snapshot with configurable
// pre-migration backup (e.g. SkipBackup=true in prompt mode before the user
// confirms restoring).
func LoadWithMigrationWithOptions(repo Repository, path string, now time.Time, opts LoadWithMigrationOptions) (daemon.WorkbenchSnapshot, LoadMetadata, error) {
	var meta LoadMetadata
	var raw []byte
	var readErr error
	switch r := repo.(type) {
	case RawReader:
		raw, readErr = r.ReadRawForLoad(path)
	case FileRepository:
		raw, readErr = os.ReadFile(path)
	case *FileRepository:
		raw, readErr = os.ReadFile(path)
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
		if !opts.SkipBackup {
			label := fmt.Sprintf("v%d", migratedFrom)
			if bmb, ok := repo.(BytesMigrationBackuper); ok {
				backupPath, berr := bmb.BackupCopyBytes(path, label, raw, now)
				if berr != nil {
					return daemon.WorkbenchSnapshot{}, meta, fmt.Errorf("backup pre-migration v%d snapshot: %w", migratedFrom, berr)
				}
				meta.MigrationBackup = backupPath
			} else if mb, ok := repo.(MigrationBackuper); ok {
				backupPath, berr := mb.BackupCopy(path, label, now)
				if berr != nil {
					return daemon.WorkbenchSnapshot{}, meta, fmt.Errorf("backup pre-migration v%d snapshot: %w", migratedFrom, berr)
				}
				meta.MigrationBackup = backupPath
			}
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

// ReadRawForLoad reads the raw JSON bytes from path for schema inspection/migration.
func (FileRepository) ReadRawForLoad(path string) ([]byte, error) {
	return os.ReadFile(path)
}

func disambiguateBackupFilePath(base string) string {
	st, err := os.Stat(base)
	if err != nil || st.IsDir() {
		return base
	}
	for i := 1; i <= 1000; i++ {
		cand := fmt.Sprintf("%s.%d", base, i)
		if _, err := os.Stat(cand); os.IsNotExist(err) {
			return cand
		}
	}
	return base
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
	if err := atomicfile.Rename(tmpPath, path); err != nil {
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
	backupPath := disambiguateBackupFilePath(fmt.Sprintf("%s.corrupt.%d", path, now.Unix()))
	if err := atomicfile.Rename(path, backupPath); err != nil {
		return "", err
	}
	return backupPath, nil
}

// BackupCopy writes a readable 0600 backup copy of path before migrating an older format.
func (f FileRepository) BackupCopy(path, label string, now time.Time) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return f.BackupCopyBytes(path, label, data, now)
}

// BackupCopyBytes atomically writes data to a unique 0600 pre-migration backup file.
func (FileRepository) BackupCopyBytes(path, label string, data []byte, now time.Time) (string, error) {
	backupPath := disambiguateBackupFilePath(fmt.Sprintf("%s.%s.bak.%d", path, label, now.Unix()))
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
	if err := atomicfile.Rename(tmpPath, backupPath); err != nil {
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

// ReadRawForLoad returns raw bytes while honoring LoadErr under r.mu.RLock.
func (r *MemoryRepository) ReadRawForLoad(path string) ([]byte, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.LoadErr != nil {
		return nil, r.LoadErr
	}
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
	base := fmt.Sprintf("%s.corrupt.%d", path, now.Unix())
	backupPath := base
	for i := 1; ; i++ {
		if _, exists := r.raw[backupPath]; !exists {
			break
		}
		backupPath = fmt.Sprintf("%s.%d", base, i)
	}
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
	return r.backupCopyBytesLocked(path, label, data, now), nil
}

// BackupCopyBytes stores data under a unique versioned backup key.
func (r *MemoryRepository) BackupCopyBytes(path, label string, data []byte, now time.Time) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.backupCopyBytesLocked(path, label, data, now), nil
}

func (r *MemoryRepository) backupCopyBytesLocked(path, label string, data []byte, now time.Time) string {
	base := fmt.Sprintf("%s.%s.bak.%d", path, label, now.Unix())
	backupPath := base
	for i := 1; ; i++ {
		if _, exists := r.raw[backupPath]; !exists {
			break
		}
		backupPath = fmt.Sprintf("%s.%d", base, i)
	}
	r.raw[backupPath] = append([]byte(nil), data...)
	return backupPath
}

// CountLayoutLeaves returns the number of leaf panes in a layout node tree.
func CountLayoutLeaves(n *daemon.MuxLayoutNodeSpec) int {
	if n == nil {
		return 0
	}
	if n.Left != nil && n.Right != nil {
		return CountLayoutLeaves(n.Left) + CountLayoutLeaves(n.Right)
	}
	return 1
}

// CountSnapshotLayout counts total tabs, visible panes, and hidden panes across snap.
func CountSnapshotLayout(snap WorkbenchSnapshot) (tabs, panes, hidden int) {
	for _, ws := range snap.Workspaces {
		tabs += len(ws.Tabs)
		for _, t := range ws.Tabs {
			panes += CountLayoutLeaves(t.Layout)
			hidden += len(t.HiddenPanes)
		}
	}
	return tabs, panes, hidden
}

// Count returns the number of stored entries.
func (r *MemoryRepository) Count() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.raw)
}
