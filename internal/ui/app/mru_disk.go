package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"dodo/internal/appport"
	"dodo/internal/atomicfile"
	"dodo/internal/ui/runtime"
)

const maxMRUFilesPerWorkspace = 64

type promptActionKind uint8

const (
	promptNone promptActionKind = iota
	promptRenameTab
	promptRenameWorkspace
	promptRenamePane
	promptNewWorkspace
	promptNewBranch
	promptUserName
)

type toastExpireMsg struct {
	Now time.Time
}

type shutdownResultMsg struct {
	Err error
}

type themePersistResultMsg struct {
	Err error
}

type tabDragState struct {
	active          bool
	dragging        bool
	switchOnRelease bool
	wsID            int
	tabID           int
	startX          int
	lastX           int
	origIndex       int
	curIndex        int
}

type appRuntimePrefsState struct {
	userNamePrompted  bool
	mouseCapture      bool
	mouseCaptureSet   bool
	mruLoadedKey      string
	reviewDefaultMode string
}

func (m *WorkbenchModel) mruFilePath() string {
	cfgPath := strings.TrimSpace(m.themeState.configPath)
	if cfgPath == "" {
		cfgPath = strings.TrimSpace(m.opts.ConfigPath)
	}
	if cfgPath == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(cfgPath), "mru.json")
}

func (m *WorkbenchModel) activeMRUWorkspaceRoot() string {
	if m != nil && m.store != nil {
		if ws := m.store.ActiveWorkspace(); ws != nil && strings.TrimSpace(ws.Root) != "" {
			return filepath.Clean(strings.TrimSpace(ws.Root))
		}
		if len(m.store.Snapshot.Workspaces) > 0 && strings.TrimSpace(m.store.Snapshot.Workspaces[0].Root) != "" {
			return filepath.Clean(strings.TrimSpace(m.store.Snapshot.Workspaces[0].Root))
		}
	}
	return ""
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

func (m *WorkbenchModel) ensureMRULoaded() {
	if m == nil {
		return
	}
	mruPath := m.mruFilePath()
	wsRoot := m.activeMRUWorkspaceRoot()
	if mruPath == "" || wsRoot == "" {
		return
	}
	key := mruPath + "|" + wsRoot
	if m.prefs.mruLoadedKey == key {
		return
	}
	m.prefs.mruLoadedKey = key
	data, err := os.ReadFile(mruPath)
	if err != nil {
		return
	}
	var disk map[string][]string
	if json.Unmarshal(data, &disk) != nil || disk == nil {
		return
	}
	loaded := disk[wsRoot]
	if len(loaded) == 0 && len(m.mruFiles) > 0 {
		return
	}
	seen := make(map[string]struct{}, len(loaded)+len(m.mruFiles))
	merged := make([]string, 0, min(maxMRUFilesPerWorkspace, len(loaded)+len(m.mruFiles)))
	for _, p := range m.mruFiles {
		norm := normalizeMRUPath(wsRoot, p)
		if norm == "" {
			continue
		}
		if _, ok := seen[norm]; ok {
			continue
		}
		seen[norm] = struct{}{}
		merged = append(merged, norm)
	}
	for _, p := range loaded {
		norm := normalizeMRUPath(wsRoot, p)
		if norm == "" {
			continue
		}
		if _, ok := seen[norm]; ok {
			continue
		}
		seen[norm] = struct{}{}
		merged = append(merged, norm)
		if len(merged) >= maxMRUFilesPerWorkspace {
			break
		}
	}
	m.mruFiles = merged
}

func (m *WorkbenchModel) saveMRUFiles() {
	if m == nil {
		return
	}
	mruPath := m.mruFilePath()
	wsRoot := m.activeMRUWorkspaceRoot()
	if mruPath == "" || wsRoot == "" {
		return
	}
	disk := map[string][]string{}
	if data, err := os.ReadFile(mruPath); err == nil {
		var parsed map[string][]string
		if json.Unmarshal(data, &parsed) == nil && parsed != nil {
			disk = parsed
		}
	}
	cp := make([]string, 0, min(maxMRUFilesPerWorkspace, len(m.mruFiles)))
	for _, p := range m.mruFiles {
		if len(cp) >= maxMRUFilesPerWorkspace {
			break
		}
		if norm := normalizeMRUPath(wsRoot, p); norm != "" {
			cp = append(cp, norm)
		}
	}
	disk[wsRoot] = cp
	encoded, err := json.MarshalIndent(disk, "", "  ")
	if err != nil || len(encoded) == 0 {
		return
	}
	_ = atomicfile.WriteFile(mruPath, encoded, 0o600)
}

func (m *WorkbenchModel) persistUserNameCmd(name string) runtime.Cmd {
	if m == nil || m.opts.Client.Config == nil {
		return nil
	}
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		trimmed = "human"
	}
	port := m.opts.Client.Config
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		snap, err := port.UpdateConfig(ctx, appport.ConfigUpdateRequest{
			UserName: &trimmed,
			Persist:  true,
		})
		return shellConfigLoadedMsg{snap: snap, err: err}
	}
}
