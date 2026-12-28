package server

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/bot"
	"dodo/internal/config"
	"dodo/internal/core"
	"dodo/internal/core/events"
	"dodo/internal/orchestration"
	"dodo/internal/server/muxrpc"
)

var (
	_ muxrpc.BotBackend = (*BotService)(nil)
	_ bot.WorkbenchOps  = (*botWorkbenchAdapter)(nil)
)

// BotService owns the Dodo Operator Bot session on the server/daemon and
// exposes muxrpc.BotBackend + appport.BotPort backed exclusively by Dodo's
// framework control services.
type BotService struct {
	disp    *ControlDispatcher
	session *bot.Session
}

// NewBotService creates a BotService attached to disp.
func NewBotService(disp *ControlDispatcher) *BotService {
	if disp == nil || disp.m == nil || disp.k == nil {
		return &BotService{disp: disp}
	}
	svc := &BotService{disp: disp}
	adapter := &botWorkbenchAdapter{
		disp:  disp,
		local: &localAppClient{m: disp.m, disp: disp},
	}
	svc.session = bot.NewSession(bot.Options{
		Ops:            adapter,
		ConfigProvider: svc.loadBotConfig,
		OnEvent:        svc.publishEvent,
	})
	return svc
}

// NewBotServiceWithProviderFactory creates a BotService using a custom LLM
// provider factory (intended for deterministic server tests).
func NewBotServiceWithProviderFactory(disp *ControlDispatcher, factory bot.ProviderFactory) *BotService {
	if disp == nil || disp.m == nil || disp.k == nil {
		return &BotService{disp: disp}
	}
	svc := &BotService{disp: disp}
	adapter := &botWorkbenchAdapter{
		disp:  disp,
		local: &localAppClient{m: disp.m, disp: disp},
	}
	svc.session = bot.NewSession(bot.Options{
		Ops:             adapter,
		ConfigProvider:  svc.loadBotConfig,
		ProviderFactory: factory,
		OnEvent:         svc.publishEvent,
	})
	return svc
}

func (s *BotService) loadBotConfig() (config.BotConfig, string) {
	if s == nil || s.disp == nil || s.disp.k == nil {
		return config.DefaultBotConfig(), ""
	}
	cfg := s.disp.k.Config()
	if s.disp.wb != nil {
		return cfg.Bot, s.disp.wb.storedBotAPIKey(cfg.FilePath)
	}
	key, _ := config.LoadBotAPIKey(cfg.FilePath)
	return cfg.Bot, key
}

func (s *BotService) publishEvent(ev bot.Event) {
	if s == nil || s.disp == nil || s.disp.k == nil {
		return
	}
	detail := ev.Detail
	text := ev.Text
	switch ev.Type {
	case "bot.delta", "bot.done", "bot.error":
		if ev.TurnID != "" {
			detail = ev.TurnID
		}
	case "bot.tool":
		if ev.Tool != nil {
			detail = ev.Tool.Name + ":" + ev.Tool.Status
			if text == "" {
				if ev.Tool.Result != "" {
					text = ev.Tool.Result
				} else {
					text = ev.Tool.Args
				}
			}
		}
	}
	s.disp.k.PublishEvent(events.Event{
		Type:   ev.Type,
		Detail: detail,
		Text:   text,
	})
}

func (s *BotService) requireSession() error {
	if s == nil || s.session == nil {
		return appport.NewError(appport.CodeUnavailable, "Dodo Bot service unavailable")
	}
	return nil
}

// BotSnapshot returns the current Bot session snapshot.
func (s *BotService) BotSnapshot(ctx context.Context) (appport.BotSnapshot, error) {
	if ctx != nil && ctx.Err() != nil {
		return appport.BotSnapshot{}, mapControlErr(ctx.Err())
	}
	if err := s.requireSession(); err != nil {
		return appport.BotSnapshot{}, err
	}
	return s.session.Snapshot(), nil
}

// BotSend starts a new asynchronous Bot turn.
func (s *BotService) BotSend(ctx context.Context, req appport.BotSendRequest) (appport.BotActionResult, error) {
	if ctx != nil && ctx.Err() != nil {
		return appport.BotActionResult{}, mapControlErr(ctx.Err())
	}
	if err := s.requireSession(); err != nil {
		return appport.BotActionResult{}, err
	}
	return s.session.Send(ctx, req)
}

