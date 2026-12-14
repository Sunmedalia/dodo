package tui

import (
	"fmt"
	"math"
	"path/filepath"
	"strconv"
	"strings"

	"dodo/internal/config"
	"dodo/internal/core"
)

func (a *App) navGlyph() string {
	if a.ascii {
		return ">"
	}
	return "›"
}

// settingSourceTag returns a compact provenance tag when a setting was supplied
// by project config, environment variable, or CLI flag.
func (a *App) settingSourceTag(id string) string {
	if len(a.cfg.Sources) == 0 {
		return ""
	}
	switch a.cfg.Sources[id] {
	case config.SourceProject:
		return "[project]"
	case config.SourceEnv:
		return "[env]"
	case config.SourceCLI:
		return "[cli]"
	default:
		return ""
	}
}

func (a *App) makeResetAction(id, label string, fallbackReset func() error) func() {
	return func() {
		if meta, ok := config.LookupSettingMeta(id); ok && len(meta.Path) > 0 && a.cfg.FilePath != "" {
			if err := a.resetSettingPath(meta.Path); err != nil {
				a.Toast("Reset failed: " + err.Error())
				return
			}
			a.Toast("Reset " + label + " to default")
			return
		}
		if fallbackReset != nil {
			if err := fallbackReset(); err != nil {
				a.Toast("Reset failed: " + err.Error())
				return
			}
			a.Toast("Reset " + label + " to default")
		}
	}
}

// --- Declarative Page Builders backed by config.SettingMetadata() ---

func (a *App) buildRootConfigItems(v *configPaneView, ag *core.AgentController) []configItem {
	navGlyph := a.navGlyph()
	na := a.cfg.NativeAgent
	providers := na.Providers
	if len(providers) == 0 {
		providers = config.DefaultNativeAgentProviders()
	}

	activePID, _, activeModel := config.ResolveActiveNativeProvider(na, a.cfg.AgentSecrets)
	activeMode := na.EffectiveMode()
	activeEffort := na.ReasoningEffort
	if ag != nil {
		snap := ag.Snapshot()
		if snap.ProviderID != "" {
			activePID = snap.ProviderID
		}
		if snap.Model != "" {
			activeModel = snap.Model
		}
		if snap.Mode != "" {
			activeMode = snap.Mode
		}
		if snap.ReasoningEffort != "" {
			activeEffort = snap.ReasoningEffort
		}
	}
	if activeEffort == "" {
		activeEffort = "default"
	}

	modelBadge := "not configured"
	modelStyle := "warning"
	if activePID != "" && activeModel != "" {
		modelBadge = activePID + " / " + activeModel
		modelStyle = "accent"
	}

	configuredKeys := 0
	for _, pid := range config.SortedProviderIDs(providers) {
		pc := providers[pid]
		if pc.Disabled {
			continue
		}
		if _, src := config.ResolveProviderAPIKey(pid, pc, a.cfg.AgentSecrets); src != "" || pid == "ollama" {
			configuredKeys++
		}
	}
	keyBadge := fmt.Sprintf("%d ready", configuredKeys)
	keyStyle := "success"
	if _, insecure := a.cachedSecretsPermissions(v); insecure {
		keyBadge = "! perms"
		keyStyle = "warning"
	} else if configuredKeys == 0 {
		keyBadge = "none"
		keyStyle = "warning"
	}

	mcpCount := len(na.MCPServers)
	mcpBadge := fmt.Sprintf("%d server(s)", mcpCount)
	mcpStyle := "muted"
	if mcpCount > 0 {
		mcpStyle = "accent"
	}
	skillsBadge := "Skills"
	if v.skillsDone {
		skillsBadge = fmt.Sprintf("%d found", len(v.skills))
	}

	themeLabel := fallback(a.cfg.Theme.Name, "dodo")
	if pr, ok := config.FindThemeInConfig(a.cfg.FilePath, a.cfg.Theme.Name); ok {
		themeLabel = pr.Label
	}

	items := []configItem{
		{
			id:         "page.general",
			category:   "General",
			label:      "General & Workbench",
			detail:     "Shell, icons, mouse, sidebar panes, scrollback, tools & workspace trust",
			badge:      "General " + navGlyph,
			badgeStyle: "accent",
			keywords:   "general workbench shell icons mouse scrollback trust tools path diff sidebar panes",
			action:     func() { v.push(configPageFrame{kind: configPageGeneral}) },
		},
		{
			id:         "page.model",
			category:   "Model",
			label:      "Model & Provider",
			detail:     "Choose active provider & model, add custom provider, or enter custom model ID",
			badge:      modelBadge + " " + navGlyph,
			badgeStyle: modelStyle,
			keywords:   "model provider llm custom anthropic openai gemini deepseek ollama",
			action:     func() { v.push(configPageFrame{kind: configPageModel}) },
		},
		{
			id:         "page.mode",
			category:   "Model",
			label:      "Default Mode",
			detail:     "auto (edits), plan (read-only), ask (confirm all), review, bypass (YOLO)",
			badge:      activeMode + " " + navGlyph,
			badgeStyle: "accent",
			keywords:   "mode auto plan ask review bypass yolo",
			action:     func() { v.push(configPageFrame{kind: configPageMode}) },
		},
		{
			id:         "page.effort",
			category:   "Model",
			label:      "Reasoning Effort",
			detail:     "Control thinking / reasoning depth (default | off | low | medium | high | max)",
			badge:      activeEffort + " " + navGlyph,
			badgeStyle: "accent",
			keywords:   "reasoning effort thinking depth budget",
			action:     func() { v.push(configPageFrame{kind: configPageEffort}) },
		},
		{
			id:         "page.display",
			category:   "Display",
			label:      "Display & Transcript",
			detail:     fmt.Sprintf("Thinking (%s), tool arguments, timestamps", na.UI.EffectiveThinkingDisplay()),
			badge:      na.UI.EffectiveThinkingDisplay() + " " + navGlyph,
			badgeStyle: "muted",
			keywords:   "display transcript thinking tool arguments timestamps",
			action:     func() { v.push(configPageFrame{kind: configPageDisplay}) },
		},
		{
			id:         "page.apikeys",
			category:   "Secrets",
			label:      "API Keys & Secrets",
			detail:     fmt.Sprintf("Manage provider credentials (%s backend; env overrides stored)", fallback(a.cfg.SecretBackend, "file")),
			badge:      keyBadge + " " + navGlyph,
			badgeStyle: keyStyle,
			keywords:   "api key secret credentials keychain token",
			action:     func() { v.push(configPageFrame{kind: configPageAPIKeys}) },
		},
		{
			id:         "page.endpoints",
			category:   "Providers",
			label:      "Providers & Custom Endpoints",
			detail:     "Add custom LLM providers, BaseURL, protocol, API keys, headers & models",
			badge:      fmt.Sprintf("%d providers %s", len(providers), navGlyph),
			badgeStyle: "accent",
			keywords:   "provider custom provider endpoint baseurl api openai anthropic gemini ollama openrouter vllm header timeout model",
			action:     func() { v.push(configPageFrame{kind: configPageEndpoints}) },
		},
		{
			id:         "page.safety",
			category:   "Safety",
			label:      "Safety & Budgets",
			detail:     "Compaction, repo map, sandbox, permissions, token & cost limits, subagent",
			badge:      "Safety " + navGlyph,
			badgeStyle: "muted",
			keywords:   "safety budget compact sandbox permission sensitive steps cost context subagent",
			action:     func() { v.push(configPageFrame{kind: configPageSafety}) },
		},
		a.rootHooksSummaryItem(v, navGlyph),
		{
			id:         "page.mcp",
			category:   "MCP",
			label:      "MCP Servers",
			detail:     "Global & workspace MCP servers (stdio/http), headers, env & bound secrets",
			badge:      mcpBadge + " " + navGlyph,
			badgeStyle: mcpStyle,
			keywords:   "mcp servers stdio http bound secrets",
			action:     func() { v.push(configPageFrame{kind: configPageMCP}) },
		},
		{
			id:         "page.skills",
			category:   "Skills",
			label:      "Skills",
			detail:     "Discover & toggle SKILL.md modules across workspace, user & extra dirs",
			badge:      skillsBadge + " " + navGlyph,
			badgeStyle: "muted",
			keywords:   "skills skill.md compat dirs",
			action: func() {
				a.refreshConfigSkillsAsync(v)
				v.push(configPageFrame{kind: configPageSkills})
			},
		},
		{
			id:         "page.theme",
			category:   "Theme",
			label:      "Theme",
			detail:     "Dark, light & adaptive terminal palettes + custom hex color overrides",
			badge:      themeLabel + " " + navGlyph,
			badgeStyle: "accent",
			keywords:   "theme color palette dark light background foreground accent",
			action:     func() { a.enterThemeConfigPage(v, configPageTheme, a.activeThemeName()) },
		},
		{
			id:         "page.sessions",
			category:   "Sessions",
			label:      "Saved Sessions",
			detail:     "Resume a previous Native Agent conversation in this workspace",
			badge:      "Resume " + navGlyph,
			badgeStyle: "muted",
			keywords:   "sessions resume history",
			action: func() {
				a.refreshConfigSessionsAsync(v, ag)
				v.push(configPageFrame{kind: configPageSessions})
			},
		},
		{
			id:         "action.reload",
			category:   "General",
			label:      "↻ Reload Config from Disk",
			detail:     shortenHomePath(fallback(a.cfg.FilePath, config.ResolveGlobalConfigPath(""))),
			badge:      "Reload",
			badgeStyle: "muted",
			keywords:   "reload config disk refresh",
			action: func() {
				a.reloadConfig(true)
			},
		},
	}
	return items
}

