package tui

import (
	"context"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"dodo/internal/config"
	"dodo/internal/core"
	"dodo/internal/group"
)

func (ctrl *modalController) openGroupAddMemberModal(groupID string) {
	a := ctrl.a
	mp := a.groupMemberPort()
	if mp == nil || strings.TrimSpace(groupID) == "" {
		return
	}
	m := &Modal{mouseSelect: true,
		Title:       "Add Agent to Group",
		Filterable:  true,
		Loading:     true,
		Wide:        true,
		Placeholder: "Search running panes or recognized agents…",
		Hint:        "Enter configure & add   Esc cancel",
	}
	ctrl.openModal(m)
	post := ctrl.groupModalPost()
	a.spawnBG(func(ctx context.Context) {
		cands, err := mp.ListGroupCandidates(groupID)
		post(func() {
			if a.modal != m {
				return
			}
			m.Loading = false
			if err != nil {
				m.BodyLines = []string{err.Error()}
				return
			}
			var items []ModalItem
			for _, c := range cands {
				cand := c
				label := cand.DisplayName
				detailParts := []string{}
				badge := ""
				switch cand.Kind {
				case "running_pane":
					label = fmt.Sprintf("Attach · %s", cand.DisplayName)
					detailParts = append(detailParts, cand.PaneRef, cand.WorkspaceTitle)
					if cand.State != "" {
						detailParts = append(detailParts, cand.State)
					}
					badge = "attach"
				case "native":
					label = "Launch · Dodo (Built-in)"
					detailParts = append(detailParts, "native agent")
					badge = "hooked"
				case "installed_cli":
					label = fmt.Sprintf("Launch · %s", cand.DisplayName)
					detailParts = append(detailParts, cand.AgentID)
					if cand.Hooked {
						badge = "hooked"
					} else if cand.SupportsHook {
						badge = "unhooked"
					} else {
						badge = "pty"
					}
				}
				if cand.Unavailable != "" {
					badge = "unavailable"
					detailParts = append([]string{cand.Unavailable}, detailParts...)
				}
				if cand.AlreadyInGroup != "" {
					detailParts = append(detailParts, "joined as @"+cand.AlreadyInGroup)
				}
				items = append(items, ModalItem{
					Label:  label,
					Detail: strings.Join(detailParts, a.dotSep()),
					Badge:  badge,
					Value:  cand.AgentID + " " + cand.DisplayName + " " + cand.PaneRef,
					Action: func() {
						if cand.Unavailable != "" {
							a.Toast(cand.Unavailable)
							return
						}
						ctrl.openGroupAddMemberForm(groupID, cand)
					},
				})
			}
			if len(items) == 0 {
				m.BodyLines = []string{"No running agent panes or installed CLI agents detected."}
			}
			m.Items = items
			m.refilter()
		})
	})
}

