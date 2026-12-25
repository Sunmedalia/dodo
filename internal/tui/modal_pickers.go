package tui

import (
	"context"
	"fmt"
	"strings"

	"dodo/internal/config"
	"dodo/internal/core"
	"dodo/internal/daemon"
)

func (ctrl *modalController) openNewTabPicker(anchor *core.Rect) {
	a := ctrl.a
	var anchorCopy *core.Rect
	if anchor != nil {
		c := *anchor
		anchorCopy = &c
	}
	title := "New Tab"
	if anchorCopy == nil {
		title = "New Tab — Choose Pane Type"
	}
	ctrl.openPaneTypePicker(&Modal{
		Title:       title,
		Placeholder: "Select pane type…",
		Hint:        "Click or Enter to open tab · Esc cancels",
		Filterable:  anchorCopy == nil,
		Dropdown:    anchorCopy != nil,
		Anchor:      anchorCopy,
		mouseSelect: true,
	}, func(kind core.PaneKind) {
		a.newWorkspaceTabWithKind(kind)
	}, func(tool launchTool) { a.activateLaunch(tool, "") })
}

func (c *modalController) openSplitPickerModal(axis core.SplitAxis) {
	c.openSplitPicker(axis, nil)
}

func (c *modalController) openSplitDropdown(axis core.SplitAxis, anchor core.Rect) {
	c.openSplitPicker(axis, &anchor)
}

// splitPickerTitlePrefix starts every split picker title; the pane header
// uses it to recognize an open split dropdown and render its pressed button.
const splitPickerTitlePrefix = "Split "

func (c *modalController) openSplitPicker(axis core.SplitAxis, anchor *core.Rect) {
	a := c.a
	dirLbl := "Right"
	if axis == core.SplitVertical {
		dirLbl = "Down"
	}
	title := splitPickerTitlePrefix + dirLbl
	if anchor == nil {
		title = splitPickerTitlePrefix + dirLbl + " — Choose Pane Type"
	}
	c.openPaneTypePicker(&Modal{
		Title:       title,
		Placeholder: "Select pane type…",
		Hint:        "Click or Enter to split · Esc cancels",
		Filterable:  anchor == nil,
		Dropdown:    anchor != nil,
		Anchor:      anchor,
		mouseSelect: true,
	}, func(kind core.PaneKind) {
		wsID, tabID := a.viewScope()
		p, _ := a.layoutPort().SplitActiveIn(wsID, tabID, axis, kind)
		a.settingsCtrl.initConfigPane(p)
		a.SyncFocusWithActivePane()
	}, func(tool launchTool) {
		wsID, tabID := a.viewScope()
		if _, err := a.wsOpsPort().SplitProgramIn(wsID, tabID, axis, tool.path, tool.label); err != nil {
			a.Toast("Could not open " + tool.label + ": " + err.Error())
			return
		}
		a.SyncFocusWithActivePane()
	})
}

func (ctrl *modalController) openNewWorkspaceModal() {
	a := ctrl.a
	ctrl.openModal(&Modal{
		Title:       "New Workspace",
		Placeholder: "Choose isolation mode" + a.ellipsis(),
		Hint:        "Git Worktree isolates branch, files, terminal cwd & diff review",
		Filterable:  true,
		mouseSelect: true,
		Items: []ModalItem{
			{
				Label:  "New Git Worktree Workspace",
				Detail: "Create an isolated branch & directory under .worktrees/",
				Badge:  "Recommended",
				Action: func() {
					ctrl.openModal(&Modal{
						Title:       "Create Git Worktree",
						Placeholder: "Branch / workspace name (e.g. fix-auth)…",
						Hint:        "Enter creates worktree & opens Agent · Esc cancels",
						OnSubmit: func(name string) {
							name = strings.TrimSpace(name)
							if name == "" {
								return
							}
							originClientID := a.activeClientID
							independent := a.viewOverride || a.isIndependentMultiClient()
							a.spawnBG(func(bgCtx context.Context) {
								ws, _, err := a.wsOpsPort().CreateWorktreeWorkspaceIn(bgCtx, name, "", core.PaneAgent, !independent)
								if bgCtx.Err() != nil {
									return
								}
								a.Post(func() {
									apply := func() {
										if err != nil {
											a.Toast("Worktree error: " + err.Error())
											return
										}
										desc := a.workspaceDesc(ws)
										if a.viewOverride && desc.ID > 0 {
											a.switchWorkspaceByID(desc.ID)
										} else {
											a.SyncFocusWithActivePane()
										}
										toastMsg := "Created worktree: " + desc.Branch
										if desc.SetupMessage != "" {
											toastMsg += " · " + desc.SetupMessage
										}
										a.Toast(toastMsg)
									}
									if independent && a.mirror != nil && originClientID != 0 {
										if c := a.mirror.find(originClientID); c != nil {
											a.withClientView(c, apply)
											a.syncVisibleViewsToManager()
											return
										}
									}
									apply()
								})
							})
						},
					})
				},
			},
			{
				Label:  "New Shared Workspace",
				Detail: "Share the current repository root with a fresh Agent & Terminal",
				Action: func() {
					ws, _ := a.wsOpsPort().CreateSharedWorkspaceIn("", core.PaneAgent, !a.viewOverride)
					desc := a.workspaceDesc(ws)
					if a.viewOverride && desc.ID > 0 {
						a.switchWorkspaceByID(desc.ID)
					} else {
						a.SyncFocusWithActivePane()
					}
					a.Toast("Created workspace: " + desc.Title)
				},
			},
		},
	})
}

