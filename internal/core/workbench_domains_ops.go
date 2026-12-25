package core

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"dodo/internal/appport"
	"dodo/internal/search"
	"dodo/internal/workspace"
)

const (
	defaultWorkbenchTreeLimit   = 2000
	maxWorkbenchTreeLimit       = 5000
	defaultWorkbenchPreviewSize = 256 * 1024
	defaultWorkbenchSearchLimit = 200
	maxWorkbenchSearchLimit     = 1000
	maxWorkbenchDiffBytes       = 256 * 1024
)

// WorkbenchDomainService owns the transport-free Files, Git/Worktree, and
// Config domain operations backing both muxrpc and localAppClient.
type WorkbenchDomainService struct {
	m *WorkspaceManager
}

func (m *WorkspaceManager) workbenchDomains() *WorkbenchDomainService {
	if m == nil {
		return nil
	}
	if m.workbenchSvc == nil {
		return &WorkbenchDomainService{m: m}
	}
	return m.workbenchSvc
}

func (s *WorkbenchDomainService) resolveWorkbenchWorkspace(wsRef string, wsID int) (int, string, string, error) {
	if s == nil || s.m == nil {
		return 0, "", "", appport.NewError(appport.CodeUnavailable, "workspace manager unavailable")
	}
	m := s.m
	m.mu.RLock()
	defer m.mu.RUnlock()
	var ws *Workspace
	if wsID > 0 {
		ws = m.mux().findWorkspaceByIDLocked(wsID)
		if ws == nil {
			return 0, "", "", appport.NewError(appport.CodeNotFound, fmt.Sprintf("workspace w%d not found", wsID))
		}
	} else {
		t := strings.TrimSpace(wsRef)
		ws = m.mux().findWorkspaceByTargetLocked(t)
		if ws == nil {
			if t == "" {
				return 0, "", "", appport.NewError(appport.CodeNotFound, "no active workspace")
			}
			return 0, "", "", appport.NewError(appport.CodeNotFound, "workspace "+t+" not found")
		}
	}
	return ws.ID, ws.ScopeRef(), filepath.Clean(ws.Root), nil
}

func resolvePathInWorkspace(root, rawPath string) (abs string, rel string, err error) {
	p := strings.TrimSpace(rawPath)
	if p == "" {
		return "", "", appport.NewError(appport.CodeInvalidArgument, "file path is required")
	}
	cleanRoot := filepath.Clean(root)
	if filepath.IsAbs(p) {
		abs = filepath.Clean(p)
	} else {
		abs = filepath.Clean(filepath.Join(cleanRoot, filepath.FromSlash(p)))
	}
	r, relErr := filepath.Rel(cleanRoot, abs)
	if relErr != nil || r == ".." || strings.HasPrefix(r, ".."+string(os.PathSeparator)) {
		return "", "", appport.NewError(appport.CodeInvalidArgument, "path escapes workspace root")
	}
	if realRoot, errR := filepath.EvalSymlinks(cleanRoot); errR == nil {
		if realAbs, errA := filepath.EvalSymlinks(abs); errA == nil {
			if realRel, errRel := filepath.Rel(realRoot, realAbs); errRel != nil || realRel == ".." || strings.HasPrefix(realRel, ".."+string(os.PathSeparator)) {
				return "", "", appport.NewError(appport.CodeInvalidArgument, "path symlink escapes workspace root")
			}
		}
	}
	return abs, filepath.ToSlash(r), nil
}

// --- Files Domain Operations ---