func (a *App) buildGeneralConfigItems(v *configPaneView) []configItem {
	navGlyph := a.navGlyph()
	def := config.Default()
	defaultAgent := fallback(a.cfg.DefaultAgent, config.NativeAgentID)
	iconMode := fallback(a.cfg.ActivityIcons, "auto")
	viewMode := a.cfg.AgentReview.EffectiveViewMode()

	wsRoot := a.activeWorkspaceRoot()
	wsTrusted, wsDirectTrusted, trustParent := a.cachedWorkspaceTrustDetail(v, wsRoot)
	trustBadge := boolBadge(wsTrusted)
	if wsTrusted && !wsDirectTrusted {
		trustBadge = "ON (parent)"
	}
	trustDetail := fmt.Sprintf("%d trusted folder(s) in config", len(a.cfg.TrustedFolders))
	if wsRoot != "" {
		if wsTrusted && !wsDirectTrusted && trustParent != "" {
			trustDetail = fmt.Sprintf("Inherited from %s (%d total)", shortenHomePath(trustParent), len(a.cfg.TrustedFolders))
		} else {
			trustDetail = fmt.Sprintf("%s (%d total)", shortenHomePath(wsRoot), len(a.cfg.TrustedFolders))
		}
	}

	extraSummary := "none"
	if len(a.cfg.ExtraPaths) > 0 {
		extraSummary = fmt.Sprintf("%d dir(s)", len(a.cfg.ExtraPaths))
	}
	toolsSummary := "none"
	if len(a.cfg.Tools) > 0 {
		toolsSummary = fmt.Sprintf("%d override(s)", len(a.cfg.Tools))
	}
	backendLabel := fallback(a.cfg.SecretBackend, "file")
	cfgFileDetail := shortenHomePath(fallback(a.cfg.FilePath, config.ResolveGlobalConfigPath("")))
	if a.cfg.ProjectFilePath != "" {
		cfgFileDetail += " + " + shortenHomePath(a.cfg.ProjectFilePath)
	}

	return []configItem{
		{
			id:         "defaultAgent",
			category:   "General",
			label:      "Default Agent",
			detail:     "Agent launched in new workspaces & Agent panes (dodo or ACP agent)",
			badge:      defaultAgent + " " + navGlyph,
			badgeStyle: "accent",
			sourceTag:  a.settingSourceTag("defaultAgent"),
			modified:   defaultAgent != config.NativeAgentID,
			keywords:   "default agent dodo claude codex gemini",
			action:     func() { v.push(configPageFrame{kind: configPageDefaultAgent}) },
			reset:      a.makeResetAction("defaultAgent", "Default Agent", func() error { return a.persistDefaultAgent("") }),
		},
		{
			id:         "nativeAgent.enabled",
			category:   "General",
			label:      "Built-in Dodo Agent",
			detail:     "Enable or disable the built-in Dodo native coding agent",
			badge:      boolBadge(a.cfg.NativeAgent.IsEnabled()),
			badgeStyle: boolBadgeStyle(a.cfg.NativeAgent.IsEnabled()),
			sourceTag:  a.settingSourceTag("nativeAgent.enabled"),
			modified:   !a.cfg.NativeAgent.IsEnabled(),
			keywords:   "native agent enabled built-in dodo",
			action: func() {
				next := !a.cfg.NativeAgent.IsEnabled()
				if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error { c.Enabled = &next; return nil }); err != nil {
					a.Toast("Save failed: " + err.Error())
					return
				}
				a.Toast("Built-in Dodo agent: " + boolBadge(next))
			},
			reset: a.makeResetAction("nativeAgent.enabled", "Built-in Dodo Agent", func() error {
				return a.persistNativeConfig(func(c *config.NativeAgentConfig) error { c.Enabled = nil; return nil })
			}),
		},
		{
			id:         "activityIcons",
			category:   "General",
			label:      "Activity Icons",
			detail:     "Glyph set for UI chrome & badges (auto | nerd | unicode | ascii)",
			badge:      iconMode + " " + navGlyph,
			badgeStyle: "accent",
			sourceTag:  a.settingSourceTag("activityIcons"),
			modified:   iconMode != def.ActivityIcons,
			keywords:   "icons nerd unicode ascii",
			action:     func() { v.push(configPageFrame{kind: configPageActivityIcons}) },
			reset:      a.makeResetAction("activityIcons", "Activity Icons", func() error { return a.persistActivityIcons(def.ActivityIcons) }),
		},
		{
			id:         "mouseCapture",
			category:   "General",
			label:      "Mouse Capture",
			detail:     "Enable terminal mouse clicks, wheel scrolling & drag-to-resize",
			badge:      boolBadge(a.cfg.MouseCapture),
			badgeStyle: boolBadgeStyle(a.cfg.MouseCapture),
			sourceTag:  a.settingSourceTag("mouseCapture"),
			modified:   a.cfg.MouseCapture != def.MouseCapture,
			keywords:   "mouse capture click scroll",
			action: func() {
				next := !a.cfg.MouseCapture
				if err := a.persistMouseCapture(next); err != nil {
					a.Toast("Save mouseCapture failed: " + err.Error())
					return
				}
				a.Toast("Mouse capture: " + boolBadge(next))
			},
			reset: a.makeResetAction("mouseCapture", "Mouse Capture", func() error { return a.persistMouseCapture(def.MouseCapture) }),
		},
		{
			id:         "sidebarShowPanes",
			category:   "General",
			label:      "Show Panes in Sidebar",
			detail:     "List panes and detected CLI agents under each workspace/tab in the left sidebar",
			badge:      boolBadge(a.cfg.SidebarShowPanes),
			badgeStyle: boolBadgeStyle(a.cfg.SidebarShowPanes),
			sourceTag:  a.settingSourceTag("sidebarShowPanes"),
			modified:   a.cfg.SidebarShowPanes != def.SidebarShowPanes,
			keywords:   "sidebar pane panes tree agent status",
			action: func() {
				a.toggleSidebarShowPanes()
			},
			reset: a.makeResetAction("sidebarShowPanes", "Show Panes in Sidebar", func() error {
				if err := a.persistSidebarShowPanes(def.SidebarShowPanes); err != nil {
					return err
				}
				if def.SidebarShowPanes {
					a.expandAllSidebarNodes()
				} else {
					a.collapseAllSidebarNodes()
				}
				return nil
			}),
		},
		{
			id:         "desktopNotifications",
			category:   "General",
			label:      "Desktop Notifications",
			detail:     "Terminal OSC desktop alerts for permissions & long tasks (auto | always | off)",
			badge:      a.cfg.EffectiveDesktopNotifications(),
			badgeStyle: boolBadgeStyle(a.cfg.EffectiveDesktopNotifications() != "off"),
			sourceTag:  a.settingSourceTag("desktopNotifications"),
			modified:   a.cfg.EffectiveDesktopNotifications() != def.EffectiveDesktopNotifications(),
			keywords:   "notifications desktop osc bell alerts",
			action: func() {
				curMode := a.cfg.EffectiveDesktopNotifications()
				next := "always"
				switch curMode {
				case "auto":
					next = "always"
				case "always":
					next = "off"
				default:
					next = "auto"
				}
				if err := a.persistDesktopNotifications(next); err != nil {
					a.Toast("Save desktopNotifications failed: " + err.Error())
					return
				}
				a.Toast("Desktop notifications: " + next)
			},
			reset: a.makeResetAction("desktopNotifications", "Desktop Notifications", func() error { return a.persistDesktopNotifications(def.DesktopNotifications) }),
		},
		{
			id:         "terminalScrollback",
			category:   "General",
			label:      "Terminal Scrollback (lines)",
			detail:     "Scrollback buffer size per terminal tab (500..100000, default 10000)",
			badge:      strconv.Itoa(a.cfg.TerminalScrollback),
			badgeStyle: "accent",
			sourceTag:  a.settingSourceTag("terminalScrollback"),
			modified:   a.cfg.TerminalScrollback != def.TerminalScrollback,
			keywords:   "terminal scrollback buffer history lines",
			action: func() {
				v.startEdit(&configInlineEdit{
					title:       "Terminal Scrollback (lines)",
					placeholder: "500..100000 (default 10000)",
					value:       strconv.Itoa(a.cfg.TerminalScrollback),
					onSubmit: func(val string) bool {
						n, err := strconv.Atoi(strings.TrimSpace(val))
						if err != nil || n < 500 || n > 100000 {
							v.setEditError("Enter lines between 500 and 100000")
							a.Toast("Enter lines between 500 and 100000")
							return false
						}
						if err := a.persistTerminalScrollback(n); err != nil {
							v.setEditError(err.Error())
							a.Toast("Save failed: " + err.Error())
							return false
						}
						a.Toast(fmt.Sprintf("Terminal scrollback: %d lines", n))
						return true
					},
				})
			},
			reset: a.makeResetAction("terminalScrollback", "Terminal Scrollback", func() error { return a.persistTerminalScrollback(def.TerminalScrollback) }),
		},
		{
			id:         "shell",
			category:   "General",
			label:      "Default Shell",
			detail:     "Shell binary for Terminal panes (empty resets to system default)",
			badge:      fallback(shortenHomePath(a.cfg.Shell), "default"),
			badgeStyle: "muted",
			sourceTag:  a.settingSourceTag("shell"),
			modified:   a.cfg.Shell != "" && a.cfg.Shell != def.Shell,
			keywords:   "shell zsh bash fish terminal",
			action: func() {
				v.startEdit(&configInlineEdit{
					title:       "Default Shell",
					placeholder: "e.g. /bin/zsh, /bin/bash (empty resets)",
					value:       a.cfg.Shell,
					onSubmit: func(val string) bool {
						if err := a.persistShell(val); err != nil {
							v.setEditError(err.Error())
							a.Toast("Save shell failed: " + err.Error())
							return false
						}
						a.Toast("Default shell: " + a.cfg.Shell)
						return true
					},
				})
			},
			reset: a.makeResetAction("shell", "Default Shell", func() error { return a.persistShell("") }),
		},
		{
			id:         "shellArgs",
			category:   "General",
			label:      "Shell Arguments",
			detail:     formatArgsJSON(a.cfg.ShellArgs) + " · Enter to edit JSON array",
			badge:      fmt.Sprintf("%d arg(s)", len(a.cfg.ShellArgs)),
			badgeStyle: "muted",
			sourceTag:  a.settingSourceTag("shellArgs"),
			modified:   len(a.cfg.ShellArgs) > 0,
			keywords:   "shell args flags login",
			action: func() {
				v.startEdit(&configInlineEdit{
					title:       "Shell Arguments",
					placeholder: `JSON array e.g. ["-l"] (empty clears)`,
					value:       formatArgsJSON(a.cfg.ShellArgs),
					onSubmit: func(raw string) bool {
						args, err := parseArgsJSON(raw)
						if err != nil {
							v.setEditError("Invalid args: " + err.Error())
							return false
						}
						if err := a.persistShellArgs(args); err != nil {
							v.setEditError(err.Error())
							return false
						}
						a.Toast("Updated shell arguments")
						return true
					},
				})
			},
			reset: a.makeResetAction("shellArgs", "Shell Arguments", func() error { return a.persistShellArgs(nil) }),
		},
		{
			id:         "extraPaths",
			category:   "General",
			label:      "Extra PATH Directories",
			detail:     "Additional directories searched for CLI tools & external agent harnesses",
			badge:      extraSummary + " " + navGlyph,
			badgeStyle: "muted",
			sourceTag:  a.settingSourceTag("extraPaths"),
			modified:   len(a.cfg.ExtraPaths) > 0,
			keywords:   "extra path directories bin homebrew",
			action:     func() { v.push(configPageFrame{kind: configPageExtraPaths}) },
			reset:      a.makeResetAction("extraPaths", "Extra PATH Directories", func() error { return a.persistExtraPaths(nil) }),
		},
		{
			id:         "tools",
			category:   "General",
			label:      "Tool Path Overrides",
			detail:     "Explicit binary paths for git, rg, gh, or acp:<agent> (config.tools)",
			badge:      toolsSummary + " " + navGlyph,
			badgeStyle: "muted",
			sourceTag:  a.settingSourceTag("tools"),
			modified:   len(a.cfg.Tools) > 0,
			keywords:   "tools git rg gh binary path override",
			action:     func() { v.push(configPageFrame{kind: configPageTools}) },
			reset:      a.makeResetAction("tools", "Tool Path Overrides", func() error { return a.persistTools(nil) }),
		},
		{
			id:         "agentReview.defaultViewMode",
			category:   "General",
			label:      "Diff Review: Default View",
			detail:     "Default diff presentation in Diff Review pane (unified ↔ split)",
			badge:      viewMode,
			badgeStyle: "accent",
			sourceTag:  a.settingSourceTag("agentReview.defaultViewMode"),
			modified:   viewMode != "unified",
			keywords:   "diff review split unified side-by-side",
			action: func() {
				nextMode := "split"
				if viewMode == "split" {
					nextMode = "unified"
				}
				if err := a.mutateAgentReview(func(r *config.AgentReviewConfig) error {
					r.DefaultViewMode = nextMode
					return nil
				}); err != nil {
					a.Toast("Save failed: " + err.Error())
					return
				}
				a.Toast("Diff view mode: " + nextMode)
			},
			reset: a.makeResetAction("agentReview.defaultViewMode", "Diff View Mode", func() error {
				return a.mutateAgentReview(func(r *config.AgentReviewConfig) error {
					r.DefaultViewMode = ""
					return nil
				})
			}),
		},
		{
			id:         "secretBackend",
			category:   "Secrets",
			label:      "Secret Storage Backend",
			detail:     "Cycle file (0600 sidecar) ↔ keychain (OS native); migrate via `dodo config secret-backend migrate`",
			badge:      backendLabel,
			badgeStyle: "muted",
			sourceTag:  a.settingSourceTag("secretBackend"),
			modified:   backendLabel != "file",
			keywords:   "secret backend keychain file credentials",
			action: func() {
				next := "keychain"
				if backendLabel == "keychain" {
					next = "file"
				} else if avail, detail := config.KeychainAvailable(); !avail {
					a.Toast("Keychain unavailable: " + detail)
					return
				}
				if err := a.persistSecretBackend(next); err != nil {
					a.Toast("Save secretBackend failed: " + err.Error())
					return
				}
				a.Toast("Secret backend: " + next)
			},
			reset: a.makeResetAction("secretBackend", "Secret Backend", func() error { return a.persistSecretBackend("file") }),
		},
		{
			id:         "trust.current",
			category:   "General",
			label:      "Trust Current Workspace",
			detail:     trustDetail,
			badge:      trustBadge,
			badgeStyle: boolBadgeStyle(wsTrusted),
			modified:   wsTrusted,
			keywords:   "trust workspace folder security mcp project",
			action: func() {
				if wsRoot == "" {
					return
				}
				if wsTrusted && !wsDirectTrusted {
					a.Toast("Trusted via parent " + shortenHomePath(trustParent) + " — manage in Trusted Folders")
					v.push(configPageFrame{kind: configPageTrustedFolders})
					return
				}
				canon := canonicalCleanPath
				canonWS := canon(wsRoot)
				var next []string
				if wsTrusted {
					for _, tf := range a.cfg.TrustedFolders {
						if canon(tf) != canonWS {
							next = append(next, tf)
						}
					}
				} else {
					next = append(append([]string(nil), a.cfg.TrustedFolders...), wsRoot)
				}
				if err := a.persistTrustedFolders(next); err != nil {
					a.Toast("Save trustedFolders failed: " + err.Error())
					return
				}
				if wsTrusted {
					a.Toast("Removed workspace from trusted folders")
				} else {
					a.Toast("Trusted workspace: " + shortenHomePath(wsRoot))
				}
			},
		},
		{
			id:         "trustedFolders",
			category:   "General",
			label:      "Trusted Folders List",
			detail:     "View, add, or remove all trusted directories & parent entries",
			badge:      fmt.Sprintf("%d folder(s) %s", len(a.cfg.TrustedFolders), navGlyph),
			badgeStyle: "muted",
			modified:   len(a.cfg.TrustedFolders) > 0,
			keywords:   "trusted folders list parent security",
			action:     func() { v.push(configPageFrame{kind: configPageTrustedFolders}) },
		},
		{
			id:         "configFile",
			category:   "General",
			label:      "Config File",
			detail:     cfgFileDetail,
			badge:      "Reload",
			badgeStyle: "muted",
			keywords:   "config file jsonc path reload",
			action: func() {
				a.reloadConfig(true)
			},
		},
	}
}