func (c *modalController) openModelPickerModal() {
	c.openModelPicker(nil)
}

func (c *modalController) openModelDropdown(anchor core.Rect) {
	c.openModelPicker(&anchor)
}

func (ctrl *modalController) openModelPicker(anchor *core.Rect) {
	a := ctrl.a
	if len(a.cfg.NativeAgent.Providers) == 0 {
		a.settingsCtrl.openNewProviderConfigPane()
		return
	}
	ag := ctrl.activeAgent()
	choices, selected, activePID := a.settingsCtrl.buildModelChoices(ag)
	items := make([]ModalItem, 0, len(choices)+3)
	for _, c := range choices {
		items = append(items, c.toModalItem())
	}
	var anchorCopy *core.Rect
	if anchor != nil {
		c := *anchor
		anchorCopy = &c
	}
	enabledProviders := ctrl.enabledProviderIDs()
	if len(enabledProviders) > 0 {
		targetPID := activePID
		if targetPID == "" {
			targetPID = enabledProviders[0]
		}
		items = append(items, ModalItem{
			Label:  "+ Add Model…",
			Detail: "Fetch /models or enter an ID",
			Badge:  "Add",
			Action: func() {
				if len(enabledProviders) == 1 {
					a.settingsCtrl.openAddModelConfigPane(enabledProviders[0])
					return
				}
				ctrl.openAddModelProviderPicker(targetPID)
			},
		})
	}
	items = append(items,
		ModalItem{
			Label:  "+ Add Provider…",
			Detail: "Set protocol, endpoint and credentials",
			Badge:  "New",
			Action: a.settingsCtrl.openNewProviderConfigPane,
		},
		ModalItem{
			Label:  "Manage Models & Providers…",
			Detail: "Open Settings → Providers",
			Badge:  "Settings",
			Action: a.settingsCtrl.openModelsConfigPane,
		},
	)
	title := "Select Model"
	if anchorCopy != nil {
		title = "Model"
	}
	hint := "* Current model · Enter switches & saves to config.json"
	if len(choices) == 0 {
		hint = "No models configured yet · Add a Provider and Model to start"
	}
	ctrl.openModal(&Modal{
		Title:       title,
		Placeholder: "Search models…",
		Hint:        hint,
		Filterable:  true,
		Dropdown:    anchorCopy != nil,
		Anchor:      anchorCopy,
		mouseSelect: true,
		Selected:    selected,
		Items:       items,
	})
}

func (c *modalController) openAPIKeyModal() {
	a := c.a
	infos := a.settingsCtrl.collectAPIKeyChoices()
	items := make([]ModalItem, 0, len(infos)+1)
	for _, info := range infos {
		pID := info.providerID
		items = append(items, ModalItem{
			Label:  pID,
			Detail: info.detail,
			Badge:  info.badge,
			Action: func() {
				c.openModal(&Modal{
					Title:       "Set API Key for " + pID,
					Placeholder: "Paste API key (empty clears saved key)…",
					Hint:        "Saved securely to 0600 secret store & hot-applied · Esc cancels",
					Secret:      true,
					OnSubmit: func(key string) {
						key = strings.TrimSpace(key)
						if err := a.persistAgentSecrets(func(secrets map[string]string) error {
							if key == "" {
								delete(secrets, pID)
							} else {
								secrets[pID] = key
							}
							return nil
						}); err != nil {
							a.Toast("Save key failed: " + err.Error())
							return
						}
						if key == "" {
							a.Toast("Cleared saved API key for " + pID)
						} else {
							a.Toast("Saved API key for " + pID + " (applied live)")
						}
					},
				})
			},
		})
	}
	items = append(items, ModalItem{
		Label:  "+ Add Provider…",
		Detail: "Set protocol, endpoint and credentials",
		Badge:  "New",
		Action: a.settingsCtrl.openNewProviderConfigPane,
	})
	c.openModal(&Modal{
		Title:       "Configure Provider API Key",
		Placeholder: "Select provider…",
		Filterable:  true,
		mouseSelect: true,
		Items:       items,
	})
}

