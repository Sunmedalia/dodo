package agentctrl

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"time"

	"dodo/internal/agent/contract"
	"dodo/internal/agentport"
	"dodo/internal/config"
)

func mcpConfigChanged(prev, next config.Config, root string) bool {
	if config.IsLocalFolderTrusted(prev.TrustedFolders, root) != config.IsLocalFolderTrusted(next.TrustedFolders, root) {
		return true
	}
	if !reflect.DeepEqual(prev.NativeAgent.MCPServers, next.NativeAgent.MCPServers) {
		return true
	}
	if !reflect.DeepEqual(prev.ProjectMCPServers, next.ProjectMCPServers) || prev.ProjectFilePath != next.ProjectFilePath {
		return true
	}
	return !reflect.DeepEqual(prev.AgentMCPSecrets, next.AgentMCPSecrets)
}

func (a *AgentController) launchMCPReconcile(cr *customBackendRunner, cfg config.Config) {
	if cr == nil || cr.sess == nil {
		return
	}
	ms, ok := cr.sess.(MCPSession)
	if !ok {
		return
	}
	// Allocate revision synchronously before launching goroutine so an older
	// reconcile finishing late cannot resurrect revoked workspace MCP trust.
	rev := ms.AllocateMCPRevision()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		notes, statuses, applied, _ := ms.ReconcileMCPWithRevision(ctx, rev, cfg)
		if !applied {
			return
		}
		a.mu.Lock()
		if !a.closed && a.runner == cr {
			a.mcpStatuses = statuses
			for _, note := range notes {
				if strings.TrimSpace(note) != "" {
					a.appendSystemLocked(note)
				}
			}
		}
		a.mu.Unlock()
		a.emitNotify()
	}()
}

// MCPStatus returns the latest live MCP server status snapshots for the active session.
func (a *AgentController) MCPStatus() []agentport.MCPServerStatus {
	a.mu.RLock()
	cr, _ := a.runner.(*customBackendRunner)
	cached := append([]agentport.MCPServerStatus(nil), a.mcpStatuses...)
	a.mu.RUnlock()
	if cr != nil && cr.sess != nil {
		if ms, ok := cr.sess.(MCPSession); ok {
			return ms.MCPStatus()
		}
	}
	return cached
}

// ReconnectMCPServer reconnects one managed MCP server on the active session.
func (a *AgentController) ReconnectMCPServer(ctx context.Context, serverID string) (string, error) {
	a.mu.RLock()
	cr, _ := a.runner.(*customBackendRunner)
	a.mu.RUnlock()
	if cr == nil || cr.sess == nil {
		return "", fmt.Errorf("no active native agent session (send a prompt first)")
	}
	ms, ok := cr.sess.(MCPSession)
	if !ok {
		return "", fmt.Errorf("active agent backend does not support MCP")
	}
	msg, err := ms.ReconnectMCPServer(ctx, serverID)
	statuses := ms.MCPStatus()
	a.mu.Lock()
	if !a.closed && a.runner == cr {
		a.mcpStatuses = statuses
	}
	a.mu.Unlock()
	a.emitNotify()
	return msg, err
}

func (a *AgentController) UpdateConfig(cfg config.Config) {
	a.updateConfig(cfg, false)
}

// ReloadConfig applies fresh configuration and forces MCP reconciliation so
// manual reloads also pick up edits to workspace .mcp.json / .dodo/mcp.json.
func (a *AgentController) ReloadConfig(cfg config.Config) {
	a.updateConfig(cfg, true)
}