func (a *App) buildDisplayConfigItems(v *configPaneView) []configItem {
	navGlyph := a.navGlyph()
	na := a.cfg.NativeAgent
	thinkMode := na.UI.EffectiveThinkingDisplay()
	return []configItem{
		{
			id:         "nativeAgent.ui.thinkingDisplay",
			category:   "Display",
			label:      "Thinking Display",
			detail:     "How reasoning / thinking blocks render in transcript",
			badge:      thinkMode + " " + navGlyph,
			badgeStyle: "accent",
			sourceTag:  a.settingSourceTag("nativeAgent.ui.thinkingDisplay"),
			modified:   thinkMode != config.ThinkingDisplayStreamCollapse,
			keywords:   "thinking display reasoning collapse hidden expanded",
			action:     func() { v.push(configPageFrame{kind: configPageThinking}) },
			reset: a.makeResetAction("nativeAgent.ui.thinkingDisplay", "Thinking Display", func() error {
				return a.persistNativeConfig(func(c *config.NativeAgentConfig) error { c.UI.ThinkingDisplay = ""; return nil })
			}),
		},
		{
			id:         "nativeAgent.ui.showToolArgs",
			category:   "Display",
			label:      "Show Tool Arguments",
			detail:     "Display compact argument preview inline on tool call lines",
			badge:      boolBadge(na.UI.EffectiveShowToolArgs()),
			badgeStyle: boolBadgeStyle(na.UI.EffectiveShowToolArgs()),
			sourceTag:  a.settingSourceTag("nativeAgent.ui.showToolArgs"),
			modified:   !na.UI.EffectiveShowToolArgs(),
			keywords:   "tool args arguments inline transcript",
			action: func() {
				next := !na.UI.EffectiveShowToolArgs()
				if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error { c.UI.ShowToolArgs = &next; return nil }); err != nil {
					a.Toast("Save failed: " + err.Error())
					return
				}
				a.Toast("Show tool args: " + boolBadge(next))
			},
			reset: a.makeResetAction("nativeAgent.ui.showToolArgs", "Show Tool Arguments", func() error {
				return a.persistNativeConfig(func(c *config.NativeAgentConfig) error { c.UI.ShowToolArgs = nil; return nil })
			}),
		},
		{
			id:         "nativeAgent.ui.showTimestamps",
			category:   "Display",
			label:      "Show Timestamps",
			detail:     "Show HH:MM timestamp markers on transcript turns",
			badge:      boolBadge(na.UI.EffectiveShowTimestamps()),
			badgeStyle: boolBadgeStyle(na.UI.EffectiveShowTimestamps()),
			sourceTag:  a.settingSourceTag("nativeAgent.ui.showTimestamps"),
			modified:   na.UI.ShowTimestamps != nil && !na.UI.EffectiveShowTimestamps(),
			keywords:   "timestamps clock time transcript",
			action: func() {
				next := !na.UI.EffectiveShowTimestamps()
				if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error { c.UI.ShowTimestamps = &next; return nil }); err != nil {
					a.Toast("Save failed: " + err.Error())
					return
				}
				a.Toast("Show timestamps: " + boolBadge(next))
			},
			reset: a.makeResetAction("nativeAgent.ui.showTimestamps", "Show Timestamps", func() error {
				return a.persistNativeConfig(func(c *config.NativeAgentConfig) error { c.UI.ShowTimestamps = nil; return nil })
			}),
		},
	}
}

