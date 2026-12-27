package agent

import (
	"fmt"
	"strings"

	"dodo/internal/ui/kit"
)

func (m *Model) rebuildAgentCfgRows() {
	s := m.cfgOverlay.snap
	e := m.cfgOverlay.eco
	var rows []agentCfgRow

	switch m.cfgOverlay.tab {
	case agentCfgProviders:
		if len(s.Providers) == 0 {
			rows = append(rows, agentCfgRow{id: "prov:empty", label: "No providers configured", description: "Press 'a' to pick a preset or add a custom LLM provider"})
		} else {
			for _, p := range s.Providers {
				val := "○ no key"
				tone := kit.ToneWarning
				if p.Disabled {
					val = "disabled"
					tone = kit.ToneNeutral
				} else if p.HasAPIKey {
					val = "✓ " + nonEmpty(p.KeySource, "key set")
					tone = kit.ToneSuccess
				} else if p.IsLocal {
					val = "✓ local"
					tone = kit.ToneSuccess
				} else if !providerMissingAPIKey(p) {
					val = "✓ auth hdr"
					tone = kit.ToneSuccess
				}
				desc := fmt.Sprintf("%s · %d models", nonEmpty(p.Kind, "openai-chat"), p.ModelCount)
				if p.BaseURL != "" {
					desc += " · " + p.BaseURL
				}
				if p.ContextWindow > 0 || p.MaxInputTokens > 0 || p.MaxOutputTokens > 0 {
					lim := formatModelCapsSummary(p.ContextWindow, p.MaxInputTokens, p.MaxOutputTokens, false, 0, 0, true, false)
					if lim != "" {
						desc += " · " + lim
					}
				}
				rows = append(rows, agentCfgRow{
					id:          "prov:" + p.ID,
					label:       nonEmpty(p.Name, p.ID),
					description: desc,
					value:       val,
					badge:       p.ID,
					tone:        tone,
					editable:    true,
					deletable:   true,
					providerID:  p.ID,
				})
			}
		}

	case agentCfgModels:
		filterQ := ""
		if m.cfgOverlay.modelFilter != nil {
			filterQ = strings.TrimSpace(m.cfgOverlay.modelFilter.Value())
		}
		if len(s.Models) == 0 {
			rows = append(rows, agentCfgRow{id: "mod:empty", label: "No models configured", description: "Press 'a' to add a model or 'f' to fetch /models from a provider"})
		} else {
			for _, mod := range s.Models {
				if filterQ != "" {
					hay := mod.ProviderID + " " + mod.ModelID + " " + mod.Name
					if _, _, matched := kit.FuzzyMatch(filterQ, hay, false); !matched {
						continue
					}
				}
				ctxW, maxIn, maxOut, think, explicit := effectiveModelLimits(mod)
				caps := formatModelCapsSummary(ctxW, maxIn, maxOut, think, mod.InputPricePerMTok, mod.OutputPricePerMTok, explicit, true)
				var descParts []string
				if mod.Name != "" && mod.Name != mod.ModelID {
					descParts = append(descParts, mod.ModelID)
				}
				if caps != "" {
					descParts = append(descParts, caps)
				}
				if mod.ThinkingMode != "" {
					descParts = append(descParts, "think:"+mod.ThinkingMode)
				}
				val := mod.ProviderID
				tone := kit.ToneNeutral
				if mod.Disabled {
					val += " (disabled)"
				} else if mod.IsDefault {
					val += " ★ default"
					tone = kit.ToneSuccess
				}
				rows = append(rows, agentCfgRow{
					id:          "mod:" + mod.ProviderID + "/" + mod.ModelID,
					label:       nonEmpty(mod.Name, mod.ModelID),
					description: strings.Join(descParts, " · "),
					value:       val,
					tone:        tone,
					editable:    true,
					deletable:   true,
					providerID:  mod.ProviderID,
					modelID:     mod.ModelID,
				})
			}
			if len(rows) == 0 {
				rows = append(rows, agentCfgRow{id: "mod:empty", label: "No models matching \"" + filterQ + "\"", description: "Press Esc to clear filter"})
			}
		}

	case agentCfgAPIKeys:
		sb := nonEmpty(e.SecretBackend, nonEmpty(s.SecretBackend, "file"))
		rows = append(rows, agentCfgRow{
			id:          "key:backend",
			label:       "Secret Backend",
			description: "Where saved API keys are stored (file | keychain)",
			value:       sb,
			tone:        kit.ToneAccent,
			editable:    true,
		})
		if e.SecretsPath != "" {
			val := "✓ 0600 ok"
			tone := kit.ToneSuccess
			if !e.SecretsModeOK {
				val = "⚠ " + nonEmpty(e.SecretsWarning, "fix 0600")
				tone = kit.ToneWarning
			}
			rows = append(rows, agentCfgRow{
				id:          "key:audit",
				label:       "Secrets File Permissions",
				description: e.SecretsPath,
				value:       val,
				tone:        tone,
				editable:    true,
			})
		}
		for _, p := range s.Providers {
			val := "○ not set"
			tone := kit.ToneWarning
			if p.HasAPIKey {
				val = "✓ " + nonEmpty(p.KeySource, "saved")
				tone = kit.ToneSuccess
			} else if p.IsLocal {
				val = "local (optional)"
				tone = kit.ToneNeutral
			} else if !providerMissingAPIKey(p) {
				val = "✓ auth hdr"
				tone = kit.ToneSuccess
			}
			desc := "Enter set/rotate key · d clear saved key"
			if p.APIKeyEnv != "" {
				desc = "env:" + p.APIKeyEnv + " · " + desc
			}
			rows = append(rows, agentCfgRow{
				id:          "key:prov:" + p.ID,
				label:       nonEmpty(p.Name, p.ID),
				description: desc,
				value:       val,
				tone:        tone,
				editable:    true,
				deletable:   true,
				providerID:  p.ID,
			})
		}

	case agentCfgMCP:
		if len(e.MCPServers) == 0 {
			rows = append(rows, agentCfgRow{id: "mcp:empty", label: "No MCP servers configured", description: "Press 'a' to add a stdio or HTTP MCP server"})
		} else {
			for _, srv := range e.MCPServers {
				val := "enabled"
				tone := kit.ToneSuccess
				if srv.Disabled {
					val = "disabled"
					tone = kit.ToneNeutral
				}
				if !srv.Trusted {
					val += " (untrusted)"
					tone = kit.ToneWarning
				}
				desc := fmt.Sprintf("%s · %s", nonEmpty(srv.Transport, "stdio"), nonEmpty(srv.Command, srv.URL))
				if srv.SecretRebindRequired {
					val = "⚠ rebind!"
					tone = kit.ToneWarning
					desc += " · ! rebind secret ('b')"
				} else if len(srv.BoundSecretKeys) > 0 {
					desc += fmt.Sprintf(" · %d secret(s)", len(srv.BoundSecretKeys))
				}
				if live, ok := m.cfgOverlay.mcpLive[srv.ID]; ok {
					if live.Status != "" {
						val += " · " + live.Status
					}
					if live.ToolCount > 0 {
						val += fmt.Sprintf(" (%d tools)", live.ToolCount)
					}
					if strings.EqualFold(live.Status, "error") || live.Error != "" {
						tone = kit.ToneError
						if live.Error != "" {
							desc = live.Error
						}
					}
				}
				rows = append(rows, agentCfgRow{
					id:          "mcp:" + srv.ID,
					label:       srv.ID,
					description: desc,
					value:       val,
					badge:       srv.Source,
					tone:        tone,
					boolVal:     !srv.Disabled,
					editable:    true,
					deletable:   srv.Source == "global",
				})
			}
		}

	case agentCfgSkills:
		rows = append(rows, agentCfgRow{
			id:          "skill:compat",
			label:       "Disable Compat Skill Dirs",
			description: "Skip ~/.claude / ~/.codex / .agents compatibility skill folders",
			value:       boolOnOff(e.SkillsDisableCompat),
			tone:        boolTone(e.SkillsDisableCompat),
			boolVal:     e.SkillsDisableCompat,
			editable:    true,
		})
		for _, dir := range e.SkillsExtraDirs {
			rows = append(rows, agentCfgRow{
				id:          "skill:dir:" + dir,
				label:       "Extra Dir · " + dir,
				description: "Press 'a' to add dir, 'd' to remove",
				value:       "active",
				tone:        kit.ToneInfo,
				deletable:   true,
			})
		}
		if len(e.Skills) == 0 {
			rows = append(rows, agentCfgRow{id: "skill:empty", label: "No discovered skills", description: "Press 'a' to add an extra skills directory"})
		} else {
			for _, sk := range e.Skills {
				val := "enabled"
				tone := kit.ToneSuccess
				if sk.Disabled {
					val = "disabled"
					tone = kit.ToneNeutral
				}
				skillKey := nonEmpty(sk.ID, sk.Name)
				rows = append(rows, agentCfgRow{
					id:          "skill:item:" + skillKey,
					label:       sk.Name,
					description: sk.Description,
					value:       val,
					badge:       sk.Source,
					tone:        tone,
					boolVal:     !sk.Disabled,
					editable:    true,
				})
			}
		}

	case agentCfgSafety:
		rows = append(rows,
			agentCfgRow{id: "saf:mode", label: "Default Agent Mode", description: "Approval policy for new sessions (auto|plan|ask|bypass)", value: nonEmpty(s.DefaultMode, "auto"), tone: kit.ToneAccent, editable: true},
			agentCfgRow{id: "saf:effort", label: "Reasoning Effort", description: "Default thinking budget (default|off|low|medium|high|max)", value: nonEmpty(s.ReasoningEffort, "default"), tone: kit.ToneAccent, editable: true},
			agentCfgRow{id: "saf:sandbox", label: "Sandbox Shell Commands", description: "Restrict agent shell execution inside workspace sandbox", value: boolOnOff(e.SandboxCommands), tone: boolTone(e.SandboxCommands), boolVal: e.SandboxCommands, editable: true},
			agentCfgRow{id: "saf:req_perm", label: "Require Command Permission", description: "Prompt before executing shell commands", value: boolOnOff(e.RequireCmdPermission), tone: boolTone(e.RequireCmdPermission), boolVal: e.RequireCmdPermission, editable: true},
			agentCfgRow{id: "saf:sensitive", label: "Sensitive File Policy", description: "Handling for .env, keys, and credentials (confirm|block|allow)", value: nonEmpty(e.SensitiveFilePolicy, "confirm"), tone: kit.ToneWarning, editable: true},
			agentCfgRow{id: "saf:web_en", label: "Web Search & Fetch", description: "Enable native web search / HTTP fetch tools", value: boolOnOff(e.WebSearchEnabled), tone: boolTone(e.WebSearchEnabled), boolVal: e.WebSearchEnabled, editable: true},
			agentCfgRow{id: "saf:web_perm", label: "Web Require Permission", description: "Ask before outbound web requests", value: boolOnOff(e.WebRequirePermission), tone: boolTone(e.WebRequirePermission), boolVal: e.WebRequirePermission, editable: true},
			agentCfgRow{id: "saf:web_prov", label: "Web Search Provider", description: "Configured search backend (blank = auto)", value: nonEmpty(e.WebSearchProvider, "(auto)"), tone: kit.ToneNeutral, editable: true},
			agentCfgRow{id: "saf:compact", label: "Auto Compact Context", description: "Automatically summarize history near context limit", value: boolOnOff(e.AutoCompact), tone: boolTone(e.AutoCompact), boolVal: e.AutoCompact, editable: true},
			agentCfgRow{id: "saf:bg_compact", label: "Background Compaction", description: "Run context compaction asynchronously", value: boolOnOff(e.BackgroundCompaction), tone: boolTone(e.BackgroundCompaction), boolVal: e.BackgroundCompaction, editable: true},
			agentCfgRow{id: "saf:verify", label: "Auto Verify Policy", description: "Post-edit verification (off|on_failure|always)", value: nonEmpty(e.AutoVerify, "on_failure"), tone: kit.ToneInfo, editable: true},
			agentCfgRow{id: "saf:repomap", label: "Enable Repo Map", description: "Attach symbol outline context for repository awareness", value: boolOnOff(e.EnableRepoMap), tone: boolTone(e.EnableRepoMap), boolVal: e.EnableRepoMap, editable: true},
			agentCfgRow{id: "saf:think_ui", label: "Thinking Display", description: "stream_collapse | collapsed | expanded | hidden", value: nonEmpty(e.ThinkingDisplay, "stream_collapse"), tone: kit.ToneNeutral, editable: true},
			agentCfgRow{id: "saf:tool_args", label: "Show Tool Args", description: "Display tool input arguments in cards", value: boolOnOff(e.ShowToolArgs), tone: boolTone(e.ShowToolArgs), boolVal: e.ShowToolArgs, editable: true},
			agentCfgRow{id: "saf:tok_spd", label: "Show Token Speed", description: "Display live tokens/sec telemetry", value: boolOnOff(e.ShowTokenSpeed), tone: boolTone(e.ShowTokenSpeed), boolVal: e.ShowTokenSpeed, editable: true},
		)
		rows = append(rows, agentCfgSafetyExtraRows(e)...)
	}

	m.cfgOverlay.rows = rows
	if m.cfgOverlay.selected >= len(rows) {
		m.cfgOverlay.selected = max(0, len(rows)-1)
	}
	if m.cfgOverlay.selected < 0 {
		m.cfgOverlay.selected = 0
	}
}