func (a *AgentController) updateConfig(cfg config.Config, forceMCPReconcile bool) {
	a.mu.Lock()
	prevCfg := a.cfg
	a.cfg = cfg
	a.cfgVersion++
	mcpChanged := forceMCPReconcile || mcpConfigChanged(prevCfg, cfg, a.root)
	na := cfg.NativeAgent
	a.reasoningEffort = na.ReasoningEffort
	thinkMode := na.UI.EffectiveThinkingDisplay()
	for i := range a.items {
		it := &a.items[i]
		if it.Kind != ItemThinking || it.Manual {
			continue
		}
		if it.Finished {
			it.Collapsed = thinkMode != config.ThinkingDisplayExpanded
		} else {
			it.Collapsed = thinkMode == config.ThinkingDisplayCollapsed
		}
	}
	a.markItemsDirtyLocked()
	if !a.isNative {
		if agCfg, ok := cfg.Agents[a.agentID]; ok {
			a.agentName = agCfg.EffectiveName(a.agentID)
		}
		a.mu.Unlock()
		a.emitNotify()
		return
	}
	if a.modelOverridden {
		pc, ok := na.Providers[a.providerID]
		_, wasConfigured := prevCfg.NativeAgent.FindModel(a.providerID, a.model)
		m, configured := na.FindModel(a.providerID, a.model)
		if !ok || pc.Disabled || m.Disabled || (wasConfigured && !configured) {
			a.modelOverridden = false
		}
	}
	if a.runner == nil {
		if !a.modeOverridden {
			if m := na.EffectiveMode(); m != "" {
				a.mode = m
			}
		}
		b := a.activeAgentBackendLocked()
		if !a.modelOverridden && (b == nil || b.Capabilities().Kind == "native") {
			pid, _, mod := config.ResolveActiveNativeProvider(na, cfg.AgentSecrets)
			a.providerID = pid
			a.model = mod
		}
		if a.turnActive {
			a.pendingProviderRebuild = true
		}
		a.mu.Unlock()
		a.emitNotify()
		return
	}
	cr, _ := a.runner.(*customBackendRunner)
	if a.turnActive {
		a.pendingProviderRebuild = true
		a.mu.Unlock()
		if cr != nil && cr.sess != nil {
			// Immediately hot-apply non-blocking security policies (Web disable,
			// command permissions, sensitive file policy, sandbox, cost cap, hooks)
			// even while a turn or /goal is running.
			if cs, ok := cr.sess.(ConfigurableSession); ok {
				cs.ApplyLivePolicy(cfg)
			}
			if mcpChanged {
				a.launchMCPReconcile(cr, cfg)
			}
		}
		a.emitNotify()
		return
	}
	a.mu.Unlock()

	if cr != nil {
		a.syncBackendRunnerConfig(cr)
		if mcpChanged {
			a.launchMCPReconcile(cr, cfg)
		}
	}
	a.emitNotify()
}

type backendConfigApplyResult struct {
	providerID string
	model      string
	mode       string
	effort     string
}

func (a *AgentController) applyConfigToBackendRunner(
	cr *customBackendRunner,
	cfg config.Config,
	curProvID, curModel, curMode string,
	modelOverridden, modeOverridden bool,
	factory ProviderFactoryFn,
) backendConfigApplyResult {
	res := backendConfigApplyResult{
		providerID: curProvID,
		model:      curModel,
		mode:       curMode,
		effort:     cfg.NativeAgent.ReasoningEffort,
	}
	if cr == nil || cr.sess == nil {
		return res
	}
	cs, ok := cr.sess.(ConfigurableSession)
	if !ok {
		return res
	}
	var ovProv, ovMod string
	if modelOverridden && curProvID != "" && curModel != "" {
		if pc, found := cfg.NativeAgent.EffectiveProviderConfig(curProvID); found && !pc.Disabled {
			ovProv, ovMod = curProvID, curModel
		}
	}
	pid, mod, mode, err := cs.UpdateConfig(context.Background(), cfg, ovProv, ovMod, modeOverridden, factory)
	if err == nil {
		res.providerID = pid
		res.model = mod
	} else if ovProv == "" {
		if newPID, _, newMod := config.ResolveActiveNativeProvider(cfg.NativeAgent, cfg.AgentSecrets); newPID == "" || newMod == "" {
			res.providerID = ""
			res.model = ""
		}
	}
	if mode != "" {
		res.mode = mode
	}
	if eff := cs.ReasoningEffort(); eff != "" {
		res.effort = eff
	}
	return res
}