func (s *WorkbenchDomainService) WorkbenchFilesTree(ctx context.Context, req appport.FilesTreeRequest) (appport.FilesTreeResult, error) {
	if ctx != nil && ctx.Err() != nil {
		return appport.FilesTreeResult{}, ctx.Err()
	}
	wsID, wsRef, root, err := s.resolveWorkbenchWorkspace(req.Workspace, req.WorkspaceID)
	if err != nil {
		return appport.FilesTreeResult{}, err
	}
	m := s.m
	if m.backend == nil {
		return appport.FilesTreeResult{}, appport.NewError(appport.CodeUnavailable, "workspace backend unavailable")
	}
	limit := req.Limit
	if limit <= 0 {
		limit = defaultWorkbenchTreeLimit
	}
	if limit > maxWorkbenchTreeLimit {
		limit = maxWorkbenchTreeLimit
	}
	filter := strings.ToLower(strings.TrimSpace(req.Filter))
	if filter != "" {
		allFiles, err := m.backend.ListFiles(ctx, root)
		if err != nil {
			return appport.FilesTreeResult{}, mapWorkbenchBackendErr(err)
		}
		entries := make([]appport.FilesTreeEntry, 0, min(len(allFiles), limit))
		truncated := false
		for _, rel := range allFiles {
			if !strings.Contains(strings.ToLower(rel), filter) {
				continue
			}
			if len(entries) >= limit {
				truncated = true
				break
			}
			entries = append(entries, appport.FilesTreeEntry{
				Path:    filepath.Join(root, filepath.FromSlash(rel)),
				RelPath: filepath.ToSlash(rel),
				Name:    filepath.ToSlash(rel),
				Depth:   0,
				Dir:     false,
			})
		}
		return appport.FilesTreeResult{
			WorkspaceID:  wsID,
			WorkspaceRef: wsRef,
			Root:         root,
			Entries:      entries,
			Truncated:    truncated,
		}, nil
	}

	expanded := make(map[string]bool, len(req.Expanded))
	for _, raw := range req.Expanded {
		if abs, _, pathErr := resolvePathInWorkspace(root, raw); pathErr == nil {
			expanded[abs] = true
		}
	}
	rawEntries, truncated, err := m.backend.ReadTree(ctx, root, expanded, limit)
	if err != nil {
		return appport.FilesTreeResult{}, mapWorkbenchBackendErr(err)
	}
	entries := make([]appport.FilesTreeEntry, 0, len(rawEntries))
	for _, ent := range rawEntries {
		abs := filepath.Clean(ent.Path)
		rel := ent.Name
		if r, rErr := filepath.Rel(root, abs); rErr == nil {
			rel = filepath.ToSlash(r)
		}
		entries = append(entries, appport.FilesTreeEntry{
			Path:     abs,
			RelPath:  rel,
			Name:     ent.Name,
			Depth:    ent.Depth,
			Dir:      ent.Dir,
			Expanded: ent.Dir && expanded[abs],
		})
	}
	return appport.FilesTreeResult{
		WorkspaceID:  wsID,
		WorkspaceRef: wsRef,
		Root:         root,
		Entries:      entries,
		Truncated:    truncated,
	}, nil
}

func (s *WorkbenchDomainService) WorkbenchFilePreview(ctx context.Context, req appport.FilePreviewRequest) (appport.FilePreviewResult, error) {
	if ctx != nil && ctx.Err() != nil {
		return appport.FilePreviewResult{}, ctx.Err()
	}
	wsID, _, root, err := s.resolveWorkbenchWorkspace(req.Workspace, req.WorkspaceID)
	if err != nil {
		return appport.FilePreviewResult{}, err
	}
	m := s.m
	if m.backend == nil {
		return appport.FilePreviewResult{}, appport.NewError(appport.CodeUnavailable, "workspace backend unavailable")
	}
	abs, rel, err := resolvePathInWorkspace(root, req.Path)
	if err != nil {
		return appport.FilePreviewResult{}, err
	}
	fi, statErr := m.backend.Stat(ctx, abs)
	if statErr != nil {
		if errors.Is(statErr, os.ErrNotExist) {
			return appport.FilePreviewResult{}, appport.NewError(appport.CodeNotFound, "file not found: "+rel)
		}
		return appport.FilePreviewResult{}, mapWorkbenchBackendErr(statErr)
	}
	if fi.IsDir {
		return appport.FilePreviewResult{}, appport.NewError(appport.CodeInvalidArgument, "cannot preview directory: "+rel)
	}
	maxBytes := req.MaxBytes
	if maxBytes <= 0 {
		maxBytes = defaultWorkbenchPreviewSize
	}
	if maxBytes > maxPreviewFileBytes {
		maxBytes = maxPreviewFileBytes
	}
	preview, err := m.backend.ReadPreview(ctx, abs, maxBytes)
	if err != nil {
		return appport.FilePreviewResult{}, mapWorkbenchBackendErr(err)
	}
	lang := strings.TrimPrefix(strings.ToLower(filepath.Ext(abs)), ".")
	if bytes.IndexByte(preview.Data, 0) >= 0 || !utf8.Valid(preview.Data) {
		return appport.FilePreviewResult{
			WorkspaceID: wsID,
			Root:        root,
			Path:        abs,
			RelPath:     rel,
			Lines:       []string{},
			TotalLines:  0,
			StartLine:   1,
			Size:        preview.Size,
			Truncated:   preview.Truncated,
			Binary:      true,
			Language:    lang,
		}, nil
	}
	decoded, _, _ := workspace.DecodeText(preview.Data)
	allLines := strings.Split(decoded, "\n")
	totalLines := len(allLines)
	startLine := req.StartLine
	if startLine < 1 {
		startLine = 1
	}
	startIdx := startLine - 1
	if startIdx > totalLines {
		startIdx = totalLines
	}
	sliced := allLines[startIdx:]
	truncated := preview.Truncated
	if req.MaxLines > 0 && len(sliced) > req.MaxLines {
		sliced = sliced[:req.MaxLines]
		truncated = true
	}
	outLines := make([]string, len(sliced))
	copy(outLines, sliced)
	return appport.FilePreviewResult{
		WorkspaceID: wsID,
		Root:        root,
		Path:        abs,
		RelPath:     rel,
		Lines:       outLines,
		TotalLines:  totalLines,
		StartLine:   startLine,
		Size:        preview.Size,
		Truncated:   truncated,
		Binary:      false,
		Language:    lang,
	}, nil
}

