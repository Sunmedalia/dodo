package grouporch

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"dodo/internal/config"
	"dodo/internal/core/agentctrl"
	"dodo/internal/group"
	"dodo/internal/toolpath"
)

type groupSpawnSpec struct {
	group            group.Group
	memberID         string
	alias            string
	agentID          string
	providerOverride string
	modelOverride    string
	reasoningEffort  string
	privilegeMode    string
	worktreeMode     string
	workspaceUID     string
	managedHidden    bool
	admin            bool
}

func (s *Service) validateSpawnLaunchConfig(agentID, providerOverride, modelOverride, effort string) (string, string, string, error) {
	agentID = strings.ToLower(strings.TrimSpace(agentID))
	prov := strings.TrimSpace(providerOverride)
	model := strings.TrimSpace(modelOverride)
	eff := strings.TrimSpace(effort)

	if agentID == config.NativeAgentID && prov == "" && strings.Contains(model, "/") {
		p, mdl, _ := strings.Cut(model, "/")
		prov, model = strings.TrimSpace(p), strings.TrimSpace(mdl)
	}
	if _, err := groupLaunchArgs(agentID, model, eff); err != nil {
		return "", "", "", err
	}
	if prov != "" || (agentID == config.NativeAgentID && model != "") {
		if agentID != config.NativeAgentID || prov == "" || model == "" {
			return "", "", "", errors.New("a model override requires a Dodo agent and provider/model")
		}
		cfg := s.ws.Config()
		provider, available := cfg.NativeAgent.EffectiveProviderConfig(prov)
		foundModel, found := cfg.NativeAgent.FindModel(prov, model)
		if !available || provider.Disabled || !found || foundModel.Disabled {
			return "", "", "", fmt.Errorf("unavailable provider or model %s/%s", prov, model)
		}
		model = foundModel.ID
	}
	return prov, model, eff, nil
}

func (s *Service) spawnGroupMemberPane(ctx context.Context, spec groupSpawnSpec) (PaneInfo, string, *TerminalBinding, error) {
	if s == nil || s.ws == nil || s.panes == nil || s.rt == nil {
		return PaneInfo{}, "", nil, errServiceUnavailable
	}
	agentID := strings.ToLower(strings.TrimSpace(spec.agentID))
	if agentID == "" {
		return PaneInfo{}, "", nil, errors.New("agentId is required to spawn a group member")
	}
	providerOverride := strings.TrimSpace(spec.providerOverride)
	modelOverride := strings.TrimSpace(spec.modelOverride)
	reasoningEffort := strings.TrimSpace(spec.reasoningEffort)
	args, err := groupLaunchArgs(agentID, modelOverride, reasoningEffort)
	if err != nil {
		return PaneInfo{}, "", nil, err
	}
	if err := validateGroupPrivilege(agentID, spec.privilegeMode); err != nil {
		return PaneInfo{}, "", nil, err
	}

	if providerOverride != "" || (agentID == config.NativeAgentID && modelOverride != "") {
		if agentID != config.NativeAgentID || providerOverride == "" || modelOverride == "" {
			return PaneInfo{}, "", nil, errors.New("a model override requires a new Dodo agent and provider/model")
		}
		cfg := s.ws.Config()
		provider, available := cfg.NativeAgent.EffectiveProviderConfig(providerOverride)
		model, found := cfg.NativeAgent.FindModel(providerOverride, modelOverride)
		if !available || provider.Disabled || !found || model.Disabled {
			return PaneInfo{}, "", nil, fmt.Errorf("unavailable provider or model %s/%s", providerOverride, modelOverride)
		}
		modelOverride = model.ID
	}

	var binPath string
	var extEnv []string
	if agentID != config.NativeAgentID {
		extSpec, handled, lErr := s.ws.ResolveExternalLaunch(ctx, agentID, modelOverride, reasoningEffort)
		if lErr != nil {
			return PaneInfo{}, "", nil, lErr
		}
		if handled {
			if !filepath.IsAbs(extSpec.Binary) {
				return PaneInfo{}, "", nil, fmt.Errorf("%s executable not found", agentID)
			}
			binPath = extSpec.Binary
			if len(extSpec.Args) > 0 {
				args = extSpec.Args
			}
			if len(extSpec.Env) > 0 {
				extEnv = append(extEnv, extSpec.Env...)
			}
		} else {
			launch := toolpath.ResolveRequest{Primary: toolpath.Candidate{Command: agentID}, DisallowBatch: true}
			if names := config.HarnessBinaries(agentID); len(names) > 0 {
				launch.Primary.Command = names[0]
				for _, name := range names[1:] {
					launch.Fallbacks = append(launch.Fallbacks, toolpath.Candidate{Command: name})
				}
			}
			resolvedPath, rerr := s.ws.ResolveToolPath(launch)
			if rerr != nil || !filepath.IsAbs(resolvedPath) {
				if rerr != nil {
					return PaneInfo{}, "", nil, fmt.Errorf("%s executable not found: %w", agentID, rerr)
				}
				return PaneInfo{}, "", nil, fmt.Errorf("%s executable not found", agentID)
			}
			binPath = resolvedPath
		}
		if s.ws.TargetOS() == "windows" && !windowsAgentExecutable(binPath, agentID) {
			return PaneInfo{}, "", nil, errors.New(windowsGroupRequirement)
		}
	}

	g := spec.group
	alias := spec.alias
	// An alias can be renamed or auto-suffixed after spawn. Only the member
	// ID is stable and unique across new members and daemon restarts.
	wtName := "grp-" + spec.memberID
	wsInfo, err := s.ws.ResolveOrCreateMemberWorkspace(ctx, MemberWorkspaceRequest{
		WorkspaceUID:     spec.workspaceUID,
		GroupWorkspaceID: g.WorkspaceID,
		WorktreeMode:     spec.worktreeMode,
		WorktreeName:     wtName,
	})
	if err != nil {
		return PaneInfo{}, "", nil, err
	}
	if wsInfo.ID <= 0 {
		return PaneInfo{}, "", nil, errors.New("workspace unavailable")
	}

	paneUID := s.rt.NewPaneUID()
	env := []string{
		"DODO_GROUP_ID=" + g.ID,
		"DODO_GROUP_NAME=" + g.Name,
		"DODO_GROUP_MEMBER=" + spec.memberID,
		"DODO_GROUP_ALIAS=" + alias,
	}
	if len(extEnv) > 0 {
		env = append(env, extEnv...)
	}

	spawnReq := MemberPaneSpawnRequest{
		WorkspaceID:      wsInfo.ID,
		GroupID:          g.ID,
		PaneUID:          paneUID,
		Title:            alias,
		Kind:             PaneKindAgent,
		ExtraEnv:         env,
		ManagedHidden:    spec.managedHidden,
		Admin:            spec.admin,
		ProviderOverride: providerOverride,
		ModelOverride:    modelOverride,
		ReasoningEffort:  reasoningEffort,
		PrivilegeMode:    spec.privilegeMode,
		AgentID:          agentID,
	}

	var binding *TerminalBinding
	if agentID != config.NativeAgentID {
		launchOpts := LaunchOpts{
			Program:     binPath,
			ProgramArgs: args,
			ExtraEnv:    env,
		}
		warning := ConfigureGroupLaunch(ctx, &launchOpts, agentID, spec.privilegeMode, wsInfo.Root, modelOverride)
		if err := ctx.Err(); err != nil {
			return PaneInfo{}, "", nil, err
		}
		binding = &TerminalBinding{UID: paneUID, LaunchWarning: warning}
		if spec.privilegeMode == "full" {
			binding.ApprovalTimeout = groupApprovalTimeout
		}
		if modelOverride != "" && agentID == "goose" {
			launchOpts.ExtraEnv = append(launchOpts.ExtraEnv, "GOOSE_MODEL="+modelOverride)
		}
		if agentID == "droid" && (modelOverride != "" || reasoningEffort != "") {
			path, derr := droidGroupSettings(modelOverride, reasoningEffort)
			if derr != nil {
				return PaneInfo{}, "", nil, derr
			}
			launchOpts.ProgramArgs = append(launchOpts.ProgramArgs, "--settings", path)
			spawnReq.CleanupProgram = func() { _ = os.Remove(path) }
		}
		spawnReq.Kind = PaneKindTerminal
		spawnReq.Program = launchOpts.Program
		spawnReq.ProgramArgs = launchOpts.ProgramArgs
		spawnReq.ExtraEnv = launchOpts.ExtraEnv
	}

	paneInfo, err := s.panes.SpawnMemberPane(ctx, spawnReq)
	if err != nil {
		return PaneInfo{}, "", nil, err
	}
	if binding != nil {
		binding.Session = paneInfo.TerminalSession
	}
	return paneInfo, wsInfo.UID, binding, nil
}