func (a *App) buildSafetyConfigItems(v *configPaneView) []configItem {
	na := a.cfg.NativeAgent
	thresholdPct := int(math.Round(na.EffectiveCompactionThreshold() * 100))
	sens := na.EffectiveSensitiveFilePolicy()
	ctxLbl := formatOptionalTokens(na.ContextWindow)
	outLbl := formatOptionalTokens(na.MaxOutputTokens)
	stepLbl := "unlimited"
	if na.MaxStepsPerTurn > 0 {
		stepLbl = strconv.Itoa(na.MaxStepsPerTurn)
	}
	costLbl := "unlimited"
	if na.MaxCostUSDPerTurn > 0 {
		costLbl = fmt.Sprintf("$%.2f", na.MaxCostUSDPerTurn)
	}
	timeoutLbl := fmt.Sprintf("%ds", na.EffectivePermissionTimeoutSec())
	subagentLbl := "inherit"
	if na.SubagentProvider != "" || na.SubagentModel != "" {
		subagentLbl = strings.Trim(na.SubagentProvider+"/"+na.SubagentModel, "/")
	}

	return []configItem{
		{
			id:         "nativeAgent.autoCompact",
			category:   "Safety",
			label:      "Auto-Compact Context",
			detail:     fmt.Sprintf("Automatically summarize history at %d%% context", thresholdPct),
			badge:      boolBadge(na.EffectiveAutoCompact()),
			badgeStyle: boolBadgeStyle(na.EffectiveAutoCompact()),
			sourceTag:  a.settingSourceTag("nativeAgent.autoCompact"),
			modified:   !na.EffectiveAutoCompact(),
			keywords:   "auto compact summarize context",
			action: func() {
				next := !na.EffectiveAutoCompact()
				if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error { c.AutoCompact = &next; return nil }); err != nil {
					a.Toast("Save failed: " + err.Error())
					return
				}
				a.Toast("Auto-Compact: " + boolBadge(next))
			},
			reset: a.makeResetAction("nativeAgent.autoCompact", "Auto-Compact Context", func() error {
				return a.persistNativeConfig(func(c *config.NativeAgentConfig) error { c.AutoCompact = nil; return nil })
			}),
		},
		{
			id:         "nativeAgent.compactionThreshold",
			category:   "Safety",
			label:      "Compaction Threshold (%)",
			detail:     "Context occupancy threshold for auto-compaction (40..95%, default 80%)",
			badge:      fmt.Sprintf("%d%%", thresholdPct),
			badgeStyle: "accent",
			sourceTag:  a.settingSourceTag("nativeAgent.compactionThreshold"),
			modified:   na.CompactionThreshold != 0 && thresholdPct != 80,
			keywords:   "compaction threshold percent context",
			action: func() {
				v.startEdit(&configInlineEdit{
					title:       "Compaction Threshold (%)",
					placeholder: "40..95 (e.g. 80) or 0.40..0.95; empty resets to 80%",
					value:       strconv.Itoa(thresholdPct),
					onSubmit: func(val string) bool {
						raw := strings.TrimSuffix(strings.TrimSpace(val), "%")
						if raw == "" {
							if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error { c.CompactionThreshold = 0; return nil }); err != nil {
								v.setEditError(err.Error())
								return false
							}
							a.Toast("Compaction threshold reset to default (80%)")
							return true
						}
						f, err := strconv.ParseFloat(raw, 64)
						if err != nil {
							v.setEditError("Enter a percentage between 40 and 95 (or 0.40..0.95)")
							return false
						}
						if f > 1 {
							f = f / 100.0
						}
						if f < 0.40 || f > 0.95 {
							v.setEditError("Threshold must be between 40% and 95%")
							return false
						}
						if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error { c.CompactionThreshold = f; return nil }); err != nil {
							v.setEditError(err.Error())
							return false
						}
						a.Toast(fmt.Sprintf("Compaction threshold: %.0f%%", f*100))
						return true
					},
				})
			},
			reset: a.makeResetAction("nativeAgent.compactionThreshold", "Compaction Threshold", func() error {
				return a.persistNativeConfig(func(c *config.NativeAgentConfig) error { c.CompactionThreshold = 0; return nil })
			}),
		},
		{
			id:         "nativeAgent.backgroundCompaction",
			category:   "Safety",
			label:      "Background Compaction",
			detail:     "Prepare context summaries asynchronously before hitting the threshold",
			badge:      boolBadge(na.BackgroundCompaction),
			badgeStyle: boolBadgeStyle(na.BackgroundCompaction),
			sourceTag:  a.settingSourceTag("nativeAgent.backgroundCompaction"),
			modified:   na.BackgroundCompaction,
			keywords:   "background compaction async",
			action: func() {
				next := !na.BackgroundCompaction
				if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error { c.BackgroundCompaction = next; return nil }); err != nil {
					a.Toast("Save failed: " + err.Error())
					return
				}
				a.Toast("Background compaction: " + boolBadge(next))
			},
			reset: a.makeResetAction("nativeAgent.backgroundCompaction", "Background Compaction", func() error {
				return a.persistNativeConfig(func(c *config.NativeAgentConfig) error { c.BackgroundCompaction = false; return nil })
			}),
		},
		{
			id:         "nativeAgent.enableRepoMap",
			category:   "Safety",
			label:      "Enable Repo Map",
			detail:     "Include compact codebase symbol map in Native Agent context",
			badge:      boolBadge(na.EffectiveEnableRepoMap()),
			badgeStyle: boolBadgeStyle(na.EffectiveEnableRepoMap()),
			sourceTag:  a.settingSourceTag("nativeAgent.enableRepoMap"),
			modified:   !na.EffectiveEnableRepoMap(),
			keywords:   "repo map symbols index",
			action: func() {
				next := !na.EffectiveEnableRepoMap()
				if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error { c.EnableRepoMap = &next; return nil }); err != nil {
					a.Toast("Save failed: " + err.Error())
					return
				}
				a.Toast("Repo Map: " + boolBadge(next))
			},
			reset: a.makeResetAction("nativeAgent.enableRepoMap", "Enable Repo Map", func() error {
				return a.persistNativeConfig(func(c *config.NativeAgentConfig) error { c.EnableRepoMap = nil; return nil })
			}),
		},
		{
			id:         "nativeAgent.sandboxCommands",
			category:   "Safety",
			label:      "Sandbox Commands",
			detail:     "Restrict shell execution to workspace sandbox where supported",
			badge:      boolBadge(na.SandboxCommands),
			badgeStyle: boolBadgeStyle(na.SandboxCommands),
			sourceTag:  a.settingSourceTag("nativeAgent.sandboxCommands"),
			modified:   na.SandboxCommands,
			keywords:   "sandbox commands security shell",
			action: func() {
				next := !na.SandboxCommands
				if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error { c.SandboxCommands = next; return nil }); err != nil {
					a.Toast("Save failed: " + err.Error())
					return
				}
				a.Toast("Sandbox Commands: " + boolBadge(next))
			},
			reset: a.makeResetAction("nativeAgent.sandboxCommands", "Sandbox Commands", func() error {
				return a.persistNativeConfig(func(c *config.NativeAgentConfig) error { c.SandboxCommands = false; return nil })
			}),
		},
		{
			id:         "nativeAgent.requireCommandPermission",
			category:   "Safety",
			label:      "Require Command Permission",
			detail:     "Prompt before running shell commands in auto mode",
			badge:      boolBadge(na.EffectiveRequireCommandPermission()),
			badgeStyle: boolBadgeStyle(na.EffectiveRequireCommandPermission()),
			sourceTag:  a.settingSourceTag("nativeAgent.requireCommandPermission"),
			modified:   na.EffectiveRequireCommandPermission(),
			keywords:   "require command permission prompt security",
			action: func() {
				next := !na.EffectiveRequireCommandPermission()
				if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error { c.RequireCommandPermission = &next; return nil }); err != nil {
					a.Toast("Save failed: " + err.Error())
					return
				}
				a.Toast("Command Permission: " + boolBadge(next))
			},
			reset: a.makeResetAction("nativeAgent.requireCommandPermission", "Require Command Permission", func() error {
				return a.persistNativeConfig(func(c *config.NativeAgentConfig) error { c.RequireCommandPermission = nil; return nil })
			}),
		},
		{
			id:         "nativeAgent.sensitiveFilePolicy",
			category:   "Safety",
			label:      "Sensitive File Policy",
			detail:     "Cycle confirm → block → allow for .env / secrets / SSH files",
			badge:      sens,
			badgeStyle: "accent",
			sourceTag:  a.settingSourceTag("nativeAgent.sensitiveFilePolicy"),
			modified:   sens != "confirm",
			keywords:   "sensitive file policy env ssh secrets",
			action: func() {
				next := map[string]string{"confirm": "block", "block": "allow", "allow": "confirm"}[sens]
				if next == "" {
					next = "confirm"
				}
				if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error { c.SensitiveFilePolicy = next; return nil }); err != nil {
					a.Toast("Save failed: " + err.Error())
					return
				}
				a.Toast("Sensitive File Policy: " + next)
			},
			reset: a.makeResetAction("nativeAgent.sensitiveFilePolicy", "Sensitive File Policy", func() error {
				return a.persistNativeConfig(func(c *config.NativeAgentConfig) error { c.SensitiveFilePolicy = ""; return nil })
			}),
		},
		{
			id:         "nativeAgent.contextWindow",
			category:   "Safety",
			label:      "Context Window Override",
			detail:     "0 = use model default (or 8192..2000000 tokens)",
			badge:      ctxLbl,
			badgeStyle: "accent",
			sourceTag:  a.settingSourceTag("nativeAgent.contextWindow"),
			modified:   na.ContextWindow > 0,
			keywords:   "context window tokens override",
			action: func() {
				v.startEdit(&configInlineEdit{
					title:       "Context Window Override",
					placeholder: "0 = auto, or e.g. 200000, 1000000",
					value:       strconv.Itoa(na.ContextWindow),
					onSubmit: func(val string) bool {
						n, err := strconv.Atoi(strings.TrimSpace(val))
						if err != nil || (n != 0 && (n < 8192 || n > 2_000_000)) {
							v.setEditError("Enter 0 (auto) or an integer between 8192 and 2000000")
							return false
						}
						if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error { c.ContextWindow = n; return nil }); err != nil {
							v.setEditError(err.Error())
							return false
						}
						if n == 0 {
							a.Toast("Context window override cleared")
						} else {
							a.Toast("Context window override: " + formatCompactTokens(n))
						}
						return true
					},
				})
			},
			reset: a.makeResetAction("nativeAgent.contextWindow", "Context Window", func() error {
				return a.persistNativeConfig(func(c *config.NativeAgentConfig) error { c.ContextWindow = 0; return nil })
			}),
		},
		{
			id:         "nativeAgent.maxOutputTokens",
			category:   "Safety",
			label:      "Max Output Tokens Override",
			detail:     "0 = use model default (or 256..200000 tokens)",
			badge:      outLbl,
			badgeStyle: "accent",
			sourceTag:  a.settingSourceTag("nativeAgent.maxOutputTokens"),
			modified:   na.MaxOutputTokens > 0,
			keywords:   "max output tokens override",
			action: func() {
				v.startEdit(&configInlineEdit{
					title:       "Max Output Tokens Override",
					placeholder: "0 = auto, or e.g. 8192, 16384",
					value:       strconv.Itoa(na.MaxOutputTokens),
					onSubmit: func(val string) bool {
						n, err := strconv.Atoi(strings.TrimSpace(val))
						if err != nil || (n != 0 && (n < 256 || n > 200_000)) {
							v.setEditError("Enter 0 (auto) or an integer between 256 and 200000")
							return false
						}
						if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error { c.MaxOutputTokens = n; return nil }); err != nil {
							v.setEditError(err.Error())
							return false
						}
						if n == 0 {
							a.Toast("Max output tokens reset to model default")
						} else {
							a.Toast("Max output tokens: " + formatCompactTokens(n))
						}
						return true
					},
				})
			},
			reset: a.makeResetAction("nativeAgent.maxOutputTokens", "Max Output Tokens", func() error {
				return a.persistNativeConfig(func(c *config.NativeAgentConfig) error { c.MaxOutputTokens = 0; return nil })
			}),
		},
		{
			id:         "nativeAgent.maxStepsPerTurn",
			category:   "Safety",
			label:      "Max Steps per Turn",
			detail:     "0 = unlimited (pause turn after N LLM steps)",
			badge:      stepLbl,
			badgeStyle: "accent",
			sourceTag:  a.settingSourceTag("nativeAgent.maxStepsPerTurn"),
			modified:   na.MaxStepsPerTurn > 0,
			keywords:   "max steps per turn budget limit",
			action: func() {
				v.startEdit(&configInlineEdit{
					title:       "Max Steps per Turn",
					placeholder: "0 for unlimited (e.g. 25, 50, 100)",
					value:       strconv.Itoa(na.MaxStepsPerTurn),
					onSubmit: func(val string) bool {
						n, err := strconv.Atoi(strings.TrimSpace(val))
						if err != nil || n < 0 || n > config.MaxStepsPerTurnLimit {
							v.setEditError("Enter an integer between 0 and 10000")
							return false
						}
						if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error { c.MaxStepsPerTurn = n; return nil }); err != nil {
							v.setEditError(err.Error())
							return false
						}
						a.Toast(fmt.Sprintf("Max steps per turn: %d", n))
						return true
					},
				})
			},
			reset: a.makeResetAction("nativeAgent.maxStepsPerTurn", "Max Steps per Turn", func() error {
				return a.persistNativeConfig(func(c *config.NativeAgentConfig) error { c.MaxStepsPerTurn = 0; return nil })
			}),
		},
		{
			id:         "nativeAgent.maxCostUSDPerTurn",
			category:   "Safety",
			label:      "Max Cost (USD) per Turn",
			detail:     "0 = unlimited (pause turn when estimated cost exceeds limit)",
			badge:      costLbl,
			badgeStyle: "accent",
			sourceTag:  a.settingSourceTag("nativeAgent.maxCostUSDPerTurn"),
			modified:   na.MaxCostUSDPerTurn > 0,
			keywords:   "max cost usd budget spend limit",
			action: func() {
				v.startEdit(&configInlineEdit{
					title:       "Max Cost USD per Turn",
					placeholder: "0 for unlimited (e.g. 0.50, 2.00)",
					value:       fmt.Sprintf("%.2f", na.MaxCostUSDPerTurn),
					onSubmit: func(val string) bool {
						f, err := strconv.ParseFloat(strings.TrimSpace(val), 64)
						if err != nil || f < 0 || f > 1000 {
							v.setEditError("Enter a number between 0 and 1000")
							return false
						}
						if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error { c.MaxCostUSDPerTurn = f; return nil }); err != nil {
							v.setEditError(err.Error())
							return false
						}
						a.Toast(fmt.Sprintf("Max cost per turn: $%.2f", f))
						return true
					},
				})
			},
			reset: a.makeResetAction("nativeAgent.maxCostUSDPerTurn", "Max Cost per Turn", func() error {
				return a.persistNativeConfig(func(c *config.NativeAgentConfig) error { c.MaxCostUSDPerTurn = 0; return nil })
			}),
		},
		{
			id:         "nativeAgent.permissionTimeoutSec",
			category:   "Safety",
			label:      "Permission Prompt Timeout (sec)",
			detail:     "0 = default 600s; 30..3600s auto-cancels unanswered prompts",
			badge:      timeoutLbl,
			badgeStyle: "accent",
			sourceTag:  a.settingSourceTag("nativeAgent.permissionTimeoutSec"),
			modified:   na.PermissionTimeoutSec > 0,
			keywords:   "permission timeout seconds prompt",
			action: func() {
				v.startEdit(&configInlineEdit{
					title:       "Permission Timeout (seconds)",
					placeholder: "0 = default 600s (or 30..3600)",
					value:       strconv.Itoa(na.PermissionTimeoutSec),
					onSubmit: func(val string) bool {
						n, err := strconv.Atoi(strings.TrimSpace(val))
						if err != nil || n < 0 || n > 3600 {
							v.setEditError("Enter seconds between 0 and 3600")
							return false
						}
						if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error { c.PermissionTimeoutSec = n; return nil }); err != nil {
							v.setEditError(err.Error())
							return false
						}
						a.Toast(fmt.Sprintf("Permission timeout: %ds", n))
						return true
					},
				})
			},
			reset: a.makeResetAction("nativeAgent.permissionTimeoutSec", "Permission Timeout", func() error {
				return a.persistNativeConfig(func(c *config.NativeAgentConfig) error { c.PermissionTimeoutSec = 0; return nil })
			}),
		},
		{
			id:         "nativeAgent.subagentModel",
			category:   "Safety",
			label:      "Subagent Model Override",
			detail:     "Optional faster/cheaper provider/model for subagents (empty inherits main model)",
			badge:      subagentLbl,
			badgeStyle: "muted",
			sourceTag:  a.settingSourceTag("nativeAgent.subagentModel"),
			modified:   na.SubagentProvider != "" || na.SubagentModel != "",
			keywords:   "subagent model provider override",
			action: func() {
				curVal := ""
				if na.SubagentProvider != "" && na.SubagentModel != "" {
					curVal = na.SubagentProvider + "/" + na.SubagentModel
				} else if na.SubagentModel != "" {
					curVal = na.SubagentModel
				}
				v.startEdit(&configInlineEdit{
					title:       "Subagent Provider/Model",
					placeholder: "provider/model (e.g. openai/gpt-5-mini) or empty to inherit",
					value:       curVal,
					onSubmit: func(raw string) bool {
						s := strings.TrimSpace(raw)
						var sp, sm string
						if s != "" {
							if left, right, ok := strings.Cut(s, "/"); ok {
								sp, sm = strings.TrimSpace(left), strings.TrimSpace(right)
							} else {
								sm = s
							}
						}
						if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
							c.SubagentProvider = sp
							c.SubagentModel = sm
							return nil
						}); err != nil {
							v.setEditError(err.Error())
							return false
						}
						if s == "" {
							a.Toast("Subagent model reset to inherit main model")
						} else {
							a.Toast("Subagent model: " + s)
						}
						return true
					},
				})
			},
			reset: func() {
				if a.cfg.FilePath != "" {
					if err := config.PatchSettings(a.cfg.FilePath, []config.JSONCPatch{
						{Path: []string{"nativeAgent", "subagentProvider"}, Delete: true},
						{Path: []string{"nativeAgent", "subagentModel"}, Delete: true},
					}); err != nil {
						a.Toast("Reset failed: " + err.Error())
						return
					}
					a.markConfigSelfWrite()
					a.reloadAfterGlobalSave()
					a.notifyConfigChanged(a.cfg.FilePath)
					a.Toast("Reset Subagent Model to default")
					return
				}
				if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
					c.SubagentProvider = ""
					c.SubagentModel = ""
					return nil
				}); err != nil {
					a.Toast("Reset failed: " + err.Error())
					return
				}
				a.Toast("Reset Subagent Model to default")
			},
		},
	}
}

