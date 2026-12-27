package daemon

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"dodo/internal/filelock"
)

// Project combines a live registry entry with the per-config recent list.
// A process that misses a ping is never a candidate for a second launch.
type Project struct {
	Root, Socket, ID string
	Status           WelcomeResponse
	Unavailable      bool
	Recent           bool
	RecentIndex      int
	Missing          bool
}

func (p Project) Running() bool { return p.Socket != "" && !p.Unavailable }
func (p Project) Switchable() bool {
	return !p.Unavailable && (!p.Running() || (p.Status.ProjectSwitch && p.Status.ProtocolVersion == ProtocolVersion))
}

const maxConcurrentProjectPings = 8

func readProjectMetadata(dir, cfg, onlyRoot string) ([]Metadata, error) {
	// Read metadata without performing the cleanup done by ListInDir.
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var metas []Metadata
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".json") || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		meta, err := ReadMetadata(filepath.Join(dir, e.Name()))
		if err != nil || meta.Root == "" || CanonicalPath(meta.ConfigPath) != cfg {
			continue
		}
		if onlyRoot != "" && CanonicalPath(meta.Root) != onlyRoot {
			continue
		}
		metas = append(metas, meta)
	}
	return metas, nil
}

func probeProjectMetas(dir, cfg string, metas []Metadata) []Project {
	if len(metas) == 0 {
		return nil
	}
	type probeResult struct {
		project Project
		ok      bool
	}
	results := make([]probeResult, len(metas))
	probeOne := func(i int, meta Metadata) {
		sock := meta.SocketPath
		if sock == "" {
			sock = DaemonEndpoint(dir, cfg, meta.ID)
		}
		status, err := Ping(sock, pingTimeout)
		if err != nil && !processAlive(meta.PID) {
			return
		}
		root := CanonicalPath(meta.Root)
		results[i] = probeResult{
			ok: true,
			project: Project{
				Root:        root,
				Socket:      sock,
				ID:          meta.ID,
				Status:      status,
				Unavailable: err != nil || status.ID != meta.ID || CanonicalPath(status.Root) != root,
				RecentIndex: -1,
			},
		}
	}
	if len(metas) == 1 {
		probeOne(0, metas[0])
	} else {
		sem := make(chan struct{}, min(maxConcurrentProjectPings, len(metas)))
		var wg sync.WaitGroup
		for i, meta := range metas {
			wg.Add(1)
			sem <- struct{}{}
			go func(idx int, m Metadata) {
				defer wg.Done()
				defer func() { <-sem }()
				probeOne(idx, m)
			}(i, meta)
		}
		wg.Wait()
	}

	var projects []Project
	byRoot := map[string]int{}
	for _, res := range results {
		if !res.ok {
			continue
		}
		p := res.project
		if i, ok := byRoot[p.Root]; ok {
			if !p.Unavailable && (projects[i].Unavailable || p.Status.StartedAt.After(projects[i].Status.StartedAt)) {
				projects[i] = p
			}
			continue
		}
		byRoot[p.Root] = len(projects)
		projects = append(projects, p)
	}
	return projects
}

// ProjectForRoot probes only registry entries matching targetRoot under cfg,
// avoiding unrelated daemon pings and history reads while holding registry locks.
func ProjectForRoot(cfg, targetRoot string) (Project, bool, error) {
	dir, err := RuntimeDir(cfg)
	if err != nil {
		return Project{}, false, err
	}
	cfg = CanonicalPath(cfg)
	targetRoot = CanonicalPath(targetRoot)
	metas, err := readProjectMetadata(dir, cfg, targetRoot)
	if err != nil {
		return Project{}, false, err
	}
	projects := probeProjectMetas(dir, cfg, metas)
	if len(projects) == 0 {
		return Project{}, false, nil
	}
	return projects[0], true, nil
}

func Projects(cfg string) ([]Project, error) {
	dir, err := RuntimeDir(cfg)
	if err != nil {
		return nil, err
	}
	cfg = CanonicalPath(cfg)
	metas, err := readProjectMetadata(dir, cfg, "")
	if err != nil {
		return nil, err
	}
	projects := probeProjectMetas(dir, cfg, metas)
	byRoot := make(map[string]int, len(projects))
	for i, p := range projects {
		projects[i].RecentIndex = -1
		byRoot[p.Root] = i
	}
	recent, err := readProjects(cfg)
	for idx, root := range recent {
		if i, ok := byRoot[root]; ok {
			if !projects[i].Recent {
				projects[i].Recent = true
				projects[i].RecentIndex = idx
			}
			continue
		}
		leafLink := isLeafSymlink(root)
		canon := CanonicalPath(root)
		if !leafLink && canon != "" && canon != root {
			if i, ok := byRoot[canon]; ok {
				if !projects[i].Recent {
					projects[i].Recent = true
					projects[i].RecentIndex = idx
				}
				continue
			}
		}
		st, statErr := os.Stat(root)
		missing := errors.Is(statErr, os.ErrNotExist) || (statErr == nil && !st.IsDir())
		displayRoot := root
		if !leafLink && canon != "" {
			displayRoot = canon
		}
		if i, ok := byRoot[displayRoot]; ok {
			if !projects[i].Recent {
				projects[i].Recent = true
				projects[i].RecentIndex = idx
			}
			continue
		}
		byRoot[displayRoot] = len(projects)
		projects = append(projects, Project{Root: displayRoot, Recent: true, RecentIndex: idx, Missing: missing})
	}
	return projects, err
}

func isLeafSymlink(path string) bool {
	if path == "" {
		return false
	}
	p := filepath.Clean(path)
	if p == "/" || p == "." {
		return false
	}
	st, err := os.Lstat(p)
	return err == nil && st.Mode()&os.ModeSymlink != 0
}

func projectFile(cfg string) string { return CanonicalPath(cfg) + ".projects.json" }
func readProjects(cfg string) ([]string, error) {
	data, err := os.ReadFile(projectFile(cfg))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var roots []string
	err = json.Unmarshal(data, &roots)
	return roots, err
}

func UpdateRecentProject(cfg, root string, remove bool) error {
	// A saved directory may now be a symlink to another recent project.
	// When removing a symlink entry, remove only the stored key even if repeated.
	cfg = CanonicalPath(cfg)
	removeSymlink := remove && isLeafSymlink(root)
	if !remove {
		root = CanonicalPath(root)
	}
	if root == "" || cfg == "" {
		return fmt.Errorf("missing project or config path")
	}
	canonRoot := ""
	if !removeSymlink {
		canonRoot = CanonicalPath(root)
	}
	path := projectFile(cfg)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	unlock, err := filelock.Acquire(path)
	if err != nil {
		return err
	}
	defer unlock()
	roots, err := readProjects(cfg)
	if err != nil {
		return err
	}
	roots = slices.DeleteFunc(roots, func(s string) bool {
		if s == root {
			return true
		}
		if removeSymlink || canonRoot == "" {
			return false
		}
		if remove && isLeafSymlink(s) {
			return false
		}
		return CanonicalPath(s) == canonRoot
	})
	if !remove {
		roots = append([]string{root}, roots...)
	}
	data, err := json.Marshal(roots[:min(50, len(roots))])
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".projects-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), path)
}