func (ctrl *modalController) openThemePickerModal() {
	a := ctrl.a
	active := a.activeThemeName()
	presets := config.AllThemePresets(a.cfg.FilePath)
	choices := selectableThemes(presets, active)
	committed := false
	selected := 0
	byKey := make(map[string]config.ThemePreset, len(choices))
	items := make([]ModalItem, 0, len(choices))
	for i, p := range choices {
		name := p.Theme.Name
		byKey[strings.ToLower(name)] = p
		c := a.settingsCtrl.themeChoice(p, active)
		if c.active {
			selected = i
		}
		item := c.toModalItem()
		item.Active, item.Value = c.active, name
		item.Action = func() { committed = true; c.action() }
		items = append(items, item)
	}
	ctrl.openModal(&Modal{
		Title:       "Switch Theme",
		Placeholder: "Search themes and modes…",
		Hint:        "↑/↓ live preview · * active · Enter save · Esc restore",
		Filterable:  true,
		mouseSelect: true,
		Selected:    selected,
		Items:       items,
		OnHighlight: func(it ModalItem, idx int) {
			if idx < 0 || it.Value == "" {
				a.restoreThemePreview()
				return
			}
			if pr, ok := byKey[strings.ToLower(it.Value)]; ok {
				a.previewThemePresetWithPresets(pr, presets)
			}
		},
		OnCancel: func() {
			if !committed {
				a.restoreThemePreview()
			}
		},
	})
}

func (c *modalController) paletteScriptItems() []ModalItem {
	a := c.a
	wsID := a.currentView().WSID
	if wsID <= 0 {
		return nil
	}
	wsRef := core.WorkspaceRef(wsID)
	res, err := a.wsOpsPort().ListProjectScripts(wsRef, false)
	if err != nil || len(res.Scripts) == 0 {
		return nil
	}
	out := make([]ModalItem, 0, len(res.Scripts))
	for _, sc := range res.Scripts {
		sc := sc
		detail := sc.Cmd
		if sc.Description != "" && sc.Description != sc.Cmd {
			detail = sc.Description + " · " + sc.Cmd
		}
		out = append(out, ModalItem{
			Label:  "Script: " + sc.Name,
			Detail: detail,
			Badge:  sc.Mode,
			Value:  "script:" + sc.Name,
			Action: func() {
				c.runProjectScriptInTUI(wsRef, sc, false)
			},
		})
	}
	return out
}

func (c *modalController) openProjectScriptsModal() {
	a := c.a
	wsID := a.currentView().WSID
	if wsID <= 0 {
		a.Toast("No active workspace")
		return
	}
	wsRef := core.WorkspaceRef(wsID)
	res, err := a.wsOpsPort().ListProjectScripts(wsRef, true)
	if err != nil {
		a.Toast("Scripts error: " + err.Error())
		return
	}
	if len(res.Scripts) == 0 {
		a.Toast("No project scripts found (define \"scripts\" in .dodo/config.jsonc or add package.json / Makefile)")
		return
	}
	items := make([]ModalItem, 0, len(res.Scripts))
	for _, sc := range res.Scripts {
		sc := sc
		detail := sc.Cmd
		if sc.CWD != "" {
			detail += " (cwd: " + sc.CWD + ")"
		}
		badge := sc.Source
		if sc.Mode != "" {
			badge = sc.Source + " · " + sc.Mode
		}
		if !sc.Trusted {
			badge += " · untrusted"
		}
		items = append(items, ModalItem{
			Label:  sc.Name,
			Detail: detail,
			Badge:  badge,
			Value:  sc.Name,
			Action: func() {
				if !sc.Trusted {
					c.openConfirmModal(
						fmt.Sprintf("Run script %q?", sc.Name),
						fmt.Sprintf("Workspace is not trusted. Run %q (%s)?", sc.Cmd, sc.Source),
						"Run once",
						func() { c.runProjectScriptInTUI(wsRef, sc, true) },
					)
					return
				}
				c.runProjectScriptInTUI(wsRef, sc, false)
			},
		})
	}
	c.openModal(&Modal{
		Title:       "Project Scripts",
		Placeholder: "Filter scripts…",
		Hint:        "Enter runs in managed terminal / popup · config scripts override discovered scripts",
		Filterable:  true,
		mouseSelect: true,
		Items:       items,
	})
}

func (c *modalController) runProjectScriptInTUI(wsRef string, sc daemon.MuxScriptInfo, allowUntrusted bool) {
	a := c.a
	allowDisc := true
	resp, err := a.wsOpsPort().RunProjectScript(context.Background(), daemon.MuxRunScriptRequest{
		Workspace:         wsRef,
		Name:              sc.Name,
		InPane:            true,
		AllowDiscovered:   &allowDisc,
		AllowUntrustedRun: allowUntrusted,
	})
	if err != nil {
		a.Toast("Script error: " + err.Error())
		return
	}
	a.SyncFocusWithActivePane()
	if resp.Popup {
		a.Toast("Running script " + sc.Name + " in popup")
	} else if resp.Reused && sc.Mode == config.ScriptModeService {
		a.Toast("Focused service script " + sc.Name + " (" + resp.PaneRef + ")")
	} else {
		a.Toast("Running script " + sc.Name + " in " + resp.PaneRef)
	}
}
