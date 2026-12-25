package tui

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"dodo/internal/config"
)

func (ctrl *settingsController) buildDisplayConfigItems(v *configPaneView) []configItem {
	a := ctrl.a
	navGlyph := ctrl.navGlyph()
	na := a.cfg.NativeAgent
	thinkMode := na.UI.EffectiveThinkingDisplay()
	return []configItem{
		{
			id:         "nativeAgent.ui.thinkingDisplay",
			category:   "Display",
			label:      configPageThinking.title(),
			detail:     "Reasoning block style",
			badge:      thinkMode + " " + navGlyph,
			badgeStyle: "accent",
			sourceTag:  ctrl.settingSourceTag("nativeAgent.ui.thinkingDisplay"),
			modified:   thinkMode != config.ThinkingDisplayStreamCollapse,
			keywords:   "thinking display reasoning collapse hidden expanded",
			action:     func() { v.push(configPageFrame{kind: configPageThinking}) },
			reset: ctrl.makeResetAction("nativeAgent.ui.thinkingDisplay", "Thinking Display", func() error {
				return a.persistNativeConfig(func(c *config.NativeAgentConfig) error { c.UI.ThinkingDisplay = ""; return nil })
			}),
		},
		{
			id:         "nativeAgent.ui.showToolArgs",
			category:   "Display",
			label:      "Show Tool Arguments",
			detail:     "Inline tool arg preview",
			badge:      boolBadge(na.UI.EffectiveShowToolArgs()),
			badgeStyle: boolBadgeStyle(na.UI.EffectiveShowToolArgs()),
			sourceTag:  ctrl.settingSourceTag("nativeAgent.ui.showToolArgs"),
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
			reset: ctrl.makeResetAction("nativeAgent.ui.showToolArgs", "Show Tool Arguments", func() error {
				return a.persistNativeConfig(func(c *config.NativeAgentConfig) error { c.UI.ShowToolArgs = nil; return nil })
			}),
		},
		{
			id:         "nativeAgent.ui.showTimestamps",
			category:   "Display",
			label:      "Show Timestamps",
			detail:     "Turn timestamps",
			badge:      boolBadge(na.UI.EffectiveShowTimestamps()),
			badgeStyle: boolBadgeStyle(na.UI.EffectiveShowTimestamps()),
			sourceTag:  ctrl.settingSourceTag("nativeAgent.ui.showTimestamps"),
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
			reset: ctrl.makeResetAction("nativeAgent.ui.showTimestamps", "Show Timestamps", func() error {
				return a.persistNativeConfig(func(c *config.NativeAgentConfig) error { c.UI.ShowTimestamps = nil; return nil })
			}),
		},
		{
			id:         "nativeAgent.ui.showTokenSpeed",
			category:   "Display",
			label:      "Show Token Speed",
			detail:     "Output tokens per second",
			badge:      boolBadge(na.UI.EffectiveShowTokenSpeed()),
			badgeStyle: boolBadgeStyle(na.UI.EffectiveShowTokenSpeed()),
			sourceTag:  ctrl.settingSourceTag("nativeAgent.ui.showTokenSpeed"),
			modified:   na.UI.EffectiveShowTokenSpeed(),
			keywords:   "tokens speed tok/s throughput",
			action: func() {
				next := !na.UI.EffectiveShowTokenSpeed()
				if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error { c.UI.ShowTokenSpeed = &next; return nil }); err != nil {
					a.Toast("Save failed: " + err.Error())
					return
				}
				a.Toast("Show token speed: " + boolBadge(next))
			},
			reset: ctrl.makeResetAction("nativeAgent.ui.showTokenSpeed", "Show Token Speed", func() error {
				return a.persistNativeConfig(func(c *config.NativeAgentConfig) error { c.UI.ShowTokenSpeed = nil; return nil })
			}),
		},
	}
}

