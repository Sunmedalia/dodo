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

func (c *sessionConfig) launchMCPReconcile(cr *customBackendRunner, cfg config.Config) {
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
		c.ctrl.mu.Lock()
		if !c.ctrl.closed && c.ctrl.runner == cr {
			c.mcpStatuses = statuses
			for _, note := range notes {
				if strings.TrimSpace(note) != "" {
					c.ctrl.transcriptStore.appendSystemLocked(note)
				}
			}
		}
		c.ctrl.mu.Unlock()
		c.ctrl.emitNotify()
	}()
}

// MCPStatus returns the latest live MCP server status snapshots for the active session.
func (c *sessionConfig) MCPStatus() []agentport.MCPServerStatus {
	c.ctrl.mu.RLock()
	cr, _ := c.ctrl.runner.(*customBackendRunner)
	cached := append([]agentport.MCPServerStatus(nil), c.mcpStatuses...)
	c.ctrl.mu.RUnlock()
	if cr != nil && cr.sess != nil {
		if ms, ok := cr.sess.(MCPSession); ok {
			return ms.MCPStatus()
		}
	}
	return cached
}

// ReconnectMCPServer reconnects one managed MCP server on the active session.
func (c *sessionConfig) ReconnectMCPServer(ctx context.Context, serverID string) (string, error) {
	c.ctrl.mu.RLock()
	cr, _ := c.ctrl.runner.(*customBackendRunner)
	c.ctrl.mu.RUnlock()
	if cr == nil || cr.sess == nil {
		return "", fmt.Errorf("no active native agent session (send a prompt first)")
	}
	ms, ok := cr.sess.(MCPSession)
	if !ok {
		return "", fmt.Errorf("active agent backend does not support MCP")
	}
	msg, err := ms.ReconnectMCPServer(ctx, serverID)
	statuses := ms.MCPStatus()
	c.ctrl.mu.Lock()
	if !c.ctrl.closed && c.ctrl.runner == cr {
		c.mcpStatuses = statuses
	}
	c.ctrl.mu.Unlock()
	c.ctrl.emitNotify()
	return msg, err
}

// UpdateConfig applies updated configuration, hot-reloading live policy and runner config.
func (c *sessionConfig) UpdateConfig(cfg config.Config) {
	c.updateConfig(cfg, false)
}

// ReloadConfig applies fresh configuration and forces MCP reconciliation so
// manual reloads also pick up edits to workspace .mcp.json / .dodo/mcp.json.
func (c *sessionConfig) ReloadConfig(cfg config.Config) {
	c.updateConfig(cfg, true)
}

func (c *sessionConfig) updateConfig(cfg config.Config, forceMCPReconcile bool) {
	c.ctrl.mu.Lock()
	prevCfg := c.cfg
	c.cfg = cfg
	c.cfgVersion++
	mcpChanged := forceMCPReconcile || mcpConfigChanged(prevCfg, cfg, c.ctrl.root)
	na := cfg.NativeAgent
	c.reasoningEffort = na.ReasoningEffort
	c.ctrl.transcriptStore.applyThinkingDisplayLocked(na.UI.EffectiveThinkingDisplay())
	if !c.isNative {
		if agCfg, ok := cfg.Agents[c.agentID]; ok {
			c.agentName = agCfg.EffectiveName(c.agentID)
		}
		c.ctrl.mu.Unlock()
		c.ctrl.emitNotify()
		return
	}
	if c.modelOverridden {
		pc, ok := na.Providers[c.providerID]
		_, wasConfigured := prevCfg.NativeAgent.FindModel(c.providerID, c.model)
		m, configured := na.FindModel(c.providerID, c.model)
		if !ok || pc.Disabled || m.Disabled || (wasConfigured && !configured) {
			c.modelOverridden = false
		}
	}
	if c.ctrl.runner == nil {
		if !c.modeOverridden {
			if m := na.EffectiveMode(); m != "" {
				c.mode = m
			}
		}
		b := c.activeAgentBackendLocked()
		if !c.modelOverridden && (b == nil || b.Capabilities().Kind == "native") {
			pid, _, mod := config.ResolveActiveNativeProvider(na, cfg.AgentSecrets)
			c.providerID = pid
			c.model = mod
		}
		if c.ctrl.turnTracker.turnActive {
			c.pendingProviderRebuild = true
		}
		c.ctrl.mu.Unlock()
		c.ctrl.emitNotify()
		return
	}
	cr, _ := c.ctrl.runner.(*customBackendRunner)
	if c.ctrl.turnTracker.turnActive {
		c.pendingProviderRebuild = true
		c.ctrl.mu.Unlock()
		if cr != nil && cr.sess != nil {
			// Immediately hot-apply non-blocking security policies (Web disable,
			// command permissions, sensitive file policy, sandbox, cost cap, hooks)
			// even while a turn or /goal is running.
			if cs, ok := cr.sess.(ConfigurableSession); ok {
				cs.ApplyLivePolicy(cfg)
			}
			if mcpChanged {
				c.launchMCPReconcile(cr, cfg)
			}
		}
		c.ctrl.emitNotify()
		return
	}
	c.ctrl.mu.Unlock()

	if cr != nil {
		c.syncBackendRunnerConfig(cr)
		if mcpChanged {
			c.launchMCPReconcile(cr, cfg)
		}
	}
	c.ctrl.emitNotify()
}

