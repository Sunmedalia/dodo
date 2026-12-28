package server

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"unicode/utf8"

	"dodo/internal/appport"
	"dodo/internal/core"
	"dodo/internal/search"
	"dodo/internal/term/fuzzy"
	"dodo/internal/workspace"
)

const (
	defaultWorkbenchTreeLimit   = 2000
	maxWorkbenchTreeLimit       = 5000
	defaultWorkbenchPreviewSize = core.MaxPreviewFileBytes
	defaultWorkbenchSearchLimit = 200
	maxWorkbenchSearchLimit     = 1000
	maxWorkbenchDiffBytes       = 256 * 1024
)

// WorkbenchDomainService owns the transport-free Files, Git/Worktree, and
// Config domain operations backing both muxrpc and localAppClient.
type WorkbenchDomainService struct {
	m            *core.WorkspaceManager
	k            *core.Kernel
	botKeyMu     sync.RWMutex
	memBotKey    string
	memBotKeySet bool
}

// NewWorkbenchDomainService constructs a WorkbenchDomainService bound to mgr.
func NewWorkbenchDomainService(mgr *core.WorkspaceManager) *WorkbenchDomainService {
	if mgr == nil {
		return nil
	}
	return &WorkbenchDomainService{m: mgr, k: mgr.Kernel()}
}

func (s *WorkbenchDomainService) resolveWorkbenchWorkspace(wsRef string, wsID int) (int, string, string, error) {
	if s == nil || s.m == nil || s.k == nil {
		return 0, "", "", appport.NewError(appport.CodeUnavailable, "workspace manager unavailable")
	}
	var rw core.ResolvedWorkspace
	var err error
	if wsID > 0 {
		rw, err = s.k.ResolveWorkspaceByID(wsID)
	} else {
		rw, err = s.k.ResolveWorkspaceTarget(wsRef)
	}
	if err != nil {
		return 0, "", "", err
	}
	return rw.ID, rw.Ref, filepath.Clean(rw.Root), nil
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
	backend := s.k.Backend()
	if backend == nil {
		return appport.FilesTreeResult{}, appport.NewError(appport.CodeUnavailable, "workspace backend unavailable")
	}
	limit := req.Limit
	if limit <= 0 {
		limit = defaultWorkbenchTreeLimit
	}
	if limit > maxWorkbenchTreeLimit {
		limit = maxWorkbenchTreeLimit
	}
	rawFilter := strings.TrimSpace(req.Filter)
	filter := strings.ToLower(rawFilter)
	if filter != "" || req.Flat {
		allFiles, err := backend.ListFiles(ctx, root)
		if err != nil {
			return appport.FilesTreeResult{}, mapWorkbenchBackendErr(err)
		}
		normalizeFile := func(raw string) (abs, relSlash string) {
			cleaned := filepath.Clean(raw)
			if filepath.IsAbs(cleaned) {
				abs = cleaned
				if r, rErr := filepath.Rel(root, abs); rErr == nil && !strings.HasPrefix(r, "..") {
					relSlash = filepath.ToSlash(r)
				} else {
					relSlash = filepath.ToSlash(cleaned)
				}
				return abs, relSlash
			}
			relSlash = filepath.ToSlash(cleaned)
			abs = filepath.Join(root, filepath.FromSlash(relSlash))
			return abs, relSlash
		}
		if filter == "" {
			entries := make([]appport.FilesTreeEntry, 0, min(len(allFiles), limit))
			truncated := len(allFiles) > limit
			for _, raw := range allFiles {
				if len(entries) >= limit {
					break
				}
				abs, relSlash := normalizeFile(raw)
				entries = append(entries, appport.FilesTreeEntry{
					Path:    abs,
					RelPath: relSlash,
					Name:    relSlash,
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
		type scoredFile struct {
			abs   string
			rel   string
			score int
		}
		fq := fuzzy.Prepare(rawFilter)
		scored := make([]scoredFile, 0, min(len(allFiles), limit))
		for _, raw := range allFiles {
			abs, relSlash := normalizeFile(raw)
			if fq.Possible(relSlash) {
				if res := fq.Score(relSlash, true); res.Matched {
					scored = append(scored, scoredFile{abs: abs, rel: relSlash, score: res.Score})
					continue
				}
			}
			if strings.Contains(strings.ToLower(relSlash), filter) {
				scored = append(scored, scoredFile{abs: abs, rel: relSlash, score: 0})
			}
		}
		sort.SliceStable(scored, func(i, j int) bool {
			if scored[i].score != scored[j].score {
				return scored[i].score > scored[j].score
			}
			if len(scored[i].rel) != len(scored[j].rel) {
				return len(scored[i].rel) < len(scored[j].rel)
			}
			return scored[i].rel < scored[j].rel
		})
		truncated := len(scored) > limit
		n := min(len(scored), limit)
		entries := make([]appport.FilesTreeEntry, 0, n)
		for i := 0; i < n; i++ {
			entries = append(entries, appport.FilesTreeEntry{
				Path:    scored[i].abs,
				RelPath: scored[i].rel,
				Name:    scored[i].rel,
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
	rawEntries, truncated, err := backend.ReadTree(ctx, root, expanded, limit)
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
	backend := s.k.Backend()
	if backend == nil {
		return appport.FilePreviewResult{}, appport.NewError(appport.CodeUnavailable, "workspace backend unavailable")
	}
	abs, rel, err := resolvePathInWorkspace(root, req.Path)
	if err != nil {
		return appport.FilePreviewResult{}, err
	}
	fi, statErr := backend.Stat(ctx, abs)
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
	if maxBytes > core.MaxPreviewFileBytes {
		maxBytes = core.MaxPreviewFileBytes
	}
	preview, err := backend.ReadPreview(ctx, abs, maxBytes)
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
	backend := s.k.Backend()
	if backend == nil {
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
	hits, truncated, err := backend.Search(ctx, root, query, search.Options{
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
	if errors.Is(err, core.ErrSwitchInProgress) {
		return appport.WrapError(appport.CodeBusy, err.Error(), err)
	}
	return appport.WrapError(appport.CodeInvalidArgument, err.Error(), err)
}
