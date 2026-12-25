package tui

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"dodo/internal/config"
	"dodo/internal/core"
	"dodo/internal/group"
	o "dodo/internal/orchestration"
	"github.com/gdamore/tcell/v3"
)

func (c *modalController) openGroupPolicyModal(groupID string) {
	a := c.a
	if a.groupMessagingPort() == nil {
		a.Toast(errGroupUnavailable.Error())
		return
	}
	gp, err := requireGroupQueryPort(a.groupQueryPort())
	if err != nil {
		return
	}
	g, err := gp.GetGroup(groupID)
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
			if _, err := a.groupMessagingPort().UpdateGroupPolicy(g.ID, pol); err != nil {
				return err
			}
			a.Toast("Saved policy for #" + g.Name)
			return nil
		},
	}
	a.gitCtrl.openFormModal(fm)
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

func (c *modalController) openGroupGoalModal(v *groupPaneView) {
	a := c.a
	if a.groupMessagingPort() == nil {
		a.Toast(errGroupUnavailable.Error())
		return
	}
	if v == nil || strings.TrimSpace(v.groupID) == "" {
		return
	}
	gp, err := requireGroupMemberPort(a.groupMemberPort())
	if err != nil {
		a.Toast("Group error: " + err.Error())
		return
	}
	members, err := gp.ListMembers(v.groupID)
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
			res, err := a.groupMessagingPort().StartGroupGoal(group.GroupGoalInput{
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
	a.gitCtrl.openFormModal(fm)
}

func (c *modalController) openGroupMemberMenu(r core.Rect, groupID string, m group.Member) {
	a := c.a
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
			Action: func() { a.groupCtrl.jumpToGroupMember(m) },
		})
		if !m.Hidden && a.workspaceQueryPort() != nil && a.groupMemberPort() != nil {
			items = append(items, ModalItem{Label: "Hide in background", Detail: "Keep session running", Action: func() { a.groupCtrl.hideGroupSession(a.workspaceQueryPort().WorkerPaneID(m.PaneUID), groupID) }})
		}
	} else {
		items = append(items,
			ModalItem{Label: "Reopen pane", Detail: "Relaunch with saved settings", Action: func() { a.groupCtrl.reopenGroupMember(m, true) }},
			ModalItem{Label: "Restart in background", Detail: "Keep session hidden", Action: func() { a.groupCtrl.reopenGroupMember(m, false) }},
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
				mp, err := requireGroupMemberPort(a.groupMemberPort())
				if err != nil {
					a.Toast(err.Error())
					return
				}
				updated, err := mp.UpdateGroupMember(context.Background(), group.UpdateMemberRequest{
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
		ModalItem{Label: "Edit member…", Action: func() { a.groupCtrl.editGroupMember(m) }},
		ModalItem{Label: "Remove from group", Detail: m.Source, Action: func() { c.confirmRemoveGroupTarget(groupID, m) }},
	)
	c.openModal(&Modal{mouseSelect: true,
		Title:     "@" + m.Alias + " (" + m.AgentID + ")",
		BodyLines: body,
		Items:     items,
		Hint:      "Enter select   Esc cancel",
	})
}

func (c *modalController) confirmRemoveGroupMember(groupID, alias string) {
	a := c.a
	mp, err := requireGroupMemberPort(a.groupMemberPort())
	if err != nil {
		return
	}
	norm := group.NormalizeAlias(alias)
	members, _ := mp.ListMembers(groupID)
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
	c.confirmRemoveGroupTarget(groupID, *target)
}

func (c *modalController) confirmRemoveGroupTarget(groupID string, target group.Member) {
	a := c.a
	remove := func(closePane bool) func() {
		return func() {
			mp, err := requireGroupMemberPort(a.groupMemberPort())
			if err != nil {
				a.Toast(err.Error())
				return
			}
			if _, err := mp.RemoveGroupMemberByID(groupID, target.ID, closePane); err != nil {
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
	c.openConfirmModal("Remove @"+target.Alias+"?", "Cancel group work and keep the pane open.", "Remove member", remove(false), extra...)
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

func (c *modalController) confirmGroupTask(gp GroupQueryPort, id, ref, arg string) {
	a := c.a
	if gp == nil || a.groupMemberPort() == nil || a.groupMessagingPort() == nil {
		a.Toast(errGroupUnavailable.Error())
		return
	}
	alias, spec, ok := strings.Cut(strings.TrimSpace(arg), " ")
	spec = strings.TrimSpace(spec)
	if !ok || spec == "" {
		a.Toast("Usage: /task @alias <instructions>")
		return
	}
	r, err := gp.Round(id, ref)
	if err != nil {
		a.Toast(err.Error())
		return
	}
	members, err := a.groupMemberPort().ListMembers(id)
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
		messages := a.groupMessagingPort()
		post := c.groupModalPost()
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
					out, err := messages.StartGroupTask(ctx, id, root, q)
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
			c.openConfirmDetailsModal(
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
		c.openModal(&Modal{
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

func (c *modalController) confirmGroupRetry(gp GroupQueryPort, id, ref, alias string) {
	a := c.a
	if gp == nil {
		a.Toast(errGroupUnavailable.Error())
		return
	}
	r, err := gp.Round(id, ref)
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
			c.confirmGroupDispatchRetry(a.groupDispatchPort(), m, d)
			return
		}
	}
	a.Toast("No failed or timed-out request to retry for this member")
}

// Bind the confirmation to the exact request displayed. Engine.Retry checks
// that the dispatch is still the latest attempt for the same member and pane.
func (c *modalController) confirmGroupDispatchRetry(gp GroupDispatchPort, m group.Message, d group.Dispatch) {
	a := c.a
	if gp == nil {
		a.Toast(errGroupUnavailable.Error())
		return
	}
	c.openConfirmDetailsModal("Retry only @"+d.MemberAlias+"?", []string{
		fmt.Sprintf("Round #%d%srequest #%d%s%s", m.RoundSeq, a.dotSep(), m.GroupSeq, a.dotSep(), d.Status),
		"Check for work already performed. This uses one more dispatch.",
		"Original request:", m.Body,
	}, "Retry", func() {
		if _, err := gp.Retry(d.ID); err != nil {
			a.Toast(err.Error())
			return
		}
		a.Toast("Retried @" + d.MemberAlias)
	})
}

func (c *modalController) openGroupDecisionsModal(v *groupPaneView) {
	a := c.a
	if v == nil || strings.TrimSpace(v.groupID) == "" {
		return
	}
	groupID := v.groupID
	gp, err := requireGroupQueryPort(a.groupQueryPort())
	if err != nil {
		a.Toast("Group error: " + err.Error())
		return
	}
	decisions, err := gp.ListDecisions(groupID, 0, 50)
	if err != nil {
		a.Toast(err.Error())
		return
	}
	gName := groupID
	if g, gerr := gp.GetGroup(groupID); gerr == nil {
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
				r, rerr := gp.Round(groupID, roundRef)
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
				c.openGroupRecordDecisionModal(v)
				return true
			}
			return false
		},
	}
	if len(items) == 0 {
		m.BodyLines = []string{"No decisions recorded yet. Press Ctrl+N or use /decision <outcome> to pin one."}
	}
	c.openModal(m)
}

func (c *modalController) openGroupRecordDecisionModal(v *groupPaneView) {
	a := c.a
	if a.groupMessagingPort() == nil {
		a.Toast(errGroupUnavailable.Error())
		return
	}
	if v == nil || strings.TrimSpace(v.groupID) == "" {
		return
	}
	gp, err := requireGroupQueryPort(a.groupQueryPort())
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
			r, rerr := gp.Round(v.groupID, v.roundRef)
			if rerr != nil {
				a.Toast(rerr.Error())
				return
			}
			if _, perr := a.groupMessagingPort().PostMessage(group.PostInput{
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
	c.openModal(m)
}
