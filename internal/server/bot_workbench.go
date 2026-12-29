package server

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"dodo/internal/agentbackend/external"
	"dodo/internal/appport"
	"dodo/internal/bot"
	"dodo/internal/config"
	"dodo/internal/core"
	"dodo/internal/orchestration"
	"dodo/internal/server/muxrpc"
	"dodo/internal/toolpath"
)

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
	return a.waitPaneInternal(ctx, req, nil)
}

func (a *botWorkbenchAdapter) WaitPaneStream(ctx context.Context, req bot.WaitPaneRequest, onOutput func(string) bool) (bot.WaitPaneResult, error) {
	return a.waitPaneInternal(ctx, req, onOutput)
}

func (a *botWorkbenchAdapter) waitPaneInternal(ctx context.Context, req bot.WaitPaneRequest, onOutput func(string) bool) (bot.WaitPaneResult, error) {
	res, err := a.disp.k.WaitPane(ctx, core.KernelWaitRequest{
		Target:             req.Target,
		Idle:               req.Idle,
		Blocked:            req.Blocked,
		Error:              req.Error,
		Match:              req.Match,
		Exit:               req.Exit,
		ExternalState:      req.ExternalState,
		ExternalAgentReady: req.ExternalAgentReady,
		StableMs:           req.StableMs,
		StallMs:            req.StallMs,
		AfterSend:          req.AfterSend,
		PreFeedSeq:         req.PreFeedSeq,
		PreEventSeq:        req.PreEventSeq,
		HasPreEventSeq:     req.HasPreEventSeq,
		JoinWrapped:        req.JoinWrapped,
		TimeoutMs:          req.TimeoutMs,
		LastLines:          req.LastLines,
		ScrollbackLines:    req.ScrollbackLines,
		Capture:            true,
	}, onOutput)

	timedOut := false
	if err != nil {
		var wte *core.KernelWaitTimeoutError
		if errors.As(err, &wte) && wte != nil {
			res = wte.Result
			timedOut = true
			err = nil
		} else if appport.IsCode(err, appport.CodeTimeout) {
			timedOut = true
			err = nil
		} else {
			return bot.WaitPaneResult{}, mapControlErr(err)
		}
	}

	out := bot.WaitPaneResult{
		Matched:            res.Matched && !timedOut,
		TimedOut:           timedOut,
		Reason:             res.Reason,
		PaneRef:            res.PaneRef,
		PaneUID:            res.PaneUID,
		State:              res.State,
		MatchedHit:         res.MatchedLine,
		ExternalAgent:      res.ExternalAgent,
		ExternalAgentState: res.ExternalAgentState,
		ErrorMessage:       res.ErrorMessage,
	}
	if timedOut {
		if out.Reason == "" {
			out.Reason = "timeout"
		}
		if out.State == "" {
			out.State = "timeout"
		}
	}
	if res.BlockInfo != nil {
		out.BlockSource = res.BlockInfo.Source
		out.BlockKind = res.BlockInfo.Kind
		out.BlockSummary = res.BlockInfo.Summary
	}
	if res.Capture != nil {
		out.TailText = res.Capture.Text
		if out.TailText == "" && len(res.Capture.Lines) > 0 {
			out.TailText = strings.Join(res.Capture.Lines, "\n")
		}
		if res.Capture.Info.Exited {
			ec := res.Capture.Info.ExitCode
			out.ExitCode = &ec
		}
	}
	return out, nil
}

