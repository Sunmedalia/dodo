package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"dodo/internal/appport"
	"dodo/internal/atomicfile"
	"dodo/internal/ui/runtime"
)

var (
	mruDiskMu     sync.Mutex
	mruPending    = map[string]map[string][]string{}
	mruWriteCh    = make(chan struct{}, 1)
	mruWorkerOnce sync.Once
	uiStateMu     sync.Mutex
)

func ensureMRUWriter() {
	mruWorkerOnce.Do(func() {
		go func() {
			for range mruWriteCh {
				flushPendingMRUWrites()
			}
		}()
	})
}

func flushPendingMRUWrites() {
	for {
		mruDiskMu.Lock()
		var targetPath string
		var updates map[string][]string
		for path, roots := range mruPending {
			targetPath = path
			updates = make(map[string][]string, len(roots))
			for r, entries := range roots {
				cp := make([]string, len(entries))
				copy(cp, entries)
				updates[r] = cp
			}
			delete(mruPending, path)
			break
		}
		mruDiskMu.Unlock()
		if targetPath == "" {
			return
		}
		writeMRUFilesDisk(targetPath, updates)
	}
}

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
	key := mruPath + "|" + wsRoot
	if m.prefs.mruLoadedKey == key {
		return
	}
	m.prefs.mruLoadedKey = key
	m.mruFiles = nil
	if mruPath == "" || wsRoot == "" {
		return
	}
	mruDiskMu.Lock()
	var loaded []string
	var hasPending bool
	if byRoot, ok := mruPending[mruPath]; ok {
		if entries, ok2 := byRoot[wsRoot]; ok2 {
			loaded = append([]string(nil), entries...)
			hasPending = true
		}
	}
	mruDiskMu.Unlock()
	if !hasPending {
		data, err := os.ReadFile(mruPath)
		if err != nil {
			return
		}
		var disk map[string][]string
		if json.Unmarshal(data, &disk) != nil || disk == nil {
			return
		}
		loaded = disk[wsRoot]
	}
	seen := make(map[string]struct{}, len(loaded))
	merged := make([]string, 0, min(maxMRUFilesPerWorkspace, len(loaded)))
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
	cp := make([]string, 0, min(maxMRUFilesPerWorkspace, len(m.mruFiles)))
	for _, p := range m.mruFiles {
		if len(cp) >= maxMRUFilesPerWorkspace {
			break
		}
		if norm := normalizeMRUPath(wsRoot, p); norm != "" {
			cp = append(cp, norm)
		}
	}
	ensureMRUWriter()
	mruDiskMu.Lock()
	if mruPending[mruPath] == nil {
		mruPending[mruPath] = make(map[string][]string)
	}
	mruPending[mruPath][wsRoot] = cp
	mruDiskMu.Unlock()
	select {
	case mruWriteCh <- struct{}{}:
	default:
	}
}

func writeMRUFilesDisk(mruPath string, updates map[string][]string) {
	mruDiskMu.Lock()
	defer mruDiskMu.Unlock()
	disk := map[string][]string{}
	if data, err := os.ReadFile(mruPath); err == nil {
		var parsed map[string][]string
		if json.Unmarshal(data, &parsed) == nil && parsed != nil {
			disk = parsed
		}
	}
	for wsRoot, entries := range updates {
		disk[wsRoot] = entries
	}
	encoded, err := json.MarshalIndent(disk, "", "  ")
	if err != nil || len(encoded) == 0 {
		return
	}
	_ = atomicfile.WriteFile(mruPath, encoded, 0o600)
}

type persistedUIState struct {
	SidebarOpen  *bool `json:"sidebarOpen,omitempty"`
	SidebarWidth int   `json:"sidebarWidth,omitempty"`
}

func (m *WorkbenchModel) uiStateFilePath() string {
	cfgPath := strings.TrimSpace(m.themeState.configPath)
	if cfgPath == "" {
		cfgPath = strings.TrimSpace(m.opts.ConfigPath)
	}
	if cfgPath == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(cfgPath), "ui_state.json")
}

func (m *WorkbenchModel) loadSidebarState() {
	if m == nil || m.store == nil {
		return
	}
	path := m.uiStateFilePath()
	if path == "" {
		return
	}
	uiStateMu.Lock()
	data, err := os.ReadFile(path)
	uiStateMu.Unlock()
	if err != nil {
		return
	}
	var st persistedUIState
	if json.Unmarshal(data, &st) != nil {
		return
	}
	if st.SidebarOpen != nil {
		m.store.SidebarOpen = *st.SidebarOpen
	}
	if st.SidebarWidth > 0 {
		m.store.SetSidebarWidth(st.SidebarWidth)
	}
}

func (m *WorkbenchModel) persistSidebarState() {
	if m == nil || m.store == nil {
		return
	}
	open := m.store.SidebarOpen
	width := m.store.SidebarWidth
	if m.opts.OnSaveSidebarState != nil {
		m.opts.OnSaveSidebarState(open, width)
	}
	path := m.uiStateFilePath()
	if path == "" {
		return
	}
	go func() {
		uiStateMu.Lock()
		defer uiStateMu.Unlock()
		o := open
		encoded, err := json.MarshalIndent(persistedUIState{
			SidebarOpen:  &o,
			SidebarWidth: width,
		}, "", "  ")
		if err != nil || len(encoded) == 0 {
			return
		}
		_ = atomicfile.WriteFile(path, encoded, 0o600)
	}()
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
