package tui

import (
	"path/filepath"
	"strings"

	"dodo/internal/config"
	"dodo/internal/core"
)

func (ctrl *settingsController) buildThemeConfigItems(v *configPaneView) []configItem {
	a := ctrl.a
	navGlyph := ctrl.navGlyph()
	activeName := a.activeThemeName()
	presets, visible := ctrl.configThemePresets(v, activeName)
	items := make([]configItem, 0, len(visible)+4)
	for _, pr := range visible {
		preset := pr
		name := preset.Theme.Name
		c := ctrl.themeChoice(preset, activeName)
		items = append(items, configItem{
			id:         "theme.preset." + name,
			category:   "Theme",
			label:      c.label,
			detail:     c.detail,
			badge:      c.badge,
			badgeStyle: c.badgeStyle,
			onHighlight: func() {
				v.themePreviewActive = true
				a.previewThemePresetWithPresets(preset, presets)
			},
			action: func() {
				v.themePreviewActive = false
				c.action()
				v.themePresets = nil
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
			detail:      "Use terminal background",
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
			label:       configPageThemeAutoDark.title(),
			keywords:    "auto mode dark theme",
			detail:      "Auto dark preset",
			badge:       a.cfg.Theme.EffectiveDark() + " " + navGlyph,
			badgeStyle:  "accent",
			onHighlight: restoreOnHighlight,
			action: func() {
				ctrl.enterThemeConfigPage(v, configPageThemeAutoDark, a.cfg.Theme.EffectiveDark())
			},
		},
		configItem{
			id:          "theme.autoLight",
			category:    "Theme",
			label:       configPageThemeAutoLight.title(),
			keywords:    "auto mode light theme",
			detail:      "Auto light preset",
			badge:       a.cfg.Theme.EffectiveLight() + " " + navGlyph,
			badgeStyle:  "accent",
			onHighlight: restoreOnHighlight,
			action: func() {
				ctrl.enterThemeConfigPage(v, configPageThemeAutoLight, a.cfg.Theme.EffectiveLight())
			},
		},
		configItem{
			id:          "theme.overrides",
			category:    "Theme",
			label:       configPageThemeOverrides.title(),
			keywords:    "custom color overrides",
			detail:      "Hex & syntax overrides",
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

func (ctrl *settingsController) buildThemeAutoPairConfigItems(v *configPaneView, isLightSlot bool) []configItem {
	a := ctrl.a
	currentTarget := a.cfg.Theme.EffectiveDark()
	if isLightSlot {
		currentTarget = a.cfg.Theme.EffectiveLight()
	}
	presets, visible := ctrl.configThemePresets(v, currentTarget)
	items := make([]configItem, 0, len(visible)+4)
	for _, pr := range visible {
		preset := pr
		if strings.EqualFold(preset.Theme.Name, "auto") {
			continue
		}
		name := preset.Theme.Name
		c := ctrl.themeChoice(preset, currentTarget)
		items = append(items, configItem{
			id:         "theme.autoPair." + name,
			category:   "Theme",
			label:      c.label,
			detail:     c.detail,
			badge:      c.badge,
			badgeStyle: c.badgeStyle,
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
				ctrl.popConfigPage(v)
			},
		})
	}
	return items
}

func (c *settingsController) buildThemeOverridesConfigItems(v *configPaneView) []configItem {
	a := c.a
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
		det := "#RRGGBB override"
		if !hexOnly {
			ph = "Syntax theme name (empty restores preset)"
			det = "Syntax palette"
		}
		return configItem{
			id:         "theme." + field,
			category:   "Theme",
			label:      label,
			detail:     det,
			badge:      fallback(current, "(preset)"),
			badgeStyle: "accent",
			sourceTag:  c.settingSourceTag("theme." + field),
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
			detail:     "Restore preset colors",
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

func (c *settingsController) secretPermissionItems(v *configPaneView) []configItem {
	a := c.a
	var items []configItem
	if warn, insecure := c.cachedSecretsPermissions(v); insecure {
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
	return items
}

func (c *settingsController) buildAPIKeysConfigItems(v *configPaneView) []configItem {
	a := c.a
	var items []configItem
	for _, info := range c.collectAPIKeyChoices() {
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

func (ctrl *settingsController) allSearchableSettings(v *configPaneView, paneID int) []configItem {
	a := ctrl.a
	ag := a.modalCtrl.activeAgent()
	var all []configItem
	all = append(all, ctrl.buildGeneralConfigItems(v)...)
	all = append(all, ctrl.buildDisplayConfigItems(v)...)
	all = append(all, ctrl.buildSafetyConfigItems(v)...)
	all = append(all, ctrl.buildThemeOverridesConfigItems(v)...)
	all = append(all, ctrl.buildAPIKeysConfigItems(v)...)
	for _, it := range ctrl.buildEndpointsConfigItems(v) {
		if it.id != "provider.empty" {
			all = append(all, it)
		}
	}
	all = append(all, ctrl.buildMCPConfigItems(v)...)
	all = append(all, ctrl.buildSkillsConfigItems(v)...)
	all = append(all, ctrl.buildHooksConfigItems(v)...)
	modeChoices, _ := ctrl.buildModeChoices(ag, true)
	for _, c := range modeChoices {
		all = append(all, c.toConfigItem("Mode"))
	}
	effChoices, _ := ctrl.buildEffortChoices(ag)
	for _, c := range effChoices {
		all = append(all, c.toConfigItem("Effort"))
	}
	themeChoices, _ := ctrl.buildThemeChoices()
	for _, c := range themeChoices {
		all = append(all, c.toConfigItem("Theme"))
	}
	choices, _, _ := ctrl.buildModelChoices(ag)
	all = append(all, choicesToConfigItems(choices, "Model")...)
	return all
}

func (c *settingsController) countModifiedSettings(v *configPaneView) int {
	return c.cachedModifiedCount(v, 0)
}

// paletteSettingItems generates Command Palette quick actions directly from the
// canonical Setting Registry metadata so UI controls and Palette never drift.
func (c *settingsController) paletteSettingItems() []ModalItem {
	a := c.a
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
					c.openConfigPane()
					if desc := a.paneDesc(a.currentPane()); desc.ID > 0 && desc.Kind == core.PaneConfig {
						c.configView(desc.ID).push(configPageFrame{kind: configPageActivityIcons})
					}
				},
			})
		}
	}
	return out
}

func (c *settingsController) cachedSecretsPermissions(v *configPaneView) (string, bool) {
	a := c.a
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

func (c *settingsController) cachedWorkspaceTrustDetail(v *configPaneView, wsRoot string) (trusted, direct bool, parent string) {
	a := c.a
	if wsRoot == "" {
		return false, false, ""
	}
	key := wsRoot + "\x00" + strings.Join(a.cfg.TrustedFolders, "\x00")
	if v != nil && v.trustCacheKey == key {
		return v.trustCached, v.trustDirect, v.trustParent
	}
	trusted, direct, parent = c.workspaceTrustDetail(wsRoot)
	if v != nil {
		v.trustCacheKey = key
		v.trustCached = trusted
		v.trustDirect = direct
		v.trustParent = parent
	}
	return trusted, direct, parent
}

func (c *settingsController) workspaceTrustDetail(wsRoot string) (trusted, direct bool, parent string) {
	a := c.a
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