func (ctrl *settingsController) buildSafetyConfigItems(v *configPaneView) []configItem {
	a := ctrl.a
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
			detail:     fmt.Sprintf("Summarize at %d%%", thresholdPct),
			badge:      boolBadge(na.EffectiveAutoCompact()),
			badgeStyle: boolBadgeStyle(na.EffectiveAutoCompact()),
			sourceTag:  ctrl.settingSourceTag("nativeAgent.autoCompact"),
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
			reset: ctrl.makeResetAction("nativeAgent.autoCompact", "Auto-Compact Context", func() error {
				return a.persistNativeConfig(func(c *config.NativeAgentConfig) error { c.AutoCompact = nil; return nil })
			}),
		},
		{
			id:         "nativeAgent.compactionThreshold",
			category:   "Safety",
			label:      "Compaction Threshold (%)",
			detail:     "40–95% (default 80%)",
			badge:      fmt.Sprintf("%d%%", thresholdPct),
			badgeStyle: "accent",
			sourceTag:  ctrl.settingSourceTag("nativeAgent.compactionThreshold"),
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
			reset: ctrl.makeResetAction("nativeAgent.compactionThreshold", "Compaction Threshold", func() error {
				return a.persistNativeConfig(func(c *config.NativeAgentConfig) error { c.CompactionThreshold = 0; return nil })
			}),
		},
		{
			id:         "nativeAgent.backgroundCompaction",
			category:   "Safety",
			label:      "Background Compaction",
			detail:     "Async pre-compaction",
			badge:      boolBadge(na.BackgroundCompaction),
			badgeStyle: boolBadgeStyle(na.BackgroundCompaction),
			sourceTag:  ctrl.settingSourceTag("nativeAgent.backgroundCompaction"),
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
			reset: ctrl.makeResetAction("nativeAgent.backgroundCompaction", "Background Compaction", func() error {
				return a.persistNativeConfig(func(c *config.NativeAgentConfig) error { c.BackgroundCompaction = false; return nil })
			}),
		},
		{
			id:         "nativeAgent.autoVerify",
			category:   "Safety",
			label:      "Post-Edit Verification",
			detail:     "Post-edit check policy",
			badge:      na.EffectiveAutoVerify(),
			badgeStyle: "accent",
			sourceTag:  ctrl.settingSourceTag("nativeAgent.autoVerify"),
			modified:   na.EffectiveAutoVerify() != "on_failure",
			keywords:   "verify verification test check auto post-edit",
			action: func() {
				cur := na.EffectiveAutoVerify()
				next := map[string]string{"on_failure": "off", "off": "always", "always": "on_failure"}[cur]
				if next == "" {
					next = "on_failure"
				}
				a.modalCtrl.applyVerifyPreference(a.modalCtrl.activeAgent(), next)
			},
			reset: ctrl.makeResetAction("nativeAgent.autoVerify", "Post-Edit Verification", func() error {
				return a.persistNativeConfig(func(c *config.NativeAgentConfig) error { c.AutoVerify = ""; return nil })
			}),
		},
		{
			id:         "nativeAgent.enableRepoMap",
			category:   "Safety",
			label:      "Enable Repo Map",
			detail:     "Codebase symbol index",
			badge:      boolBadge(na.EffectiveEnableRepoMap()),
			badgeStyle: boolBadgeStyle(na.EffectiveEnableRepoMap()),
			sourceTag:  ctrl.settingSourceTag("nativeAgent.enableRepoMap"),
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
			reset: ctrl.makeResetAction("nativeAgent.enableRepoMap", "Enable Repo Map", func() error {
				return a.persistNativeConfig(func(c *config.NativeAgentConfig) error { c.EnableRepoMap = nil; return nil })
			}),
		},
		{
			id:         "nativeAgent.sandboxCommands",
			category:   "Safety",
			label:      "Sandbox Commands",
			detail:     "Workspace shell sandbox",
			badge:      boolBadge(na.SandboxCommands),
			badgeStyle: boolBadgeStyle(na.SandboxCommands),
			sourceTag:  ctrl.settingSourceTag("nativeAgent.sandboxCommands"),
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
			reset: ctrl.makeResetAction("nativeAgent.sandboxCommands", "Sandbox Commands", func() error {
				return a.persistNativeConfig(func(c *config.NativeAgentConfig) error { c.SandboxCommands = false; return nil })
			}),
		},
		{
			id:         "nativeAgent.web.enabled",
			category:   "Safety",
			label:      "Native Web Tools",
			detail:     "Allow web_search and web_fetch",
			badge:      boolBadge(na.Web.IsEnabled()),
			badgeStyle: boolBadgeStyle(na.Web.IsEnabled()),
			sourceTag:  ctrl.settingSourceTag("nativeAgent.web.enabled"),
			modified:   !na.Web.IsEnabled(),
			keywords:   "network internet search fetch 联网 搜索",
			action: func() {
				next := !na.Web.IsEnabled()
				if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error { c.Web.Enabled = &next; return nil }); err != nil {
					a.Toast("Save failed: " + err.Error())
					return
				}
				a.Toast("Native Web Tools: " + boolBadge(next))
			},
			reset: ctrl.makeResetAction("nativeAgent.web.enabled", "Native Web Tools", func() error {
				return a.persistNativeConfig(func(c *config.NativeAgentConfig) error { c.Web.Enabled = nil; return nil })
			}),
		},
		{
			id:         "nativeAgent.requireCommandPermission",
			category:   "Safety",
			label:      "Require Command Permission",
			detail:     "Confirm shell in auto mode",
			badge:      boolBadge(na.EffectiveRequireCommandPermission()),
			badgeStyle: boolBadgeStyle(na.EffectiveRequireCommandPermission()),
			sourceTag:  ctrl.settingSourceTag("nativeAgent.requireCommandPermission"),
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
			reset: ctrl.makeResetAction("nativeAgent.requireCommandPermission", "Require Command Permission", func() error {
				return a.persistNativeConfig(func(c *config.NativeAgentConfig) error { c.RequireCommandPermission = nil; return nil })
			}),
		},
		{
			id:         "nativeAgent.sensitiveFilePolicy",
			category:   "Safety",
			label:      "Sensitive File Policy",
			detail:     "Policy for .env / keys",
			badge:      sens,
			badgeStyle: "accent",
			sourceTag:  ctrl.settingSourceTag("nativeAgent.sensitiveFilePolicy"),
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
			reset: ctrl.makeResetAction("nativeAgent.sensitiveFilePolicy", "Sensitive File Policy", func() error {
				return a.persistNativeConfig(func(c *config.NativeAgentConfig) error { c.SensitiveFilePolicy = ""; return nil })
			}),
		},
		{
			id:         "nativeAgent.contextWindow",
			category:   "Safety",
			label:      "Context Window Override",
			detail:     "0 = model default",
			badge:      ctxLbl,
			badgeStyle: "accent",
			sourceTag:  ctrl.settingSourceTag("nativeAgent.contextWindow"),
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
			reset: ctrl.makeResetAction("nativeAgent.contextWindow", "Context Window", func() error {
				return a.persistNativeConfig(func(c *config.NativeAgentConfig) error { c.ContextWindow = 0; return nil })
			}),
		},
		{
			id:         "nativeAgent.maxOutputTokens",
			category:   "Safety",
			label:      "Max Output Tokens Override",
			detail:     "0 = model default",
			badge:      outLbl,
			badgeStyle: "accent",
			sourceTag:  ctrl.settingSourceTag("nativeAgent.maxOutputTokens"),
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
			reset: ctrl.makeResetAction("nativeAgent.maxOutputTokens", "Max Output Tokens", func() error {
				return a.persistNativeConfig(func(c *config.NativeAgentConfig) error { c.MaxOutputTokens = 0; return nil })
			}),
		},
		{
			id:         "nativeAgent.maxStepsPerTurn",
			category:   "Safety",
			label:      "Max Steps per Turn",
			detail:     "0 = unlimited",
			badge:      stepLbl,
			badgeStyle: "accent",
			sourceTag:  ctrl.settingSourceTag("nativeAgent.maxStepsPerTurn"),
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
			reset: ctrl.makeResetAction("nativeAgent.maxStepsPerTurn", "Max Steps per Turn", func() error {
				return a.persistNativeConfig(func(c *config.NativeAgentConfig) error { c.MaxStepsPerTurn = 0; return nil })
			}),
		},
		{
			id:         "nativeAgent.maxCostUSDPerTurn",
			category:   "Safety",
			label:      "Max Cost (USD) per Turn",
			detail:     "0 = unlimited",
			badge:      costLbl,
			badgeStyle: "accent",
			sourceTag:  ctrl.settingSourceTag("nativeAgent.maxCostUSDPerTurn"),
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
			reset: ctrl.makeResetAction("nativeAgent.maxCostUSDPerTurn", "Max Cost per Turn", func() error {
				return a.persistNativeConfig(func(c *config.NativeAgentConfig) error { c.MaxCostUSDPerTurn = 0; return nil })
			}),
		},
		{
			id:         "nativeAgent.permissionTimeoutSec",
			category:   "Safety",
			label:      "Permission Prompt Timeout (sec)",
			detail:     "0 = 600s default",
			badge:      timeoutLbl,
			badgeStyle: "accent",
			sourceTag:  ctrl.settingSourceTag("nativeAgent.permissionTimeoutSec"),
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
			reset: ctrl.makeResetAction("nativeAgent.permissionTimeoutSec", "Permission Timeout", func() error {
				return a.persistNativeConfig(func(c *config.NativeAgentConfig) error { c.PermissionTimeoutSec = 0; return nil })
			}),
		},
		{
			id:         "nativeAgent.subagentModel",
			category:   "Safety",
			label:      "Subagent Model Override",
			detail:     "Empty inherits main",
			badge:      subagentLbl,
			badgeStyle: "muted",
			sourceTag:  ctrl.settingSourceTag("nativeAgent.subagentModel"),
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

func (c *settingsController) buildActivityIconsConfigItems() []configItem {
	a := c.a
	cur := fallback(a.cfg.ActivityIcons, "auto")
	opts := []struct{ id, detail string }{
		{"auto", "Auto-detect icons"},
		{"nerd", "Nerd Font glyphs"},
		{"unicode", "Unicode symbols"},
		{"ascii", "7-bit ASCII"},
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