func (c *modalController) openGroupAddMemberForm(groupID string, cand group.AgentCandidate) {
	a := c.a
	fields := []FormField{
		newTextField("alias", "Alias (@handle)", "e.g. claude, reviewer", cand.SuggestedAlias, true),
		newTextField("role", "Role (optional)", "e.g. Security reviewer, Test writer", "", false),
	}
	if cand.Kind != "running_pane" {
		model, efforts := core.GroupLaunchOptions(cand.AgentID)
		if cand.AgentID == config.NativeAgentID {
			options := []string{"Default"}
			for _, m := range a.cfg.NativeAgent.EffectiveModels() {
				if provider, ok := a.cfg.NativeAgent.EffectiveProviderConfig(m.Provider); ok && !provider.Disabled && !m.Disabled {
					options = append(options, m.Provider+"/"+m.ID)
				}
			}
			fields = append(fields, newSelectField("model", "Model", options, 0))
		} else if model {
			fields = append(fields, newTextField("model", "Model", "CLI default (or enter model ID)", "", false))
		}
		if len(efforts) > 0 {
			fields = append(fields, newSelectField("effort", "Reasoning effort", append([]string{"Default"}, efforts...), 0))
		}
		fields = append(fields, newSelectField("worktree", "Workspace", []string{"Shared workspace", "New Git worktree"}, 0))
		if modes := config.GroupPrivilegeModes(cand.AgentID); len(modes) > 0 {
			fields = append(fields, groupPrivilegeField(modes, modes[0]))
		}
		fields = append(fields, newToggleField("hidden", "Keep pane hidden (background)", true))
	}
	fields = append(fields, newToggleField("history", "Send chat history", true), newToggleField("admin", "Group admin (can dispatch tasks & @all)", false))
	fm := &FormModal{
		Title:       "Add " + cand.DisplayName,
		Subtitle:    "Click or press Enter to choose   Tab next   Ctrl+S add",
		SubmitLabel: "Add Member",
		Fields:      fields,
		OnSubmit: func(values map[string]string, bools map[string]bool) error {
			alias := group.NormalizeAlias(values["alias"])
			if !group.ValidAlias(alias) {
				return fmt.Errorf("invalid alias %q", values["alias"])
			}
			req := group.AddMemberRequest{
				Group:           groupID,
				Alias:           alias,
				Role:            strings.TrimSpace(values["role"]),
				Admin:           bools["admin"],
				SkipHistory:     !bools["history"],
				AutoSuffixAlias: true,
			}
			if cand.Kind == "running_pane" {
				req.Source = group.SourceAttached
				req.Pane = cand.PaneUID
			} else {
				req.Source = group.SourceSpawned
				req.AgentID = cand.AgentID
				req.PrivilegeMode = values["privilegeMode"]
				model := strings.TrimSpace(values["model"])
				if cand.AgentID == config.NativeAgentID {
					if model != "" && model != "Default" {
						req.ProviderOverride, req.ModelOverride, _ = strings.Cut(model, "/")
					}
				} else {
					req.ModelOverride = model
				}
				if values["effort"] != "Default" {
					req.ReasoningEffort = values["effort"]
				}
				if values["worktree"] == "New Git worktree" {
					req.WorktreeMode = group.WorktreeIsolated
				} else {
					req.WorktreeMode = group.WorktreeShared
				}
				hidden := bools["hidden"]
				req.ManagedHidden = &hidden
			}
			mp := a.groupMemberPort()
			if mp == nil {
				return errGroupUnavailable
			}
			post := c.groupModalPost()
			a.Toast("Adding @" + alias + "…")
			a.spawnBG(func(ctx context.Context) {
				mem, err := mp.AddGroupMember(ctx, req)
				post(func() {
					if err != nil {
						a.Toast("Add failed: " + err.Error())
						return
					}
					a.groupList = sidebarGroupList{}
					msg := fmt.Sprintf("Added @%s (%s)", mem.Alias, mem.AgentID)
					if mem.LaunchWarning != "" {
						msg += " · " + mem.LaunchWarning
					}
					a.Toast(msg)
				})
			})
			return nil
		},
	}
	for i := range fm.Fields {
		f := &fm.Fields[i]
		f.picker = f.Kind == FormFieldSelect || f.Key == "model"
		if f.Key == "model" && f.Kind == FormFieldText {
			f.Options = []string{""}
		}
	}
	if cand.Kind == "running_pane" {
		fm.Subtitle = "Attach to the running session with its current settings"
	}
	a.gitCtrl.openFormModal(fm)
	if cand.Kind == "installed_cli" && filepath.IsAbs(cand.BinaryPath) {
		a.groupCtrl.loadGroupModels(fm, cand)
	}
}

func (c *modalController) toggleShowArchivedGroups() {
	a := c.a
	a.groupCtrl.showArchived = !a.groupCtrl.showArchived
	a.groupList = sidebarGroupList{}
	if a.groupCtrl.showArchived {
		a.Toast("Showing archived groups")
	} else {
		a.Toast("Hiding archived groups")
	}
}

