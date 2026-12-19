package tui

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"dodo/internal/core"
	"dodo/internal/group"
)

func (a *App) openGroupAddMemberModal(groupID string) {
	if a.mgr == nil || strings.TrimSpace(groupID) == "" {
		return
	}
	m := &Modal{
		Title:       "Add Agent to Group",
		Filterable:  true,
		Loading:     true,
		Wide:        true,
		Placeholder: "Search running panes or recognized agents…",
		Hint:        "Enter configure & add   Esc cancel",
	}
	a.openModal(m)
	a.spawnBG(func(ctx context.Context) {
		cands, err := a.mgr.ListGroupCandidates(groupID)
		a.Post(func() {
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
				if cand.AlreadyInGroup != "" {
					detailParts = append(detailParts, "joined as @"+cand.AlreadyInGroup)
				}
				items = append(items, ModalItem{
					Label:  label,
					Detail: strings.Join(detailParts, a.dotSep()),
					Badge:  badge,
					Value:  cand.AgentID + " " + cand.DisplayName + " " + cand.PaneRef,
					Action: func() {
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
		fields = append(fields,
			newSelectField("worktree", "Workspace", []string{"Shared workspace", "New Git worktree"}, 0),
			newToggleField("hidden", "Keep pane hidden (background)", true),
		)
	}
	fm := &FormModal{
		Title:       "Add " + cand.DisplayName,
		Subtitle:    "Press Enter to join with defaults",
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
				AutoSuffixAlias: true,
			}
			if cand.Kind == "running_pane" {
				req.Source = group.SourceAttached
				req.Pane = cand.PaneUID
			} else {
				req.Source = group.SourceSpawned
				req.AgentID = cand.AgentID
				if values["worktree"] == "New Git worktree" {
					req.WorktreeMode = group.WorktreeIsolated
				} else {
					req.WorktreeMode = group.WorktreeShared
				}
				hidden := bools["hidden"]
				req.ManagedHidden = &hidden
			}
			a.Toast("Adding @" + alias + "…")
			a.spawnBG(func(ctx context.Context) {
				mem, err := a.mgr.AddGroupMember(ctx, req)
				a.Post(func() {
					if err != nil {
						a.Toast("Add failed: " + err.Error())
						return
					}
					a.Toast(fmt.Sprintf("Added @%s (%s)", mem.Alias, mem.AgentID))
				})
			})
			return nil
		},
	}
	a.openFormModal(fm)
}

func (a *App) openGroupSwitcherModal(paneID int) {
	groups, err := a.mgr.ListGroups()
	if err != nil {
		a.Toast("Failed to list groups: " + err.Error())
		return
	}
	items := make([]ModalItem, 0, len(groups)+1)
	items = append(items, ModalItem{
		Label:  "+ New Group…",
		Detail: "Create a new multi-agent channel",
		Action: func() { a.openGroupCreateModal(paneID) },
	})
	for _, grp := range groups {
		g := grp
		badge := fmt.Sprintf("%d members", g.MemberCount)
		if g.LoopGuard.Paused {
			badge = "paused"
		}
		items = append(items, ModalItem{
			Label:  "#" + g.Name,
			Detail: g.Topic,
			Badge:  badge,
			Value:  g.Name + " " + g.Topic,
			Action: func() {
				a.openGroupPaneWithID(g.ID)
			},
		})
	}
	a.openModal(&Modal{
		Title:       "Agent Groups",
		Filterable:  true,
		Items:       items,
		Placeholder: "Switch group or create new…",
		Hint:        "Enter open   Esc cancel",
	})
}

func (a *App) openGroupCreateModal(paneID int) {
	fm := &FormModal{
		Title:       "Create Agent Group",
		SubmitLabel: "Create",
		Fields: []FormField{
			newTextField("name", "Group Name", "e.g. auth-review", "", true),
			newTextField("topic", "Topic (optional)", "e.g. Review token middleware", "", false),
			newTextField("hops", "Max Agent Hops", "3", "3", false),
			newSelectField("mode", "Dispatch Mode", []string{"parallel", "sequential"}, 0),
		},
		OnSubmit: func(values map[string]string, _ map[string]bool) error {
			eng, err := a.mgr.GroupEngine()
			if err != nil {
				return err
			}
			pol := group.DefaultPolicy()
			if n, err := strconv.Atoi(strings.TrimSpace(values["hops"])); err == nil && n >= 0 {
				pol.MaxAgentHops = n
			}
			pol.DispatchMode = values["mode"]
			g, err := eng.Store().CreateGroup(values["name"], values["topic"], 0, pol)
			if err != nil {
				return err
			}
			a.openGroupPaneWithID(g.ID)
			a.Toast("Created #" + g.Name)
			return nil
		},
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
	}
	fm := &FormModal{
		Title:       "Group Policy · #" + g.Name,
		SubmitLabel: "Save",
		Fields: []FormField{
			newToggleField("requireMention", "Require @mention to invoke agents", g.Policy.RequireMention),
			newToggleField("allowAgentMentions", "Allow agent-to-agent @mentions", g.Policy.AllowAgentMentions),
			newTextField("maxHops", "Max consecutive agent hops", "3", strconv.Itoa(g.Policy.MaxAgentHops), false),
			newSelectField("mode", "Dispatch mode", []string{"parallel", "sequential"}, modeIdx),
			newTextField("timeout", "Reply timeout (seconds)", "300", strconv.Itoa(g.Policy.ReplyTimeoutSec), false),
		},
		OnSubmit: func(values map[string]string, bools map[string]bool) error {
			pol := g.Policy
			pol.RequireMention = bools["requireMention"]
			pol.AllowAgentMentions = bools["allowAgentMentions"]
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

func (a *App) openGroupMemberMenu(r core.Rect, groupID string, m group.Member) {
	items := []ModalItem{
		{
			Label:  "Jump to pane",
			Detail: m.PaneRef,
			Action: func() { a.jumpToGroupMember(m) },
		},
		{
			Label: "Rename alias…",
			Action: func() {
				a.openModal(&Modal{
					Title:       "Rename @" + m.Alias,
					Placeholder: m.Alias,
					OnSubmit: func(raw string) {
						eng, err := a.mgr.GroupEngine()
						if err != nil {
							return
						}
						if _, err := eng.Store().UpdateMember(groupID, m.Alias, func(mm *group.Member) error {
							mm.Alias = raw
							return nil
						}); err != nil {
							a.Toast(err.Error())
							return
						}
						a.Toast("Renamed to @" + group.NormalizeAlias(raw))
					},
				})
			},
		},
		{
			Label: "Edit role…",
			Action: func() {
				a.openModal(&Modal{
					Title:       "Role for @" + m.Alias,
					Placeholder: m.Role,
					OnSubmit: func(raw string) {
						eng, err := a.mgr.GroupEngine()
						if err != nil {
							return
						}
						if _, err := eng.Store().UpdateMember(groupID, m.Alias, func(mm *group.Member) error {
							mm.Role = strings.TrimSpace(raw)
							return nil
						}); err != nil {
							a.Toast(err.Error())
							return
						}
						a.Toast("Updated role for @" + m.Alias)
					},
				})
			},
		},
		{
			Label:  "Remove from group",
			Detail: m.Source,
			Action: func() { a.confirmRemoveGroupMember(groupID, m.Alias) },
		},
	}
	a.openModal(&Modal{
		Title: "@" + m.Alias + " (" + m.AgentID + ")",
		Items: items,
		Hint:  "Enter select   Esc cancel",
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
	if target.Source == group.SourceSpawned {
		a.openConfirmModal(
			"Remove @"+target.Alias+"?",
			"Close its managed pane too? (Worktree files are always preserved.)",
			"Remove & Close",
			func() {
				if _, err := a.mgr.RemoveGroupMember(groupID, target.Alias, true); err != nil {
					a.Toast(err.Error())
					return
				}
				a.Toast("Removed @" + target.Alias)
			},
		)
		return
	}
	if _, err := a.mgr.RemoveGroupMember(groupID, target.Alias, false); err != nil {
		a.Toast(err.Error())
		return
	}
	a.Toast("Detached @" + target.Alias + " (pane kept running)")
}