func (a *App) buildDefaultAgentConfigItems() []configItem {
	cur := fallback(a.cfg.DefaultAgent, config.NativeAgentID)
	items := []configItem{
		{
			id:         "defaultAgent.dodo",
			category:   "General",
			label:      markActive(cur == config.NativeAgentID, "dodo (Built-in Native Agent)"),
			detail:     "Direct streaming LLM harness with checkpoints, diff review, MCP & skills",
			badge:      activeBadge(cur == config.NativeAgentID),
			badgeStyle: activeStyle(cur == config.NativeAgentID),
			action: func() {
				if err := a.persistDefaultAgent(config.NativeAgentID); err != nil {
					a.Toast("Save failed: " + err.Error())
					return
				}
				a.Toast("Default agent: dodo")
			},
		},
	}
	agents := a.cfg.Agents
	if len(agents) == 0 {
		agents = config.DefaultAgents()
	}
	for _, id := range config.SortedAgentIDs(agents) {
		aid := id
		ag := agents[id]
		if ag.Disabled {
			continue
		}
		isAct := cur == aid
		items = append(items, configItem{
			id:         "defaultAgent." + aid,
			category:   "General",
			label:      markActive(isAct, fmt.Sprintf("%s (%s)", ag.EffectiveName(aid), aid)),
			detail:     ag.Command,
			badge:      activeBadge(isAct),
			badgeStyle: activeStyle(isAct),
			action: func() {
				if err := a.persistDefaultAgent(aid); err != nil {
					a.Toast("Save failed: " + err.Error())
					return
				}
				a.Toast("Default agent: " + aid)
			},
		})
	}
	return items
}