func (c *modalController) confirmArchiveGroup(groupID, groupName string) {
	a := c.a
	if a.groupMessagingPort() == nil {
		a.Toast(errGroupUnavailable.Error())
		return
	}
	label := groupName
	if label == "" {
		label = groupID
	}
	if !strings.HasPrefix(label, "#") {
		label = "#" + label
	}
	c.openConfirmModal(
		"Archive "+label+"?",
		"Active dispatches will be cancelled. History and members are preserved and can be restored anytime.",
		"Archive",
		func() {
			g, err := a.groupMessagingPort().ArchiveGroup(groupID)
			if err != nil {
				a.Toast("Archive failed: " + err.Error())
				return
			}
			a.groupList = sidebarGroupList{}
			a.Toast("Archived #" + g.Name)
		},
	)
}

func (c *modalController) unarchiveGroup(groupID string) {
	a := c.a
	if a.groupMessagingPort() == nil {
		a.Toast(errGroupUnavailable.Error())
		return
	}
	g, err := a.groupMessagingPort().UnarchiveGroup(groupID)
	if err != nil {
		a.Toast("Unarchive failed: " + err.Error())
		return
	}
	a.groupList = sidebarGroupList{}
	a.Toast("Unarchived #" + g.Name)
}

func (c *modalController) openGroupTopicModal(groupID, groupName string) {
	a := c.a
	if a.groupMessagingPort() == nil {
		a.Toast(errGroupUnavailable.Error())
		return
	}
	gp, err := requireGroupQueryPort(a.groupQueryPort())
	if err != nil {
		a.Toast(err.Error())
		return
	}
	g, err := gp.GetGroup(groupID)
	if err != nil {
		a.Toast(err.Error())
		return
	}
	label := groupName
	if label == "" {
		label = "#" + g.Name
	}
	m := &Modal{
		Title:       "Edit Topic · " + label,
		Input:       g.Topic,
		Placeholder: "Group topic (empty clears topic)…",
		Hint:        "Enter saves · ←/→ edit existing · Esc cancels",
		OnSubmit: func(topic string) {
			updated, err := a.groupMessagingPort().UpdateGroupTopic(groupID, strings.TrimSpace(topic))
			if err != nil {
				a.Toast("Topic update failed: " + err.Error())
				return
			}
			a.groupList = sidebarGroupList{}
			a.Toast("Updated topic for #" + updated.Name)
		},
	}
	m.textInput.SetValueSelected(g.Topic)
	c.openModal(m)
}

func (c *modalController) confirmDeleteGroup(groupID, groupName string) {
	a := c.a
	if a.groupMessagingPort() == nil {
		a.Toast(errGroupUnavailable.Error())
		return
	}
	label := groupName
	if label == "" {
		label = groupID
	}
	if !strings.HasPrefix(label, "#") {
		label = "#" + label
	}
	c.openConfirmModal(
		"Delete "+label+"?",
		"Stop dispatches, close group-created agents and permanently delete history. Attached panes stay open.",
		"Delete group",
		func() {
			g, err := a.groupMessagingPort().DeleteGroup(groupID)
			if err != nil {
				a.Toast("Delete failed: " + err.Error())
				return
			}
			a.groupList = sidebarGroupList{}
			a.Toast("Deleted #" + g.Name)
		},
	)
}

