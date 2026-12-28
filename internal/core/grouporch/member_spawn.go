package grouporch

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"dodo/internal/config"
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

func errBuiltinAgentRemoved() error {
	return errors.New("built-in dodo coding agent has been removed; use an external CLI agent (claude, codex, gemini, opencode, pi, agy)")
}

func (s *Service) validateSpawnLaunchConfig(agentID, providerOverride, modelOverride, effort string) (string, string, string, error) {
	agentID = strings.ToLower(strings.TrimSpace(agentID))
	if agentID == "dodo" {
		return "", "", "", errBuiltinAgentRemoved()
	}
	prov := strings.TrimSpace(providerOverride)
	model := strings.TrimSpace(modelOverride)
	eff := strings.TrimSpace(effort)

	if prov != "" {
		return "", "", "", errors.New("provider override is not supported for external CLI agents")
	}
	if _, err := groupLaunchArgs(agentID, model, eff); err != nil {
		return "", "", "", err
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
	if agentID == "dodo" {
		return PaneInfo{}, "", nil, errBuiltinAgentRemoved()
	}
	providerOverride := strings.TrimSpace(spec.providerOverride)
	if providerOverride != "" {
		return PaneInfo{}, "", nil, errors.New("provider override is not supported for external CLI agents")
	}
	modelOverride := strings.TrimSpace(spec.modelOverride)
	reasoningEffort := strings.TrimSpace(spec.reasoningEffort)
	args, err := groupLaunchArgs(agentID, modelOverride, reasoningEffort)
	if err != nil {
		return PaneInfo{}, "", nil, err
	}
	if err := validateGroupPrivilege(agentID, spec.privilegeMode); err != nil {
		return PaneInfo{}, "", nil, err
	}

	var binPath string
	var extEnv []string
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

	launchOpts := LaunchOpts{
		Program:     binPath,
		ProgramArgs: args,
		ExtraEnv:    env,
	}
	warning := ConfigureGroupLaunch(ctx, &launchOpts, agentID, spec.privilegeMode, wsInfo.Root, modelOverride)
	if err := ctx.Err(); err != nil {
		return PaneInfo{}, "", nil, err
	}
	binding := &TerminalBinding{UID: paneUID, LaunchWarning: warning}
	if spec.privilegeMode == "full" {
		binding.ApprovalTimeout = groupApprovalTimeout
	}
	if modelOverride != "" && agentID == "goose" {
		launchOpts.ExtraEnv = append(launchOpts.ExtraEnv, "GOOSE_MODEL="+modelOverride)
	}
	var cleanupFn func()
	if agentID == "droid" && (modelOverride != "" || reasoningEffort != "") {
		path, derr := droidGroupSettings(modelOverride, reasoningEffort)
		if derr != nil {
			return PaneInfo{}, "", nil, derr
		}
		launchOpts.ProgramArgs = append(launchOpts.ProgramArgs, "--settings", path)
		cleanupFn = func() { _ = os.Remove(path) }
	}

	spawnReq := MemberPaneSpawnRequest{
		WorkspaceID:     wsInfo.ID,
		GroupID:         g.ID,
		PaneUID:         paneUID,
		Title:           alias,
		Kind:            PaneKindTerminal,
		Program:         launchOpts.Program,
		ProgramArgs:     launchOpts.ProgramArgs,
		CleanupProgram:  cleanupFn,
		ExtraEnv:        launchOpts.ExtraEnv,
		ManagedHidden:   spec.managedHidden,
		Admin:           spec.admin,
		ModelOverride:   modelOverride,
		ReasoningEffort: reasoningEffort,
		PrivilegeMode:   spec.privilegeMode,
		AgentID:         agentID,
	}

	paneInfo, err := s.panes.SpawnMemberPane(ctx, spawnReq)
	if err != nil {
		return PaneInfo{}, "", nil, err
	}
	binding.Session = paneInfo.TerminalSession
	return paneInfo, wsInfo.UID, binding, nil
}

// BindRestoredGroupSessions rebinds restored pane ownership markers after a
// workbench session restore.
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
	eng, _, err := s.Engine()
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
			if mem.Source == group.SourceSpawned && p.Kind == PaneKindTerminal && s.panes != nil {
				s.panes.MarkRestoredMemberPane(p.UID, mem.GroupID, mem.ManagedHidden)
			}
		}
	}
	return nil
}