func (a *App) buildActivityIconsConfigItems() []configItem {
	cur := fallback(a.cfg.ActivityIcons, "auto")
	opts := []struct{ id, detail string }{
		{"auto", "Detect Nerd Font / Unicode / ASCII from terminal capabilities"},
		{"nerd", "Force Nerd Font glyphs"},
		{"unicode", "Standard Unicode symbols without Nerd Font"},
		{"ascii", "Pure 7-bit ASCII symbols (maximum compatibility)"},
	}
	items := make([]configItem, 0, len(opts))
	for _, o := range opts {
		mode := o.id
		isAct := cur == mode
		items = append(items, configItem{
			id:         "activityIcons." + mode,
			category:   "General",
			label:      markActive(isAct, mode),
			detail:     o.detail,
			badge:      activeBadge(isAct),
			badgeStyle: activeStyle(isAct),
			action: func() {
				if err := a.persistActivityIcons(mode); err != nil {
					a.Toast("Save failed: " + err.Error())
					return
				}
				a.Toast("Activity icons: " + mode)
			},
		})
	}
	return items
}

func (a *App) buildThemeConfigItems(v *configPaneView) []configItem {
	navGlyph := a.navGlyph()
	presets := a.configThemePresets(v)
	activeName := a.activeThemeName()
	items := make([]configItem, 0, len(presets)+4)
	for _, pr := range presets {
		preset := pr
		name := preset.Theme.Name
		lbl := preset.Label
		badge, bStyle := preset.Tone(), "muted"
		if preset.Custom {
			badge, bStyle = "custom · "+preset.Tone(), "accent"
		}
		detail := preset.Description
		if strings.EqualFold(name, "auto") {
			detail = fmt.Sprintf("Auto · dark: %s / light: %s", a.cfg.Theme.EffectiveDark(), a.cfg.Theme.EffectiveLight())
		}
		if strings.EqualFold(name, activeName) {
			lbl = "* " + lbl
			badge, bStyle = "active", "success"
		}
		items = append(items, configItem{
			id:         "theme.preset." + name,
			category:   "Theme",
			label:      lbl,
			detail:     detail,
			badge:      badge,
			badgeStyle: bStyle,
			onHighlight: func() {
				v.themePreviewActive = true
				a.previewThemePresetWithPresets(preset, presets)
			},
			action: func() {
				v.themePreviewActive = false
				a.SetTheme(name, true)
			},
		})
	}
	transparent := a.cfg.Theme.IsTransparent()
	restoreOnHighlight := func() {
		if v.themePreviewActive {
			v.themePreviewActive = false
			a.restoreThemePreview()
		}
	}
	items = append(items,
		configItem{
			id:          "theme.transparent",
			category:    "Theme",
			label:       "Transparent Background",
			detail:      "Keep theme accent & syntax colors while letting outer terminal background show through",
			badge:       boolBadge(transparent),
			badgeStyle:  boolBadgeStyle(transparent),
			onHighlight: restoreOnHighlight,
			action: func() {
				next := !a.cfg.Theme.IsTransparent()
				if err := a.persistThemeBackground(next); err != nil {
					a.Toast("Save failed: " + err.Error())
					return
				}
				a.Toast("Transparent background: " + boolBadge(next))
			},
		},
		configItem{
			id:          "theme.autoDark",
			category:    "Theme",
			label:       "Auto Mode · Dark Theme",
			detail:      "Theme used when mode is auto and outer terminal is dark",
			badge:       a.cfg.Theme.EffectiveDark() + " " + navGlyph,
			badgeStyle:  "accent",
			onHighlight: restoreOnHighlight,
			action: func() {
				a.enterThemeConfigPage(v, configPageThemeAutoDark, a.cfg.Theme.EffectiveDark())
			},
		},
		configItem{
			id:          "theme.autoLight",
			category:    "Theme",
			label:       "Auto Mode · Light Theme",
			detail:      "Theme used when mode is auto and outer terminal is light",
			badge:       a.cfg.Theme.EffectiveLight() + " " + navGlyph,
			badgeStyle:  "accent",
			onHighlight: restoreOnHighlight,
			action: func() {
				a.enterThemeConfigPage(v, configPageThemeAutoLight, a.cfg.Theme.EffectiveLight())
			},
		},
		configItem{
			id:          "theme.overrides",
			category:    "Theme",
			label:       "Custom Color Overrides…",
			detail:      fmt.Sprintf("BG=%s · FG=%s · Accent=%s · Syntax=%s", a.cfg.Theme.Background, a.cfg.Theme.Foreground, a.cfg.Theme.Accent, fallback(a.cfg.Theme.Syntax, "auto")),
			badge:       "Customize " + navGlyph,
			badgeStyle:  "muted",
			onHighlight: restoreOnHighlight,
			action: func() {
				restoreOnHighlight()
				v.push(configPageFrame{kind: configPageThemeOverrides})
			},
		},
	)
	return items
}