// installBackendRunner reconciles any config updates that arrived while
// openBackendRunner was running before publishing cr as a.runner.
func (a *AgentController) installBackendRunner(ctx context.Context, init backendRunnerInit, postInstallLocked func(cr *customBackendRunner)) bool {
	cr := init.runner
	appliedVer := init.cfgVersion
	curProvID := init.providerID
	curModel := init.model
	curMode := init.mode
	curEffort := init.effort
	needMCPReconcile := false

	a.rebuildMu.Lock()
	defer a.rebuildMu.Unlock()

	for {
		a.mu.Lock()
		if a.closed || (ctx != nil && ctx.Err() != nil) {
			a.mu.Unlock()
			cr.Close()
			return false
		}
		targetVer := a.cfgVersion
		if targetVer == appliedVer {
			if a.turnActive && a.modeOverridden && a.mode != curMode {
				selected := a.mode
				a.mu.Unlock()
				err := cr.SetMode(selected)
				if err == nil {
					curMode = selected
					continue
				}
				cr.Close()
				a.finishTurnError(err)
				return false
			}
			prev := a.runner
			var prevPB PermissionBrokerSession
			var prevLocalPerms []*PendingPermission
			if prev != nil && prev != cr {
				prevPB, prevLocalPerms = a.takePermissionsForCancelLocked(prev)
				a.mcpStatuses = nil
			}
			a.runner = cr
			if cr != nil && cr.sess != nil {
				if gl, ok := cr.sess.(GoalLoopSession); ok {
					a.goalState = contract.CloneGoalState(gl.GoalState())
				}
				if pb, ok := cr.sess.(PermissionBrokerSession); ok {
					if sid := pb.InstanceID(); sid != "" {
						a.instanceID = sid
					}
				}
			}
			a.sessionSeq++
			a.providerID = curProvID
			a.model = curModel
			a.mode = curMode
			a.reasoningEffort = curEffort
			a.appliedCfgVersion = appliedVer
			a.pendingProviderRebuild = false
			if postInstallLocked != nil {
				postInstallLocked(cr)
			}
			cfgSnap := a.cfg
			scope := AgentToolScope{
				IsGroupMember:      a.toolScopeGroupMember,
				IsGroupAdmin:       a.toolScopeGroupAdmin,
				IsDispatchedWorker: a.toolScopeDispatchedWorker,
			}
			if !scope.IsDispatchedWorker && envVarValue(a.muxEnv, "DODO_DISPATCH_ID") != "" {
				scope.IsDispatchedWorker = true
			}
			staticExt := a.staticSystemExt
			compFocus := a.compactionFocus
			msgTTL := a.messageCacheTTL
			a.mu.Unlock()

			cancelPermissionsUnlocked(prevPB, prevLocalPerms)
			if cr != nil && cr.sess != nil {
				if cs, ok := cr.sess.(ConfigurableSession); ok {
					if staticExt != "" {
						cs.SetStaticSystemExtension(staticExt)
					}
					if compFocus != "" {
						cs.SetCompactionFocus(compFocus)
					}
					if msgTTL != "" {
						cs.SetMessageCacheTTL(msgTTL)
					}
					cs.ActivateDeferredTools(ScopedDeferredToolNames(scope)...)
				}
			}
			if prev != nil && prev != cr {
				prev.Close()
			}
			if needMCPReconcile {
				a.launchMCPReconcile(cr, cfgSnap)
			}
			return true
		}
		cfg := a.cfg
		overridden := a.modelOverridden
		modeOverridden := a.modeOverridden
		overrideProvID := a.providerID
		overrideModel := a.model
		factory := a.providerFactory
		a.mu.Unlock()

		res := a.applyConfigToBackendRunner(cr, cfg, overrideProvID, overrideModel, curMode, overridden, modeOverridden, factory)
		curProvID = res.providerID
		curModel = res.model
		curMode = res.mode
		curEffort = res.effort
		appliedVer = targetVer
		needMCPReconcile = true
	}
}

func (a *AgentController) syncBackendRunnerConfig(cr *customBackendRunner) {
	if cr == nil {
		return
	}
	a.rebuildMu.Lock()
	defer a.rebuildMu.Unlock()

	for {
		a.mu.Lock()
		if a.closed || a.runner != cr || a.turnActive {
			a.mu.Unlock()
			return
		}
		targetVer := a.cfgVersion
		if a.appliedCfgVersion == targetVer && !a.pendingProviderRebuild {
			a.mu.Unlock()
			return
		}
		cfg := a.cfg
		curProvID := a.providerID
		curModel := a.model
		curMode := a.mode
		overridden := a.modelOverridden
		modeOverridden := a.modeOverridden
		factory := a.providerFactory
		a.mu.Unlock()

		res := a.applyConfigToBackendRunner(cr, cfg, curProvID, curModel, curMode, overridden, modeOverridden, factory)

		a.mu.Lock()
		if a.closed || a.runner != cr {
			a.mu.Unlock()
			return
		}
		a.providerID = res.providerID
		a.model = res.model
		if !a.modeOverridden {
			a.mode = res.mode
		}
		if a.cfgVersion == targetVer {
			a.appliedCfgVersion = targetVer
			a.pendingProviderRebuild = false
			a.mu.Unlock()
			return
		}
		a.mu.Unlock()
	}
}

func (a *AgentController) RunningNative() bool {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.turnActive && a.isNative
}
