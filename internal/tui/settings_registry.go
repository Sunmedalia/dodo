package tui

import (
	"fmt"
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

func (a *App) buildRootConfigItems(v *configPaneView, ag *core.AgentController) []configItem {
	navGlyph := a.navGlyph()
	na := a.cfg.NativeAgent
	providers := na.Providers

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

	provBadge := fmt.Sprintf("%d configured", len(providers))
	provStyle := "accent"
	if len(providers) == 0 {
		provBadge = "0 configured"
		provStyle = "warning"
	}

	if _, insecure := a.cachedSecretsPermissions(v); insecure {
		provBadge = "! perms"
		provStyle = "warning"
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
			label:      configPageGeneral.title(),
			detail:     "Shell, layout & mouse",
			badge:      navGlyph,
			badgeStyle: "accent",
			keywords:   "general workbench shell icons mouse scrollback trust tools path diff sidebar panes",
			action:     func() { v.push(configPageFrame{kind: configPageGeneral}) },
		},
		{
			id:         "page.model",
			category:   "Model",
			label:      "Model",
			detail:     "Switch active model",
			badge:      modelBadge + " " + navGlyph,
			badgeStyle: modelStyle,
			keywords:   "model models llm switch add",
			action:     func() { a.openModelPickerModal() },
		},
		{
			id:         "page.mode",
			category:   "Model",
			label:      configPageMode.title(),
			detail:     "Approval policy",
			badge:      activeMode + " " + navGlyph,
			badgeStyle: "accent",
			keywords:   "default mode auto plan ask review bypass yolo",
			action:     func() { v.push(configPageFrame{kind: configPageMode}) },
		},
		{
			id:         "page.effort",
			category:   "Model",
			label:      configPageEffort.title(),
			detail:     "Thinking depth",
			badge:      activeEffort + " " + navGlyph,
			badgeStyle: "accent",
			keywords:   "reasoning effort thinking depth budget",
			action:     func() { v.push(configPageFrame{kind: configPageEffort}) },
		},
		{
			id:         "page.display",
			category:   "Display",
			label:      configPageDisplay.title(),
			detail:     "Thinking & tool output",
			badge:      na.UI.EffectiveThinkingDisplay() + " " + navGlyph,
			badgeStyle: "muted",
			keywords:   "display transcript thinking tool arguments timestamps",
			action:     func() { v.push(configPageFrame{kind: configPageDisplay}) },
		},
		{
			id:         "page.endpoints",
			category:   "Providers",
			label:      configPageEndpoints.title(),
			detail:     "Connections, keys & models",
			badge:      provBadge + " " + navGlyph,
			badgeStyle: provStyle,
			keywords:   "provider providers models endpoint baseurl api key credentials header timeout",
			action:     func() { v.push(configPageFrame{kind: configPageEndpoints}) },
		},
		{
			id:         "page.safety",
			category:   "Safety",
			label:      configPageSafety.title(),
			detail:     "Limits & sandbox",
			badge:      navGlyph,
			badgeStyle: "muted",
			keywords:   "safety budgets compact sandbox permission sensitive steps cost context subagent",
			action:     func() { v.push(configPageFrame{kind: configPageSafety}) },
		},
		a.rootHooksSummaryItem(v, navGlyph),
		{
			id:         "page.mcp",
			category:   "MCP",
			label:      configPageMCP.title(),
			detail:     "Tool servers",
			badge:      mcpBadge + " " + navGlyph,
			badgeStyle: mcpStyle,
			keywords:   "mcp servers stdio http bound secrets",
			action:     func() { v.push(configPageFrame{kind: configPageMCP}) },
		},
		{
			id:         "page.skills",
			category:   "Skills",
			label:      configPageSkills.title(),
			detail:     "SKILL.md modules",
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
			label:      configPageTheme.title(),
			detail:     "Colors & palettes",
			badge:      themeLabel + " " + navGlyph,
			badgeStyle: "accent",
			keywords:   "theme color palette dark light background foreground accent",
			action:     func() { a.enterThemeConfigPage(v, configPageTheme, a.activeThemeName()) },
		},
		{
			id:         "page.sessions",
			category:   "Sessions",
			label:      configPageSessions.title(),
			detail:     "Resume conversation",
			badge:      "Resume " + navGlyph,
			badgeStyle: "muted",
			keywords:   "saved sessions resume history",
			action: func() {
				a.refreshConfigSessionsAsync(v, ag)
				v.push(configPageFrame{kind: configPageSessions})
			},
		},
		{
			id:         "action.reload",
			category:   "General",
			label:      "Reload",
			detail:     shortenHomePath(fallback(a.cfg.FilePath, config.ResolveGlobalConfigPath(""))),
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
			id:         "userName",
			category:   "General",
			label:      "User Name",
			detail:     "Display name in groups",
			badge:      a.cfg.EffectiveUserName(),
			badgeStyle: "accent",
			sourceTag:  a.settingSourceTag("userName"),
			modified:   a.cfg.HasConfiguredUserName() && !strings.EqualFold(a.cfg.EffectiveUserName(), config.DefaultUserName),
			keywords:   "user name profile alias identity human",
			action: func() {
				v.startEdit(&configInlineEdit{
					title:       "User Name",
					placeholder: "Display name (empty resets to human)",
					value:       a.cfg.EffectiveUserName(),
					onSubmit: func(val string) bool {
						if err := a.persistUserName(val); err != nil {
							v.setEditError(err.Error())
							a.ToastError(err.Error())
							return false
						}
						a.ToastSuccess("User name: " + a.cfg.EffectiveUserName())
						return true
					},
				})
			},
			reset: a.makeResetAction("userName", "User Name", func() error { return a.persistUserName(config.DefaultUserName) }),
		},
		{
			id:         "nativeAgent.enabled",
			category:   "General",
			label:      "Built-in Dodo Agent",
			detail:     "Native coding agent",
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
			label:      configPageActivityIcons.title(),
			detail:     "Icon glyph set",
			badge:      iconMode + " " + navGlyph,
			badgeStyle: "accent",
			sourceTag:  a.settingSourceTag("activityIcons"),
			modified:   iconMode != def.ActivityIcons,
			keywords:   "activity icons nerd unicode ascii",
			action:     func() { v.push(configPageFrame{kind: configPageActivityIcons}) },
			reset:      a.makeResetAction("activityIcons", "Activity Icons", func() error { return a.persistActivityIcons(def.ActivityIcons) }),
		},
		{
			id:         "mouseCapture",
			category:   "General",
			label:      "Mouse Capture",
			detail:     "Clicks, wheel & drag",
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
			detail:     "Show pane tree in rail",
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
			detail:     "OSC desktop alerts",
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
			detail:     "Lines per terminal",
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
			detail:     "Terminal shell binary",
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
			detail:     formatArgsJSON(a.cfg.ShellArgs),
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
			label:      configPageExtraPaths.title(),
			detail:     "Extra CLI search dirs",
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
			label:      configPageTools.title(),
			detail:     "Custom tool binaries",
			badge:      toolsSummary + " " + navGlyph,
			badgeStyle: "muted",
			sourceTag:  a.settingSourceTag("tools"),
			modified:   len(a.cfg.Tools) > 0,
			keywords:   "tools git rg gh binary path overrides",
			action:     func() { v.push(configPageFrame{kind: configPageTools}) },
			reset:      a.makeResetAction("tools", "Tool Path Overrides", func() error { return a.persistTools(nil) }),
		},
		{
			id:         "agentReview.defaultViewMode",
			category:   "General",
			label:      "Diff Review: Default View",
			detail:     "Unified or split",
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
			detail:     "File or OS keychain",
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
			label:      configPageTrustedFolders.title(),
			detail:     "Trusted project dirs",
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