func (a *App) buildThemeAutoPairConfigItems(v *configPaneView, isLightSlot bool) []configItem {
	currentTarget := a.cfg.Theme.EffectiveDark()
	if isLightSlot {
		currentTarget = a.cfg.Theme.EffectiveLight()
	}
	presets := a.configThemePresets(v)
	items := make([]configItem, 0, len(presets))
	for _, pr := range presets {
		preset := pr
		if strings.EqualFold(preset.Theme.Name, "auto") {
			continue
		}
		name := preset.Theme.Name
		lbl := preset.Label
		badge, bStyle := preset.Tone(), "muted"
		if preset.Custom {
			badge, bStyle = "custom · "+preset.Tone(), "accent"
		}
		if strings.EqualFold(name, currentTarget) {
			lbl = "* " + lbl
			badge, bStyle = "active", "success"
		}
		items = append(items, configItem{
			id:         "theme.autoPair." + name,
			category:   "Theme",
			label:      lbl,
			detail:     preset.Description,
			badge:      badge,
			badgeStyle: bStyle,
			onHighlight: func() {
				v.themePreviewActive = true
				a.previewThemePresetWithPresets(preset, presets)
			},
			action: func() {
				var err error
				if isLightSlot {
					err = a.persistThemeAutoPair("", name)
				} else {
					err = a.persistThemeAutoPair(name, "")
				}
				if err != nil {
					a.Toast("Save failed: " + err.Error())
					return
				}
				if isLightSlot {
					a.Toast("Auto light theme: " + preset.Label)
				} else {
					a.Toast("Auto dark theme: " + preset.Label)
				}
				v.themePreviewActive = false
				a.popConfigPage(v)
			},
		})
	}
	return items
}

func (a *App) buildThemeOverridesConfigItems(v *configPaneView) []configItem {
	cur := a.cfg.Theme
	preset := cur
	foundPreset := false
	if v != nil && len(v.themePresets) > 0 {
		for _, p := range v.themePresets {
			if strings.EqualFold(p.Theme.Name, cur.Name) {
				preset = p.Theme
				foundPreset = true
				break
			}
		}
	}
	if !foundPreset {
		if p, ok := config.FindThemeInConfig(a.cfg.FilePath, cur.Name); ok {
			preset = p.Theme
		}
	}
	editColor := func(field, label, current, presetVal string, hexOnly bool) configItem {
		isMod := strings.TrimSpace(current) != "" && !strings.EqualFold(strings.TrimSpace(current), strings.TrimSpace(presetVal))
		ph := "#RRGGBB (empty clears override)"
		det := "Hex #RRGGBB override (empty restores preset color)"
		if !hexOnly {
			ph = "Syntax theme name (empty restores preset)"
			det = "Syntax highlight palette override (empty restores preset)"
		}
		return configItem{
			id:         "theme." + field,
			category:   "Theme",
			label:      label,
			detail:     det,
			badge:      fallback(current, "(preset)"),
			badgeStyle: "accent",
			sourceTag:  a.settingSourceTag("theme." + field),
			modified:   isMod,
			action: func() {
				v.startEdit(&configInlineEdit{
					title:       label,
					placeholder: ph,
					value:       current,
					onSubmit: func(raw string) bool {
						val := strings.TrimSpace(raw)
						if hexOnly && val != "" && !config.ValidHexColor(val) {
							v.setEditError("Enter a valid #RRGGBB hex color (e.g. #1e1e2e)")
							return false
						}
						if err := a.persistThemeColorOverride(field, val); err != nil {
							v.setEditError(err.Error())
							return false
						}
						if val == "" {
							a.Toast("Reset " + label + " to preset")
						} else {
							a.Toast("Updated " + label)
						}
						return true
					},
				})
			},
			reset: func() {
				if err := a.persistThemeColorOverride(field, ""); err != nil {
					a.Toast("Reset failed: " + err.Error())
					return
				}
				a.Toast("Reset " + label + " to preset")
			},
		}
	}
	return []configItem{
		editColor("background", "Background Color", cur.Background, preset.Background, true),
		editColor("foreground", "Foreground Color", cur.Foreground, preset.Foreground, true),
		editColor("accent", "Accent Color", cur.Accent, preset.Accent, true),
		editColor("syntax", "Syntax Palette", cur.Syntax, preset.Syntax, false),
		{
			id:         "theme.resetOverrides",
			category:   "Theme",
			label:      "Reset All Custom Color Overrides",
			detail:     "Clear all custom overrides and restore active preset colors",
			badge:      "Reset All",
			badgeStyle: "warning",
			action: func() {
				if err := a.resetThemeOverrides(); err != nil {
					a.Toast("Reset failed: " + err.Error())
					return
				}
				a.Toast("Restored preset theme colors")
			},
		},
	}
}

