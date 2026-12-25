package grouporch

import (
	"fmt"
	"path/filepath"
	"runtime"
	"strings"

	"dodo/internal/config"
	"dodo/internal/group"
	"dodo/internal/terminal"
	"dodo/internal/toolpath"
)

const windowsGroupRequirement = "Windows requires a directly launched agent .exe with a verifiable single-process console"

func windowsAgentExecutable(path, id string) bool {
	agent, _ := terminal.WindowsAgentExecutable(path)
	return agent != "" && strings.EqualFold(agent, id)
}

func normalizeWorktreeMode(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", group.WorktreeShared:
		return group.WorktreeShared, nil
	case group.WorktreeIsolated, "new":
		return group.WorktreeIsolated, nil
	default:
		return "", fmt.Errorf("invalid worktree mode %q (use shared or worktree)", raw)
	}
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

// GroupMembers resolves live member state for all clients.
func (s *Service) GroupMembers(ref string) ([]group.Member, error) {
	eng, err := s.engineOnly()
	if err != nil {
		return nil, err
	}
	members, err := eng.Store().ListMembers(ref)
	if err != nil {
		return nil, err
	}
	return s.enrichMembers(ref, members), nil
}

// enrichMembers populates live runtime telemetry fields on each member.
func (s *Service) enrichMembers(groupID string, members []group.Member) []group.Member {
	if len(members) == 0 || s == nil || s.panes == nil {
		return members
	}
	s.state.mu.Lock()
	eng, dispatcher := s.state.engine, s.state.dispatcher
	s.state.mu.Unlock()
	bindings := make(map[string]TerminalBinding)
	if dispatcher != nil {
		dispatcher.mu.Lock()
		for _, mem := range members {
			bindings[mem.ID] = dispatcher.terminals[mem.ID]
		}
		dispatcher.mu.Unlock()
	}
	var activeDispatches []group.Dispatch
	if eng != nil {
		activeDispatches, _ = eng.Store().ActiveDispatches(groupID)
	}
	dispByMember := make(map[string]group.Dispatch, len(activeDispatches))
	for _, d := range activeDispatches {
		if prev, ok := dispByMember[d.MemberID]; !ok || prev.Status == group.DispatchQueued {
			dispByMember[d.MemberID] = d
		}
	}

	out := make([]group.Member, len(members))
	for i, mem := range members {
		mem.EffectiveModel = mem.ModelOverride
		if b := bindings[mem.ID]; b.UID == mem.PaneUID {
			mem.LaunchWarning = b.LaunchWarning
		}
		mem.EffectiveEffort = mem.ReasoningEffort
		if d, ok := dispByMember[mem.ID]; ok {
			switch d.Status {
			case group.DispatchPermission:
				mem.Status = "permission"
			case group.DispatchWorking, group.DispatchDelivering:
				mem.Status = "working"
			case group.DispatchQueued:
				mem.Status = "queued"
			}
		}
		if strings.TrimSpace(mem.PaneUID) == "" {
			if mem.Status == "" {
				mem.Status = "offline"
			}
			out[i] = mem
			continue
		}
		info, ok := s.panes.ResolvePane(mem.PaneUID)
		if !ok {
			if mem.Status == "" {
				mem.Status = "offline"
			}
			out[i] = mem
			continue
		}
		mem.PaneRef = info.Ref
		mem.Hidden = info.Hidden
		if info.Kind == PaneKindAgent && info.Agent != nil {
			as := info.Agent.Summary()
			mem.Hooked = true
			if as.ActiveTool != "" {
				mem.Tool = as.ActiveTool
			}
			mem.InputTokens = as.InputTokens
			mem.OutputTokens = as.OutputTokens
			if as.Model != "" {
				mem.EffectiveModel = as.Model
			}
			if as.ReasoningEffort != "" {
				mem.EffectiveEffort = as.ReasoningEffort
			}
			if mem.Status == "" {
				switch {
				case len(as.Permissions) > 0:
					mem.Status = "permission"
				case as.TurnActive:
					mem.Status = "working"
				case as.State == "error":
					mem.Status = "error"
				default:
					mem.Status = "idle"
				}
			}
		} else if info.Kind == PaneKindTerminal {
			if info.TerminalExited || bindings[mem.ID].Session == nil || bindings[mem.ID].Session != info.TerminalSession {
				if mem.Status == "" {
					mem.Status = "offline"
				}
			} else if ext := info.External; ext != nil {
				mem.Hooked = true
				mem.Tool = ext.Tool
				if ext.Model != "" {
					mem.EffectiveModel = ext.Model
				}
				if ext.ReasoningEffort != "" {
					mem.EffectiveEffort = ext.ReasoningEffort
				}
				if mem.Status == "" {
					switch ext.State {
					case "permission":
						mem.Status = "permission"
					case "running":
						mem.Status = "working"
					case "error":
						mem.Status = "error"
					default:
						mem.Status = "idle"
					}
				}
			} else if mem.Status == "" {
				mem.Status = "idle"
			}
		}
		out[i] = mem
	}
	return out
}