// BotCancel aborts any active Bot turn.
func (s *BotService) BotCancel(ctx context.Context) (appport.BotActionResult, error) {
	if ctx != nil && ctx.Err() != nil {
		return appport.BotActionResult{}, mapControlErr(ctx.Err())
	}
	if err := s.requireSession(); err != nil {
		return appport.BotActionResult{}, err
	}
	return s.session.Cancel(), nil
}

// BotClear resets the Bot conversation history.
func (s *BotService) BotClear(ctx context.Context) (appport.BotActionResult, error) {
	if ctx != nil && ctx.Err() != nil {
		return appport.BotActionResult{}, mapControlErr(ctx.Err())
	}
	if err := s.requireSession(); err != nil {
		return appport.BotActionResult{}, err
	}
	res, err := s.session.Clear(ctx)
	if err != nil {
		return appport.BotActionResult{}, mapControlErr(err)
	}
	return res, nil
}

// BotConfirm approves or denies a pending destructive Bot action.
func (s *BotService) BotConfirm(ctx context.Context, req appport.BotConfirmRequest) (appport.BotActionResult, error) {
	if ctx != nil && ctx.Err() != nil {
		return appport.BotActionResult{}, mapControlErr(ctx.Err())
	}
	if err := s.requireSession(); err != nil {
		return appport.BotActionResult{}, err
	}
	return s.session.Confirm(req)
}

// WaitIdle blocks until any in-flight Bot turn finishes.
func (s *BotService) WaitIdle(ctx context.Context) error {
	if s == nil || s.session == nil {
		return nil
	}
	return s.session.WaitIdle(ctx)
}

// Close cancels active work and closes the Bot session.
func (s *BotService) Close() {
	if s != nil && s.session != nil {
		s.session.Close()
	}
}

// botWorkbenchAdapter implements bot.WorkbenchOps strictly via Dodo's
// ControlDispatcher, WorkbenchDomainService, and core domain services.
type botWorkbenchAdapter struct {
	disp  *ControlDispatcher
	local *localAppClient
}

// --- MuxOps ---

func (a *botWorkbenchAdapter) ListWorkspaces(ctx context.Context) (appport.WorkspaceSnapshot, error) {
	return a.local.ListWorkspaces(ctx)
}

func (a *botWorkbenchAdapter) NewWorkspace(ctx context.Context, title, worktree, baseRef string, noSetup bool) (appport.WorkspaceInfo, error) {
	if wt := strings.TrimSpace(worktree); wt != "" {
		ws, err := a.disp.wb.WorkbenchCreateWorktree(ctx, appport.WorktreeCreateRequest{
			Name:        wt,
			BaseRef:     strings.TrimSpace(baseRef),
			InitialKind: string(core.PaneTerminal),
			NoSetup:     noSetup,
		})
		if err != nil {
			return appport.WorkspaceInfo{}, mapControlErr(err)
		}
		if t := strings.TrimSpace(title); t != "" {
			_ = a.local.RenameWorkspace(ctx, ws.Ref, t)
			ws.Title = t
		}
		return ws, nil
	}
	ws, err := a.disp.NewWorkspaceDomain(ctx, muxrpc.NewWorkspaceRequest{
		Title:   strings.TrimSpace(title),
		Kind:    string(core.PaneTerminal),
		NoSetup: noSetup,
	})
	if err != nil {
		return appport.WorkspaceInfo{}, mapControlErr(err)
	}
	return workspaceInfoToAppPort(ws), nil
}

func (a *botWorkbenchAdapter) KillWorkspace(ctx context.Context, target string, removeWorktree, force bool) error {
	_, err := a.disp.KillWorkspaceDomain(ctx, muxrpc.TargetRequest{
		Target:         target,
		RemoveWorktree: removeWorktree,
		Force:          force,
	})
	return mapControlErr(err)
}

func (a *botWorkbenchAdapter) NewTab(ctx context.Context, req appport.NewTabRequest) (appport.NewTabResult, error) {
	return a.local.NewTab(ctx, req)
}

func (a *botWorkbenchAdapter) SplitPane(ctx context.Context, req appport.SplitRequest) (appport.PaneInfo, error) {
	return a.local.SplitPane(ctx, req)
}

func (a *botWorkbenchAdapter) ClosePane(ctx context.Context, target string, force bool) error {
	if ctx != nil && ctx.Err() != nil {
		return mapControlErr(ctx.Err())
	}
	_, err := a.disp.KillPaneDomain(muxrpc.TargetRequest{Target: target, Force: force})
	return mapControlErr(err)
}

func (a *botWorkbenchAdapter) FocusPane(ctx context.Context, target string) error {
	return a.local.FocusPane(ctx, target)
}