func (a *App) buildAPIKeysConfigItems(v *configPaneView) []configItem {
	var items []configItem
	if warn, insecure := a.cachedSecretsPermissions(v); insecure {
		items = append(items, configItem{
			id:         "secrets.fixPerm",
			category:   "Secrets",
			label:      "! Fix Secrets File Permissions (chmod 600)",
			detail:     warn,
			badge:      "Fix 0600",
			badgeStyle: "warning",
			action: func() {
				if err := config.FixAgentSecretsPermissions(a.cfg.FilePath); err != nil {
					a.Toast("chmod 600 failed: " + err.Error())
					return
				}
				if v != nil {
					v.secPermDone = false
				}
				a.reloadConfig(false)
				a.Toast("Tightened secrets file permissions to 0600")
			},
		})
	}
	for _, info := range a.collectAPIKeyChoices() {
		pID := info.providerID
		items = append(items, configItem{
			id:         "apikey." + pID,
			category:   "Secrets",
			label:      pID,
			detail:     info.detail,
			badge:      info.badge,
			badgeStyle: info.badgeStyle,
			keywords:   "api key secret " + pID,
			action: func() {
				v.startEdit(&configInlineEdit{
					title:       "API Key for " + pID,
					placeholder: "Paste API key (empty clears saved key)…",
					secret:      true,
					onSubmit: func(raw string) bool {
						key := strings.TrimSpace(raw)
						if err := a.persistAgentSecrets(func(secrets map[string]string) error {
							if key == "" {
								delete(secrets, pID)
							} else {
								secrets[pID] = key
							}
							return nil
						}); err != nil {
							v.setEditError(err.Error())
							a.Toast("Save key failed: " + err.Error())
							return false
						}
						if key == "" {
							a.Toast("Cleared saved API key for " + pID)
						} else {
							a.Toast("Saved API key for " + pID + " (applied live)")
						}
						return true
					},
				})
			},
		})
	}
	return items
}

// --- Cross-Category Global Search, Modified Filter & Command Palette ---

func (a *App) allSearchableSettings(v *configPaneView, paneID int) []configItem {
	ag := a.activeAgent()
	var all []configItem
	all = append(all, a.buildGeneralConfigItems(v)...)
	all = append(all, a.buildDisplayConfigItems(v)...)
	all = append(all, a.buildSafetyConfigItems(v)...)
	all = append(all, a.buildThemeOverridesConfigItems(v)...)
	all = append(all, a.buildAPIKeysConfigItems(v)...)
	all = append(all, a.buildEndpointsConfigItems(v)...)
	all = append(all, a.buildAgentsConfigItems(v)...)
	all = append(all, a.buildMCPConfigItems(v)...)
	all = append(all, a.buildSkillsConfigItems(v)...)
	all = append(all, a.buildHooksConfigItems(v)...)
	modeChoices, _ := a.buildModeChoices(ag, true)
	for _, c := range modeChoices {
		all = append(all, c.toConfigItem("Mode"))
	}
	effChoices, _ := a.buildEffortChoices(ag)
	for _, c := range effChoices {
		all = append(all, c.toConfigItem("Effort"))
	}
	themeChoices, _ := a.buildThemeChoices()
	for _, c := range themeChoices {
		all = append(all, c.toConfigItem("Theme"))
	}
	modelChoices, _, _ := a.buildModelChoices(ag, v.remotePID, v.remoteModels)
	for _, c := range modelChoices {
		all = append(all, c.toConfigItem("Model"))
	}
	return all
}

func (a *App) countModifiedSettings(v *configPaneView) int {
	return a.cachedModifiedCount(v, 0)
}

// paletteSettingItems generates Command Palette quick actions directly from the
// canonical Setting Registry metadata so UI controls and Palette never drift.
func (a *App) paletteSettingItems() []ModalItem {
	var out []ModalItem
	for _, meta := range config.SettingMetadata() {
		if !meta.PaletteAction {
			continue
		}
		switch meta.ID {
		case "mouseCapture":
			next := !a.cfg.MouseCapture
			out = append(out, ModalItem{
				Label:  "Setting: Toggle Mouse Capture",
				Detail: meta.Description,
				Badge:  boolBadge(a.cfg.MouseCapture),
				Action: func() {
					if err := a.persistMouseCapture(next); err != nil {
						a.Toast("Save failed: " + err.Error())
						return
					}
					a.Toast("Mouse capture: " + boolBadge(next))
				},
			})
		case "sidebarShowPanes":
			out = append(out, ModalItem{
				Label:  "Setting: Toggle Panes in Sidebar",
				Detail: meta.Description,
				Badge:  boolBadge(a.cfg.SidebarShowPanes),
				Action: func() {
					a.toggleSidebarShowPanes()
				},
			})
		case "agentReview.defaultViewMode":
			cur := a.cfg.AgentReview.EffectiveViewMode()
			nextMode := "split"
			if cur == "split" {
				nextMode = "unified"
			}
			out = append(out, ModalItem{
				Label:  "Setting: Toggle Diff View Mode (Unified ↔ Split)",
				Detail: meta.Description,
				Badge:  cur,
				Action: func() {
					if err := a.mutateAgentReview(func(r *config.AgentReviewConfig) error {
						r.DefaultViewMode = nextMode
						return nil
					}); err != nil {
						a.Toast("Save failed: " + err.Error())
						return
					}
					a.Toast("Diff view mode: " + nextMode)
				},
			})
		case "activityIcons":
			out = append(out, ModalItem{
				Label:  "Setting: Activity Icons…",
				Detail: meta.Description,
				Badge:  fallback(a.cfg.ActivityIcons, "auto"),
				Action: func() {
					a.openConfigPane()
					if p := a.currentPane(); p != nil && p.Kind == core.PaneConfig {
						a.configView(p.ID).push(configPageFrame{kind: configPageActivityIcons})
					}
				},
			})
		}
	}
	return out
}

func (a *App) cachedSecretsPermissions(v *configPaneView) (string, bool) {
	p := a.cfg.FilePath
	if v != nil && v.secPermDone && v.secPermPath == p {
		return v.secPermWarn, v.secPermInsecure
	}
	warn, insecure := config.CheckAgentSecretsPermissions(p)
	if v != nil {
		v.secPermPath = p
		v.secPermWarn = warn
		v.secPermInsecure = insecure
		v.secPermDone = true
	}
	return warn, insecure
}

func (a *App) cachedWorkspaceTrustDetail(v *configPaneView, wsRoot string) (trusted, direct bool, parent string) {
	if wsRoot == "" {
		return false, false, ""
	}
	key := wsRoot + "\x00" + strings.Join(a.cfg.TrustedFolders, "\x00")
	if v != nil && v.trustCacheKey == key {
		return v.trustCached, v.trustDirect, v.trustParent
	}
	trusted, direct, parent = a.workspaceTrustDetail(wsRoot)
	if v != nil {
		v.trustCacheKey = key
		v.trustCached = trusted
		v.trustDirect = direct
		v.trustParent = parent
	}
	return trusted, direct, parent
}

func (a *App) workspaceTrustDetail(wsRoot string) (trusted, direct bool, parent string) {
	if wsRoot == "" {
		return false, false, ""
	}
	if !config.IsLocalFolderTrusted(a.cfg.TrustedFolders, wsRoot) {
		return false, false, ""
	}
	canonWS := canonicalCleanPath(wsRoot)
	for _, tf := range a.cfg.TrustedFolders {
		canonTF := canonicalCleanPath(tf)
		if canonTF == canonWS {
			return true, true, ""
		}
		if rel, err := filepath.Rel(canonTF, canonWS); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			if parent == "" || len(canonTF) > len(parent) {
				parent = tf
			}
		}
	}
	return true, false, parent
}

func canonicalCleanPath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	p = filepath.Clean(p)
	if real, err := filepath.EvalSymlinks(p); err == nil {
		p = filepath.Clean(real)
	}
	return p
}

func markActive(active bool, s string) string {
	if active {
		return "* " + s
	}
	return s
}

func activeBadge(active bool) string {
	if active {
		return "Active"
	}
	return ""
}

func activeStyle(active bool) string {
	if active {
		return "accent"
	}
	return ""
}
