package server

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"dodo/internal/appport"
	"dodo/internal/config"
	"dodo/internal/core"
	"dodo/internal/hostexec"
	"dodo/internal/server/muxrpc"
)

// ListScriptsDomain lists configured (.dodo/config.jsonc) and optionally
// discovered (package.json / Makefile) shortcut commands for a workspace in
// transport-free appport form.
func (d *ControlDispatcher) ListScriptsDomain(wsTarget string, includeDiscovered bool) (appport.ScriptsListResult, error) {
	if err := d.requireReady(); err != nil {
		return appport.ScriptsListResult{}, err
	}
	ws, err := d.k.ResolveWorkspaceTarget(wsTarget)
	if err != nil {
		return appport.ScriptsListResult{}, err
	}
	cfg := d.k.Config()
	repoRoot := d.k.Root()

	wsTrusted := config.IsLocalFolderTrusted(cfg.TrustedFolders, ws.Root) ||
		config.IsLocalFolderTrusted(cfg.TrustedFolders, repoRoot)

	var configured []appport.ScriptInfo
	seen := make(map[string]bool, len(cfg.Scripts))
	if len(cfg.Scripts) > 0 {
		names := make([]string, 0, len(cfg.Scripts))
		for k := range cfg.Scripts {
			names = append(names, k)
		}
		sort.Strings(names)
		for _, name := range names {
			sc := cfg.Scripts[name]
			seen[name] = true
			configured = append(configured, appport.ScriptInfo{
				Name:        name,
				Cmd:         strings.TrimSpace(sc.Cmd),
				CWD:         strings.TrimSpace(sc.CWD),
				Env:         sc.Clone().Env,
				Mode:        sc.EffectiveMode(),
				Title:       sc.EffectiveTitle(name),
				Description: strings.TrimSpace(sc.Description),
				Source:      "config",
				Trusted:     true,
			})
		}
	}

	var discovered []appport.ScriptInfo
	if includeDiscovered {
		for _, disc := range config.DiscoverProjectScripts(ws.Root) {
			if seen[disc.Name] {
				continue
			}
			seen[disc.Name] = true
			discovered = append(discovered, appport.ScriptInfo{
				Name:        disc.Name,
				Cmd:         strings.TrimSpace(disc.Script.Cmd),
				CWD:         strings.TrimSpace(disc.Script.CWD),
				Mode:        disc.Script.EffectiveMode(),
				Title:       disc.Script.EffectiveTitle(disc.Name),
				Description: strings.TrimSpace(disc.Description),
				Source:      disc.Source,
				Trusted:     wsTrusted,
			})
		}
	}

	all := make([]appport.ScriptInfo, 0, len(configured)+len(discovered))
	all = append(all, configured...)
	all = append(all, discovered...)
	return appport.ScriptsListResult{
		WorkspaceRef:     ws.Ref,
		WorkspaceID:      ws.ID,
		WorkspaceRoot:    ws.Root,
		WorkspaceTrusted: wsTrusted,
		Scripts:          all,
	}, nil
}