func (a *botWorkbenchAdapter) HidePane(ctx context.Context, target string) error {
	return a.local.HidePane(ctx, target)
}

func (a *botWorkbenchAdapter) ShowPane(ctx context.Context, target string) error {
	return a.local.ShowPane(ctx, target)
}

func (a *botWorkbenchAdapter) SendKeys(ctx context.Context, req appport.TerminalSendRequest) error {
	return a.local.SendTerminalKeys(ctx, req)
}

func (a *botWorkbenchAdapter) CapturePane(ctx context.Context, target string, lines int) (appport.TerminalCapture, error) {
	return a.local.CapturePane(ctx, target, lines)
}

func (a *botWorkbenchAdapter) WaitPane(ctx context.Context, req bot.WaitPaneRequest) (bot.WaitPaneResult, error) {
	res, err := a.disp.WaitPaneDomain(ctx, muxrpc.WaitRequest{
		Target:          req.Target,
		Idle:            req.Idle,
		Match:           req.Match,
		Exit:            req.Exit,
		ExternalState:   req.ExternalState,
		TimeoutMs:       req.TimeoutMs,
		LastLines:       req.LastLines,
		ScrollbackLines: req.ScrollbackLines,
		Capture:         true,
	})
	out := bot.WaitPaneResult{
		Matched:    res.Matched,
		Reason:     res.Reason,
		PaneRef:    res.PaneRef,
		PaneUID:    res.PaneUID,
		State:      res.State,
		MatchedHit: res.MatchedLine,
	}
	if res.Capture != nil {
		out.TailText = res.Capture.Text
		if res.Capture.Exited {
			ec := res.Capture.ExitCode
			out.ExitCode = &ec
		}
	}
	if err != nil {
		return out, mapControlErr(err)
	}
	return out, nil
}

func (a *botWorkbenchAdapter) ListScripts(ctx context.Context, workspace string) (appport.ScriptsListResult, error) {
	return a.local.ListScripts(ctx, workspace)
}

func (a *botWorkbenchAdapter) RunScript(ctx context.Context, req appport.RunScriptRequest) (appport.RunScriptResult, error) {
	return a.local.RunScript(ctx, req)
}

// --- OrchOps ---

func (a *botWorkbenchAdapter) ListRuns(ctx context.Context) ([]appport.RunSummary, error) {
	return a.local.ListRuns(ctx)
}

func (a *botWorkbenchAdapter) CreateRun(ctx context.Context, title string) (string, error) {
	return a.local.CreateRun(ctx, title)
}

func (a *botWorkbenchAdapter) CreateTask(ctx context.Context, req appport.CreateTaskRequest) (appport.RunActionResult, error) {
	return a.local.CreateTask(ctx, req)
}

func (a *botWorkbenchAdapter) StartWorker(ctx context.Context, req appport.StartWorkerRequest) (appport.RunActionResult, error) {
	return a.local.StartWorker(ctx, req)
}

func (a *botWorkbenchAdapter) StopWorker(ctx context.Context, workerID string) error {
	return a.local.StopWorker(ctx, workerID)
}

func (a *botWorkbenchAdapter) RetryTask(ctx context.Context, runID, taskID, agent string) error {
	return a.local.RetryTask(ctx, runID, taskID, agent)
}

func (a *botWorkbenchAdapter) DiffRun(ctx context.Context, runID string) (appport.RunActionResult, error) {
	return a.local.DiffRun(ctx, runID)
}

func (a *botWorkbenchAdapter) IntegrateRun(ctx context.Context, runID, confirmedTreeHash string) (appport.RunActionResult, error) {
	return a.local.IntegrateRun(ctx, runID, confirmedTreeHash)
}

func (a *botWorkbenchAdapter) ResolveGate(ctx context.Context, gateID, choice string) error {
	return a.local.ResolveGate(ctx, gateID, choice)
}

func (a *botWorkbenchAdapter) workflowSearchDirs() []struct {
	dir    string
	source string
} {
	var dirs []struct {
		dir    string
		source string
	}
	if root := strings.TrimSpace(a.disp.k.Root()); root != "" {
		dirs = append(dirs, struct {
			dir    string
			source string
		}{dir: filepath.Join(root, ".dodo", "workflows"), source: "project"})
	}
	if cfgPath := strings.TrimSpace(a.disp.k.Config().FilePath); cfgPath != "" {
		dirs = append(dirs, struct {
			dir    string
			source string
		}{dir: filepath.Join(filepath.Dir(cfgPath), "workflows"), source: "global"})
	}
	return dirs
}

