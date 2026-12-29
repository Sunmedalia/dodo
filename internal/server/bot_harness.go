package server

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"dodo/internal/agentbackend/external"
	"dodo/internal/appport"
	"dodo/internal/bot"
	"dodo/internal/config"
	"dodo/internal/core"
	"dodo/internal/server/muxrpc"
	"dodo/internal/toolpath"
)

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

func (a *botWorkbenchAdapter) CaptureHarnessSnapshot(ctx context.Context, paneUID string) (bot.HarnessCaptureSnapshot, error) {
	if ctx != nil && ctx.Err() != nil {
		return bot.HarnessCaptureSnapshot{}, mapControlErr(ctx.Err())
	}
	if strings.TrimSpace(paneUID) == "" {
		return bot.HarnessCaptureSnapshot{}, appport.NewError(appport.CodeInvalidArgument, "pane UID is required")
	}
	evSeq := uint64(0)
	if a.disp != nil && a.disp.k != nil && a.disp.k.Events() != nil {
		evSeq = a.disp.k.Events().CurrentSeq()
	}
	capRes, err := a.disp.k.CapturePaneEnriched(core.KernelCaptureRequest{
		Target:          paneUID,
		ScrollbackLines: 400,
		JoinWrapped:     true,
	}, 200, "")
	if err != nil {
		return bot.HarnessCaptureSnapshot{}, mapControlErr(err)
	}
	text := capRes.Text
	if text == "" && len(capRes.Lines) > 0 {
		text = strings.Join(capRes.Lines, "\n")
	}
	return bot.HarnessCaptureSnapshot{
		Text:              text,
		FeedSeq:           capRes.FeedSeq,
		CmdSeq:            capRes.CmdSeq,
		EventSeq:          evSeq,
		ExternalUpdatedMs: capRes.Info.ExternalAgentUpdatedMs,
		BracketedPaste:    capRes.BracketedPaste,
		AltScreen:         capRes.AltScreen,
		Exited:            capRes.Info.Exited,
	}, nil
}

func (a *botWorkbenchAdapter) SpawnBotHarnessPane(ctx context.Context, req bot.BotHarnessSpawnRequest) (bot.BotHarnessPaneInfo, error) {
	wsSpec := strings.TrimSpace(req.Workspace)
	ws, err := a.disp.k.ResolveWorkspaceTarget(wsSpec)
	if err != nil {
		return bot.BotHarnessPaneInfo{}, mapControlErr(err)
	}
	targetSpec := ws.Ref
	if uid := strings.TrimSpace(req.SelfPaneUID); uid != "" {
		if rp, rErr := a.disp.k.ResolvePaneTarget(uid); rErr == nil && rp.WorkspaceID == ws.ID && rp.PaneUID != "" {
			targetSpec = rp.PaneUID
		}
	}

	binPath, args, env, err := a.resolveHarnessBinary(ctx, req.Harness, req.Model, req.ReasoningLevel)
	if err != nil {
		return bot.BotHarnessPaneInfo{}, err
	}
	launchOpts := external.InteractiveLaunchOpts{
		Program:     binPath,
		ProgramArgs: append(args, req.ExtraArgs...),
		ExtraEnv:    env,
	}
	harnessID := strings.ToLower(strings.TrimSpace(req.Harness))
	var cleanupProgram func()
	if harnessID == "droid" && (strings.TrimSpace(req.Model) != "" || strings.TrimSpace(req.ReasoningLevel) != "") {
		if settingsPath, dErr := external.CreateDroidSettingsFile(strings.TrimSpace(req.Model), strings.TrimSpace(req.ReasoningLevel)); dErr == nil {
			launchOpts.ProgramArgs = append(launchOpts.ProgramArgs, "--settings", settingsPath)
			cleanupProgram = func() { _ = os.Remove(settingsPath) }
		}
	}
	if harnessID == "goose" && strings.TrimSpace(req.Model) != "" {
		launchOpts.ExtraEnv = append(launchOpts.ExtraEnv, "GOOSE_MODEL="+strings.TrimSpace(req.Model))
	}

	permMode := config.NormalizeBotPermissionMode(req.PermissionMode)
	if warning := external.ConfigureInteractiveLaunch(ctx, &launchOpts, req.Harness, permMode, ws.Root, req.Model); warning != "" && permMode == config.BotPermReadOnly {
		if cleanupProgram != nil {
			cleanupProgram()
		}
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
			Program:        launchOpts.Program,
			ProgramArgs:    launchOpts.ProgramArgs,
			CleanupProgram: cleanupProgram,
			Dir:            ws.Root,
			Title:          "Bot: " + title,
			ExtraEnv:       extraEnv,
			OwnerBotID:     req.BotID,
			ManagedHidden:  true,
		},
	})
	if err != nil {
		if cleanupProgram != nil {
			cleanupProgram()
		}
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
