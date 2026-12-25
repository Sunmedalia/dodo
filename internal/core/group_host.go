package core

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"dodo/internal/config"
	"dodo/internal/core/agentctrl"
	"dodo/internal/core/events"
	"dodo/internal/core/grouporch"
	"dodo/internal/core/ports"
	gitservice "dodo/internal/git"
	"dodo/internal/group"
	"dodo/internal/inbox"
	o "dodo/internal/orchestration"
	"dodo/internal/toolpath"
)

var (
	_ grouporch.WorkspaceHost  = (*managerGroupWorkspaceHost)(nil)
	_ grouporch.PaneHost       = (*managerGroupPaneHost)(nil)
	_ grouporch.TerminalIOHost = (*managerGroupTerminalIOHost)(nil)
	_ grouporch.RuntimeHost    = (*managerGroupRuntimeHost)(nil)
)

func paneKindToGroupOrch(k PaneKind) grouporch.PaneKind {
	switch k {
	case PaneAgent:
		return grouporch.PaneKindAgent
	case PaneTerminal:
		return grouporch.PaneKindTerminal
	case PaneGroup:
		return grouporch.PaneKindGroup
	default:
		return grouporch.PaneKindOther
	}
}

func paneKindFromGroupOrch(k grouporch.PaneKind) PaneKind {
	switch k {
	case grouporch.PaneKindAgent:
		return PaneAgent
	case grouporch.PaneKindTerminal:
		return PaneTerminal
	case grouporch.PaneKindGroup:
		return PaneGroup
	default:
		return PaneTerminal
	}
}

func paneInfoLocked(ws *Workspace, p *Pane) grouporch.PaneInfo {
	info := grouporch.PaneInfo{
		ID:            p.ID,
		UID:           p.UID,
		Ref:           p.ScopeRef(ws.ID),
		WorkspaceID:   ws.ID,
		WorkspaceUID:  ws.UID,
		WorkspaceRoot: ws.Root,
		Kind:          paneKindToGroupOrch(p.Kind),
		CustomTitle:   p.CustomTitle,
		OwnerGroupID:  p.OwnerGroupID,
		GroupID:       p.GroupID,
		Hidden:        p.tab != nil && p.tab.hiddenIndex(p.ID) >= 0,
		Agent:         p.Agent,
	}
	if p.Kind == PaneTerminal {
		t := p.ActiveTerminal()
		if t == nil || t.IsExited() {
			info.TerminalExited = true
		} else {
			info.TerminalSession = t.ActiveSession()
		}
	}
	if ext := p.ExternalAgentStatus(); ext != nil {
		info.External = &grouporch.ExternalAgentInfo{
			Agent:           ext.Agent,
			State:           ext.State,
			Tool:            ext.Tool,
			Message:         ext.Message,
			SessionID:       ext.SessionID,
			Model:           ext.Model,
			ReasoningEffort: ext.ReasoningEffort,
			UpdatedAt:       ext.UpdatedAt,
		}
	}
	if det := p.DetectedAgentStatus(); det != nil {
		promptLine := ""
		if det.ScreenState != nil {
			promptLine = det.ScreenState.PromptLine
		}
		info.Detected = &grouporch.DetectedAgentInfo{
			Agent:         det.Agent,
			AgentName:     det.AgentName,
			CommandActive: det.CommandActive,
			Running:       det.Running,
			ScreenBlocked: det.IsScreenBlocked(),
			PromptLine:    promptLine,
		}
	}
	return info
}

func sameLocalPath(a, b string) bool {
	ca, cb := filepath.Clean(a), filepath.Clean(b)
	if ra, err := filepath.EvalSymlinks(ca); err == nil {
		ca = filepath.Clean(ra)
	}
	if rb, err := filepath.EvalSymlinks(cb); err == nil {
		cb = filepath.Clean(rb)
	}
	if runtime.GOOS == "windows" {
		return strings.EqualFold(ca, cb)
	}
	return ca == cb
}

// --- WorkspaceHost adapter ---

type managerGroupWorkspaceHost struct {
	m         *WorkspaceManager
	cmdRunner ports.CommandRunner
}

func (h *managerGroupWorkspaceHost) Root() string { return h.m.root }

func (h *managerGroupWorkspaceHost) InboxPath() string {
	path := h.m.Inbox().Path()
	if path == "" {
		path = inbox.DefaultPath("", h.m.root)
	}
	return path
}

func (h *managerGroupWorkspaceHost) IsClosed() bool { return h.m.closed.Load() }