func (a *botWorkbenchAdapter) ListWorkflows(ctx context.Context) ([]bot.WorkflowSummary, error) {
	if ctx != nil && ctx.Err() != nil {
		return nil, mapControlErr(ctx.Err())
	}
	seen := make(map[string]bool)
	var out []bot.WorkflowSummary
	for _, sc := range a.workflowSearchDirs() {
		entries, err := os.ReadDir(sc.dir)
		if err != nil {
			continue
		}
		for _, ent := range entries {
			if ent.IsDir() {
				continue
			}
			ext := strings.ToLower(filepath.Ext(ent.Name()))
			if ext != ".yaml" && ext != ".yml" && ext != ".json" {
				continue
			}
			full := filepath.Join(sc.dir, ent.Name())
			raw, rErr := os.ReadFile(full)
			if rErr != nil {
				continue
			}
			wf, pErr := orchestration.ParseWorkflow(raw)
			if pErr != nil || wf == nil {
				continue
			}
			name := strings.TrimSpace(wf.Name)
			if name == "" {
				name = strings.TrimSuffix(ent.Name(), ext)
			}
			if seen[name] {
				continue
			}
			seen[name] = true
			out = append(out, bot.WorkflowSummary{
				Name:   name,
				Source: sc.source,
			})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (a *botWorkbenchAdapter) RunWorkflow(ctx context.Context, name string, vars map[string]string) (appport.RunActionResult, error) {
	target := strings.TrimSpace(name)
	if target == "" {
		return appport.RunActionResult{}, appport.NewError(appport.CodeInvalidArgument, "workflow name is required")
	}
	var wf *orchestration.Workflow
	for _, sc := range a.workflowSearchDirs() {
		entries, err := os.ReadDir(sc.dir)
		if err != nil {
			continue
		}
		for _, ent := range entries {
			if ent.IsDir() {
				continue
			}
			ext := strings.ToLower(filepath.Ext(ent.Name()))
			if ext != ".yaml" && ext != ".yml" && ext != ".json" {
				continue
			}
			full := filepath.Join(sc.dir, ent.Name())
			raw, rErr := os.ReadFile(full)
			if rErr != nil {
				continue
			}
			parsed, pErr := orchestration.ParseWorkflow(raw)
			if pErr != nil || parsed == nil {
				continue
			}
			base := strings.TrimSuffix(ent.Name(), ext)
			if strings.EqualFold(parsed.Name, target) || strings.EqualFold(base, target) || strings.EqualFold(ent.Name(), target) {
				wf = parsed
				break
			}
		}
		if wf != nil {
			break
		}
	}
	if wf == nil {
		return appport.RunActionResult{}, appport.NewError(appport.CodeNotFound, fmt.Sprintf("workflow %q not found in .dodo/workflows", target))
	}
	if len(vars) > 0 && len(wf.Tasks) > 0 {
		for id, step := range wf.Tasks {
			p := step.Prompt
			for k, v := range vars {
				p = strings.ReplaceAll(p, "{{"+k+"}}", v)
			}
			step.Prompt = p
			wf.Tasks[id] = step
		}
	}
	resp, err := a.disp.m.Orchestration().Orchestrate(ctx, orchestration.Request{
		Op:       "workflow.run",
		Workflow: wf,
		Caller:   "dodo-bot",
	})
	if err != nil {
		return appport.RunActionResult{}, mapOrchLocalErr(err)
	}
	return convertOrchActionResult(resp), nil
}

// --- CollabOps ---

func (a *botWorkbenchAdapter) ListGroups(ctx context.Context, includeArchived bool) (appport.GroupListResult, error) {
	return a.local.ListGroups(ctx, includeArchived)
}

func (a *botWorkbenchAdapter) GetGroup(ctx context.Context, groupRef string, limit int) (appport.GroupDetailResult, error) {
	return a.local.GetGroup(ctx, groupRef, limit)
}

func (a *botWorkbenchAdapter) CreateGroup(ctx context.Context, req appport.GroupCreateRequest) (appport.GroupSummary, error) {
	return a.local.CreateGroup(ctx, req)
}

func (a *botWorkbenchAdapter) ListGroupCandidates(ctx context.Context, groupRef string) ([]appport.GroupCandidate, error) {
	return a.local.ListGroupCandidates(ctx, groupRef)
}

func (a *botWorkbenchAdapter) AddGroupMember(ctx context.Context, req appport.GroupAddMemberRequest) (appport.GroupMemberSummary, error) {
	return a.local.AddGroupMember(ctx, req)
}

func (a *botWorkbenchAdapter) RemoveGroupMember(ctx context.Context, req appport.GroupRemoveMemberRequest) (appport.GroupMemberSummary, error) {
	return a.local.RemoveGroupMember(ctx, req)
}

func (a *botWorkbenchAdapter) PostGroupMessage(ctx context.Context, req appport.GroupPostRequest) (appport.GroupPostResult, error) {
	return a.local.PostGroupMessage(ctx, req)
}

func (a *botWorkbenchAdapter) GroupCritique(ctx context.Context, groupRef, targetRef string, aliases []string) (appport.GroupPostResult, error) {
	return a.local.CritiqueGroupRound(ctx, appport.GroupCritiqueRequest{
		Group:    groupRef,
		RoundRef: targetRef,
		Targets:  append([]string(nil), aliases...),
	})
}

func (a *botWorkbenchAdapter) GroupCouncil(ctx context.Context, groupRef, topic string, reviewers []string, summarizer string) (appport.GroupPostResult, error) {
	res, err := a.local.StartGroupCouncil(ctx, appport.GroupCouncilRequest{
		Group:     groupRef,
		Body:      topic,
		Reviewers: append([]string(nil), reviewers...),
		Chair:     summarizer,
	})
	if err != nil {
		return appport.GroupPostResult{}, err
	}
	return appport.GroupPostResult{
		Group:      res.Group,
		Message:    res.Message,
		Dispatches: res.Dispatches,
	}, nil
}

func (a *botWorkbenchAdapter) GroupSummarize(ctx context.Context, groupRef, roundRef, alias string) (appport.GroupPostResult, error) {
	return a.local.SummarizeGroupRound(ctx, groupRef, roundRef, alias)
}

func (a *botWorkbenchAdapter) GroupDecision(ctx context.Context, groupRef, body, replyTo string) (appport.GroupPostResult, error) {
	res, err := a.local.PostGroupDecision(ctx, appport.GroupDecisionRequest{
		Group:    groupRef,
		Body:     body,
		RoundRef: replyTo,
	})
	if err != nil {
		return appport.GroupPostResult{}, err
	}
	g := res.Group
	return appport.GroupPostResult{
		Group:   &g,
		Message: res.Message,
	}, nil
}

func (a *botWorkbenchAdapter) StopGroup(ctx context.Context, groupRef string) (int, error) {
	return a.local.StopGroup(ctx, groupRef)
}

func (a *botWorkbenchAdapter) ListInbox(ctx context.Context, req appport.InboxListRequest) (appport.InboxListResult, error) {
	return a.local.ListInbox(ctx, req)
}

func (a *botWorkbenchAdapter) SendInbox(ctx context.Context, req appport.InboxSendRequest) (appport.InboxMessageResult, error) {
	return a.local.SendInboxMessage(ctx, req)
}

func (a *botWorkbenchAdapter) AckInbox(ctx context.Context, req appport.InboxAckRequest) (appport.InboxMutationResult, error) {
	return a.local.AckInbox(ctx, req)
}

// --- ObserveOps ---

func (a *botWorkbenchAdapter) GitStatus(ctx context.Context, workspace string) (appport.GitStatusResult, error) {
	return a.local.GitStatus(ctx, appport.GitTargetRequest{Workspace: workspace})
}

func (a *botWorkbenchAdapter) GitDiff(ctx context.Context, workspace, path string, staged bool) (appport.GitDiffResult, error) {
	return a.local.GitDiff(ctx, appport.GitDiffRequest{Workspace: workspace, Path: path, Staged: staged})
}

func (a *botWorkbenchAdapter) WorkspacePS(ctx context.Context, includePorts bool) (appport.WorkspacePSResult, error) {
	return a.local.WorkspacePS(ctx, includePorts, false)
}

func (a *botWorkbenchAdapter) ListPorts(ctx context.Context, workspace string) (appport.PortsListResult, error) {
	return a.local.ListPorts(ctx, workspace)
}

func (a *botWorkbenchAdapter) Diagnostics(ctx context.Context) (appport.DiagnosticsSummary, error) {
	return a.local.Diagnostics(ctx)
}

func (a *botWorkbenchAdapter) ListExternalAgents(ctx context.Context) ([]appport.EcosystemExternalHarnessInfo, error) {
	if ctx != nil && ctx.Err() != nil {
		return nil, mapControlErr(ctx.Err())
	}
	cfg := a.disp.k.Config()
	return collectExternalHarnessInfos(a.disp.k.Root(), cfg.ExtraPaths), nil
}
