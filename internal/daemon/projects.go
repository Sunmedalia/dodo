package daemon

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"dodo/internal/filelock"
)

// Project combines a live registry entry with the per-config recent list.
// A process that misses a ping is never a candidate for a second launch.
type Project struct {
	Root, Socket, ID string
	Status           WelcomeResponse
	Unavailable      bool
	Recent           bool
}

func (p Project) Running() bool { return p.Socket != "" && !p.Unavailable }
func (p Project) Switchable() bool {
	return !p.Unavailable && (!p.Running() || (p.Status.ProjectSwitch && p.Status.ProtocolVersion == ProtocolVersion))
}

func Projects(cfg string) ([]Project, error) {
	dir, err := RuntimeDir(cfg)
	if err != nil {
		return nil, err
	}
	// Read metadata without performing the cleanup done by ListInDir.
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	cfg = CanonicalPath(cfg)
	var projects []Project
	byRoot := map[string]int{}
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".json") || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		meta, err := ReadMetadata(filepath.Join(dir, e.Name()))
		if err != nil || meta.Root == "" || CanonicalPath(meta.ConfigPath) != cfg {
			continue
		}
		sock := meta.SocketPath
		if sock == "" {
			sock = DaemonEndpoint(dir, cfg, meta.ID)
		}
		status, err := Ping(sock, pingTimeout)
		if err != nil && !processAlive(meta.PID) {
			continue
		}
		root := CanonicalPath(meta.Root)
		p := Project{Root: root, Socket: sock, ID: meta.ID, Status: status, Unavailable: err != nil || status.ID != meta.ID || CanonicalPath(status.Root) != root}
		if i, ok := byRoot[root]; ok {
			if !p.Unavailable && (projects[i].Unavailable || status.StartedAt.After(projects[i].Status.StartedAt)) {
				projects[i] = p
			}
			continue
		}
		byRoot[root] = len(projects)
		projects = append(projects, p)
	}
	recent, err := readProjects(cfg)
	for _, root := range recent {
		if i, ok := byRoot[root]; ok {
			projects[i].Recent = true
			continue
		}
		byRoot[root] = len(projects)
		projects = append(projects, Project{Root: root, Recent: true})
	}
	return projects, err
}

func projectFile(cfg string) string { return cfg + ".projects.json" }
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
	// Remove only the stored key, even if the operation is repeated.
	if !remove {
		root = CanonicalPath(root)
	}
	if root == "" || cfg == "" {
		return fmt.Errorf("missing project or config path")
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
	roots = slices.DeleteFunc(roots, func(s string) bool { return s == root })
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