func (h *managerGroupWorkspaceHost) Config() config.Config { return h.m.Config() }

func (h *managerGroupWorkspaceHost) EffectiveUserName() string { return h.m.EffectiveUserName() }

func (h *managerGroupWorkspaceHost) ActiveWorkspaceID() int {
	h.m.mu.RLock()
	defer h.m.mu.RUnlock()
	if ws := h.m.activeWorkspaceLocked(); ws != nil {
		return ws.ID
	}
	return 0
}

func (h *managerGroupWorkspaceHost) WorkspaceRootForPane(paneUID string) string {
	h.m.mu.RLock()
	defer h.m.mu.RUnlock()
	if uid := strings.TrimSpace(paneUID); uid != "" {
		if ws, _, err := h.m.Kernel().resolveTargetRLocked(uid); err == nil && ws != nil {
			return ws.Root
		}
		return ""
	}
	if ws := h.m.activeWorkspaceLocked(); ws != nil {
		return ws.Root
	}
	return ""
}

func (h *managerGroupWorkspaceHost) TargetOS() string {
	h.m.mu.RLock()
	b := h.m.backend
	h.m.mu.RUnlock()
	if b == nil {
		return runtime.GOOS
	}
	return b.Target().OS
}

func (h *managerGroupWorkspaceHost) ResolveToolPath(req toolpath.ResolveRequest) (string, error) {
	h.m.mu.RLock()
	resolver := h.m.backend.ToolResolver()
	h.m.mu.RUnlock()
	if resolver == nil {
		runner := h.cmdRunner
		if runner == nil {
			runner = h.m.cmdRunner
		}
		if path, err := runner.LookPath(req.Primary.Command); err == nil {
			return path, nil
		}
		for _, fb := range req.Fallbacks {
			if path, err := runner.LookPath(fb.Command); err == nil {
				return path, nil
			}
		}
		return "", fmt.Errorf("%s not found", req.Primary.Command)
	}
	res, err := resolver.Resolve(req)
	if err != nil {
		return "", err
	}
	return res.Path, nil
}

func (h *managerGroupWorkspaceHost) ResolveExternalLaunch(ctx context.Context, agentID, model, effort string) (agentctrl.ExternalLaunchSpec, bool, error) {
	h.m.mu.RLock()
	resolver := h.m.backend.ToolResolver()
	h.m.mu.RUnlock()
	if resolver == nil {
		return agentctrl.ExternalLaunchSpec{}, false, errors.New("tool resolver unavailable")
	}
	ext, ok := h.m.AgentBackendFor(agentID).(ExternalLaunchBackend)
	if !ok || ext == nil {
		return agentctrl.ExternalLaunchSpec{}, false, nil
	}
	spec, err := ext.ResolveLaunch(ctx, toolResolverAdapter{r: resolver}, "", model, effort, nil)
	return spec, true, err
}

func (h *managerGroupWorkspaceHost) SummarizeWithNativeBackend(ctx context.Context, req agentctrl.SummaryRequest) (string, bool, error) {
	sumBackend, ok := h.m.AgentBackendFor(config.NativeAgentID).(SummaryBackend)
	if !ok || sumBackend == nil {
		return "", false, nil
	}
	out, err := sumBackend.Summarize(ctx, req)
	return out, true, err
}