func (ctrl *modalController) openGroupSidebarMenuAt(anchor *core.Rect, groupID, groupName string, archived bool) {
	a := ctrl.a
	items := []ModalItem{
		{Label: "Open group", Action: func() { a.groupCtrl.openGroupPaneWithID(groupID) }},
		{Label: "Manage members…", Action: func() { a.groupCtrl.openGroupMembers(groupID) }},
		{Label: "Edit topic…", Action: func() { ctrl.openGroupTopicModal(groupID, groupName) }},
		{Label: "Group policy…", Action: func() { ctrl.openGroupPolicyModal(groupID) }},
	}
	if archived {
		items = append(items, ModalItem{
			Label:  "Unarchive group",
			Detail: "Restore to active list",
			Action: func() { ctrl.unarchiveGroup(groupID) },
		})
	} else {
		items = append(items,
			ModalItem{
				Label:  "Wake offline members",
				Detail: "Reopen all offline member panes in background",
				Action: func() { a.groupCtrl.wakeGroupMembers(groupID, nil) },
			},
			ModalItem{
				Label:  "Hide all member panes",
				Detail: "Keep visible member sessions running in background",
				Action: func() { a.groupCtrl.hideGroupMembers(groupID, nil) },
			},
			ModalItem{Label: "Clear chat history…", warning: true, Action: func() { a.groupCtrl.confirmClearGroup(groupID) }},
			ModalItem{
				Label:  "Archive group…",
				Detail: "Cancel active dispatches and hide from active list",
				Action: func() { ctrl.confirmArchiveGroup(groupID, groupName) },
			},
		)
	}
	toggleLbl := "Show archived groups"
	if a.groupCtrl.showArchived {
		toggleLbl = "Hide archived groups"
	}
	items = append(items,
		ModalItem{
			Label:  toggleLbl,
			Action: func() { ctrl.toggleShowArchivedGroups() },
		},
		ModalItem{
			Label:   "Delete group…",
			warning: true,
			Detail:  "Permanently delete this group and its history",
			Action:  func() { ctrl.confirmDeleteGroup(groupID, groupName) },
		},
	)
	var anchorCopy *core.Rect
	if anchor != nil {
		c := *anchor
		anchorCopy = &c
	}
	ctrl.openModal(&Modal{
		mouseSelect: true,
		Title:       groupName,
		Dropdown:    anchorCopy != nil,
		Anchor:      anchorCopy,
		Items:       items,
		Hint:        "Enter select   Esc cancel",
	})
}

func (c *modalController) openGroupPresetsModal(paneID int) {
	a := c.a
	if a.groupQueryPort() == nil {
		a.Toast(errGroupUnavailable.Error())
		return
	}
	presets := a.groupQueryPort().ListGroupPresets()
	items := make([]ModalItem, 0, len(presets))
	for _, pr := range presets {
		p := pr
		members := make([]string, 0, len(p.Members))
		for _, m := range p.Members {
			lbl := m.Alias
			if lbl == "" {
				lbl = m.Agent
			}
			members = append(members, "@"+lbl)
		}
		detail := p.Description
		if detail == "" {
			detail = p.Topic
		}
		if len(members) > 0 {
			if detail != "" {
				detail += a.dotSep()
			}
			detail += strings.Join(members, ", ")
		}
		badge := p.Source
		if badge == "" {
			badge = "builtin"
		}
		items = append(items, ModalItem{
			Label:  p.ID,
			Detail: detail,
			Badge:  badge,
			Value:  p.ID + " " + detail,
			Action: func() { c.openGroupCreateModalWithPreset(paneID, p.ID) },
		})
	}
	m := &Modal{
		mouseSelect: true,
		Wide:        true,
		Title:       "Group Presets",
		Filterable:  true,
		Items:       items,
		Placeholder: "Choose a preset to create a group…",
		Hint:        "Enter create from preset   Esc cancel",
	}
	if len(items) == 0 {
		m.BodyLines = []string{"No group presets available."}
	}
	c.openModal(m)
}