// RunScriptDomain executes a named project script in the target workspace
// (supporting once, service, and popup execution modes) in transport-free form.
func (d *ControlDispatcher) RunScriptDomain(ctx context.Context, req muxrpc.RunScriptInput) (appport.RunScriptResult, error) {
	if err := d.requireReady(); err != nil {
		return appport.RunScriptResult{}, err
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		return appport.RunScriptResult{}, invalidControl("script name is required")
	}
	allowDiscovered := true
	if req.AllowDiscovered != nil {
		allowDiscovered = *req.AllowDiscovered
	}
	listed, err := d.ListScriptsDomain(req.Workspace, allowDiscovered)
	if err != nil {
		return appport.RunScriptResult{}, err
	}

	var chosen *appport.ScriptInfo
	for i := range listed.Scripts {
		if listed.Scripts[i].Name == name {
			chosen = &listed.Scripts[i]
			break
		}
	}
	if chosen == nil {
		for i := range listed.Scripts {
			if strings.EqualFold(listed.Scripts[i].Name, name) {
				chosen = &listed.Scripts[i]
				break
			}
		}
	}
	if chosen == nil {
		return appport.RunScriptResult{}, notFoundControl(fmt.Sprintf("project script %q not found in workspace %s", name, listed.WorkspaceRef))
	}
	if !chosen.Trusted && !req.AllowUntrustedRun {
		return appport.RunScriptResult{}, invalidControl(fmt.Sprintf("script %q (%s) is in an untrusted workspace; trust workspace in Settings or pass --allow-untrusted", chosen.Name, chosen.Source))
	}

	runDir := listed.WorkspaceRoot
	if chosen.CWD != "" {
		cand := chosen.CWD
		if !filepath.IsAbs(cand) {
			cand = filepath.Join(listed.WorkspaceRoot, cand)
		}
		cand = filepath.Clean(cand)
		st, statErr := os.Stat(cand)
		if statErr != nil || !st.IsDir() {
			return appport.RunScriptResult{}, invalidControl(fmt.Sprintf("script %q invalid cwd %q", chosen.Name, chosen.CWD))
		}
		runDir = cand
	}

	extraEnv := formatSortedEnvSlice(chosen.Env)
	mode := chosen.Mode
	if req.Popup {
		mode = config.ScriptModePopup
	}

	// 1. Popup execution mode.
	if mode == config.ScriptModePopup {
		closeOnExit := false
		popRes, err := d.k.Popup(core.KernelPopupOptions{
			Target:      listed.WorkspaceRef,
			Cmd:         chosen.Cmd,
			Dir:         runDir,
			Title:       chosen.Title,
			CloseOnExit: &closeOnExit,
			ExtraEnv:    extraEnv,
		})
		if err != nil {
			return appport.RunScriptResult{}, err
		}
		return appport.RunScriptResult{
			OK:           true,
			WorkspaceRef: listed.WorkspaceRef,
			WorkspaceID:  listed.WorkspaceID,
			PaneID:       popRes.PaneID,
			PaneUID:      popRes.PaneUID,
			Script:       *chosen,
			Popup:        true,
		}, nil
	}

	// 2. Stateless headless wait mode (`dodo mux run-script test --wait` without `--in-pane`).
	if req.Wait && !req.InPane && mode == config.ScriptModeOnce {
		paneID := 0
		if ws, rErr := d.k.ResolveWorkspaceByID(listed.WorkspaceID); rErr == nil {
			paneID = ws.ActivePaneID
		}
		muxEnv := d.k.PaneMuxEnv(listed.WorkspaceID, paneID)

		timeout := time.Duration(req.TimeoutMs) * time.Millisecond
		if timeout <= 0 {
			timeout = 5 * time.Minute
		}
		start := time.Now()
		host := hostexec.NewLocalHostEnvWithBackend(runDir, false, d.k.Backend())
		host.ExtraEnv = append(muxEnv, extraEnv...)
		res, runErr := host.RunHostCommand(ctx, hostexec.CommandRequest{
			Command: chosen.Cmd,
			CWD:     runDir,
			Timeout: timeout,
		}, nil)
		if runErr != nil {
			if errors.Is(runErr, context.Canceled) {
				return appport.RunScriptResult{}, appport.NewError(appport.CodeCancelled, fmt.Sprintf("script %q cancelled", chosen.Name))
			}
			if errors.Is(runErr, context.DeadlineExceeded) {
				return appport.RunScriptResult{}, appport.NewError(appport.CodeTimeout, fmt.Sprintf("script %q timed out", chosen.Name))
			}
			return appport.RunScriptResult{}, invalidControl(runErr.Error())
		}
		ec := res.ExitCode
		return appport.RunScriptResult{
			OK:           ec == 0,
			WorkspaceRef: listed.WorkspaceRef,
			WorkspaceID:  listed.WorkspaceID,
			Script:       *chosen,
			ExitCode:     &ec,
			Output:       res.Output,
			ElapsedMs:    time.Since(start).Milliseconds(),
		}, nil
	}

	// 3. Managed terminal pane execution (service reuse or interactive once-in-pane).
	launched, err := d.k.LaunchScriptPane(core.KernelScriptPaneOptions{
		WorkspaceID: listed.WorkspaceID,
		ScriptName:  chosen.Name,
		Title:       chosen.Title,
		Dir:         runDir,
		Cmd:         chosen.Cmd,
		ExtraEnv:    extraEnv,
		IsService:   mode == config.ScriptModeService,
		Restart:     req.Restart,
	})
	if err != nil {
		return appport.RunScriptResult{}, err
	}

	resp := appport.RunScriptResult{
		OK:           true,
		WorkspaceRef: listed.WorkspaceRef,
		WorkspaceID:  listed.WorkspaceID,
		PaneRef:      launched.Pane.PaneRef,
		PaneUID:      launched.Pane.PaneUID,
		PaneID:       launched.Pane.PaneID,
		Script:       *chosen,
		Reused:       launched.Reused,
	}

	if req.Wait {
		wres, werr := d.WaitPaneDomain(ctx, muxrpc.WaitRequest{
			Target:         launched.Pane.PaneRef,
			Idle:           true,
			Exit:           true,
			TimeoutMs:      req.TimeoutMs,
			Capture:        true,
			AfterSend:      true,
			WaitForCommand: !launched.Reused || req.Restart,
		})
		if werr != nil {
			return resp, werr
		}
		if wres.Capture != nil {
			resp.Output = wres.Capture.Text
			if wres.Capture.LastExitCode != nil {
				ec := *wres.Capture.LastExitCode
				resp.ExitCode = &ec
				resp.OK = ec == 0
			}
		}
		resp.ElapsedMs = wres.ElapsedMs
	}
	return resp, nil
}

func formatSortedEnvSlice(env map[string]string) []string {
	if len(env) == 0 {
		return nil
	}
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, k+"="+env[k])
	}
	return out
}
