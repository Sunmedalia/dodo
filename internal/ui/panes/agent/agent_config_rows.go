package agent

import (
	"fmt"
	"strconv"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/textutil"
	"dodo/internal/ui/kit"
)

func (m *Model) modelProviderChips() []struct {
	id    string
	label string
	count int
} {
	s := m.cfgOverlay.snap
	provNames := make(map[string]string, len(s.Providers))
	for _, p := range s.Providers {
		provNames[strings.ToLower(p.ID)] = nonEmpty(p.Name, p.ID)
	}
	counts := make(map[string]int)
	var order []string
	seen := make(map[string]bool)
	for _, p := range s.Providers {
		k := strings.ToLower(p.ID)
		if !seen[k] {
			seen[k] = true
			order = append(order, p.ID)
		}
	}
	for _, mod := range s.Models {
		k := strings.ToLower(mod.ProviderID)
		counts[k]++
		if !seen[k] && mod.ProviderID != "" {
			seen[k] = true
			order = append(order, mod.ProviderID)
		}
	}
	chips := []struct {
		id    string
		label string
		count int
	}{{id: "", label: "All", count: len(s.Models)}}
	for _, pid := range order {
		k := strings.ToLower(pid)
		if counts[k] == 0 && len(s.Models) > 0 && !strings.EqualFold(m.cfgOverlay.modelProvFilter, pid) {
			continue
		}
		chips = append(chips, struct {
			id    string
			label string
			count int
		}{id: pid, label: nonEmpty(provNames[k], pid), count: counts[k]})
	}
	return chips
}