func (s *WorkbenchDomainService) WorkbenchFilesSearch(ctx context.Context, req appport.FileSearchRequest) (appport.FileSearchResult, error) {
	if ctx != nil && ctx.Err() != nil {
		return appport.FileSearchResult{}, ctx.Err()
	}
	wsID, _, root, err := s.resolveWorkbenchWorkspace(req.Workspace, req.WorkspaceID)
	if err != nil {
		return appport.FileSearchResult{}, err
	}
	m := s.m
	if m.backend == nil {
		return appport.FileSearchResult{}, appport.NewError(appport.CodeUnavailable, "workspace backend unavailable")
	}
	query := strings.TrimSpace(req.Query)
	if query == "" {
		return appport.FileSearchResult{
			WorkspaceID: wsID,
			Root:        root,
			Query:       "",
			Hits:        []appport.FileSearchHit{},
		}, nil
	}
	limit := req.Limit
	if limit <= 0 {
		limit = defaultWorkbenchSearchLimit
	}
	if limit > maxWorkbenchSearchLimit {
		limit = maxWorkbenchSearchLimit
	}
	hits, truncated, err := m.backend.Search(ctx, root, query, search.Options{
		Regex:   req.Regex,
		Case:    req.CaseSensitive,
		Include: strings.TrimSpace(req.Include),
		Exclude: strings.TrimSpace(req.Exclude),
	}, nil)
	if err != nil {
		return appport.FileSearchResult{}, mapWorkbenchBackendErr(err)
	}
	out := make([]appport.FileSearchHit, 0, min(len(hits), limit))
	for _, h := range hits {
		if len(out) >= limit {
			truncated = true
			break
		}
		abs := h.Path
		if !filepath.IsAbs(abs) {
			abs = filepath.Join(root, filepath.FromSlash(abs))
		}
		abs = filepath.Clean(abs)
		rel := filepath.ToSlash(h.Path)
		if r, rErr := filepath.Rel(root, abs); rErr == nil && !strings.HasPrefix(r, "..") {
			rel = filepath.ToSlash(r)
		}
		out = append(out, appport.FileSearchHit{
			Path:    abs,
			RelPath: rel,
			Line:    h.Line,
			Column:  h.Column,
			Text:    h.Text,
		})
	}
	return appport.FileSearchResult{
		WorkspaceID: wsID,
		Root:        root,
		Query:       query,
		Hits:        out,
		Truncated:   truncated,
	}, nil
}

func workspaceInfoFromWorkspaceLocked(ws *Workspace, activeWSID int) appport.WorkspaceInfo {
	if ws == nil {
		return appport.WorkspaceInfo{}
	}
	tabs := make([]appport.TabInfo, 0, len(ws.tabs))
	for i, tab := range ws.tabs {
		if tab == nil {
			continue
		}
		tabs = append(tabs, appport.TabInfo{
			ID:           tab.ID,
			WorkspaceID:  ws.ID,
			Index:        i + 1,
			Ref:          tab.ScopeRef(ws.ID),
			UID:          tab.UID,
			Title:        tab.Title,
			Active:       tab == ws.WorkspaceTab,
			ActivePaneID: tab.ActivePaneID,
			ZoomedPaneID: tab.ZoomedPaneID,
			PaneCount:    len(tab.allPaneIDs()),
			HiddenCount:  len(tab.Hidden),
		})
	}
	var activeTabID, activePaneID, zoomedPaneID int
	var activePaneUID string
	if ws.WorkspaceTab != nil {
		activeTabID = ws.WorkspaceTab.ID
		activePaneID = ws.WorkspaceTab.ActivePaneID
		zoomedPaneID = ws.WorkspaceTab.ZoomedPaneID
		if p := ws.Panes[activePaneID]; p != nil {
			activePaneUID = p.UID
		}
	}
	var setupState, setupMsg string
	if st := ws.SetupStatus(); st != nil {
		setupState = st.State
		setupMsg = st.Message
	}
	return appport.WorkspaceInfo{
		ID:            ws.ID,
		Ref:           ws.ScopeRef(),
		UID:           ws.UID,
		Title:         ws.DisplayTitle(),
		Root:          ws.Root,
		Branch:        ws.Branch,
		IsWorktree:    ws.IsWorktree,
		Active:        ws.ID == activeWSID,
		ActiveTabID:   activeTabID,
		ActivePaneID:  activePaneID,
		ActivePaneUID: activePaneUID,
		ZoomedPaneID:  zoomedPaneID,
		SetupState:    setupState,
		SetupMessage:  setupMsg,
		Tabs:          tabs,
	}
}

func mapWorkbenchBackendErr(err error) error {
	if err == nil {
		return nil
	}
	var ae *appport.AppError
	if errors.As(err, &ae) && ae != nil {
		return err
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	if errors.Is(err, os.ErrNotExist) {
		return appport.WrapError(appport.CodeNotFound, err.Error(), err)
	}
	if errors.Is(err, ErrSwitchInProgress) {
		return appport.WrapError(appport.CodeBusy, err.Error(), err)
	}
	return appport.WrapError(appport.CodeInvalidArgument, err.Error(), err)
}
