package core

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"time"

	"dodo/internal/agent"
	"dodo/internal/agent/llm"
	"dodo/internal/agent/tools"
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

type mcpReconcileTask struct {
	nr      *nativeRunner
	rev     uint64
	naCfg   config.NativeAgentConfig
	secrets map[string]config.BoundMCPSecret
	trusted bool
}

// prepareNativeMCPReconcileLocked allocates the monotonic MCP revision and
// snapshots config/trust state while the caller holds a.mu so concurrent
// runner installs and UpdateConfig calls cannot invert revision order.
func (a *AgentController) prepareNativeMCPReconcileLocked(nr *nativeRunner, cfg config.Config) *mcpReconcileTask {
	if nr == nil || nr.sess == nil {
		return nil
	}
	return &mcpReconcileTask{
		nr:      nr,
		rev:     nr.sess.AllocateMCPRevision(),
		naCfg:   config.CloneNativeAgentConfig(cfg.NativeAgent),
		secrets: config.CloneAgentMCPSecrets(cfg.AgentMCPSecrets),
		trusted: config.IsLocalFolderTrusted(cfg.TrustedFolders, a.root),
	}
}

func (a *AgentController) launchNativeMCPReconcile(task *mcpReconcileTask) {
	if task == nil || task.nr == nil || task.nr.sess == nil {
		return
	}
	go func(t *mcpReconcileTask) {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		notes, applied := t.nr.sess.ReconcileMCPServersWithTrustRevision(ctx, t.rev, t.naCfg, t.secrets, t.trusted)
		if !applied {
			return
		}
		statuses := t.nr.sess.MCPStatus()
		a.mu.Lock()
		if !a.closed && a.runner == t.nr {
			a.mcpStatuses = statuses
			for _, note := range notes {
				if strings.TrimSpace(note) != "" {
					a.appendSystemLocked(note)
				}
			}
		}
		a.mu.Unlock()
		a.emitNotify()
	}(task)
}

// MCPStatus returns the latest live MCP server status snapshots for a native session.
func (a *AgentController) MCPStatus() []tools.MCPServerStatus {
	a.mu.RLock()
	nr, _ := a.runner.(*nativeRunner)
	cached := append([]tools.MCPServerStatus(nil), a.mcpStatuses...)
	a.mu.RUnlock()
	if nr != nil && nr.sess != nil {
		return nr.sess.MCPStatus()
	}
	return cached
}

