package daemon

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"dodo/internal/atomicfile"
)

const (
	// Keep Unix domain socket paths safely below macOS's 104-byte sun_path limit.
	maxRuntimeDirLen = 78
	pingTimeout      = 400 * time.Millisecond
	shutdownTimeout  = 3 * time.Second
)

type Metadata struct {
	ProtocolVersion    int       `json:"protocolVersion"`
	ID                 string    `json:"id"`
	PID                int       `json:"pid"`
	Root               string    `json:"root"`
	ConfigPath         string    `json:"configPath"`
	SocketPath         string    `json:"socketPath"`
	Version            string    `json:"version,omitempty"`
	BuildID            string    `json:"buildId,omitempty"`
	BinaryHash         string    `json:"binaryHash,omitempty"`
	StartedAt          time.Time `json:"startedAt"`
	Attached           bool      `json:"attached"`
	AttachedClients    int       `json:"attachedClients,omitempty"`
	LastAttachedAt     time.Time `json:"lastAttachedAt,omitempty"`
	OpenDocs           int       `json:"openDocs,omitempty"`
	DirtyDocs          int       `json:"dirtyDocs,omitempty"`
	Terminals          int       `json:"terminals,omitempty"`
	ForwardedPorts     int       `json:"forwardedPorts,omitempty"`
	ActiveAgents       int       `json:"activeAgents,omitempty"`
	PendingPermissions int       `json:"pendingPermissions,omitempty"`
	PendingReviews     int       `json:"pendingReviews,omitempty"`
	WorkspaceMode      string    `json:"workspaceMode,omitempty"` // "ide" or "ade"
	ActiveLanes        int       `json:"activeLanes,omitempty"`
	RunningLanes       int       `json:"runningLanes,omitempty"`
	SessionProtected   bool      `json:"sessionProtected,omitempty"`
}

type Info struct {
	ID                 string
	PID                int
	Root               string
	ConfigPath         string
	SocketPath         string
	MetaPath           string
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
	StartedAt          time.Time
	LastAttachedAt     time.Time
	Version            string
	BuildID            string
	BinaryHash         string
	ProtocolVersion    int
	SafeShutdown       bool
	IdleShutdown       bool
}

// CanonicalPath returns an absolute, clean path with symlinks resolved on the
// longest existing prefix so /tmp and /private/tmp (or non-existent files inside
// symlinked dirs) always compare equal. Filesystem whitespace is preserved verbatim.
func CanonicalPath(path string) string {
	if path == "" {
		return ""
	}
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	path = filepath.Clean(path)
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return filepath.Clean(real)
	}
	// Resolve symlinks on the longest existing ancestor when leaf doesn't exist yet.
	cur := path
	var tail []string
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return path
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
		if real, err := filepath.EvalSymlinks(cur); err == nil {
			for i := len(tail) - 1; i >= 0; i-- {
				real = filepath.Join(real, tail[i])
			}
			return filepath.Clean(real)
		}
	}
}

// ResolveTarget resolves an optional CLI path argument into the canonical
// project directory and optional file path, matching ui.New semantics.
// Only an empty string is treated as omitted; whitespace in filenames is preserved.
func ResolveTarget(arg string) (targetDir, targetFile string, err error) {
	if arg == "" {
		cwd, err := os.Getwd()
		if err != nil {
			return "", "", err
		}
		return CanonicalPath(cwd), "", nil
	}
	abs, err := filepath.Abs(arg)
	if err != nil {
		return "", "", err
	}
	st, statErr := os.Stat(abs)
	if statErr == nil && st.IsDir() {
		return CanonicalPath(abs), "", nil
	}
	if statErr == nil || os.IsNotExist(statErr) {
		dir := CanonicalPath(filepath.Dir(abs))
		file := CanonicalPath(abs)
		return dir, file, nil
	}
	return "", "", statErr
}