func (m *Model) rebuildAgentCfgRows() {
	s := m.cfgOverlay.snap
	e := m.cfgOverlay.eco
	var rows []agentCfgRow

	switch m.cfgOverlay.tab {
	case agentCfgProviders:
		if len(s.Providers) == 0 {
			rows = append(rows, agentCfgRow{
				id:          "prov:empty",
				label:       "No providers configured",
				description: "Press 'a' or click + Add to choose a preset or custom endpoint",
				detail:      "Add an OpenAI, Anthropic, Gemini, DeepSeek, Ollama, or custom OpenAI-compatible provider.",
			})
		} else {
			for _, p := range s.Providers {
				val := "○ no key"
				tone := kit.ToneWarning
				dot := '○'
				dotTone := kit.ToneWarning
				if p.Disabled {
					val = "disabled"
					tone = kit.ToneNeutral
					dot = '◌'
					dotTone = kit.ToneNeutral
				} else if p.HasAPIKey {
					val = "✓ " + nonEmpty(p.KeySource, "key set")
					tone = kit.ToneSuccess
					dot = '●'
					dotTone = kit.ToneSuccess
				} else if p.IsLocal {
					val = "✓ local"
					tone = kit.ToneSuccess
					dot = '●'
					dotTone = kit.ToneSuccess
				} else if !providerMissingAPIKey(p) {
					val = "✓ auth hdr"
					tone = kit.ToneSuccess
					dot = '●'
					dotTone = kit.ToneSuccess
				}
				kind := nonEmpty(p.Kind, "openai-chat")
				desc := kind
				if p.Name != "" && !strings.EqualFold(p.Name, p.ID) {
					desc = p.ID + " · " + kind
				}
				modelBadge := fmt.Sprintf("%d models", p.ModelCount)
				if p.ModelCount == 1 {
					modelBadge = "1 model"
				}
				var det []string
				if p.BaseURL != "" {
					det = append(det, "Endpoint: "+p.BaseURL)
				}
				det = append(det, "Protocol: "+kind)
				if p.APIKeyEnv != "" {
					det = append(det, "Env: $"+p.APIKeyEnv)
				}
				if p.TimeoutSec > 0 {
					det = append(det, fmt.Sprintf("Timeout: %ds", p.TimeoutSec))
				}
				if p.ContextWindow > 0 || p.MaxInputTokens > 0 || p.MaxOutputTokens > 0 {
					if lim := formatModelCapsSummary(p.ContextWindow, p.MaxInputTokens, p.MaxOutputTokens, false, 0, 0, true, false); lim != "" {
						det = append(det, "Defaults: "+lim)
					}
				}
				rows = append(rows, agentCfgRow{
					id:          "prov:" + p.ID,
					label:       nonEmpty(p.Name, p.ID),
					description: desc,
					detail:      strings.Join(det, " · "),
					value:       val,
					badge:       modelBadge,
					tone:        tone,
					statusDot:   dot,
					statusTone:  dotTone,
					editable:    true,
					deletable:   true,
					providerID:  p.ID,
				})
			}
		}

	case agentCfgModels:
		// Validate active provider filter still exists.
		if pf := strings.TrimSpace(m.cfgOverlay.modelProvFilter); pf != "" {
			found := false
			for _, p := range s.Providers {
				if strings.EqualFold(p.ID, pf) {
					found = true
					break
				}
			}
			if !found {
				for _, mod := range s.Models {
					if strings.EqualFold(mod.ProviderID, pf) {
						found = true
						break
					}
				}
			}
			if !found {
				m.cfgOverlay.modelProvFilter = ""
			}
		}
		provFilter := strings.TrimSpace(m.cfgOverlay.modelProvFilter)
		filterQ := ""
		if m.cfgOverlay.modelFilter != nil {
			filterQ = strings.TrimSpace(m.cfgOverlay.modelFilter.Value())
		}
		if len(s.Models) == 0 {
			rows = append(rows, agentCfgRow{
				id:          "mod:empty",
				label:       "No models configured",
				description: "Press 'a' to add a custom model or 'f' to fetch /models from a provider",
				detail:      "Configure a provider first, then fetch its remote /models list or define a custom model ID.",
			})
		} else {
			for _, mod := range s.Models {
				if provFilter != "" && !strings.EqualFold(mod.ProviderID, provFilter) {
					continue
				}
				if filterQ != "" {
					hay := mod.ProviderID + " " + mod.ModelID + " " + mod.Name
					if _, _, matched := kit.FuzzyMatch(filterQ, hay, false); !matched {
						continue
					}
				}
				ctxW, maxIn, maxOut, think, explicit := effectiveModelLimits(mod)
				caps := formatModelCapsSummary(ctxW, maxIn, maxOut, think, mod.InputPricePerMTok, mod.OutputPricePerMTok, explicit, true)
				var descParts []string
				if provFilter == "" && mod.ProviderID != "" {
					descParts = append(descParts, mod.ProviderID)
				}
				if mod.Name != "" && !strings.EqualFold(mod.Name, mod.ModelID) {
					descParts = append(descParts, mod.ModelID)
				}
				dot := '·'
				dotTone := kit.ToneNeutral
				val := caps
				tone := kit.ToneNeutral
				badge := ""
				if mod.Disabled {
					dot = '◌'
					dotTone = kit.ToneNeutral
					badge = caps
					val = "disabled"
					tone = kit.ToneWarning
				} else if mod.IsDefault {
					dot = '★'
					dotTone = kit.ToneSuccess
					badge = caps
					val = "★ default"
					tone = kit.ToneSuccess
				}
				var det []string
				det = append(det, mod.ProviderID+"/"+mod.ModelID)
				if caps != "" {
					det = append(det, caps)
				}
				if mod.ThinkingMode != "" {
					det = append(det, "thinking:"+mod.ThinkingMode)
				}
				if mod.MetadataSource != "" {
					det = append(det, "meta:"+mod.MetadataSource)
				}
				rows = append(rows, agentCfgRow{
					id:          "mod:" + mod.ProviderID + "/" + mod.ModelID,
					label:       nonEmpty(mod.Name, mod.ModelID),
					description: strings.Join(descParts, " · "),
					detail:      strings.Join(det, " · "),
					value:       val,
					badge:       badge,
					tone:        tone,
					statusDot:   dot,
					statusTone:  dotTone,
					boolVal:     !mod.Disabled,
					editable:    true,
					deletable:   true,
					providerID:  mod.ProviderID,
					modelID:     mod.ModelID,
				})
			}
			if len(rows) == 0 {
				msg := "No models match current filter"
				if filterQ != "" {
					msg = "No models matching \"" + filterQ + "\""
				} else if provFilter != "" {
					msg = "No models configured for " + provFilter
				}
				rows = append(rows, agentCfgRow{
					id:          "mod:empty",
					label:       msg,
					description: "Press 'f' to fetch /models, 'a' to add manually, or Esc to clear filter",
					detail:      "Use '[' / ']' or click a provider chip above to change provider filter.",
				})
			}
		}

	case agentCfgAPIKeys:
		sb := nonEmpty(e.SecretBackend, nonEmpty(s.SecretBackend, "file"))
		rows = append(rows, agentCfgRow{
			id:          "key:backend",
			group:       "Storage & Security",
			label:       "Secret Backend",
			description: "file | keychain",
			detail:      "Choose where saved API keys are stored: local 0600 secrets file or OS keychain.",
			value:       sb,
			tone:        kit.ToneAccent,
			toggleable:  true,
			editable:    true,
		})
		if e.SecretsPath != "" {
			val := "✓ 0600 ok"
			tone := kit.ToneSuccess
			dot := '●'
			if !e.SecretsModeOK {
				val = "⚠ " + nonEmpty(e.SecretsWarning, "fix 0600")
				tone = kit.ToneWarning
				dot = '⚠'
			}
			rows = append(rows, agentCfgRow{
				id:          "key:audit",
				group:       "Storage & Security",
				label:       "Secrets File Permissions",
				description: e.SecretsPath,
				detail:      "Path: " + e.SecretsPath + " · Press Enter to tighten permissions to 0600.",
				value:       val,
				tone:        tone,
				statusDot:   dot,
				statusTone:  tone,
				editable:    true,
			})
		}
		for _, p := range s.Providers {
			val := "○ not set"
			tone := kit.ToneWarning
			dot := '○'
			if p.HasAPIKey {
				val = "✓ " + nonEmpty(p.KeySource, "saved")
				tone = kit.ToneSuccess
				dot = '●'
			} else if p.IsLocal {
				val = "local (optional)"
				tone = kit.ToneNeutral
				dot = '·'
			} else if !providerMissingAPIKey(p) {
				val = "✓ auth hdr"
				tone = kit.ToneSuccess
				dot = '●'
			}
			desc := p.ID
			if p.APIKeyEnv != "" {
				desc = "$" + p.APIKeyEnv
			}
			det := fmt.Sprintf("Provider: %s", p.ID)
			if p.APIKeyEnv != "" {
				det += " · Env fallback: $" + p.APIKeyEnv
			}
			det += " · Enter set/rotate saved key · d clear saved key"
			rows = append(rows, agentCfgRow{
				id:          "key:prov:" + p.ID,
				group:       "Provider Credentials",
				label:       nonEmpty(p.Name, p.ID),
				description: desc,
				detail:      det,
				value:       val,
				tone:        tone,
				statusDot:   dot,
				statusTone:  tone,
				editable:    true,
				deletable:   true,
				providerID:  p.ID,
			})
		}

	case agentCfgMCP:
		if len(e.MCPServers) == 0 {
			rows = append(rows, agentCfgRow{
				id:          "mcp:empty",
				label:       "No MCP servers configured",
				description: "Press 'a' to add a stdio or HTTP MCP server",
				detail:      "Connect external Model Context Protocol (MCP) tool servers globally or via .dodo/mcp.json.",
			})
		} else {
			for _, srv := range e.MCPServers {
				val := "enabled"
				tone := kit.ToneSuccess
				dot := '●'
				if srv.Disabled {
					val = "disabled"
					tone = kit.ToneNeutral
					dot = '◌'
				}
				if !srv.Trusted {
					val += " (untrusted)"
					tone = kit.ToneWarning
					dot = '⚠'
				}
				tr := nonEmpty(srv.Transport, "stdio")
				target := nonEmpty(srv.URL, textutil.FormatShellCommand(srv.Command, srv.Args))
				desc := tr
				if srv.SecretRebindRequired {
					val = "⚠ rebind!"
					tone = kit.ToneWarning
					dot = '⚠'
					desc += " · rebind secret ('b')"
				} else if len(srv.BoundSecretKeys) > 0 {
					desc += fmt.Sprintf(" · %d secret(s)", len(srv.BoundSecretKeys))
				}
				det := fmt.Sprintf("[%s] %s · %s", nonEmpty(srv.Source, "global"), tr, nonEmpty(target, "(unset)"))
				if live, ok := m.cfgOverlay.mcpLive[srv.ID]; ok {
					if live.Status != "" {
						val += " · " + live.Status
					}
					if live.ToolCount > 0 {
						val += fmt.Sprintf(" (%d tools)", live.ToolCount)
					}
					if strings.EqualFold(live.Status, "error") || live.Error != "" {
						tone = kit.ToneError
						dot = '✗'
						if live.Error != "" {
							det = "Error: " + live.Error + " · " + det
						}
					}
				}
				rows = append(rows, agentCfgRow{
					id:          "mcp:" + srv.ID,
					label:       srv.ID,
					description: desc,
					detail:      det,
					value:       val,
					badge:       srv.Source,
					tone:        tone,
					statusDot:   dot,
					statusTone:  tone,
					boolVal:     !srv.Disabled,
					toggleable:  true,
					editable:    true,
					deletable:   srv.Source == "global",
				})
			}
		}

	case agentCfgSkills:
		rows = append(rows, agentCfgRow{
			id:          "skill:compat",
			group:       "Discovery",
			label:       "Disable Compat Skill Dirs",
			description: "Skip ~/.claude / ~/.codex / .agents folders",
			detail:      "When ON, only Dodo native skill folders and configured Extra Directories are scanned.",
			value:       boolOnOff(e.SkillsDisableCompat),
			tone:        boolTone(e.SkillsDisableCompat),
			boolVal:     e.SkillsDisableCompat,
			toggleable:  true,
			editable:    true,
		})
		for _, dir := range e.SkillsExtraDirs {
			rows = append(rows, agentCfgRow{
				id:          "skill:dir:" + dir,
				group:       "Extra Directories",
				label:       dir,
				description: "extra scan path",
				detail:      "Extra skills directory: " + dir + " · Press 'd' to remove or 'a' to add another.",
				value:       "active",
				tone:        kit.ToneInfo,
				deletable:   true,
			})
		}
		if len(e.Skills) == 0 {
			rows = append(rows, agentCfgRow{
				id:          "skill:empty",
				group:       "Installed Skills",
				label:       "No discovered skills",
				description: "Press 'a' to add an extra skills directory",
				detail:      "Place SKILL.md folders in ~/.dodo/skills, .dodo/skills, or add an extra directory.",
			})
		} else {
			for _, sk := range e.Skills {
				val := "enabled"
				tone := kit.ToneSuccess
				dot := '●'
				if sk.Disabled {
					val = "disabled"
					tone = kit.ToneNeutral
					dot = '◌'
				}
				skillKey := nonEmpty(sk.ID, sk.Name)
				det := sk.Description
				if sk.Source != "" {
					if det != "" {
						det += " · "
					}
					det += "Source: " + sk.Source
				}
				rows = append(rows, agentCfgRow{
					id:          "skill:item:" + skillKey,
					group:       "Installed Skills",
					label:       sk.Name,
					description: sk.Description,
					detail:      det,
					value:       val,
					badge:       sk.Source,
					tone:        tone,
					statusDot:   dot,
					statusTone:  tone,
					boolVal:     !sk.Disabled,
					toggleable:  true,
					editable:    true,
				})
			}
		}

	case agentCfgSafety:
		all := buildAgentCfgSafetyRows(s, e)
		filterQ := ""
		if m.cfgOverlay.safetyFilter != nil {
			filterQ = strings.TrimSpace(m.cfgOverlay.safetyFilter.Value())
		}
		for _, r := range all {
			if filterQ != "" {
				hay := r.group + " " + r.label + " " + r.description + " " + r.value
				if _, _, matched := kit.FuzzyMatch(filterQ, hay, false); !matched {
					continue
				}
			}
			rows = append(rows, r)
		}
		if len(rows) == 0 && filterQ != "" {
			rows = append(rows, agentCfgRow{
				id:          "saf:empty",
				label:       "No settings matching \"" + filterQ + "\"",
				description: "Press Esc to clear filter",
			})
		}
	}

	m.cfgOverlay.rows = rows
	if m.cfgOverlay.selected >= len(rows) {
		m.cfgOverlay.selected = max(0, len(rows)-1)
	}
	if m.cfgOverlay.selected < 0 {
		m.cfgOverlay.selected = 0
	}
}

