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
	o "dodo/internal/orchestration"
	"github.com/gdamore/tcell/v3"
)

func (a *App) openGroupAddMemberModal(groupID string) {
	if a.mgr == nil || strings.TrimSpace(groupID) == "" {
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
	a.openModal(m)
	post := a.groupModalPost()
	a.spawnBG(func(ctx context.Context) {
		cands, err := a.mgr.ListGroupCandidates(groupID)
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
						a.openGroupAddMemberForm(groupID, cand)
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

func (a *App) openGroupAddMemberForm(groupID string, cand group.AgentCandidate) {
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
			post := a.groupModalPost()
			a.Toast("Adding @" + alias + "…")
			a.spawnBG(func(ctx context.Context) {
				mem, err := a.mgr.AddGroupMember(ctx, req)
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
	a.openFormModal(fm)
	if cand.Kind == "installed_cli" && filepath.IsAbs(cand.BinaryPath) {
		a.loadGroupModels(fm, cand)
	}
}

func (a *App) toggleShowArchivedGroups() {
	a.showArchivedGroups = !a.showArchivedGroups
	a.groupList = sidebarGroupList{}
	if a.showArchivedGroups {
		a.Toast("Showing archived groups")
	} else {
		a.Toast("Hiding archived groups")
	}
}

func (a *App) confirmArchiveGroup(groupID, groupName string) {
	label := groupName
	if label == "" {
		label = groupID
	}
	if !strings.HasPrefix(label, "#") {
		label = "#" + label
	}
	a.openConfirmModal(
		"Archive "+label+"?",
		"Active dispatches will be cancelled. History and members are preserved and can be restored anytime.",
		"Archive",
		func() {
			g, err := a.mgr.ArchiveGroup(groupID)
			if err != nil {
				a.Toast("Archive failed: " + err.Error())
				return
			}
			a.groupList = sidebarGroupList{}
			a.Toast("Archived #" + g.Name)
		},
	)
}

func (a *App) unarchiveGroup(groupID string) {
	g, err := a.mgr.UnarchiveGroup(groupID)
	if err != nil {
		a.Toast("Unarchive failed: " + err.Error())
		return
	}
	a.groupList = sidebarGroupList{}
	a.Toast("Unarchived #" + g.Name)
}

func (a *App) openGroupTopicModal(groupID, groupName string) {
	eng, err := a.mgr.GroupEngine()
	if err != nil {
		a.Toast(err.Error())
		return
	}
	g, err := eng.Store().GetGroup(groupID)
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
			updated, err := eng.Store().UpdateGroupTopic(groupID, strings.TrimSpace(topic))
			if err != nil {
				a.Toast("Topic update failed: " + err.Error())
				return
			}
			a.groupList = sidebarGroupList{}
			a.Toast("Updated topic for #" + updated.Name)
		},
	}
	m.textInput.SetValueSelected(g.Topic)
	a.openModal(m)
}

func (a *App) confirmDeleteGroup(groupID, groupName string) {
	label := groupName
	if label == "" {
		label = groupID
	}
	if !strings.HasPrefix(label, "#") {
		label = "#" + label
	}
	a.openConfirmModal(
		"Delete "+label+"?",
		"Stop dispatches, close group-created agents and permanently delete history. Attached panes stay open.",
		"Delete group",
		func() {
			g, err := a.mgr.DeleteGroup(groupID)
			if err != nil {
				a.Toast("Delete failed: " + err.Error())
				return
			}
			a.groupList = sidebarGroupList{}
			a.Toast("Deleted #" + g.Name)
		},
	)
}

func (a *App) openGroupSidebarMenu(groupID, groupName string, archived bool) {
	a.openGroupSidebarMenuAt(nil, groupID, groupName, archived)
}

func (a *App) openGroupSidebarMenuAt(anchor *core.Rect, groupID, groupName string, archived bool) {
	items := []ModalItem{
		{Label: "Open group", Action: func() { a.openGroupPaneWithID(groupID) }},
		{Label: "Manage members…", Action: func() { a.openGroupMembers(groupID) }},
		{Label: "Edit topic…", Action: func() { a.openGroupTopicModal(groupID, groupName) }},
		{Label: "Group policy…", Action: func() { a.openGroupPolicyModal(groupID) }},
	}
	if archived {
		items = append(items, ModalItem{
			Label:  "Unarchive group",
			Detail: "Restore to active list",
			Action: func() { a.unarchiveGroup(groupID) },
		})
	} else {
		items = append(items,
			ModalItem{
				Label:  "Wake offline members",
				Detail: "Reopen all offline member panes in background",
				Action: func() { a.wakeGroupMembers(groupID, nil) },
			},
			ModalItem{
				Label:  "Hide all member panes",
				Detail: "Keep visible member sessions running in background",
				Action: func() { a.hideGroupMembers(groupID, nil) },
			},
			ModalItem{Label: "Clear chat history…", warning: true, Action: func() { a.confirmClearGroup(groupID) }},
			ModalItem{
				Label:  "Archive group…",
				Detail: "Cancel active dispatches and hide from active list",
				Action: func() { a.confirmArchiveGroup(groupID, groupName) },
			},
		)
	}
	toggleLbl := "Show archived groups"
	if a.showArchivedGroups {
		toggleLbl = "Hide archived groups"
	}
	items = append(items,
		ModalItem{
			Label:  toggleLbl,
			Action: func() { a.toggleShowArchivedGroups() },
		},
		ModalItem{
			Label:   "Delete group…",
			warning: true,
			Detail:  "Permanently delete this group and its history",
			Action:  func() { a.confirmDeleteGroup(groupID, groupName) },
		},
	)
	var anchorCopy *core.Rect
	if anchor != nil {
		c := *anchor
		anchorCopy = &c
	}
	a.openModal(&Modal{
		mouseSelect: true,
		Title:       groupName,
		Dropdown:    anchorCopy != nil,
		Anchor:      anchorCopy,
		Items:       items,
		Hint:        "Enter select   Esc cancel",
	})
}

func (a *App) openGroupPresetsModal(paneID int) {
	presets := a.mgr.ListGroupPresets()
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
			Action: func() { a.openGroupCreateModalWithPreset(paneID, p.ID) },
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
	a.openModal(m)
}

func (a *App) openGroupSwitcherModal(paneID int) {
	groups, err := a.mgr.ListGroupsWithOptions(a.showArchivedGroups)
	if err != nil {
		a.Toast("Failed to list groups: " + err.Error())
		return
	}
	items := make([]ModalItem, 0, len(groups)+3)
	items = append(items,
		ModalItem{
			Label:  "+ New Group…",
			Detail: "Create a new multi-agent channel (optional preset)",
			Action: func() { a.openGroupCreateModal(paneID) },
		},
		ModalItem{
			Label:  "Presets…",
			Detail: "Create a group from a built-in or configured preset",
			Action: func() { a.openGroupPresetsModal(paneID) },
		},
	)
	toggleLabel := "Show archived groups"
	if a.showArchivedGroups {
		toggleLabel = "Hide archived groups"
	}
	items = append(items, ModalItem{
		Label: toggleLabel,
		Action: func() {
			a.toggleShowArchivedGroups()
			a.openGroupSwitcherModal(paneID)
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
					a.unarchiveGroup(g.ID)
					a.openGroupSwitcherModal(paneID)
				},
			})
		} else {
			buttons = append(buttons, modalButton{
				label:  "Archive",
				action: func() { a.confirmArchiveGroup(g.ID, g.Name) },
			})
		}
		items = append(items, ModalItem{
			Label:   "#" + g.Name,
			Detail:  g.Topic,
			Badge:   badge,
			buttons: buttons,
			Value:   g.Name + " " + g.Topic,
			Action: func() {
				a.openGroupPaneWithID(g.ID)
			},
		})
	}
	a.openModal(&Modal{mouseSelect: true,
		Wide:        true,
		Title:       "Agent Groups",
		Filterable:  true,
		Items:       items,
		Placeholder: "Switch group, use a preset, or archive…",
		Hint:        "Enter open   Esc cancel",
	})
}

func (a *App) openGroupCreateModal(paneID int) {
	a.openGroupCreateModalWithPreset(paneID, "")
}

func (a *App) openGroupCreateModalWithPreset(paneID int, initialPreset string) {
	presets := a.mgr.ListGroupPresets()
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
				post := a.groupModalPost()
				a.Toast("Creating group from preset " + presetID + "…")
				a.spawnBG(func(ctx context.Context) {
					res, err := a.mgr.CreateGroupFromPreset(ctx, name, topic, presetID, 0, nil, &patch)
					post(func() {
						if err != nil {
							a.Toast("Create failed: " + err.Error())
							return
						}
						a.groupList = sidebarGroupList{}
						a.openGroupPaneWithID(res.Group.ID)
						if len(res.Skipped) > 0 {
							a.Toast(fmt.Sprintf("Created #%s (%d added, %d skipped)", res.Group.Name, len(res.Added), len(res.Skipped)))
						} else {
							a.Toast(fmt.Sprintf("Created #%s (%d member(s))", res.Group.Name, len(res.Added)))
						}
					})
				})
				return nil
			}

			eng, err := a.mgr.GroupEngine()
			if err != nil {
				return err
			}
			g, err := eng.Store().CreateGroup(values["name"], values["topic"], 0, pol)
			if err != nil {
				return err
			}
			a.groupList = sidebarGroupList{}
			a.openGroupPaneWithID(g.ID)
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
	a.openFormModal(fm)
}

func (a *App) openGroupPolicyModal(groupID string) {
	eng, err := a.mgr.GroupEngine()
	if err != nil {
		return
	}
	g, err := eng.Store().GetGroup(groupID)
	if err != nil {
		a.Toast(err.Error())
		return
	}
	modeIdx := 0
	if g.Policy.DispatchMode == group.DispatchModeSequential {
		modeIdx = 1
	} else if g.Policy.DispatchMode == group.DispatchModeIndependent {
		modeIdx = 2
	}
	fm := &FormModal{
		Title:       "Group Policy · #" + g.Name,
		SubmitLabel: "Save",
		Fields: []FormField{
			newToggleField("requireMention", "Require @mention to invoke agents", g.Policy.RequireMention),
			newToggleField("allowAgentMentions", "Allow agent handoffs", g.Policy.AllowAgentMentions),
			newToggleField("auto", "Route plain @mentions in explicit replies", g.Policy.AutoAgentMentions),
			newToggleField("broadcast", "Allow agent @all broadcasts", g.Policy.AllowAgentBroadcast),
			newToggleField("allowPass", "Allow agents to pass (stay silent)", g.Policy.AllowAgentPass),
			newToggleField("reportBack", "Report back to delegating agent", g.Policy.ReportBackOnHandoff),
			newTextField("maxWaves", "Max report-back waves (0-20)", "3", strconv.Itoa(g.Policy.MaxReportBackWaves), false),
			newTextField("budget", "Dispatches per round", "12", strconv.Itoa(g.Policy.MaxDispatchesPerRound), true),
			newTextField("parallel", "Concurrent agents", "3", strconv.Itoa(g.Policy.MaxParallelAgents), true),
			newTextField("deadline", "Round deadline (seconds)", "600", strconv.Itoa(g.Policy.RoundTimeoutSec), true),
			newTextField("maxHops", "Max consecutive agent hops", "3", strconv.Itoa(g.Policy.MaxAgentHops), false),
			newSelectField("mode", "Dispatch mode", []string{"parallel", "sequential", "independent"}, modeIdx),
			newTextField("timeout", "Reply timeout (seconds)", "300", strconv.Itoa(g.Policy.ReplyTimeoutSec), false),
		},
		OnSubmit: func(values map[string]string, bools map[string]bool) error {
			pol := g.Policy
			pol.RequireMention = bools["requireMention"]
			pol.AllowAgentMentions = bools["allowAgentMentions"]
			pol.AutoAgentMentions = bools["auto"]
			pol.AllowAgentBroadcast = bools["broadcast"]
			pol.AllowAgentPass = bools["allowPass"]
			pol.ReportBackOnHandoff = bools["reportBack"]
			if rawWaves := strings.TrimSpace(values["maxWaves"]); rawWaves != "" {
				n, err := strconv.Atoi(rawWaves)
				if err != nil || n < 0 || n > group.MaxAllowedReportBackWaves {
					return fmt.Errorf("max report-back waves must be between 0 and %d", group.MaxAllowedReportBackWaves)
				}
				pol.MaxReportBackWaves = n
			}
			for key, field := range map[string]*int{"budget": &pol.MaxDispatchesPerRound, "parallel": &pol.MaxParallelAgents, "deadline": &pol.RoundTimeoutSec} {
				n, err := strconv.Atoi(values[key])
				if err != nil || n < 1 {
					return fmt.Errorf("%s must be a positive number", key)
				}
				*field = n
			}
			if n, err := strconv.Atoi(strings.TrimSpace(values["maxHops"])); err == nil && n >= 0 {
				pol.MaxAgentHops = n
			}
			pol.DispatchMode = values["mode"]
			if n, err := strconv.Atoi(strings.TrimSpace(values["timeout"])); err == nil && n > 0 {
				pol.ReplyTimeoutSec = n
			}
			if _, err := eng.Store().UpdateGroupPolicy(g.ID, pol); err != nil {
				return err
			}
			a.Toast("Saved policy for #" + g.Name)
			return nil
		},
	}
	a.openFormModal(fm)
}

func parseGroupGoalSlashArgs(raw string) (coord string, maxWaves int, objective string, err error) {
	fields := strings.Fields(strings.TrimSpace(raw))
	if len(fields) == 0 {
		return "", 0, "", fmt.Errorf("usage: /goal @lead [--max-waves N] <objective>")
	}
	coord = group.NormalizeAlias(fields[0])
	if coord == "" {
		return "", 0, "", fmt.Errorf("goal requires a @coordinator alias")
	}
	var objParts []string
	for i := 1; i < len(fields); i++ {
		tok := fields[i]
		if len(objParts) == 0 && tok == "--max-waves" && i+1 < len(fields) {
			i++
			n, perr := strconv.Atoi(fields[i])
			if perr != nil || n < 1 || n > group.MaxAllowedReportBackWaves {
				return "", 0, "", fmt.Errorf("--max-waves must be between 1 and %d", group.MaxAllowedReportBackWaves)
			}
			maxWaves = n
			continue
		}
		if len(objParts) == 0 && strings.HasPrefix(tok, "--max-waves=") {
			n, perr := strconv.Atoi(strings.TrimPrefix(tok, "--max-waves="))
			if perr != nil || n < 1 || n > group.MaxAllowedReportBackWaves {
				return "", 0, "", fmt.Errorf("--max-waves must be between 1 and %d", group.MaxAllowedReportBackWaves)
			}
			maxWaves = n
			continue
		}
		objParts = append(objParts, tok)
	}
	objective = strings.TrimSpace(strings.Join(objParts, " "))
	if objective == "" {
		return "", 0, "", fmt.Errorf("usage: /goal @lead [--max-waves N] <objective>")
	}
	return coord, maxWaves, objective, nil
}

func (a *App) openGroupGoalModal(v *groupPaneView) {
	if a.mgr == nil || v == nil || strings.TrimSpace(v.groupID) == "" {
		return
	}
	eng, err := a.mgr.GroupEngine()
	if err != nil {
		a.Toast("Group error: " + err.Error())
		return
	}
	members, err := eng.Store().ListMembers(v.groupID)
	if err != nil {
		a.Toast(err.Error())
		return
	}
	if len(members) == 0 {
		a.Toast("Add at least one member first · use /add")
		return
	}
	opts := make([]string, 0, len(members))
	coordIdx := -1
	for i, m := range members {
		opts = append(opts, "@"+m.Alias)
		if coordIdx < 0 || m.Admin || strings.EqualFold(m.AgentID, config.NativeAgentID) {
			coordIdx = i
		}
	}
	if coordIdx < 0 {
		coordIdx = 0
	}
	fm := &FormModal{
		Title:       "Start Group Goal",
		Subtitle:    "Coordinator decomposes tasks, verifies results across waves, and summarizes",
		SubmitLabel: "Start Goal",
		Fields: []FormField{
			newSelectField("coordinator", "Coordinator (@lead)", opts, coordIdx),
			newTextField("maxWaves", "Max report-back waves (1-20)", "6", strconv.Itoa(group.DefaultGoalMaxWaves), false),
			newTextField("objective", "Objective", "Describe what should be completed and verified…", "", true),
		},
		OnSubmit: func(values map[string]string, _ map[string]bool) error {
			coord := group.NormalizeAlias(values["coordinator"])
			obj := strings.TrimSpace(values["objective"])
			if coord == "" || obj == "" {
				return fmt.Errorf("coordinator and objective are required")
			}
			maxWaves := group.DefaultGoalMaxWaves
			if rawW := strings.TrimSpace(values["maxWaves"]); rawW != "" {
				n, perr := strconv.Atoi(rawW)
				if perr != nil || n < 1 || n > group.MaxAllowedReportBackWaves {
					return fmt.Errorf("max waves must be between 1 and %d", group.MaxAllowedReportBackWaves)
				}
				maxWaves = n
			}
			res, err := eng.StartGroupGoal(group.GroupGoalInput{
				GroupRef:    v.groupID,
				SenderAlias: a.cfg.EffectiveUserName(),
				Coordinator: coord,
				Objective:   obj,
				MaxWaves:    maxWaves,
			})
			if err != nil {
				return err
			}
			v.roundRef = res.Message.Code
			a.Toast(fmt.Sprintf("Started goal #%d · @%s (max %d waves)", res.Goal.RoundSeq, res.Goal.CoordinatorAlias, res.Goal.MaxWaves))
			return nil
		},
	}
	a.openFormModal(fm)
}

func (a *App) openGroupMemberMenu(r core.Rect, groupID string, m group.Member) {
	model := strings.TrimSpace(m.EffectiveModel)
	if model == "" {
		model = strings.TrimSpace(m.ModelOverride)
	}
	effort := strings.TrimSpace(m.EffectiveEffort)
	if effort == "" {
		effort = strings.TrimSpace(m.ReasoningEffort)
	}
	body := []string{"Agent: " + m.AgentID}
	if model != "" {
		body = append(body, "Model: "+model)
	}
	if m.LaunchWarning != "" {
		body = append(body, "Launch warning: "+m.LaunchWarning)
	}
	if m.PrivilegeMode != "" {
		body = append(body, "Privilege mode (launch): "+m.PrivilegeMode)
	}
	if effort != "" {
		body = append(body, "Reasoning effort: "+effort)
	}
	if role := strings.TrimSpace(m.Role); role != "" {
		body = append(body, "Role: "+role)
	}
	if m.Admin {
		body = append(body, "Admin: yes (can dispatch tasks & @all)")
	}
	var sessionParts []string
	if m.Source != "" {
		sessionParts = append(sessionParts, m.Source)
	}
	if m.Hidden {
		sessionParts = append(sessionParts, "hidden (background)")
	}
	if m.WorktreeMode == group.WorktreeIsolated {
		sessionParts = append(sessionParts, "worktree")
	}
	if len(sessionParts) > 0 {
		body = append(body, "Session: "+strings.Join(sessionParts, a.dotSep()))
	}
	var items []ModalItem
	online := m.PaneRef != "" && m.Status != "offline"
	if online {
		items = append(items, ModalItem{
			Label:  "Jump to pane",
			Detail: m.PaneRef,
			Action: func() { a.jumpToGroupMember(m) },
		})
		if !m.Hidden {
			items = append(items, ModalItem{Label: "Hide in background", Detail: "Keep session running", Action: func() { a.hideGroupSession(a.mgr.WorkerPaneID(m.PaneUID), groupID) }})
		}
	} else {
		items = append(items,
			ModalItem{Label: "Reopen pane", Detail: "Relaunch with saved settings", Action: func() { a.reopenGroupMember(m, true) }},
			ModalItem{Label: "Restart in background", Detail: "Keep session hidden", Action: func() { a.reopenGroupMember(m, false) }},
		)
	}
	toggleAdminLabel := "Set as admin"
	toggleAdminDetail := "Allow direct task dispatch & @all"
	nextAdmin := true
	if m.Admin {
		toggleAdminLabel = "Revoke admin"
		toggleAdminDetail = "Remove direct task dispatch & @all"
		nextAdmin = false
	}
	items = append(items,
		ModalItem{
			Label:  toggleAdminLabel,
			Detail: toggleAdminDetail,
			Action: func() {
				updated, err := a.mgr.UpdateGroupMember(context.Background(), group.UpdateMemberRequest{
					Group:  groupID,
					Member: m.ID,
					Admin:  &nextAdmin,
				})
				if err != nil {
					a.Toast(err.Error())
					return
				}
				a.groupList = sidebarGroupList{}
				if nextAdmin {
					a.Toast(fmt.Sprintf("Granted admin to @%s (can dispatch tasks & @all)", updated.Alias))
				} else {
					a.Toast(fmt.Sprintf("Revoked admin from @%s", updated.Alias))
				}
			},
		},
		ModalItem{Label: "Edit member…", Action: func() { a.editGroupMember(m) }},
		ModalItem{Label: "Remove from group", Detail: m.Source, Action: func() { a.confirmRemoveGroupTarget(groupID, m) }},
	)
	a.openModal(&Modal{mouseSelect: true,
		Title:     "@" + m.Alias + " (" + m.AgentID + ")",
		BodyLines: body,
		Items:     items,
		Hint:      "Enter select   Esc cancel",
	})
}

func (a *App) confirmRemoveGroupMember(groupID, alias string) {
	eng, err := a.mgr.GroupEngine()
	if err != nil {
		return
	}
	norm := group.NormalizeAlias(alias)
	members, _ := eng.Store().ListMembers(groupID)
	var target *group.Member
	for i := range members {
		if group.NormalizeAlias(members[i].Alias) == norm {
			target = &members[i]
			break
		}
	}
	if target == nil {
		a.Toast("Member not found: @" + norm)
		return
	}
	a.confirmRemoveGroupTarget(groupID, *target)
}

func (a *App) confirmRemoveGroupTarget(groupID string, target group.Member) {
	remove := func(closePane bool) func() {
		return func() {
			if _, err := a.mgr.RemoveGroupMemberByID(groupID, target.ID, closePane); err != nil {
				a.Toast(err.Error())
				return
			}
			a.groupList = sidebarGroupList{}
			a.Toast("Removed @" + target.Alias)
		}
	}
	var extra []ModalItem
	if target.Source == group.SourceSpawned {
		extra = append(extra, ModalItem{Label: "Remove & Close pane", Detail: "Preserve worktree files", Action: remove(true)})
	}
	a.openConfirmModal("Remove @"+target.Alias+"?", "Cancel group work and keep the pane open.", "Remove member", remove(false), extra...)
}

// Only operator-entered instructions (and, when explicitly chosen in the
// confirmation modal, human /decision records from the same round) cross into
// orchestration. Peer messages remain discussion data and are never promoted
// to executable work implicitly.
func roundHumanDecisions(r group.Round) []group.Message {
	var out []group.Message
	for _, m := range r.Messages {
		if m.SenderType == group.SenderHuman && m.Intent == "decision" && strings.TrimSpace(m.Body) != "" {
			out = append(out, m)
		}
	}
	return out
}

func formatGroupTaskSpec(spec string, decisions []group.Message) string {
	if len(decisions) == 0 {
		return spec
	}
	var b strings.Builder
	b.WriteString(spec)
	b.WriteString("\n\nConfirmed decision(s):")
	for _, d := range decisions {
		fmt.Fprintf(&b, "\n- [%s] %s", d.Code, strings.TrimSpace(d.Body))
	}
	return b.String()
}

func (a *App) confirmGroupTask(eng *group.Engine, id, ref, arg string) {
	alias, spec, ok := strings.Cut(strings.TrimSpace(arg), " ")
	spec = strings.TrimSpace(spec)
	if !ok || spec == "" {
		a.Toast("Usage: /task @alias <instructions>")
		return
	}
	r, err := eng.Store().Round(id, ref)
	if err != nil {
		a.Toast(err.Error())
		return
	}
	members, err := eng.Store().ListMembers(id)
	if err != nil {
		a.Toast(err.Error())
		return
	}
	for _, member := range members {
		if member.Alias != group.NormalizeAlias(alias) {
			continue
		}
		agent := member.AgentID
		if !o.SupportsWorkerAgent(agent) {
			a.Toast("Unsupported worker agent " + agent + " · choose dodo, codex, claude or gemini")
			return
		}
		root := r.Messages[0].Code
		mgr := a.mgr
		post := a.groupModalPost()
		titleSpec := truncateRunes(spec, 60, "…")
		start := func(taskSpec string) func() {
			return func() {
				q := o.Request{
					Op:        "worker.start",
					RequestID: group.NewMessageCode(),
					Agent:     agent,
					Worktree:  "new",
					Title:     fmt.Sprintf("Round #%d · %s", r.Root, titleSpec),
					Spec:      taskSpec,
				}
				a.spawnBG(func(ctx context.Context) {
					out, err := mgr.StartGroupTask(ctx, id, root, q)
					post(func() {
						if err != nil {
							a.Toast(err.Error())
							return
						}
						a.Toast("Created " + out.TaskID + " · /tasks")
					})
				})
			}
		}
		decisions := roundHumanDecisions(r)
		if len(decisions) == 0 {
			a.openConfirmDetailsModal(
				"Start a separate worker?",
				[]string{"Agent: " + agent + " · new Git worktree from project HEAD", "Source: " + root, "Only these instructions will be sent:", spec},
				"Start task",
				start(spec),
			)
			return
		}
		lines := []string{
			"Agent: " + agent + " · new Git worktree from project HEAD",
			"Source: " + root,
			"Instructions:",
			spec,
			"Confirmed human /decision record(s) in this round (optional):",
		}
		for _, d := range decisions {
			lines = append(lines, fmt.Sprintf("  [%s] %s", d.Code, strings.TrimSpace(d.Body)))
		}
		lines = append(lines, "Peer messages are never included.")
		a.openModal(&Modal{
			Title:          "Start a separate worker?",
			Wide:           true,
			ScrollableBody: true,
			BodyLines:      lines,
			Hint:           "Tab switch option · ↑↓ scroll · y / Enter confirm · n / Esc cancel",
			Items: []ModalItem{
				{Label: "Start task (instructions only)", Badge: "y", Action: start(spec)},
				{
					Label:  "Start task with confirmed decision(s)",
					Detail: fmt.Sprintf("Append %d human /decision record(s)", len(decisions)),
					Action: start(formatGroupTaskSpec(spec, decisions)),
				},
				{Label: "Cancel", Badge: "n", Action: func() {}},
			},
			Confirm:     true,
			NoBack:      true,
			mouseSelect: true,
		})
		return
	}
	a.Toast("Unknown group member")
}

func (a *App) confirmGroupRetry(eng *group.Engine, id, ref, alias string) {
	r, err := eng.Store().Round(id, ref)
	if err != nil {
		a.Toast(err.Error())
		return
	}
	for i := len(r.Dispatches) - 1; i >= 0; i-- {
		d := r.Dispatches[i]
		if d.MemberAlias != group.NormalizeAlias(alias) {
			continue
		}
		if d.Status != group.DispatchFailed && d.Status != group.DispatchTimeout {
			break
		}
		for _, m := range r.Messages {
			if m.Code != d.TriggerMsgCode {
				continue
			}
			if m.SenderType != group.SenderHuman {
				a.Toast("Start a new request to retry a peer handoff")
				return
			}
			a.confirmGroupDispatchRetry(eng, m, d)
			return
		}
	}
	a.Toast("No failed or timed-out request to retry for this member")
}

// Bind the confirmation to the exact request displayed. Engine.Retry checks
// that the dispatch is still the latest attempt for the same member and pane.
func (a *App) confirmGroupDispatchRetry(eng *group.Engine, m group.Message, d group.Dispatch) {
	a.openConfirmDetailsModal("Retry only @"+d.MemberAlias+"?", []string{
		fmt.Sprintf("Round #%d%srequest #%d%s%s", m.RoundSeq, a.dotSep(), m.GroupSeq, a.dotSep(), d.Status),
		"Check for work already performed. This uses one more dispatch.",
		"Original request:", m.Body,
	}, "Retry", func() {
		if _, err := eng.Retry(d.ID); err != nil {
			a.Toast(err.Error())
			return
		}
		a.Toast("Retried @" + d.MemberAlias)
	})
}

func (a *App) openGroupDecisionsModal(v *groupPaneView) {
	if a.mgr == nil || v == nil || strings.TrimSpace(v.groupID) == "" {
		return
	}
	groupID := v.groupID
	eng, err := a.mgr.GroupEngine()
	if err != nil {
		a.Toast("Group error: " + err.Error())
		return
	}
	decisions, err := eng.Store().ListDecisions(groupID, 0, 50)
	if err != nil {
		a.Toast(err.Error())
		return
	}
	gName := groupID
	if g, gerr := eng.Store().GetGroup(groupID); gerr == nil {
		gName = "#" + g.Name
	}
	items := make([]ModalItem, 0, len(decisions))
	for i := len(decisions) - 1; i >= 0; i-- {
		d := decisions[i]
		ts := d.CreatedAt.Local().Format("01-02 15:04")
		summary := strings.Join(strings.Fields(d.Body), " ")
		roundRef := strconv.FormatInt(d.RoundSeq, 10)
		badge := strings.TrimSpace(d.SenderAlias)
		if badge == "" {
			badge = a.cfg.EffectiveUserName()
		}
		if d.SenderType != group.SenderHuman {
			badge = d.SenderAlias
		}
		items = append(items, ModalItem{
			Label:  fmt.Sprintf("#%d · %s", d.GroupSeq, summary),
			Detail: fmt.Sprintf("Round #%d%s%s%s%s", d.RoundSeq, a.dotSep(), ts, a.dotSep(), d.Code),
			Badge:  badge,
			Value:  fmt.Sprintf("%d %d %s %s %s", d.GroupSeq, d.RoundSeq, d.Code, d.SenderAlias, d.Body),
			Action: func() {
				r, rerr := eng.Store().Round(groupID, roundRef)
				if rerr != nil {
					a.Toast(rerr.Error())
					return
				}
				v.roundRef = r.Messages[0].Code
				v.scrollLines = 0
				a.Toast(fmt.Sprintf("Focused Round #%d · /round all to return", r.Root))
			},
		})
	}
	m := &Modal{
		mouseSelect: true,
		Title:       "Decisions · " + gName,
		Filterable:  true,
		Wide:        true,
		Placeholder: "Search decisions…",
		Items:       items,
		Hint:        "Enter focus round   Ctrl+N record decision   Esc cancel",
		OnKey: func(_ *tcell.EventKey, name string) bool {
			if name == "ctrl+n" {
				a.openGroupRecordDecisionModal(v)
				return true
			}
			return false
		},
	}
	if len(items) == 0 {
		m.BodyLines = []string{"No decisions recorded yet. Press Ctrl+N or use /decision <outcome> to pin one."}
	}
	a.openModal(m)
}

func (a *App) openGroupRecordDecisionModal(v *groupPaneView) {
	if a.mgr == nil || v == nil || strings.TrimSpace(v.groupID) == "" {
		return
	}
	eng, err := a.mgr.GroupEngine()
	if err != nil {
		a.Toast("Group error: " + err.Error())
		return
	}
	m := &Modal{
		Title:       "Record Decision",
		Placeholder: "Agreed outcome to pin without waking members…",
		Hint:        "Enter pin decision   Esc cancel",
		OnSubmit: func(text string) {
			outcome := strings.TrimSpace(text)
			if outcome == "" {
				return
			}
			r, rerr := eng.Store().Round(v.groupID, v.roundRef)
			if rerr != nil {
				a.Toast(rerr.Error())
				return
			}
			if _, perr := eng.PostMessage(group.PostInput{
				GroupRef:    v.groupID,
				ReplyToRef:  r.Messages[0].Code,
				Body:        outcome,
				SenderType:  group.SenderHuman,
				SenderAlias: a.cfg.EffectiveUserName(),
				Intent:      "decision",
			}); perr != nil {
				a.Toast(perr.Error())
				return
			}
			a.Toast(fmt.Sprintf("Pinned decision in Round #%d", r.Root))
		},
	}
	a.openModal(m)
}

func (a *App) openGroupHelpModal(p *core.Pane, v *groupPaneView) {
	if v == nil {
		return
	}
	items := make([]ModalItem, 0, len(groupSlashCmds)+16)
	for _, cat := range groupCmdCategoryOrder {
		items = append(items, ModalItem{Section: true, Label: string(cat)})
		for _, c := range groupSlashCmds {
			if c.category != cat || c.name == "/help" {
				continue
			}
			cmd := c
			badge := shortGroupCmdCategory(cmd.category)
			if cmd.secondary {
				badge = "alias"
			}
			runSafe := false
			switch cmd.name {
			case "/add", "/members", "/wake", "/hide", "/reopen", "/policy", "/switch", "/new", "/round", "/filter", "/search",
				"/council", "/topic", "/decision", "/decisions", "/task", "/tasks",
				"/summarize", "/remove", "/admin", "/retry", "/presets", "/archive", "/clear":
				runSafe = true
			}
			items = append(items, ModalItem{
				Label:  cmd.name,
				Detail: cmd.desc,
				Badge:  badge,
				Value:  cmd.name + " " + cmd.usage + " " + cmd.desc + " " + string(cmd.category),
				Action: func() {
					if runSafe {
						a.handleGroupSlashCmd(p, v, cmd.name, "")
						return
					}
					v.input = []rune(cmd.name + " ")
					v.cursor = len(v.input)
					v.railFilterFocus = false
					a.focus = FocusGroupInput
					a.syncTerminalFocus()
				},
			})
		}
	}
	items = append(items,
		ModalItem{Section: true, Label: "Keyboard Shortcuts (Browse Mode)"},
		ModalItem{Label: "Tab / i", Detail: "Switch between composer and timeline browse mode", Badge: "key"},
		ModalItem{Label: "f", Detail: "Cycle timeline filter: All → Key → Tasks", Badge: "key"},
		ModalItem{Label: "/", Detail: "Search all messages in this group", Badge: "key"},
		ModalItem{Label: "m", Detail: "Open member management tab", Badge: "key"},
		ModalItem{Label: "a", Detail: "Add an agent or running pane", Badge: "key"},
		ModalItem{Label: "p", Detail: "Open group routing & Loop Guard policy", Badge: "key"},
		ModalItem{Label: "s", Detail: "Switch group", Badge: "key"},
		ModalItem{Label: "]", Detail: "Collapse or expand right member rail", Badge: "key"},
	)
	a.openModal(&Modal{
		mouseSelect: true,
		Wide:        true,
		Filterable:  true,
		Title:       "Group Commands & Shortcuts",
		Placeholder: "Search commands, usage, or shortcuts…",
		Items:       items,
		Hint:        "Enter run or insert   Esc close",
	})
}

func (a *App) openGroupRoundPickerModal(v *groupPaneView) {
	if a.mgr == nil || v == nil || strings.TrimSpace(v.groupID) == "" {
		return
	}
	eng, err := a.mgr.GroupEngine()
	if err != nil {
		a.Toast("Group error: " + err.Error())
		return
	}
	rounds, err := eng.Store().ListRecentRounds(v.groupID, 30)
	if err != nil {
		a.Toast(err.Error())
		return
	}
	gName := v.groupID
	if g, gerr := eng.Store().GetGroup(v.groupID); gerr == nil {
		gName = "#" + g.Name
	}
	var currentRoot int64
	if v.roundRef != "" && v.round != nil {
		currentRoot = v.round.Root
	}
	items := make([]ModalItem, 0, len(rounds)+1)
	if v.roundRef != "" {
		items = append(items, ModalItem{
			Label:  "All messages",
			Detail: "Exit round focus and show full timeline",
			Badge:  "exit",
			Value:  "all messages exit",
			Action: func() {
				v.roundRef = ""
				v.scrollLines = 0
			},
		})
	}
	for _, rs := range rounds {
		summary := rs
		snippet := strings.Join(strings.Fields(summary.Body), " ")
		if run := []rune(snippet); len(run) > 64 {
			snippet = string(run[:63]) + "…"
		}
		var meta []string
		if summary.Intent != "" {
			meta = append(meta, summary.Intent)
		}
		if !summary.CreatedAt.IsZero() {
			meta = append(meta, summary.CreatedAt.Local().Format("01-02 15:04"))
		}
		meta = append(meta, fmt.Sprintf("%d msg", summary.MessageCount))
		if summary.DecisionCount > 0 {
			meta = append(meta, fmt.Sprintf("%d dec", summary.DecisionCount))
		}
		badge := ""
		tone := toneMuted
		switch {
		case summary.Active > 0:
			badge = fmt.Sprintf("%d active", summary.Active)
			tone = toneInfo
		case summary.Failed > 0:
			badge = fmt.Sprintf("!%d failed", summary.Failed)
			tone = toneDanger
		case summary.Replied > 0:
			badge = fmt.Sprintf("%d replied", summary.Replied)
			tone = toneSuccess
		}
		active := (currentRoot > 0 && currentRoot == summary.RootSeq) ||
			(v.roundRef != "" && (v.roundRef == summary.RootCode || v.roundRef == strconv.FormatInt(summary.RootSeq, 10)))
		if active {
			badge = "focused"
			tone = toneAccent
		}
		items = append(items, ModalItem{
			Label:     fmt.Sprintf("Round #%d · %s", summary.RootSeq, snippet),
			Detail:    strings.Join(meta, a.dotSep()),
			Badge:     badge,
			BadgeTone: tone,
			Active:    active,
			Value:     fmt.Sprintf("%d %s %s %s", summary.RootSeq, summary.RootCode, summary.Intent, summary.Body),
			Action: func() {
				v.roundRef = summary.RootCode
				v.scrollLines = 0
				a.Toast(fmt.Sprintf("Focused Round #%d · /round all to return", summary.RootSeq))
			},
		})
	}
	m := &Modal{
		mouseSelect: true,
		Wide:        true,
		Filterable:  true,
		Title:       "Rounds · " + gName,
		Placeholder: "Jump to a discussion round…",
		Items:       items,
		Hint:        "Enter focus round   Esc cancel",
	}
	if len(items) == 0 {
		m.BodyLines = []string{"No discussions yet. Send a message to start Round #1."}
	}
	a.openModal(m)
}

func (a *App) openGroupCouncilModal(v *groupPaneView) {
	if a.mgr == nil || v == nil || strings.TrimSpace(v.groupID) == "" {
		return
	}
	eng, err := a.mgr.GroupEngine()
	if err != nil {
		a.Toast("Group error: " + err.Error())
		return
	}
	members, err := eng.Store().ListMembers(v.groupID)
	if err != nil {
		a.Toast(err.Error())
		return
	}
	if len(members) < group.MinCritiqueResponses {
		a.Toast(fmt.Sprintf("Council requires at least %d members · use /add first", group.MinCritiqueResponses))
		return
	}
	chairOpts := make([]string, 0, len(members))
	chairIdx := len(members) - 1
	for i, m := range members {
		chairOpts = append(chairOpts, "@"+m.Alias)
		if strings.EqualFold(m.Alias, config.NativeAgentID) || strings.EqualFold(m.AgentID, config.NativeAgentID) {
			chairIdx = i
		}
	}
	var revDefaults []string
	for i, m := range members {
		if i == chairIdx && len(members) > group.MinCritiqueResponses {
			continue
		}
		revDefaults = append(revDefaults, "@"+m.Alias)
		if len(revDefaults) == group.MinCritiqueResponses {
			break
		}
	}
	defaultReviewers := strings.Join(revDefaults, " ")
	fm := &FormModal{
		Title:       "Start 3-Stage Council Review",
		Subtitle:    "Stage 1 independent → Stage 2 blind critique → Stage 3 chair synthesis",
		SubmitLabel: "Start Council",
		Fields: []FormField{
			newTextField("reviewers", "Reviewers (≥2 @aliases)", "@codex @claude", defaultReviewers, true),
			newSelectField("chair", "Chair (synthesizer)", chairOpts, chairIdx),
			newToggleField("anonymous", "Anonymous cross-critique (recommended)", true),
			newTextField("prompt", "Review prompt", "What should the council review?", "", true),
		},
		OnSubmit: func(values map[string]string, bools map[string]bool) error {
			var reviewers []string
			for _, tok := range strings.FieldsFunc(values["reviewers"], func(r rune) bool {
				return r == ' ' || r == ',' || r == '\t'
			}) {
				if al := group.NormalizeAlias(tok); al != "" {
					reviewers = append(reviewers, al)
				}
			}
			chair := group.NormalizeAlias(values["chair"])
			prompt := strings.TrimSpace(values["prompt"])
			if len(reviewers) < group.MinCritiqueResponses {
				return fmt.Errorf("specify at least %d reviewers", group.MinCritiqueResponses)
			}
			if chair == "" || prompt == "" {
				return fmt.Errorf("chair and review prompt are required")
			}
			res, err := a.mgr.StartCouncil(context.Background(), core.CouncilRequest{
				GroupRef:  v.groupID,
				Reviewers: reviewers,
				Chair:     chair,
				Prompt:    prompt,
				Anonymous: bools["anonymous"],
			})
			if err != nil {
				return err
			}
			a.Toast(fmt.Sprintf("Started council #%d (%d reviewer(s), chair @%s)", res.Message.RoundSeq, len(reviewers), chair))
			return nil
		},
	}
	for i := range fm.Fields {
		if fm.Fields[i].Kind == FormFieldSelect {
			fm.Fields[i].picker = true
		}
	}
	a.openFormModal(fm)
}

func (a *App) openGroupSummarizePickerModal(v *groupPaneView) {
	if a.mgr == nil || v == nil || strings.TrimSpace(v.groupID) == "" {
		return
	}
	eng, err := a.mgr.GroupEngine()
	if err != nil {
		a.Toast("Group error: " + err.Error())
		return
	}
	members, err := eng.Store().ListMembers(v.groupID)
	if err != nil {
		a.Toast(err.Error())
		return
	}
	if len(members) == 0 {
		a.Toast("No members in group · use /add first")
		return
	}
	items := make([]ModalItem, 0, len(members))
	for _, mem := range members {
		m := mem
		badge := m.AgentID
		if m.Admin {
			badge = "★ admin"
		}
		items = append(items, ModalItem{
			Label:  "@" + m.Alias,
			Detail: m.Role,
			Badge:  badge,
			Value:  m.Alias + " " + m.AgentID + " " + m.Role,
			Action: func() {
				if _, err := eng.Summarize(v.groupID, v.roundRef, m.Alias); err != nil {
					a.Toast(err.Error())
					return
				}
				a.Toast("Requested summary from @" + m.Alias)
			},
		})
	}
	a.openModal(&Modal{
		mouseSelect: true,
		Filterable:  true,
		Title:       "Summarize Round · Choose Member",
		Placeholder: "Pick who should synthesize this round…",
		Items:       items,
		Hint:        "Enter summarize   Esc cancel",
	})
}

func (a *App) openGroupRemovePickerModal(v *groupPaneView) {
	if a.mgr == nil || v == nil || strings.TrimSpace(v.groupID) == "" {
		return
	}
	eng, err := a.mgr.GroupEngine()
	if err != nil {
		a.Toast("Group error: " + err.Error())
		return
	}
	members, err := eng.Store().ListMembers(v.groupID)
	if err != nil {
		a.Toast(err.Error())
		return
	}
	if len(members) == 0 {
		a.Toast("No members to remove")
		return
	}
	items := make([]ModalItem, 0, len(members))
	for _, mem := range members {
		m := mem
		items = append(items, ModalItem{
			Label:  "@" + m.Alias,
			Detail: m.AgentID + a.dotSep() + m.Source,
			Badge:  "remove",
			Value:  m.Alias + " " + m.AgentID + " " + m.Role,
			Action: func() {
				a.confirmRemoveGroupTarget(v.groupID, m)
			},
		})
	}
	a.openModal(&Modal{
		mouseSelect: true,
		Filterable:  true,
		Title:       "Remove Member",
		Placeholder: "Select member to remove…",
		Items:       items,
		Hint:        "Enter confirm removal   Esc cancel",
	})
}

func (a *App) openGroupAdminPickerModal(v *groupPaneView) {
	if a.mgr == nil || v == nil || strings.TrimSpace(v.groupID) == "" {
		return
	}
	eng, err := a.mgr.GroupEngine()
	if err != nil {
		a.Toast("Group error: " + err.Error())
		return
	}
	members, err := eng.Store().ListMembers(v.groupID)
	if err != nil {
		a.Toast(err.Error())
		return
	}
	if len(members) == 0 {
		a.Toast("No members in group · use /add first")
		return
	}
	items := make([]ModalItem, 0, len(members))
	for _, mem := range members {
		m := mem
		nextAdmin := !m.Admin
		badge := "member"
		tone := toneMuted
		detail := "Grant direct task dispatch & @all"
		if m.Admin {
			badge = "★ admin"
			if a.ascii {
				badge = "* admin"
			}
			tone = toneAccent
			detail = "Revoke direct task dispatch & @all"
		}
		items = append(items, ModalItem{
			Label:     "@" + m.Alias,
			Detail:    detail,
			Badge:     badge,
			BadgeTone: tone,
			Active:    m.Admin,
			Value:     m.Alias + " " + m.AgentID,
			Action: func() {
				updated, uerr := a.mgr.UpdateGroupMember(context.Background(), group.UpdateMemberRequest{
					Group:  v.groupID,
					Member: m.ID,
					Admin:  &nextAdmin,
				})
				if uerr != nil {
					a.Toast(uerr.Error())
					return
				}
				a.groupList = sidebarGroupList{}
				if nextAdmin {
					a.Toast(fmt.Sprintf("Granted admin to @%s (can dispatch tasks & @all)", updated.Alias))
				} else {
					a.Toast(fmt.Sprintf("Revoked admin from @%s", updated.Alias))
				}
			},
		})
	}
	a.openModal(&Modal{
		mouseSelect: true,
		Filterable:  true,
		Title:       "Group Admins",
		Placeholder: "Toggle admin privilege for a member…",
		Items:       items,
		Hint:        "Enter toggle admin   Esc cancel",
	})
}

func (a *App) openGroupRetryPickerModal(v *groupPaneView) {
	if a.mgr == nil || v == nil || strings.TrimSpace(v.groupID) == "" {
		return
	}
	eng, err := a.mgr.GroupEngine()
	if err != nil {
		a.Toast("Group error: " + err.Error())
		return
	}
	r, err := eng.Store().Round(v.groupID, v.roundRef)
	if err != nil {
		a.Toast("No failed or timed-out dispatches to retry")
		return
	}
	msgByCode := make(map[string]group.Message, len(r.Messages))
	for _, m := range r.Messages {
		msgByCode[m.Code] = m
	}
	seenMember := make(map[string]bool)
	type candidate struct {
		msg  group.Message
		disp group.Dispatch
	}
	var cands []candidate
	for i := len(r.Dispatches) - 1; i >= 0; i-- {
		d := r.Dispatches[i]
		key := d.MemberID + ":" + d.PaneUID
		if seenMember[key] {
			continue
		}
		seenMember[key] = true
		if d.Status != group.DispatchFailed && d.Status != group.DispatchTimeout {
			continue
		}
		msg, ok := msgByCode[d.TriggerMsgCode]
		if !ok || msg.SenderType != group.SenderHuman {
			continue
		}
		cands = append(cands, candidate{msg: msg, disp: d})
	}
	if len(cands) == 0 {
		a.Toast("No failed or timed-out dispatches to retry")
		return
	}
	if len(cands) == 1 {
		a.confirmGroupDispatchRetry(eng, cands[0].msg, cands[0].disp)
		return
	}
	items := make([]ModalItem, 0, len(cands))
	for _, c := range cands {
		cand := c
		snippet := strings.Join(strings.Fields(cand.msg.Body), " ")
		if len(snippet) > 64 {
			snippet = truncateRunes(snippet, 63, "…")
		}
		items = append(items, ModalItem{
			Label:     "@" + cand.disp.MemberAlias + " · " + cand.disp.Status,
			Detail:    fmt.Sprintf("#%d: %s", cand.msg.GroupSeq, snippet),
			Badge:     "retry",
			BadgeTone: toneDanger,
			Value:     cand.disp.MemberAlias + " " + cand.disp.Status + " " + cand.msg.Body,
			Action: func() {
				a.confirmGroupDispatchRetry(eng, cand.msg, cand.disp)
			},
		})
	}
	a.openModal(&Modal{
		mouseSelect: true,
		Wide:        true,
		Filterable:  true,
		Title:       fmt.Sprintf("Retry Failed Member · Round #%d", r.Root),
		Placeholder: "Choose a dispatch to retry…",
		Items:       items,
		Hint:        "Enter confirm retry   Esc cancel",
	})
}

// Independent clients keep their modals on the client view between frames.
func (a *App) groupModalPost() func(func()) {
	return a.groupModalPostWithCleanup(nil)
}

// Shared state must be released on the UI loop even if the initiating
// independent client has disconnected before its result arrives.
func (a *App) groupModalPostWithCleanup(cleanup func()) func(func()) {
	independent, id := a.viewOverride, a.activeClientID
	return func(fn func()) {
		a.Post(func() {
			if cleanup != nil {
				cleanup()
			}
			if !independent {
				fn()
			} else if a.mirror != nil {
				if c := a.mirror.find(id); c != nil {
					a.withClientView(c, fn)
				}
			}
		})
	}
}