// IsPathWithin reports whether target equals base or lies strictly inside base.
func IsPathWithin(base, target string) bool {
	base = CanonicalPath(base)
	target = CanonicalPath(target)
	if base == "" || target == "" {
		return false
	}
	rel, err := filepath.Rel(base, target)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

// GenerateID returns a random 8-hex-character identifier for a daemon instance.
func GenerateID() (string, error) {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

func configNamespaceKey(configPath string) string {
	canon := CanonicalPath(configPath)
	if canon == "" {
		canon = "default"
	}
	sum := sha256.Sum256([]byte(canon))
	return hex.EncodeToString(sum[:4])
}

// RuntimeDir returns a short, user-private directory for daemon sockets and
// metadata scoped to configPath.
func RuntimeDir(configPath string) (string, error) {
	if !Supported() {
		return "", ErrUnsupported
	}
	if custom := os.Getenv("DODO_DAEMON_DIR"); custom != "" {
		dir := CanonicalPath(custom)
		if err := ensurePrivateDir(dir); err != nil {
			return "", err
		}
		return dir, nil
	}
	key := configNamespaceKey(configPath)
	candidates := platformRuntimeCandidates(key)
	var lastErr error
	for _, dir := range candidates {
		if enforceRuntimeDirMaxLen() && len(dir) > maxRuntimeDirLen {
			continue
		}
		if err := ensurePrivateDir(dir); err != nil {
			lastErr = err
			continue
		}
		return dir, nil
	}
	if lastErr != nil {
		return "", lastErr
	}
	return "", fmt.Errorf("could not select a short daemon runtime directory")
}

// WriteMetadata atomically writes daemon metadata with 0600 permissions.
func WriteMetadata(metaPath string, meta Metadata) error {
	data, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	dir := filepath.Dir(metaPath)
	tmp, err := os.CreateTemp(dir, ".meta-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	ok := false
	defer func() {
		if !ok {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmp.Chmod(0600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := atomicfile.Rename(tmpPath, metaPath); err != nil {
		return err
	}
	ok = true
	return nil
}

func ReadMetadata(metaPath string) (Metadata, error) {
	raw, err := os.ReadFile(metaPath)
	if err != nil {
		return Metadata{}, err
	}
	var meta Metadata
	if err := json.Unmarshal(raw, &meta); err != nil {
		return Metadata{}, err
	}
	return meta, nil
}

func RemoveFiles(sockPath, metaPath string) {
	if sockPath != "" {
		RemoveEndpoint(sockPath)
	}
	if metaPath != "" {
		_ = os.Remove(metaPath)
	}
}

// List returns all live daemons registered under configPath's namespace and
// cleans up stale socket/metadata pairs from dead processes.
func List(configPath string) ([]Info, error) {
	dir, err := RuntimeDir(configPath)
	if err != nil {
		return nil, err
	}
	return ListInDir(dir)
}

// ListInDir enumerates live daemons inside an explicit runtime directory.
func ListInDir(dir string) ([]Info, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	knownSocks := map[string]bool{}
	var live []Info
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasSuffix(name, ".json") || strings.HasPrefix(name, ".") {
			continue
		}
		metaPath := filepath.Join(dir, name)
		meta, err := ReadMetadata(metaPath)
		if err != nil {
			if info, statErr := entry.Info(); statErr == nil && time.Since(info.ModTime()) > 5*time.Second {
				_ = os.Remove(metaPath)
			}
			continue
		}
		sockPath := meta.SocketPath
		if sockPath == "" {
			sockPath = DaemonEndpoint(dir, meta.ConfigPath, strings.TrimSuffix(name, ".json"))
		}
		knownSocks[filepath.Base(sockPath)] = true
		resp, pingErr := Ping(sockPath, pingTimeout)
		if pingErr != nil {
			if !processAlive(meta.PID) {
				RemoveFiles(sockPath, metaPath)
			}
			continue
		}
		root := resp.Root
		if root == "" {
			root = meta.Root
		}
		pid := resp.PID
		if pid == 0 {
			pid = meta.PID
		}
		id := resp.ID
		if id == "" {
			id = meta.ID
		}
		started := resp.StartedAt
		if started.IsZero() {
			started = meta.StartedAt
		}
		workspaceMode := NormalizeWorkspaceMode(resp.WorkspaceMode)
		if workspaceMode == "" {
			workspaceMode = NormalizeWorkspaceMode(meta.WorkspaceMode)
		}
		attachedClients := resp.AttachedClients
		if attachedClients == 0 && resp.Attached {
			attachedClients = 1
		}
		ver := resp.Version
		if ver == "" {
			ver = meta.Version
		}
		buildID := resp.BuildID
		if buildID == "" {
			buildID = meta.BuildID
		}
		binHash := resp.BinaryHash
		if binHash == "" {
			binHash = meta.BinaryHash
		}
		live = append(live, Info{
			ID:                 id,
			PID:                pid,
			Root:               CanonicalPath(root),
			ConfigPath:         CanonicalPath(meta.ConfigPath),
			SocketPath:         sockPath,
			MetaPath:           metaPath,
			Attached:           resp.Attached || attachedClients > 0,
			AttachedClients:    attachedClients,
			OpenDocs:           resp.OpenDocs,
			DirtyDocs:          resp.DirtyDocs,
			Terminals:          resp.Terminals,
			ForwardedPorts:     resp.ForwardedPorts,
			ActiveAgents:       resp.ActiveAgents,
			PendingPermissions: resp.PendingPermissions,
			PendingReviews:     resp.PendingReviews,
			WorkspaceMode:      workspaceMode,
			ActiveLanes:        resp.ActiveLanes,
			RunningLanes:       resp.RunningLanes,
			SessionProtected:   resp.SessionProtected || meta.SessionProtected,
			StartedAt:          started,
			LastAttachedAt:     meta.LastAttachedAt,
			Version:            ver,
			BuildID:            buildID,
			BinaryHash:         binHash,
			ProtocolVersion:    resp.ProtocolVersion,
			SafeShutdown:       resp.SafeShutdown,
			IdleShutdown:       resp.IdleShutdown,
		})
	}
	// Clean up orphaned sockets that have no matching metadata file.
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasSuffix(name, ".sock") || knownSocks[name] {
			continue
		}
		if info, err := entry.Info(); err == nil && time.Since(info.ModTime()) > 5*time.Second {
			sockPath := filepath.Join(dir, name)
			if _, pingErr := Ping(sockPath, 150*time.Millisecond); pingErr != nil {
				_ = os.Remove(sockPath)
			}
		}
	}
	sort.Slice(live, func(i, j int) bool {
		if live[i].Root != live[j].Root {
			return live[i].Root < live[j].Root
		}
		return live[i].StartedAt.Before(live[j].StartedAt)
	})
	return live, nil
}

// FindBestMatch returns the live daemon whose Root equals targetDir or is the
// nearest ancestor directory of targetDir.
func FindBestMatch(list []Info, targetDir string) (Info, bool) {
	target := CanonicalPath(targetDir)
	if target == "" {
		return Info{}, false
	}
	var best Info
	bestLen := -1
	found := false
	for _, info := range list {
		if info.ProtocolVersion != 0 && info.ProtocolVersion != ProtocolVersion {
			continue
		}
		root := CanonicalPath(info.Root)
		if !IsPathWithin(root, target) {
			continue
		}
		rootLen := len(root)
		if !found || rootLen > bestLen {
			best, bestLen, found = info, rootLen, true
			continue
		}
		if rootLen == bestLen {
			bestTime := best.LastAttachedAt
			if bestTime.IsZero() {
				bestTime = best.StartedAt
			}
			curTime := info.LastAttachedAt
			if curTime.IsZero() {
				curTime = info.StartedAt
			}
			if curTime.After(bestTime) {
				best = info
			}
		}
	}
	return best, found
}

// ProcessAlive reports whether a local daemon process is still alive.
func ProcessAlive(pid int) bool { return processAlive(pid) }