func (c *modalController) openGroupSwitcherModal(paneID int) {
	a := c.a
	if a.groupQueryPort() == nil {
		a.Toast(errGroupUnavailable.Error())
		return
	}
	groups, err := a.groupQueryPort().ListGroupsWithOptions(a.groupCtrl.showArchived)
	if err != nil {
		a.Toast("Failed to list groups: " + err.Error())
		return
	}
	items := make([]ModalItem, 0, len(groups)+3)
	items = append(items,
		ModalItem{
			Label:  "+ New Group…",
			Detail: "Create a new multi-agent channel (optional preset)",
			Action: func() { c.openGroupCreateModal(paneID) },
		},
		ModalItem{
			Label:  "Presets…",
			Detail: "Create a group from a built-in or configured preset",
			Action: func() { c.openGroupPresetsModal(paneID) },
		},
	)
	toggleLabel := "Show archived groups"
	if a.groupCtrl.showArchived {
		toggleLabel = "Hide archived groups"
	}
	items = append(items, ModalItem{
		Label: toggleLabel,
		Action: func() {
			c.toggleShowArchivedGroups()
			c.openGroupSwitcherModal(paneID)
		},
	})
	for _, grp := range groups {
		g := grp
		badge := fmt.Sprintf("%d members", g.MemberCount)
		if g.Archived {
			badge = "archived"
		} else if g.LoopGuard.Paused {
			badge = "paused"
		}
		var buttons []modalButton
		if g.Archived {
			buttons = append(buttons, modalButton{
				label: "Unarchive",
				action: func() {
					c.unarchiveGroup(g.ID)
					c.openGroupSwitcherModal(paneID)
				},
			})
		} else {
			buttons = append(buttons, modalButton{
				label:  "Archive",
				action: func() { c.confirmArchiveGroup(g.ID, g.Name) },
			})
		}
		items = append(items, ModalItem{
			Label:   "#" + g.Name,
			Detail:  g.Topic,
			Badge:   badge,
			buttons: buttons,
			Value:   g.Name + " " + g.Topic,
			Action: func() {
				a.groupCtrl.openGroupPaneWithID(g.ID)
			},
		})
	}
	c.openModal(&Modal{mouseSelect: true,
		Wide:        true,
		Title:       "Agent Groups",
		Filterable:  true,
		Items:       items,
		Placeholder: "Switch group, use a preset, or archive…",
		Hint:        "Enter open   Esc cancel",
	})
}

func (c *modalController) openGroupCreateModal(paneID int) {
	c.openGroupCreateModalWithPreset(paneID, "")
}