func (a *botWorkbenchAdapter) PromptPane(ctx context.Context, req bot.PromptPaneRequest) (bot.PromptPaneResult, error) {
	wait := true
	if req.Wait != nil {
		wait = *req.Wait
	}
	lines := req.LastLines
	if lines <= 0 {
		lines = 120
	}
	var beforeCap appport.TerminalCapture
	var haveBefore bool
	if c, cerr := a.CapturePane(ctx, req.Target, max(lines, 200)); cerr == nil {
		beforeCap = c
		haveBefore = true
	}

	res, err := a.disp.PromptPaneDomain(ctx, muxrpc.PromptRequest{
		Target:          req.Target,
		Prompt:          req.Prompt,
		Wait:            wait,
		TimeoutMs:       req.TimeoutMs,
		LastLines:       lines,
		ScrollbackLines: max(req.ScrollbackLines, lines*2),
		Capture:         true,
		JoinWrapped:     true,
	})
	if err != nil {
		return bot.PromptPaneResult{}, mapControlErr(err)
	}
	out := bot.PromptPaneResult{
		OK:           res.OK,
		PaneRef:      res.PaneRef,
		PaneUID:      res.PaneUID,
		State:        res.State,
		TimedOut:     res.State == "timeout",
		ElapsedMs:    res.ElapsedMs,
		Reply:        res.Reply,
		ErrorMessage: res.ErrorMessage,
	}
	if res.BlockInfo != nil {
		out.BlockSource = res.BlockInfo.Source
		out.BlockKind = res.BlockInfo.Kind
		out.BlockSummary = res.BlockInfo.Summary
	}
	if haveBefore && res.Capture != nil {
		rawText := res.Capture.Text
		if rawText == "" && len(res.Capture.Lines) > 0 {
			rawText = strings.Join(res.Capture.Lines, "\n")
		}
		delta := bot.ExtractHarnessReply(beforeCap.Text, rawText, req.Prompt)
		if delta == "" {
			delta = bot.ComputeDeltaText(beforeCap.Text, rawText)
		}
		out.DeltaText = delta
		if out.Reply == "" {
			out.Reply = delta
		}
	}
	return out, nil
}

func (a *botWorkbenchAdapter) ExecPane(ctx context.Context, req bot.ExecPaneRequest) (bot.ExecPaneResult, error) {
	res, err := a.disp.ExecCommandDomain(ctx, muxrpc.ExecRequest{
		Target:    req.Target,
		Command:   req.Command,
		Create:    req.Create,
		InPane:    true,
		TimeoutMs: req.TimeoutMs,
	})
	if err != nil {
		return bot.ExecPaneResult{}, mapControlErr(err)
	}
	return bot.ExecPaneResult{
		OK:          res.ExitCode == 0,
		WorkspaceID: res.WorkspaceID,
		PaneID:      res.PaneID,
		ExitCode:    res.ExitCode,
		Output:      res.Output,
		ElapsedMs:   res.ElapsedMs,
	}, nil
}

func (a *botWorkbenchAdapter) resolveHarnessBinary(ctx context.Context, harness, model, effort string) (string, []string, []string, error) {
	id := strings.ToLower(strings.TrimSpace(harness))
	if norm, err := config.NormalizeHookAgentID(id); err == nil {
		id = norm
	}
	if ext := a.disp.m.ExternalAgentFor(id); ext != nil {
		if resolver := a.disp.k.ToolResolver(); resolver != nil {
			spec, err := ext.ResolveLaunch(ctx, botToolResolverAdapter{r: resolver}, "", model, effort, nil)
			if err == nil && filepath.IsAbs(spec.Binary) {
				return spec.Binary, append([]string(nil), spec.Args...), append([]string(nil), spec.Env...), nil
			}
		}
	}
	req := toolpath.ResolveRequest{Primary: toolpath.Candidate{Command: id}, DisallowBatch: true}
	if bins := config.HarnessBinaries(id); len(bins) > 0 {
		req.Primary.Command = bins[0]
		for _, alt := range bins[1:] {
			req.Fallbacks = append(req.Fallbacks, toolpath.Candidate{Command: alt})
		}
	}
	if resolver := a.disp.k.ToolResolver(); resolver != nil {
		if res, err := resolver.Resolve(req); err == nil && filepath.IsAbs(res.Path) {
			args, err := external.BuildInteractiveArgs(id, model, effort)
			return res.Path, args, nil, err
		}
	}
	for _, cand := range append([]string{req.Primary.Command}, func() []string {
		var out []string
		for _, f := range req.Fallbacks {
			out = append(out, f.Command)
		}
		return out
	}()...) {
		if path, err := exec.LookPath(cand); err == nil && filepath.IsAbs(path) {
			args, err := external.BuildInteractiveArgs(id, model, effort)
			return path, args, nil, err
		}
	}
	return "", nil, nil, appport.NewError(appport.CodeNotFound, fmt.Sprintf("harness executable for %q not found", id))
}

type botToolResolverAdapter struct {
	r *toolpath.Resolver
}

func (a botToolResolverAdapter) ResolveCommand(command string) (string, error) {
	res, err := a.r.Resolve(toolpath.ResolveRequest{
		Primary:       toolpath.Candidate{Command: command},
		DisallowBatch: true,
	})
	if err != nil {
		return "", err
	}
	return res.Path, nil
}