// ListGroupCandidates returns all agents discoverable for joining groupRef:
// running agent panes (Attach), built-in dodo native agent (Spawn), and
// installed external CLIs detected on the host (Spawn).
func (s *Service) ListGroupCandidates(groupRef string) ([]group.AgentCandidate, error) {
	eng, _, err := s.Engine()
	if err != nil {
		return nil, err
	}
	boundByPane := map[string]string{}
	if strings.TrimSpace(groupRef) != "" {
		if members, merr := eng.Store().ListMembers(groupRef); merr == nil {
			for _, mem := range members {
				if mem.PaneUID != "" {
					boundByPane[mem.PaneUID] = mem.Alias
				}
			}
		}
	}

	cfg := s.ws.Config()
	root := s.ws.Root()
	extraPaths := append([]string(nil), cfg.ExtraPaths...)
	nativeEnabled := cfg.NativeAgent.Enabled == nil || *cfg.NativeAgent.Enabled
	targetOS := s.ws.TargetOS()

	var out []group.AgentCandidate
	if s.panes != nil {
		for _, cand := range s.panes.ListCandidatePanes() {
			out = append(out, group.AgentCandidate{
				Kind:           "running_pane",
				AgentID:        cand.AgentID,
				DisplayName:    cand.DisplayName,
				SuggestedAlias: cand.SuggestedAlias,
				PaneUID:        cand.PaneUID,
				PaneRef:        cand.PaneRef,
				WorkspaceRef:   cand.WorkspaceRef,
				WorkspaceTitle: cand.WorkspaceTitle,
				Branch:         cand.Branch,
				State:          cand.State,
				SupportsHook:   cand.SupportsHook,
				Hooked:         cand.Hooked,
				AlreadyInGroup: boundByPane[cand.PaneUID],
			})
		}
	}

	if nativeEnabled {
		out = append(out, group.AgentCandidate{
			Kind:           "native",
			AgentID:        config.NativeAgentID,
			DisplayName:    "Dodo (Built-in)",
			SuggestedAlias: config.NativeAgentID,
			SupportsHook:   true,
			Hooked:         true,
		})
	}

	lookPath := func(name string) (string, error) {
		return s.ws.ResolveToolPath(toolpath.ResolveRequest{
			Primary:       toolpath.Candidate{Command: name},
			DisallowBatch: true,
		})
	}
	detected := config.DetectExternalHarnesses(config.HarnessDetectOptions{
		ProjectDir: root,
		ExtraPaths: extraPaths,
		LookPath:   lookPath,
	})
	seenCLI := map[string]bool{}
	for _, h := range detected {
		if !h.Detected || h.BinaryPath == "" {
			continue
		}
		seenCLI[h.ID] = true
		out = append(out, group.AgentCandidate{
			Kind:           "installed_cli",
			AgentID:        h.ID,
			DisplayName:    h.Name,
			SuggestedAlias: group.SanitizeAlias(h.ID),
			BinaryPath:     h.BinaryPath,
			SupportsHook:   h.SupportsHook,
			Hooked:         h.Hooked,
		})
	}
	// Supplement additional CLIs known to terminal detection but not in DetectExternalHarnesses.
	for _, extraID := range []string{"omp", "kilo", "grok"} {
		if seenCLI[extraID] {
			continue
		}
		if bin, err := lookPath(extraID); err == nil && filepath.IsAbs(bin) {
			out = append(out, group.AgentCandidate{
				Kind:           "installed_cli",
				AgentID:        extraID,
				DisplayName:    terminal.AgentDisplayName(extraID),
				SuggestedAlias: group.SanitizeAlias(extraID),
				BinaryPath:     bin,
			})
		}
	}
	if targetOS == "windows" {
		for i := range out {
			c := &out[i]
			switch c.Kind {
			case "running_pane":
				if c.AgentID != config.NativeAgentID {
					var sess *terminal.Session
					if s.panes != nil {
						if info, ok := s.panes.ResolvePane(c.PaneUID); ok {
							sess = info.TerminalSession
						}
					}
					if sess == nil || sess.InspectForeground().InputProcessID() <= 0 {
						c.Unavailable = windowsGroupRequirement
					}
				}
			case "installed_cli":
				if !windowsAgentExecutable(c.BinaryPath, c.AgentID) {
					c.Unavailable = windowsGroupRequirement
				}
			}
		}
	}
	return out, nil
}