type backendConfigApplyResult struct {
	providerID string
	model      string
	mode       string
	effort     string
}

func (c *sessionConfig) applyConfigToBackendRunner(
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
// openBackendRunner was running before publishing cr as c.ctrl.runner.
func (c *sessionConfig) installBackendRunner(ctx context.Context, init backendRunnerInit, postInstallLocked func(cr *customBackendRunner)) bool {
	cr := init.runner
	appliedVer := init.cfgVersion
	curProvID := init.providerID
	curModel := init.model
	curMode := init.mode
	curEffort := init.effort
	needMCPReconcile := false

	c.ctrl.rebuildMu.Lock()
	defer c.ctrl.rebuildMu.Unlock()

	for {
		c.ctrl.mu.Lock()
		if c.ctrl.closed || (ctx != nil && ctx.Err() != nil) {
			c.ctrl.mu.Unlock()
			cr.Close()
			return false
		}
		targetVer := c.cfgVersion
		if targetVer == appliedVer {
			if c.ctrl.turnTracker.turnActive && c.modeOverridden && c.mode != curMode {
				selected := c.mode
				c.ctrl.mu.Unlock()
				err := cr.SetMode(selected)
				if err == nil {
					curMode = selected
					continue
				}
				cr.Close()
				c.ctrl.turnTracker.finishTurnError(err)
				return false
			}
			prev := c.ctrl.runner
			var prevPB PermissionBrokerSession
			var prevLocalPerms []*PendingPermission
			if prev != nil && prev != cr {
				prevPB, prevLocalPerms = c.ctrl.permissionBroker.takePermissionsForCancelLocked(prev)
				c.mcpStatuses = nil
			}
			c.ctrl.runner = cr
			if cr != nil && cr.sess != nil {
				if gl, ok := cr.sess.(GoalLoopSession); ok {
					c.ctrl.turnTracker.goalState = contract.CloneGoalState(gl.GoalState())
				}
				if pb, ok := cr.sess.(PermissionBrokerSession); ok {
					c.ctrl.permissionBroker.setInstanceIDLocked(pb.InstanceID())
				}
			}
			c.ctrl.sessionSeq++
			c.providerID = curProvID
			c.model = curModel
			c.mode = curMode
			c.reasoningEffort = curEffort
			c.appliedCfgVersion = appliedVer
			c.pendingProviderRebuild = false
			if postInstallLocked != nil {
				postInstallLocked(cr)
			}
			cfgSnap := c.cfg
			scope := c.effectiveToolScopeLocked()
			staticExt := c.staticSystemExt
			compFocus := c.compactionFocus
			msgTTL := c.messageCacheTTL
			c.ctrl.mu.Unlock()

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
				c.launchMCPReconcile(cr, cfgSnap)
			}
			return true
		}
		cfg := c.cfg
		overridden := c.modelOverridden
		modeOverridden := c.modeOverridden
		overrideProvID := c.providerID
		overrideModel := c.model
		factory := c.providerFactory
		c.ctrl.mu.Unlock()

		res := c.applyConfigToBackendRunner(cr, cfg, overrideProvID, overrideModel, curMode, overridden, modeOverridden, factory)
		curProvID = res.providerID
		curModel = res.model
		curMode = res.mode
		curEffort = res.effort
		appliedVer = targetVer
		needMCPReconcile = true
	}
}

func (c *sessionConfig) syncBackendRunnerConfig(cr *customBackendRunner) {
	if cr == nil {
		return
	}
	c.ctrl.rebuildMu.Lock()
	defer c.ctrl.rebuildMu.Unlock()

	for {
		c.ctrl.mu.Lock()
		if c.ctrl.closed || c.ctrl.runner != cr || c.ctrl.turnTracker.turnActive {
			c.ctrl.mu.Unlock()
			return
		}
		targetVer := c.cfgVersion
		if c.appliedCfgVersion == targetVer && !c.pendingProviderRebuild {
			c.ctrl.mu.Unlock()
			return
		}
		cfg := c.cfg
		curProvID := c.providerID
		curModel := c.model
		curMode := c.mode
		overridden := c.modelOverridden
		modeOverridden := c.modeOverridden
		factory := c.providerFactory
		c.ctrl.mu.Unlock()

		res := c.applyConfigToBackendRunner(cr, cfg, curProvID, curModel, curMode, overridden, modeOverridden, factory)

		c.ctrl.mu.Lock()
		if c.ctrl.closed || c.ctrl.runner != cr {
			c.ctrl.mu.Unlock()
			return
		}
		c.providerID = res.providerID
		c.model = res.model
		if !c.modeOverridden {
			c.mode = res.mode
		}
		if c.cfgVersion == targetVer {
			c.appliedCfgVersion = targetVer
			c.pendingProviderRebuild = false
			c.ctrl.mu.Unlock()
			return
		}
		c.ctrl.mu.Unlock()
	}
}
