package tui

import (
	"fmt"
	"path/filepath"
	"strings"

	"dodo/internal/config"
)

func (c *settingsController) rootHooksSummaryItem(v *configPaneView, navGlyph string) configItem {
	a := c.a
	badge := "Hooks"
	bStyle := "muted"
	lifecycleCount := len(a.cfg.NativeAgent.Hooks)
	if v.harnessesDone {
		hooked, detected, needsRepair := 0, 0, 0
		for _, h := range v.harnesses {
			if h.Hooked {
				hooked++
				if h.NeedsRepair {
					needsRepair++
				}
			}
			if h.Detected {
				detected++
			}
		}
		switch {
		case needsRepair > 0:
			badge = fmt.Sprintf("%d hooked · repair", hooked)
			bStyle = "warning"
		case hooked > 0:
			badge = fmt.Sprintf("%d hooked", hooked)
			bStyle = "success"
		case detected > 0:
			badge = fmt.Sprintf("%d detected", detected)
			bStyle = "accent"
		}
	}
	if lifecycleCount > 0 {
		ruleStr := fmt.Sprintf("%d rule", lifecycleCount)
		if lifecycleCount > 1 {
			ruleStr += "s"
		}
		if badge == "Hooks" {
			badge = ruleStr
			bStyle = "accent"
		} else {
			badge += " · " + ruleStr
		}
	}
	return configItem{
		id:         "page.hooks",
		category:   "Hooks",
		label:      configPageHooks.title(),
		detail:     "External CLI bridges",
		badge:      badge + " " + navGlyph,
		badgeStyle: bStyle,
		keywords:   "agent hooks claude gemini codex cursor opencode pi agy harnesses lifecycle",
		action: func() {
			c.refreshConfigHarnesses(v)
			v.push(configPageFrame{kind: configPageHooks})
		},
	}
}