func (c *modalController) openGroupCreateModalWithPreset(paneID int, initialPreset string) {
	a := c.a
	if a.groupMessagingPort() == nil {
		a.Toast(errGroupUnavailable.Error())
		return
	}
	var presets []group.PresetInfo
	if query := a.groupQueryPort(); query != nil {
		presets = query.ListGroupPresets()
	}
	presetOpts := make([]string, 0, len(presets)+1)
	presetOpts = append(presetOpts, "None (custom)")
	presetByID := make(map[string]group.PresetInfo, len(presets))
	presetIdx := 0
	for _, p := range presets {
		presetByID[p.ID] = p
		presetOpts = append(presetOpts, p.ID)
		if initialPreset != "" && strings.EqualFold(p.ID, initialPreset) {
			presetIdx = len(presetOpts) - 1
		}
	}

	initTopic := ""
	initHops := "3"
	initModeIdx := 0
	if presetIdx > 0 {
		if p, ok := presetByID[presetOpts[presetIdx]]; ok {
			initTopic = p.Topic
			if p.Policy != nil {
				if p.Policy.MaxAgentHops != nil {
					initHops = strconv.Itoa(*p.Policy.MaxAgentHops)
				}
				if p.Policy.DispatchMode != nil {
					switch strings.ToLower(strings.TrimSpace(*p.Policy.DispatchMode)) {
					case group.DispatchModeSequential:
						initModeIdx = 1
					case group.DispatchModeIndependent:
						initModeIdx = 2
					}
				}
			}
		}
	}

	fm := &FormModal{
		Title:       "Create Agent Group",
		SubmitLabel: "Create",
		Fields: []FormField{
			newTextField("name", "Group Name", "e.g. auth-review", "", true),
			newSelectField("preset", "Preset", presetOpts, presetIdx),
			newTextField("topic", "Topic (optional)", "e.g. Review token middleware", initTopic, false),
			newTextField("hops", "Max Agent Hops", "3", initHops, false),
			newSelectField("mode", "Dispatch Mode", []string{"parallel", "sequential", "independent"}, initModeIdx),
		},
		OnSubmit: func(values map[string]string, _ map[string]bool) error {
			presetID := strings.TrimSpace(values["preset"])
			if presetID == "None (custom)" {
				presetID = ""
			}
			pol := group.DefaultPolicy()
			rawHops := strings.TrimSpace(values["hops"])
			if rawHops != "" {
				n, err := strconv.Atoi(rawHops)
				if err != nil || n < 0 || n > group.MaxAllowedHops {
					return fmt.Errorf("max agent hops must be an integer between 0 and %d", group.MaxAllowedHops)
				}
				pol.MaxAgentHops = n
			}
			pol.DispatchMode = values["mode"]

			if presetID != "" {
				name := strings.TrimSpace(values["name"])
				if !group.ValidGroupName(name) {
					return fmt.Errorf("invalid group name %q (use letters, digits, '.', '_', '-')", values["name"])
				}
				topic := values["topic"]
				patch := group.PolicyPatch{
					MaxAgentHops: &pol.MaxAgentHops,
					DispatchMode: &pol.DispatchMode,
				}
				post := c.groupModalPost()
				a.Toast("Creating group from preset " + presetID + "…")
				a.spawnBG(func(ctx context.Context) {
					res, err := a.groupMessagingPort().CreateGroupFromPreset(ctx, name, topic, presetID, 0, nil, &patch)
					post(func() {
						if err != nil {
							a.Toast("Create failed: " + err.Error())
							return
						}
						a.groupList = sidebarGroupList{}
						a.groupCtrl.openGroupPaneWithID(res.Group.ID)
						if len(res.Skipped) > 0 {
							a.Toast(fmt.Sprintf("Created #%s (%d added, %d skipped)", res.Group.Name, len(res.Added), len(res.Skipped)))
						} else {
							a.Toast(fmt.Sprintf("Created #%s (%d member(s))", res.Group.Name, len(res.Added)))
						}
					})
				})
				return nil
			}

			gp, err := requireGroupMessagingPort(a.groupMessagingPort())
			if err != nil {
				return err
			}
			g, err := gp.CreateGroup(values["name"], values["topic"], 0, pol)
			if err != nil {
				return err
			}
			a.groupList = sidebarGroupList{}
			a.groupCtrl.openGroupPaneWithID(g.ID)
			a.Toast("Created #" + g.Name)
			return nil
		},
	}
	for i := range fm.Fields {
		if fm.Fields[i].Kind == FormFieldSelect {
			fm.Fields[i].picker = true
		}
	}
	fm.onChange = func(changed *FormField) {
		if changed.Key != "preset" {
			return
		}
		p, hasPreset := presetByID[changed.TextValue()]
		for i := range fm.Fields {
			f := &fm.Fields[i]
			switch f.Key {
			case "topic":
				topic := ""
				if hasPreset {
					topic = p.Topic
				}
				f.input.SetValue(topic)
			case "hops":
				hops := strconv.Itoa(group.DefaultMaxHops)
				if hasPreset && p.Policy != nil && p.Policy.MaxAgentHops != nil {
					hops = strconv.Itoa(*p.Policy.MaxAgentHops)
				}
				f.input.SetValue(hops)
			case "mode":
				idx := 0
				if hasPreset && p.Policy != nil && p.Policy.DispatchMode != nil {
					switch strings.ToLower(strings.TrimSpace(*p.Policy.DispatchMode)) {
					case group.DispatchModeParallel:
						idx = 0
					case group.DispatchModeSequential:
						idx = 1
					case group.DispatchModeIndependent:
						idx = 2
					}
				}
				f.SelectIdx = idx
			}
		}
	}
	a.gitCtrl.openFormModal(fm)
}