func syncNativeGroupToolScope(store *group.Store, paneUID string, kind PaneKind, agent *agentctrl.AgentController) {
	if store == nil || kind != PaneKindAgent || agent == nil {
		return
	}
	members, err := store.FindMembersByPaneUID(paneUID)
	if err != nil {
		return
	}
	isMember := len(members) > 0
	isAdmin := false
	for _, mem := range members {
		if mem.Admin {
			isAdmin = true
			break
		}
	}
	_, _, isWorker := agent.ToolScope()
	agent.ConfigureToolScope(isMember, isAdmin, isWorker)
}

// BindGroupSession wires session save/clear callbacks for a group-spawned native agent.
// Attached agents may have private conversations outside the group, so their sessions
// are never copied.
func BindGroupSession(store *group.Store, disp *Dispatcher, mem group.Member, paneUID string, kind PaneKind, agent *agentctrl.AgentController) {
	if kind != PaneKindAgent || agent == nil || mem.Source != group.SourceSpawned {
		return
	}
	syncNativeGroupToolScope(store, paneUID, kind, agent)
	id, uid := mem.ID, mem.PaneUID
	agent.SetGroupSessionHooks(
		func(sessionID string) {
			_ = store.SaveNativeSession(id, uid, sessionID)
			if sessionID == "" && disp != nil {
				disp.ClearMemberSession(id)
			}
		},
		func() {
			if disp != nil {
				disp.ClearMemberSession(id)
			}
		},
	)
}

// BindRestoredGroupSessions rebinds restored pane ownership markers, tool scope,
// and native session persistence hooks after a workbench session restore.
func (s *Service) BindRestoredGroupSessions(panes []RestoredPane) error {
	if len(panes) == 0 || s == nil || s.ws == nil {
		return nil
	}
	// Workbench restore also runs for projects that have never used groups.
	if _, err := os.Stat(s.DBPath()); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	eng, disp, err := s.Engine()
	if err != nil {
		return err
	}
	store := eng.Store()
	for _, p := range panes {
		members, err := store.FindMembersByPaneUID(p.UID)
		if err != nil {
			return err
		}
		for _, mem := range members {
			if mem.Source == group.SourceSpawned && (p.Kind == PaneKindTerminal || p.Kind == PaneKindAgent) && s.panes != nil {
				s.panes.MarkRestoredMemberPane(p.UID, mem.GroupID, mem.ManagedHidden)
			}
			BindGroupSession(store, disp, mem, p.UID, p.Kind, p.Agent)
		}
		if len(members) > 0 {
			syncNativeGroupToolScope(store, p.UID, p.Kind, p.Agent)
		}
	}
	return nil
}