func (c *settingsController) buildHooksConfigItems(v *configPaneView) []configItem {
	a := c.a
	if !v.harnessesDone && !v.harnessesLoading {
		c.refreshConfigHarnesses(v)
	}
	scope := "user"
	scopeDetail := "User-wide (~/.claude, etc.)"
	if v.hookProjectScope {
		scope = "project"
		wsRoot := "."
		if ws := a.currentWorkspace(); ws != nil && ws.Root != "" {
			wsRoot = shortenHomePath(ws.Root)
		}
		scopeDetail = fmt.Sprintf("Project (%s)", wsRoot)
	}

	items := []configItem{
		{
			id:         "hooks.scope",
			category:   "Hooks",
			label:      "Hook Install Scope",
			detail:     scopeDetail,
			badge:      scope,
			badgeStyle: "accent",
			action: func() {
				v.hookProjectScope = !v.hookProjectScope
				c.refreshConfigHarnesses(v)
				nextScope := "user"
				if v.hookProjectScope {
					nextScope = "project"
				}
				a.Toast("Hook scope: " + nextScope)
			},
		},
	}

	pendingInstall := 0
	hookedCount := 0
	repairCount := 0
	for _, h := range v.harnesses {
		st := h
		if st.SupportsHook {
			if st.Hooked {
				hookedCount++
				if st.NeedsRepair {
					repairCount++
				}
			} else if st.Detected {
				pendingInstall++
			}
			lbl := st.Name
			badge := "install"
			bStyle := "accent"
			if st.Hooked && st.NeedsRepair {
				lbl = "! " + lbl
				badge = "needs repair · manage"
				bStyle = "warning"
			} else if st.Hooked {
				lbl = "* " + lbl
				badge = "hooked · uninstall"
				bStyle = "success"
			} else if !st.Detected {
				badge = "not found · install"
				bStyle = "muted"
			}
			var parts []string
			if st.Hooked && st.NeedsRepair && len(st.HookIssues) > 0 {
				parts = append(parts, st.HookIssues[0])
			} else {
				switch {
				case st.BinaryPath != "":
					parts = append(parts, "installed: "+shortenHomePath(st.BinaryPath))
				case st.ConfigDirHit:
					parts = append(parts, "config dir found")
				default:
					parts = append(parts, "not found in PATH")
				}
			}
			if st.SettingsPath != "" {
				parts = append(parts, c.formatHookDisplayPath(st.SettingsPath))
			}
			items = append(items, configItem{
				id:         "hooks.ext." + st.ID,
				category:   "Hooks",
				label:      lbl,
				detail:     strings.Join(parts, " · "),
				badge:      badge,
				badgeStyle: bStyle,
				action: func() {
					if st.SettingsPath == "" {
						a.Toast("Could not resolve settings path for " + st.Name)
						return
					}
					if st.Hooked && st.NeedsRepair {
						c.openManageRepairHookModal(v, st, scope)
						return
					}
					if st.Hooked {
						c.confirmUninstallSingleHook(v, st, scope)
						return
					}
					c.installSingleHook(v, st)
				},
			})
			continue
		}

		detail := shortenHomePath(st.BinaryPath)
		if st.Note != "" {
			if detail != "" {
				detail += " · " + st.Note
			} else {
				detail = st.Note
			}
		}
		items = append(items, configItem{
			id:         "hooks.cli." + st.ID,
			category:   "Hooks",
			label:      st.Name,
			detail:     detail,
			badge:      "detected",
			badgeStyle: "muted",
			action: func() {
				a.Toast(fmt.Sprintf("%s detected (%s) — run in a terminal pane", st.Name, shortenHomePath(st.BinaryPath)))
			},
		})
	}

	if repairCount > 0 {
		items = append(items, configItem{
			id:         "hooks.repairAll",
			category:   "Hooks",
			label:      fmt.Sprintf("! Repair Outdated Hooks (%d)", repairCount),
			detail:     fmt.Sprintf("Fix outdated hooks (%s)", scope),
			badge:      "Repair All",
			badgeStyle: "warning",
			action: func() {
				var missingBin string
				repaired, failed := 0, 0
				for _, st := range v.harnesses {
					if !st.SupportsHook || !st.Hooked || !st.NeedsRepair || st.SettingsPath == "" {
						continue
					}
					hookBin, resolved := config.ResolveHookBinary(st.ID, "")
					if !resolved {
						missingBin = hookBin
					}
					if _, err := config.InstallExternalHook(st.ID, st.SettingsPath, hookBin, false); err != nil {
						failed++
					} else {
						repaired++
					}
				}
				c.refreshConfigHarnesses(v)
				if failed > 0 {
					a.Toast(fmt.Sprintf("Repaired %d hook(s), %d failed", repaired, failed))
				} else if missingBin != "" {
					a.Toast(fmt.Sprintf("Repaired %d hook(s) (warning: %q not in PATH)", repaired, missingBin))
				} else {
					a.Toast(fmt.Sprintf("Repaired %d harness hook(s)", repaired))
				}
			},
		})
	}

	if pendingInstall > 0 {
		items = append(items, configItem{
			id:         "hooks.installAll",
			category:   "Hooks",
			label:      fmt.Sprintf("+ Install Hooks for All Detected (%d)", pendingInstall),
			detail:     fmt.Sprintf("Install all detected (%s)", scope),
			badge:      "Install All",
			badgeStyle: "accent",
			action: func() {
				var missingBin string
				installed, failed := 0, 0
				for _, st := range v.harnesses {
					if !st.SupportsHook || !st.Detected || st.Hooked || st.SettingsPath == "" {
						continue
					}
					hookBin, resolved := config.ResolveHookBinary(st.ID, "")
					if !resolved {
						missingBin = hookBin
					}
					if _, err := config.InstallExternalHook(st.ID, st.SettingsPath, hookBin, false); err != nil {
						failed++
					} else {
						installed++
					}
				}
				c.refreshConfigHarnesses(v)
				if failed > 0 {
					a.Toast(fmt.Sprintf("Installed %d hook(s), %d failed", installed, failed))
				} else if missingBin != "" {
					a.Toast(fmt.Sprintf("Installed hooks for %d harness(es) (warning: %q not in PATH)", installed, missingBin))
				} else {
					a.Toast(fmt.Sprintf("Installed hooks for %d detected harness(es)", installed))
				}
			},
		})
	}
	if hookedCount > 0 {
		items = append(items, configItem{
			id:         "hooks.test",
			category:   "Hooks",
			label:      fmt.Sprintf("▶ Test Installed Hooks (%d)", hookedCount),
			detail:     fmt.Sprintf("Run hook diagnostics (%s)", scope),
			badge:      "Test",
			badgeStyle: "accent",
			action: func() {
				var hooked []config.ExternalHarnessStatus
				for _, st := range v.harnesses {
					if st.SupportsHook && st.Hooked {
						hooked = append(hooked, st)
					}
				}
				c.openHookDiagnosticsModal(v, hooked)
			},
		})
		items = append(items, configItem{
			id:         "hooks.uninstallAll",
			category:   "Hooks",
			label:      fmt.Sprintf("× Uninstall All Dodo Hooks (%d)", hookedCount),
			detail:     fmt.Sprintf("Remove all hooks (%s)", scope),
			badge:      "Uninstall All",
			badgeStyle: "warning",
			action: func() {
				c.confirmUninstallAllHooks(v, scope)
			},
		})
	}
	items = append(items, configItem{
		id:         "hooks.rescan",
		category:   "Hooks",
		label:      "↻ Rescan Installed Harnesses",
		detail:     "Re-detect CLI tools",
		badge:      "Rescan",
		badgeStyle: "muted",
		action: func() {
			c.refreshConfigHarnesses(v)
			det, hk, rep := 0, 0, 0
			for _, st := range v.harnesses {
				if st.Detected {
					det++
				}
				if st.Hooked {
					hk++
					if st.NeedsRepair {
						rep++
					}
				}
			}
			if rep > 0 {
				a.Toast(fmt.Sprintf("Scanned harnesses: %d detected, %d hooked (%d need repair)", det, hk, rep))
			} else {
				a.Toast(fmt.Sprintf("Scanned harnesses: %d detected, %d hooked", det, hk))
			}
		},
	})

	hooksFromProject := a.cfg.Sources["nativeAgent.hooks"] == config.SourceProject
	for i, hk := range a.cfg.NativeAgent.Hooks {
		idx := i
		h := hk
		tool := fallback(h.MatchTool, "*")
		cmdSummary := h.Command
		if len(h.Args) > 0 {
			cmdSummary += " " + strings.Join(h.Args, " ")
		}
		detail := fmt.Sprintf("%s · %ds", cmdSummary, h.EffectiveTimeoutSec())
		srcTag := ""
		if hooksFromProject {
			srcTag = "[project]"
			detail += " · defined in project config"
		}
		items = append(items, configItem{
			id:         fmt.Sprintf("hooks.native.%d", idx),
			category:   "Hooks",
			label:      fmt.Sprintf("[dodo] %s (%s)", h.Event, tool),
			detail:     detail,
			badge:      boolBadge(!h.Disabled),
			badgeStyle: boolBadgeStyle(!h.Disabled),
			sourceTag:  srcTag,
			modified:   true,
			action: func() {
				if hooksFromProject {
					a.Toast("Hook is defined in " + filepath.Base(a.cfg.ProjectFilePath) + " — edit project config directly")
					return
				}
				c.openManageLifecycleHookModal(v, idx, h)
			},
		})
	}
	items = append(items, configItem{
		id:         "hooks.native.add",
		category:   "Hooks",
		label:      "+ Add Dodo Lifecycle Hook…",
		detail:     "Add shell hook",
		badge:      "Add Hook",
		badgeStyle: "accent",
		action: func() {
			c.openAddLifecycleHookModal(v)
		},
	})
	return items
}