// ReconnectMCPServer reconnects one managed MCP server on the active native session.
func (a *AgentController) ReconnectMCPServer(ctx context.Context, serverID string) (string, error) {
	a.mu.RLock()
	nr, _ := a.runner.(*nativeRunner)
	a.mu.RUnlock()
	if nr == nil || nr.sess == nil {
		return "", fmt.Errorf("no active native agent session (send a prompt first)")
	}
	msg, err := nr.sess.ReconnectMCPServer(ctx, serverID)
	statuses := nr.sess.MCPStatus()
	a.mu.Lock()
	if !a.closed && a.runner == nr {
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
		if !a.modelOverridden {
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
	native, _ := a.runner.(*nativeRunner)
	var mcpTask *mcpReconcileTask
	if native != nil && mcpChanged {
		mcpTask = a.prepareNativeMCPReconcileLocked(native, cfg)
	}
	if a.turnActive {
		a.pendingProviderRebuild = true
		provCfg, _ := na.EffectiveProviderConfig(a.providerID)
		a.mu.Unlock()
		if native != nil {
			native.sess.UpdateRuntimeConfig(na, provCfg)
			a.launchNativeMCPReconcile(mcpTask)
		}
		a.emitNotify()
		return
	}
	a.mu.Unlock()

	if native != nil {
		a.syncNativeRunnerConfig(native)
		a.launchNativeMCPReconcile(mcpTask)
	}
	a.emitNotify()
}

type nativeConfigApplyResult struct {
	providerID string
	model      string
	mode       string
	effort     string
}

func (a *AgentController) applyNativeConfigToRunner(
	nr *nativeRunner,
	cfg config.Config,
	curProvID, curModel, curMode string,
	modelOverridden, modeOverridden bool,
	overrideProvID, overrideModel string,
	factory func(id string, cfg config.LLMProviderConfig, apiKey, proxyURL string) (llm.Provider, error),
) nativeConfigApplyResult {
	res := nativeConfigApplyResult{
		providerID: curProvID,
		model:      curModel,
		mode:       curMode,
		effort:     cfg.NativeAgent.ReasoningEffort,
	}
	if nr == nil {
		return res
	}
	na := cfg.NativeAgent
	targetProvID := curProvID
	targetModel := curModel
	effectiveOverridden := false
	if modelOverridden && overrideProvID != "" && overrideModel != "" {
		if pc, ok := na.EffectiveProviderConfig(overrideProvID); ok && !pc.Disabled {
			targetProvID = overrideProvID
			targetModel = overrideModel
			effectiveOverridden = true
		}
	}
	targetPCfg, _ := na.EffectiveProviderConfig(targetProvID)
	if !effectiveOverridden {
		if newPID, newPCfg, newModel := config.ResolveActiveNativeProvider(na, cfg.AgentSecrets); newPID != "" && newModel != "" {
			targetProvID = newPID
			targetPCfg = newPCfg
			targetModel = newModel
		} else {
			targetProvID = ""
			targetModel = ""
			res.providerID = ""
			res.model = ""
		}
	}
	if nr.localHost != nil {
		nr.localHost.SetSecretEnv(agent.ProviderSecretEnvNames(na))
	}
	nr.sess.UpdateRuntimeConfig(na, targetPCfg)
	if !modeOverridden {
		if m := na.EffectiveMode(); m != "" && m != nr.sess.Mode() {
			if err := nr.SetMode(m); err == nil {
				res.mode = m
			}
		}
	}
	var activeProv llm.Provider
	if factory != nil && targetProvID != "" && targetModel != "" {
		apiKey, _ := config.ResolveProviderAPIKey(targetProvID, targetPCfg, cfg.AgentSecrets)
		if prov, err := factory(targetProvID, config.ExpandProviderConfigHeaders(targetPCfg, cfg.AgentSecrets), apiKey, ""); err == nil {
			activeProv = prov
			nr.sess.SetProviderModel(targetProvID, targetPCfg, prov, targetModel)
			res.providerID = targetProvID
			res.model = targetModel
		}
	}
	var subProv llm.Provider
	subModel := strings.TrimSpace(na.SubagentModel)
	if spID := strings.TrimSpace(na.SubagentProvider); spID != "" && factory != nil {
		if spCfg, ok := na.EffectiveProviderConfig(spID); ok && !spCfg.Disabled {
			spKey, _ := config.ResolveProviderAPIKey(spID, spCfg, cfg.AgentSecrets)
			if sp, err := factory(spID, config.ExpandProviderConfigHeaders(spCfg, cfg.AgentSecrets), spKey, ""); err == nil {
				subProv = sp
				if subModel == "" {
					subModel = na.DefaultModelForProvider(spID)
				}
			}
		}
	}
	nr.sess.SetSubagentProviderModel(subProv, subModel)
	if factory != nil {
		compProv, compProvCfg, compModel, fallbacks := resolveCompactionAndFallbacks(na, cfg.AgentSecrets, targetProvID, targetPCfg, activeProv, factory)
		nr.sess.SetCompactionProviderModel(compProv, compProvCfg, compModel)
		nr.sess.SetFallbacks(fallbacks)
	}
	return res
}

// installNativeRunner reconciles any config updates that arrived while initNativeRunner was running
// before publishing nr as a.runner, preventing stale initialization snapshots from clobbering hot reloads.
func (a *AgentController) installNativeRunner(ctx context.Context, init nativeRunnerInit, postInstallLocked func(nr *nativeRunner)) bool {
	nr := init.runner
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
			nr.Close()
			return false
		}
		targetVer := a.cfgVersion
		if targetVer == appliedVer {
			// The first turn may still be building its provider when the user
			// switches modes. SetMode emits events, so release mu first.
			if a.turnActive && a.modeOverridden && a.mode != curMode {
				selected := a.mode
				a.mu.Unlock()
				err := nr.SetMode(selected)
				if err == nil {
					curMode = selected
					continue
				}
				nr.Close()
				a.finishTurnError(err)
				return false
			}
			prev := a.runner
			a.runner = nr
			if nr != nil && nr.sess != nil {
				a.goalState = cloneHarnessGoal(nr.sess.GoalState())
			}
			if prev != nil && prev != nr {
				a.mcpStatuses = nil
			}
			a.sessionSeq++
			a.providerID = curProvID
			a.model = curModel
			a.mode = curMode
			a.reasoningEffort = curEffort
			a.appliedCfgVersion = appliedVer
			a.pendingProviderRebuild = false
			if postInstallLocked != nil {
				postInstallLocked(nr)
			}
			var mcpTask *mcpReconcileTask
			if needMCPReconcile {
				mcpTask = a.prepareNativeMCPReconcileLocked(nr, a.cfg)
			}
			gm, ga, dw := a.toolScopeGroupMember, a.toolScopeGroupAdmin, a.toolScopeDispatchedWorker
			if !dw && envVarValue(a.muxEnv, "DODO_DISPATCH_ID") != "" {
				dw = true
			}
			var reg *tools.Registry
			if nr != nil {
				reg = nr.registry
			}
			staticExt := a.staticSystemExt
			compFocus := a.compactionFocus
			msgTTL := a.messageCacheTTL
			a.mu.Unlock()
			if nr != nil && nr.sess != nil {
				if staticExt != "" {
					nr.sess.SetStaticSystemExtension(staticExt)
				}
				if compFocus != "" {
					nr.sess.SetCompactionFocus(compFocus)
				}
				if msgTTL != "" {
					nr.sess.SetMessageCacheTTL(msgTTL)
				}
			}
			activateScopedOrchestrationTools(reg, gm, ga, dw)
			if prev != nil && prev != nr {
				prev.Close()
			}
			a.launchNativeMCPReconcile(mcpTask)
			return true
		}
		cfg := a.cfg
		overridden := a.modelOverridden
		modeOverridden := a.modeOverridden
		overrideProvID := a.providerID
		overrideModel := a.model
		factory := a.providerFactory
		a.mu.Unlock()

		res := a.applyNativeConfigToRunner(nr, cfg, curProvID, curModel, curMode, overridden, modeOverridden, overrideProvID, overrideModel, factory)
		curProvID = res.providerID
		curModel = res.model
		curMode = res.mode
		curEffort = res.effort
		appliedVer = targetVer
		needMCPReconcile = true
	}
}

func (a *AgentController) syncNativeRunnerConfig(nr *nativeRunner) {
	if nr == nil {
		return
	}
	a.rebuildMu.Lock()
	defer a.rebuildMu.Unlock()

	for {
		a.mu.Lock()
		if a.closed || a.runner != nr || a.turnActive {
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

		res := a.applyNativeConfigToRunner(nr, cfg, curProvID, curModel, curMode, overridden, modeOverridden, curProvID, curModel, factory)

		a.mu.Lock()
		if a.closed || a.runner != nr {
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
