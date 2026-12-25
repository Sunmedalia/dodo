package tui

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"dodo/internal/config"
	"dodo/internal/core"
	"dodo/internal/group"
)

func (ctrl *modalController) openGroupHelpModal(p *core.Pane, v *groupPaneView) {
	a := ctrl.a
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
						a.groupCtrl.handleGroupSlashCmd(p, v, cmd.name, "")
						return
					}
					v.input = []rune(cmd.name + " ")
					v.cursor = len(v.input)
					v.railFilterFocus = false
					a.focus = FocusGroupInput
					a.termUI.syncTerminalFocus()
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
	ctrl.openModal(&Modal{
		mouseSelect: true,
		Wide:        true,
		Filterable:  true,
		Title:       "Group Commands & Shortcuts",
		Placeholder: "Search commands, usage, or shortcuts…",
		Items:       items,
		Hint:        "Enter run or insert   Esc close",
	})
}

func (c *modalController) openGroupRoundPickerModal(v *groupPaneView) {
	a := c.a
	if v == nil || strings.TrimSpace(v.groupID) == "" {
		return
	}
	gp, err := requireGroupQueryPort(a.groupQueryPort())
	if err != nil {
		a.Toast("Group error: " + err.Error())
		return
	}
	rounds, err := gp.ListRecentRounds(v.groupID, 30)
	if err != nil {
		a.Toast(err.Error())
		return
	}
	gName := v.groupID
	if g, gerr := gp.GetGroup(v.groupID); gerr == nil {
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
	c.openModal(m)
}

func (c *modalController) openGroupCouncilModal(v *groupPaneView) {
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
			res, err := a.groupMessagingPort().StartCouncil(context.Background(), core.CouncilRequest{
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
	a.gitCtrl.openFormModal(fm)
}

func (c *modalController) openGroupSummarizePickerModal(v *groupPaneView) {
	a := c.a
	if a.groupDispatchPort() == nil {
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
				if _, err := a.groupDispatchPort().Summarize(v.groupID, v.roundRef, m.Alias); err != nil {
					a.Toast(err.Error())
					return
				}
				a.Toast("Requested summary from @" + m.Alias)
			},
		})
	}
	c.openModal(&Modal{
		mouseSelect: true,
		Filterable:  true,
		Title:       "Summarize Round · Choose Member",
		Placeholder: "Pick who should synthesize this round…",
		Items:       items,
		Hint:        "Enter summarize   Esc cancel",
	})
}

func (c *modalController) openGroupRemovePickerModal(v *groupPaneView) {
	a := c.a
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
				c.confirmRemoveGroupTarget(v.groupID, m)
			},
		})
	}
	c.openModal(&Modal{
		mouseSelect: true,
		Filterable:  true,
		Title:       "Remove Member",
		Placeholder: "Select member to remove…",
		Items:       items,
		Hint:        "Enter confirm removal   Esc cancel",
	})
}

func (c *modalController) openGroupAdminPickerModal(v *groupPaneView) {
	a := c.a
	if v == nil || strings.TrimSpace(v.groupID) == "" {
		return
	}
	mp, err := requireGroupMemberPort(a.groupMemberPort())
	if err != nil {
		a.Toast("Group error: " + err.Error())
		return
	}
	members, err := mp.ListMembers(v.groupID)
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
				updated, uerr := mp.UpdateGroupMember(context.Background(), group.UpdateMemberRequest{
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
	c.openModal(&Modal{
		mouseSelect: true,
		Filterable:  true,
		Title:       "Group Admins",
		Placeholder: "Toggle admin privilege for a member…",
		Items:       items,
		Hint:        "Enter toggle admin   Esc cancel",
	})
}

func (ctrl *modalController) openGroupRetryPickerModal(v *groupPaneView) {
	a := ctrl.a
	if v == nil || strings.TrimSpace(v.groupID) == "" {
		return
	}
	gp, err := requireGroupQueryPort(a.groupQueryPort())
	if err != nil {
		a.Toast("Group error: " + err.Error())
		return
	}
	r, err := gp.Round(v.groupID, v.roundRef)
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
		ctrl.confirmGroupDispatchRetry(a.groupDispatchPort(), cands[0].msg, cands[0].disp)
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
				ctrl.confirmGroupDispatchRetry(a.groupDispatchPort(), cand.msg, cand.disp)
			},
		})
	}
	ctrl.openModal(&Modal{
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
func (c *modalController) groupModalPost() func(func()) {
	return c.groupModalPostWithCleanup(nil)
}

// Shared state must be released on the UI loop even if the initiating
// independent client has disconnected before its result arrives.
func (ctrl *modalController) groupModalPostWithCleanup(cleanup func()) func(func()) {
	a := ctrl.a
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