func (a *botWorkbenchAdapter) ResolveBotWorkspace(target string) (string, error) {
	ws, err := a.disp.k.ResolveWorkspaceTarget(strings.TrimSpace(target))
	if err != nil {
		return "", mapControlErr(err)
	}
	if ws.UID != "" {
		return ws.UID, nil
	}
	return ws.Ref, nil
}

func (a *botWorkbenchAdapter) SpawnBotHarnessPane(ctx context.Context, req bot.BotHarnessSpawnRequest) (bot.BotHarnessPaneInfo, error) {
	wsSpec := strings.TrimSpace(req.Workspace)
	ws, err := a.disp.k.ResolveWorkspaceTarget(wsSpec)
	if err != nil {
		return bot.BotHarnessPaneInfo{}, mapControlErr(err)
	}
	targetSpec := ws.Ref
	binPath, args, env, err := a.resolveHarnessBinary(ctx, req.Harness, req.Model, req.ReasoningLevel)
	if err != nil {
		return bot.BotHarnessPaneInfo{}, err
	}
	launchOpts := external.InteractiveLaunchOpts{
		Program:     binPath,
		ProgramArgs: append(args, req.ExtraArgs...),
		ExtraEnv:    env,
	}
	permMode := config.NormalizeBotPermissionMode(req.PermissionMode)
	if warning := external.ConfigureInteractiveLaunch(ctx, &launchOpts, req.Harness, permMode, ws.Root, req.Model); warning != "" && permMode == config.BotPermReadOnly {
		return bot.BotHarnessPaneInfo{}, appport.NewError(appport.CodeInvalidArgument, warning)
	}

	extraEnv := append([]string(nil), launchOpts.ExtraEnv...)
	extraEnv = append(extraEnv,
		"DODO_BOT_ID="+req.BotID,
		"DODO_BOT_NAME="+req.BotName,
		"DODO_PANE_ROLE=bot",
		"DODO_BOT_PERMISSION_MODE="+permMode,
	)
	if req.SelfPaneUID != "" {
		extraEnv = append(extraEnv, "DODO_BOT_CHAT_PANE_UID="+req.SelfPaneUID)
	}
	if req.SelfPaneRef != "" {
		extraEnv = append(extraEnv, "DODO_BOT_CHAT_PANE_REF="+req.SelfPaneRef)
	}

	title := strings.TrimSpace(req.BotName)
	if title == "" {
		title = req.Harness
	}
	info, err := a.disp.k.SplitPane(core.KernelSplitOptions{
		Target: targetSpec,
		Kind:   core.PaneTerminal,
		TermOpts: core.KernelTerminalSpawnOpts{
			Program:       launchOpts.Program,
			ProgramArgs:   launchOpts.ProgramArgs,
			Dir:           ws.Root,
			Title:         "Bot: " + title,
			ExtraEnv:      extraEnv,
			OwnerBotID:    req.BotID,
			ManagedHidden: true,
		},
	})
	if err != nil {
		return bot.BotHarnessPaneInfo{}, mapControlErr(err)
	}
	return bot.BotHarnessPaneInfo{
		WorkspaceID: info.WorkspaceID,
		PaneID:      info.PaneID,
		PaneUID:     info.UID,
		PaneRef:     info.Ref,
		FeedSeq:     info.FeedSeq,
	}, nil
}

func (a *botWorkbenchAdapter) CloseBotBackingPane(ctx context.Context, paneUID string) error {
	if strings.TrimSpace(paneUID) == "" {
		return nil
	}
	if ctx != nil && ctx.Err() != nil {
		ctx = context.Background()
	}
	_, err := a.disp.KillPaneDomain(muxrpc.TargetRequest{Target: paneUID, Force: true})
	if err != nil && appport.IsCode(mapControlErr(err), appport.CodeNotFound) {
		return nil
	}
	return mapControlErr(err)
}

func (a *botWorkbenchAdapter) IsPaneAlive(ctx context.Context, paneUID string) (bool, appport.PaneInfo) {
	if strings.TrimSpace(paneUID) == "" {
		return false, appport.PaneInfo{}
	}
	snap, err := a.local.ListWorkspaces(ctx)
	if err != nil {
		return false, appport.PaneInfo{}
	}
	for _, p := range snap.Panes {
		if p.UID == paneUID {
			return !p.Exited, p
		}
	}
	return false, appport.PaneInfo{}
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