func buildAgentCfgSafetyRows(s appport.ConfigSnapshot, e appport.EcosystemSnapshot) []agentCfgRow {
	fmtIntZero := func(v int, autoLabel string) string {
		if v <= 0 {
			return autoLabel
		}
		return strconv.Itoa(v)
	}
	compactVal := "0.80"
	if e.CompactionThreshold > 0 {
		compactVal = strconv.FormatFloat(e.CompactionThreshold, 'f', 2, 64)
	}
	maxCostVal := "(no limit)"
	if e.MaxCostUSDPerTurn > 0 {
		maxCostVal = "$" + strconv.FormatFloat(e.MaxCostUSDPerTurn, 'f', 2, 64)
	}
	return []agentCfgRow{
		// Group 1: Mode & Safety (indices 0..5 — keeps 0=mode, 1=effort, 2=sandbox!)
		{id: "saf:mode", group: "Mode & Safety", label: "Default Agent Mode", description: "auto | plan | ask | bypass", detail: "Approval policy applied to new agent sessions (auto, plan, ask, bypass).", value: nonEmpty(s.DefaultMode, "auto"), tone: kit.ToneAccent, toggleable: true, editable: true},
		{id: "saf:effort", group: "Mode & Safety", label: "Reasoning Effort", description: "default | off | low | medium | high | max", detail: "Default thinking/reasoning effort budget sent to capable models.", value: nonEmpty(s.ReasoningEffort, "default"), tone: kit.ToneAccent, toggleable: true, editable: true},
		{id: "saf:sandbox", group: "Mode & Safety", label: "Sandbox Shell Commands", description: "Restrict shell commands inside workspace sandbox", detail: "Run agent shell tools inside the OS workspace sandbox to limit file/network side effects.", value: boolOnOff(e.SandboxCommands), tone: boolTone(e.SandboxCommands), boolVal: e.SandboxCommands, toggleable: true, editable: true},
		{id: "saf:req_perm", group: "Mode & Safety", label: "Require Command Permission", description: "Prompt before executing shell commands", detail: "Ask user approval before the agent executes shell commands.", value: boolOnOff(e.RequireCmdPermission), tone: boolTone(e.RequireCmdPermission), boolVal: e.RequireCmdPermission, toggleable: true, editable: true},
		{id: "saf:sensitive", group: "Mode & Safety", label: "Sensitive File Policy", description: "confirm | block | allow", detail: "Policy when accessing .env files, private keys, or credential files.", value: nonEmpty(e.SensitiveFilePolicy, "confirm"), tone: kit.ToneWarning, toggleable: true, editable: true},
		{id: "saf:perm_to", group: "Mode & Safety", label: "Permission Timeout Sec", description: "Auto-deny pending approval (0 = default 600s)", detail: "Seconds before an unanswered permission prompt auto-denies (0 = 600s, range 30–3600).", value: fmtIntZero(e.PermissionTimeoutSec, "(default)"), tone: kit.ToneNeutral, editable: true},

		// Group 2: Web Tools
		{id: "saf:web_en", group: "Web Tools", label: "Web Search & Fetch", description: "Enable native web search / HTTP fetch tools", detail: "Allow the native agent to call built-in web search and URL fetch tools.", value: boolOnOff(e.WebSearchEnabled), tone: boolTone(e.WebSearchEnabled), boolVal: e.WebSearchEnabled, toggleable: true, editable: true},
		{id: "saf:web_perm", group: "Web Tools", label: "Web Require Permission", description: "Ask before outbound web requests", detail: "Require explicit confirmation before outbound web search or fetch calls.", value: boolOnOff(e.WebRequirePermission), tone: boolTone(e.WebRequirePermission), boolVal: e.WebRequirePermission, toggleable: true, editable: true},
		{id: "saf:web_prov", group: "Web Tools", label: "Web Search Provider", description: "Configured search backend (blank = auto)", detail: "Preferred web search engine backend (e.g. duckduckgo, bing; blank = auto).", value: nonEmpty(e.WebSearchProvider, "(auto)"), tone: kit.ToneNeutral, editable: true},
		{id: "saf:web_to", group: "Web Tools", label: "Web Request Timeout", description: "Outbound web timeout seconds (0 = default)", detail: "HTTP timeout in seconds for web search/fetch calls (0–60).", value: fmtIntZero(e.WebTimeoutSec, "(default)"), tone: kit.ToneNeutral, editable: true},
		{id: "saf:web_max", group: "Web Tools", label: "Web Search Max Results", description: "Maximum search results (0–10)", detail: "Cap on search results returned per web_search call (0 = default, max 10).", value: fmtIntZero(e.WebMaxResults, "(default)"), tone: kit.ToneNeutral, editable: true},

		// Group 3: Context & Compaction
		{id: "saf:compact", group: "Context & Compaction", label: "Auto Compact Context", description: "Summarize history near context limit", detail: "Automatically compact older transcript turns as prompt usage nears the compaction threshold.", value: boolOnOff(e.AutoCompact), tone: boolTone(e.AutoCompact), boolVal: e.AutoCompact, toggleable: true, editable: true},
		{id: "saf:bg_compact", group: "Context & Compaction", label: "Background Compaction", description: "Run context compaction asynchronously", detail: "Compact context in the background without blocking interactive input.", value: boolOnOff(e.BackgroundCompaction), tone: boolTone(e.BackgroundCompaction), boolVal: e.BackgroundCompaction, toggleable: true, editable: true},
		{id: "saf:compact_thresh", group: "Context & Compaction", label: "Compaction Threshold", description: "0.40–0.95 or 40–95% of context limit", detail: "Context utilization fraction that triggers auto-compaction (default 0.80).", value: compactVal, tone: kit.ToneNeutral, editable: true},
		{id: "saf:ctx_win", group: "Context & Compaction", label: "Context Window Override", description: "Global token limit (0 = model default)", detail: "Override context window globally across models (0 or 8192–10000000).", value: fmtIntZero(e.ContextWindowOverride, "(model default)"), tone: kit.ToneNeutral, editable: true},
		{id: "saf:max_in", group: "Context & Compaction", label: "Max Input Tokens Override", description: "Global max input cap (0 = match context)", detail: "Override maximum input prompt tokens globally (0 or 8192–10000000).", value: fmtIntZero(e.MaxInputTokensOverride, "(model default)"), tone: kit.ToneNeutral, editable: true},
		{id: "saf:max_out", group: "Context & Compaction", label: "Max Output Tokens Override", description: "Global max completion tokens (0 = model default)", detail: "Override maximum output completion tokens globally (0 or 256–1000000).", value: fmtIntZero(e.MaxOutputTokensOverride, "(model default)"), tone: kit.ToneNeutral, editable: true},

		// Group 4: Execution & Budgets
		{id: "saf:enabled", group: "Execution & Budgets", label: "Native Agent Enabled", description: "Enable built-in native coding agent", detail: "Controls nativeAgent.enabled in config.json.", value: boolOnOff(e.NativeAgentEnabled), tone: boolTone(e.NativeAgentEnabled), boolVal: e.NativeAgentEnabled, toggleable: true, editable: true},
		{id: "saf:verify", group: "Execution & Budgets", label: "Auto Verify Policy", description: "off | on_failure | always", detail: "Post-edit verification behavior (off, on_failure, always).", value: nonEmpty(e.AutoVerify, "on_failure"), tone: kit.ToneInfo, toggleable: true, editable: true},
		{id: "saf:repomap", group: "Execution & Budgets", label: "Enable Repo Map", description: "Attach symbol outline context", detail: "Include repository symbol map summary for better codebase awareness.", value: boolOnOff(e.EnableRepoMap), tone: boolTone(e.EnableRepoMap), boolVal: e.EnableRepoMap, toggleable: true, editable: true},
		{id: "saf:max_steps", group: "Execution & Budgets", label: "Max Steps Per Turn", description: "Tool-call step cap (0 = default)", detail: "Maximum tool-call iterations per single turn (0 = default, max 10000).", value: fmtIntZero(e.MaxStepsPerTurn, "(default)"), tone: kit.ToneNeutral, editable: true},
		{id: "saf:max_cost", group: "Execution & Budgets", label: "Max Cost USD Per Turn", description: "Per-turn budget guard (0 = unlimited)", detail: "Maximum estimated USD spend allowed in a single agent turn (0–1000).", value: maxCostVal, tone: kit.ToneNeutral, editable: true},
		{id: "saf:goal_max", group: "Execution & Budgets", label: "Goal Max Iterations", description: "Default cap for /goal runs", detail: "Default maximum iterations for autonomous /goal loops (0 = default).", value: fmtIntZero(e.GoalMaxIterations, "(default)"), tone: kit.ToneNeutral, editable: true},
		{id: "saf:loop_max", group: "Execution & Budgets", label: "Loop Default Max Iters", description: "Default cap for /loop runs", detail: "Default maximum iterations for continuous /loop runs (0 = default).", value: fmtIntZero(e.LoopDefaultMaxIters, "(default)"), tone: kit.ToneNeutral, editable: true},
		{id: "saf:subagent_model", group: "Execution & Budgets", label: "Subagent Model Override", description: "provider/model for subagents (blank = active)", detail: "Override which provider/model spawned subagents use (leave blank to inherit active model).", value: nonEmpty(e.SubagentModel, "(inherit active)"), tone: kit.ToneNeutral, editable: true},

		// Group 5: Transcript Display
		{id: "saf:think_ui", group: "Transcript Display", label: "Thinking Display", description: "stream_collapse | collapsed | expanded | hidden", detail: "How reasoning/thinking blocks are shown in the conversation transcript.", value: nonEmpty(e.ThinkingDisplay, "stream_collapse"), tone: kit.ToneNeutral, toggleable: true, editable: true},
		{id: "saf:tool_args", group: "Transcript Display", label: "Show Tool Args", description: "Display tool input arguments in cards", detail: "Show structured tool input parameters directly inside tool execution cards.", value: boolOnOff(e.ShowToolArgs), tone: boolTone(e.ShowToolArgs), boolVal: e.ShowToolArgs, toggleable: true, editable: true},
		{id: "saf:tok_spd", group: "Transcript Display", label: "Show Token Speed", description: "Display live tokens/sec telemetry", detail: "Show streaming generation speed (tok/s) in turn telemetry.", value: boolOnOff(e.ShowTokenSpeed), tone: boolTone(e.ShowTokenSpeed), boolVal: e.ShowTokenSpeed, toggleable: true, editable: true},
		{id: "saf:timestamps", group: "Transcript Display", label: "Show Message Timestamps", description: "Display HH:MM timestamps on headers", detail: "Render local HH:MM timestamps on transcript message headers.", value: boolOnOff(e.ShowTimestamps), tone: boolTone(e.ShowTimestamps), boolVal: e.ShowTimestamps, toggleable: true, editable: true},
	}
}