func (h *managerGroupWorkspaceHost) ResolveOrCreateMemberWorkspace(ctx context.Context, req grouporch.MemberWorkspaceRequest) (grouporch.MemberWorkspaceInfo, error) {
	m := h.m
	var ws *Workspace
	m.mu.RLock()
	root := m.root
	if req.WorkspaceUID != "" {
		for _, cand := range m.workspaces {
			if cand != nil && cand.UID == req.WorkspaceUID {
				ws = cand
				break
			}
		}
	}
	if ws == nil && req.WorktreeMode != group.WorktreeIsolated {
		if req.GroupWorkspaceID > 0 {
			ws = m.workspaceByIDLocked(req.GroupWorkspaceID)
		}
		if ws == nil {
			ws = m.activeWorkspaceLocked()
		}
	}
	if ws != nil {
		root = ws.Root
	}
	m.mu.RUnlock()

	if ws == nil && req.WorktreeMode == group.WorktreeIsolated {
		// Only reopen a registered checkout of this repository. A directory
		// with a matching name alone does not establish worktree ownership.
		// Checking even when req.WorkspaceUID is empty allows switching a
		// member worktree -> shared -> worktree without hitting ErrWorktreeExists.
		trees, err := gitservice.ListWorktrees(ctx, root)
		if err != nil {
			return grouporch.MemberWorkspaceInfo{}, err
		}
		slug := gitservice.SanitizeWorktreeSlug(req.WorktreeName)
		// Git reports physical paths even when the project was opened via a symlink.
		physicalRoot, err := filepath.EvalSymlinks(root)
		if err != nil {
			return grouporch.MemberWorkspaceInfo{}, err
		}
		path := filepath.Join(physicalRoot, ".worktrees", slug)
		for _, tree := range trees {
			if tree.IsMain || tree.Prunable || !sameLocalPath(tree.Path, path) {
				continue
			}
			m.mu.Lock()
			for _, cand := range m.workspaces {
				if cand != nil && cand.IsWorktree && sameLocalPath(cand.Root, path) {
					ws = cand
					break
				}
			}
			if ws == nil {
				ws, _ = m.newWorkspaceLocked(slug, path, true, tree.Branch, "", PaneDiff)
				m.workspaces = append(m.workspaces, ws)
			}
			m.mu.Unlock()
			break
		}
	}

	if ws == nil && req.WorktreeMode == group.WorktreeIsolated {
		runner := h.cmdRunner
		if runner == nil {
			runner = m.cmdRunner
		}
		head, err := runner.Output(ctx, "", "git", "-C", root, "rev-parse", "--verify", "HEAD")
		if err != nil {
			return grouporch.MemberWorkspaceInfo{}, fmt.Errorf("cannot resolve git HEAD for worktree isolation: %w", err)
		}
		wtWS, _, err := m.CreateWorktreeWorkspaceWithOptions(ctx, WorktreeCreateOptions{
			Name:        req.WorktreeName,
			BaseRef:     strings.TrimSpace(string(head)),
			InitialKind: PaneDiff,
			WaitSetup:   true,
		})
		if err != nil {
			return grouporch.MemberWorkspaceInfo{}, err
		}
		ws = wtWS
	}
	if ws == nil {
		return grouporch.MemberWorkspaceInfo{}, errors.New("workspace unavailable")
	}
	m.mu.RLock()
	info := grouporch.MemberWorkspaceInfo{ID: ws.ID, UID: ws.UID, Root: ws.Root}
	m.mu.RUnlock()
	return info, nil
}

// --- RuntimeHost adapter ---

type managerGroupRuntimeHost struct {
	m             *WorkspaceManager
	procInspector ports.ProcessInspector
}

func (h *managerGroupRuntimeHost) PublishEvent(ev events.Event) { h.m.publishEvent(ev) }
func (h *managerGroupRuntimeHost) EmitChange()                  { h.m.emitChange() }
func (h *managerGroupRuntimeHost) EmitStreamPaint()             { h.m.emitStreamPaint() }
func (h *managerGroupRuntimeHost) CurrentEventSeq() uint64      { return h.m.events.CurrentSeq() }
func (h *managerGroupRuntimeHost) SpawnBG(fn func(context.Context)) {
	h.m.spawnBG(fn)
}
func (h *managerGroupRuntimeHost) NewPaneUID() string { return NewEntityUID(UIDPrefixPane) }

func (h *managerGroupRuntimeHost) ProcessAlive(pid int) bool {
	if h.procInspector != nil {
		return h.procInspector.Alive(pid)
	}
	if h.m != nil && h.m.procInspector != nil {
		return h.m.procInspector.Alive(pid)
	}
	return ports.OSProcessInspector{}.Alive(pid)
}

func (h *managerGroupRuntimeHost) Orchestrate(ctx context.Context, req o.Request) (o.Response, error) {
	return h.m.Orchestration().Orchestrate(ctx, req)
}

func (h *managerGroupRuntimeHost) WorkerDiffStat(ctx context.Context, root, base string) string {
	if root == "" || base == "" {
		return ""
	}
	if _, err := os.Stat(root); err != nil {
		return ""
	}
	gctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	tmp, err := os.MkdirTemp("", "dodo-stat-")
	if err != nil {
		return ""
	}
	defer os.RemoveAll(tmp)
	idx, err := snapshotIndex(gctx, root, base, tmp)
	if err != nil {
		return ""
	}
	out, err := workerGit(gctx, root, idx, nil, "diff", "--cached", "--stat", "--no-ext-diff", "--no-textconv", base, "--")
	if err != nil {
		return ""
	}
	return grouporch.TruncateDiffStat(strings.ToValidUTF8(string(out), ""), 6, 500)
}
