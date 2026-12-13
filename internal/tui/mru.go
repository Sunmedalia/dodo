package tui

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

const maxMRUFilesPerWorkspace = 64

type mruStore struct {
	mu    sync.Mutex
	path  string
	files map[string][]string // workspace root -> most-recent-first relative paths
}

func loadMRUStore(cfgPath string) *mruStore {
	s := &mruStore{
		files: map[string][]string{},
	}
	if strings.TrimSpace(cfgPath) == "" {
		return s
	}
	s.path = filepath.Join(filepath.Dir(cfgPath), "mru.json")
	data, err := os.ReadFile(s.path)
	if err != nil {
		return s
	}
	var loaded map[string][]string
	if json.Unmarshal(data, &loaded) == nil && loaded != nil {
		s.files = loaded
	}
	return s
}

func normalizeMRUPath(wsRoot, p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	if wsRoot != "" && filepath.IsAbs(p) {
		if rel, err := filepath.Rel(wsRoot, p); err == nil && rel != "" && !strings.HasPrefix(rel, "..") {
			p = rel
		}
	}
	return filepath.ToSlash(filepath.Clean(p))
}

func (s *mruStore) Record(wsRoot, relPath string) {
	if s == nil {
		return
	}
	wsRoot = filepath.Clean(strings.TrimSpace(wsRoot))
	relPath = normalizeMRUPath(wsRoot, relPath)
	if wsRoot == "" || relPath == "" {
		return
	}
	s.mu.Lock()
	cur := s.files[wsRoot]
	next := make([]string, 0, min(len(cur)+1, maxMRUFilesPerWorkspace))
	next = append(next, relPath)
	for _, p := range cur {
		if p == relPath {
			continue
		}
		next = append(next, p)
		if len(next) >= maxMRUFilesPerWorkspace {
			break
		}
	}
	s.files[wsRoot] = next
	path := s.path
	var encoded []byte
	if path != "" {
		encoded, _ = json.MarshalIndent(s.files, "", "  ")
	}
	s.mu.Unlock()

	if path != "" && len(encoded) > 0 {
		_ = writeFileAtomic(path, encoded, 0o600)
	}
}

func (s *mruStore) Rank(wsRoot, relPath string) int {
	if s == nil {
		return -1
	}
	wsRoot = filepath.Clean(strings.TrimSpace(wsRoot))
	relPath = normalizeMRUPath(wsRoot, relPath)
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, p := range s.files[wsRoot] {
		if p == relPath {
			return i
		}
	}
	return -1
}

// Boost returns a positive ranking boost for recently opened files (0 if unseen).
func (s *mruStore) Boost(wsRoot, relPath string) int {
	rank := s.Rank(wsRoot, relPath)
	if rank < 0 {
		return 0
	}
	return (maxMRUFilesPerWorkspace - rank) * 2
}

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".dodo-tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return os.Rename(tmpName, path)
}

func (a *App) recordMRUFile(wsRoot, relPath string) {
	if a.mru == nil {
		a.mru = loadMRUStore(a.cfg.FilePath)
	}
	a.mru.Record(wsRoot, relPath)
}

func (a *App) fileMRUBoost(wsRoot, relPath string) int {
	if a.mru == nil {
		return 0
	}
	return a.mru.Boost(wsRoot, relPath)
}
