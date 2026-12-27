package group

import (
	"fmt"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
)

func (m *Model) openManageMembersModal(ctx pane.Context) {
	roster := m.buildRoster()
	offline, visible := m.memberVisibilityCounts()
	p := kit.NewFuzzyPicker(m.paneUID+":manage_members", fmt.Sprintf("Manage Members — #%s (%d)", m.activeGroup.Name, len(roster)))
	p.Placeholder = "Find by name, role, model, or status…"
	hints := []kit.KeyHint{{Key: "Enter", Label: "Actions"}}
	if offline > 0 {
		hints = append(hints, kit.KeyHint{Key: "Ctrl+W", Label: fmt.Sprintf("Wake (%d)", offline)})
	}
	if visible > 0 {
		hints = append(hints, kit.KeyHint{Key: "Ctrl+H", Label: fmt.Sprintf("Hide (%d)", visible)})
	}
	hints = append(hints, kit.KeyHint{Key: "Ctrl+N", Label: "Add"}, kit.KeyHint{Key: "Esc", Label: "Close"})
	p.Modal.FooterHints = hints
	items := make([]kit.PickerItem, 0, len(roster)+1)
	for _, row := range roster {
		mem := row.member
		parts := []string{mem.AgentID}
		if mem.SkipHistory {
			parts = append(parts, "history off")
		}
		if mem.Admin {
			parts = append(parts, "admin")
		}
		if mdl := effectiveMemberModel(mem); mdl != "" {
			parts = append(parts, mdl)
		}
		if eff := effectiveMemberEffort(mem); eff != "" {
			parts = append(parts, eff)
		}
		if mem.Role != "" {
			parts = append(parts, mem.Role)
		}
		stat := row.statusLabel()
		if mem.Hidden {
			stat += " · hidden"
		}
		items = append(items, kit.PickerItem{
			ID:       mem.ID,
			Title:    "@" + mem.Alias,
			Detail:   strings.Join(parts, " · "),
			Category: stat,
			Keywords: mem.Alias + " " + strings.Join(parts, " ") + " " + stat,
			Data:     mem,
		})
	}
	items = append(items, kit.PickerItem{
		ID:       "__add__",
		Title:    "+ Add Member…",
		Detail:   "Launch an agent or attach a running pane",
		Category: "Action",
	})
	p.SetItems(items)
	m.picker = p
	m.activeModal = modalManageMembers
	_ = ctx
}

func (m *Model) openRemovePickerModal() {
	p := kit.NewFuzzyPicker(m.paneUID+":remove", "Remove Member from #"+m.activeGroup.Name)
	items := make([]kit.PickerItem, 0, len(m.members))
	for _, mem := range m.members {
		items = append(items, kit.PickerItem{
			ID:       mem.ID,
			Title:    "@" + mem.Alias,
			Detail:   fmt.Sprintf("%s (%s · %s)", mem.DisplayName, mem.Source, mem.Status),
			Category: mem.AgentID,
			Data:     mem,
		})
	}
	p.SetItems(items)
	m.picker = p
	m.activeModal = modalRemovePicker
}

func (m *Model) openAdminPickerModal(ctx pane.Context) {
	if len(m.members) == 0 {
		m.setNotice(kit.ToneWarning, "No members in group · use /add first", ctx)
		return
	}
	p := kit.NewFuzzyPicker(m.paneUID+":admin", "Toggle Member Admin")
	items := make([]kit.PickerItem, 0, len(m.members))
	for _, mem := range m.members {
		action := "Grant admin"
		if mem.Admin {
			action = "Revoke admin ★"
		}
		items = append(items, kit.PickerItem{
			ID:       mem.ID,
			Title:    "@" + mem.Alias,
			Detail:   action + " · " + mem.DisplayName,
			Category: mem.AgentID,
			Data:     mem,
		})
	}
	p.SetItems(items)
	m.picker = p
	m.activeModal = modalAdminPicker
}

func (m *Model) confirmRemoveMember(mem appport.GroupMemberSummary) {
	cp := mem
	m.pendingRemoveMember = &cp
	opts := []kit.ConfirmOption{
		{ID: "remove_keep", Key: "y", Label: "Remove (Keep Pane)", Tone: kit.ToneWarning, Primary: true},
	}
	if mem.Source != "attached" && strings.TrimSpace(mem.PaneUID) != "" {
		opts = append(opts, kit.ConfirmOption{ID: "remove_close", Key: "c", Label: "Remove & Close Pane", Tone: kit.ToneError})
	}
	opts = append(opts, kit.ConfirmOption{ID: "cancel", Key: "n", Label: "Cancel", Tone: kit.ToneNeutral})
	m.activeModal = modalConfirmRemoveMember
	m.confirmModal = kit.NewConfirmModal(
		m.paneUID+":rm_mem",
		"Remove @"+mem.Alias+"?",
		fmt.Sprintf("Remove @%s (%s) from #%s?", mem.Alias, mem.DisplayName, m.activeGroup.Name),
		opts...,
	)
}

func (m *Model) confirmRetryDispatch(disp appport.GroupDispatch, origMsg *appport.GroupMessageSummary) {
	cp := disp
	m.pendingRetryDispatch = &cp
	m.pendingRetryMsg = origMsg
	var details []string
	if origMsg != nil {
		details = append(details,
			fmt.Sprintf("Round #%d · request #%d · %s", origMsg.RoundSeq, origMsg.GroupSeq, disp.Status),
			"Check for work already performed. This uses one more dispatch.",
			"Original request:",
			origMsg.Body,
		)
	} else {
		details = append(details,
			fmt.Sprintf("Trigger: %s · %s (%s)", disp.TriggerMsgCode, disp.Status, disp.ErrorText),
			"Check for work already performed. This uses one more dispatch.",
		)
	}
	m.activeModal = modalConfirmRetryDispatch
	cm := kit.NewConfirmModal(
		m.paneUID+":retry_disp",
		"Retry Dispatch?",
		fmt.Sprintf("Retry only @%s?", disp.MemberAlias),
		kit.ConfirmOption{ID: "retry", Key: "y", Label: "Retry", Tone: kit.ToneWarning, Primary: true},
		kit.ConfirmOption{ID: "cancel", Key: "n", Label: "Cancel", Tone: kit.ToneNeutral},
	)
	cm.Details = details
	m.confirmModal = cm
}

func (m *Model) openMemberContextMenu(mem appport.GroupMemberSummary, x, y int) {
	isOffline := strings.EqualFold(mem.Status, "offline") || strings.TrimSpace(mem.PaneUID) == ""
	var items []kit.MenuItem

	// Compact 1–2 line member summary header instead of 8 separate read-only rows.
	var line1 []string
	if mem.AgentID != "" {
		line1 = append(line1, mem.AgentID)
	}
	if mdl := effectiveMemberModel(mem); mdl != "" {
		line1 = append(line1, mdl)
	}
	if eff := shortEffortBadge(mem.EffectiveEffort, mem.ReasoningEffort); eff != "" {
		line1 = append(line1, eff)
	}
	if len(line1) > 0 {
		items = append(items, kit.MenuItem{Label: strings.Join(line1, " · "), Disabled: true})
	}
	var line2 []string
	if role := strings.TrimSpace(mem.Role); role != "" {
		line2 = append(line2, role)
	}
	if mem.PrivilegeMode != "" {
		line2 = append(line2, mem.PrivilegeMode)
	}
	if mem.Admin {
		line2 = append(line2, "admin ★")
	}
	if mem.Source != "" {
		line2 = append(line2, mem.Source)
	}
	if mem.Hidden || mem.ManagedHidden {
		line2 = append(line2, "bg")
	}
	if mem.WorktreeMode == "worktree" {
		line2 = append(line2, "wt")
	}
	if len(line2) > 0 {
		items = append(items, kit.MenuItem{Label: strings.Join(line2, " · "), Disabled: true})
	}
	if mem.LaunchWarning != "" {
		items = append(items, kit.MenuItem{Label: "⚠ " + mem.LaunchWarning, Tone: kit.ToneWarning, Disabled: true})
	}
	items = append(items, kit.MenuItem{Divider: true})
	if isOffline {
		items = append(items,
			kit.MenuItem{ID: "mem:reopen", Label: "Reopen pane", Icon: "▶", Data: mem},
			kit.MenuItem{ID: "mem:reopen_bg", Label: "Reopen in background", Icon: "◌", Data: mem},
		)
	} else {
		items = append(items, kit.MenuItem{ID: "mem:open", Label: "Jump to pane", Icon: "→", Data: mem})
		if !mem.Hidden {
			items = append(items, kit.MenuItem{ID: "mem:hide", Label: "Hide pane (keep alive)", Icon: "◌", Data: mem})
		}
		if mem.Source != "attached" {
			items = append(items, kit.MenuItem{ID: "mem:restart", Label: "Restart member", Icon: "↻", Data: mem})
		}
	}
	admLbl := "Grant admin ★"
	if mem.Admin {
		admLbl = "Revoke admin"
	}
	items = append(items,
		kit.MenuItem{Divider: true},
		kit.MenuItem{ID: "mem:mention", Label: "Mention @" + mem.Alias, Icon: "@", Data: mem},
		kit.MenuItem{ID: "mem:admin", Label: admLbl, Icon: "★", Data: mem},
		kit.MenuItem{ID: "mem:edit", Label: "Edit member…", Icon: "✎", Data: mem},
		kit.MenuItem{Divider: true},
		kit.MenuItem{ID: "mem:remove", Label: "Remove member…", Icon: "×", Tone: kit.ToneError, Data: mem},
	)
	m.contextMenu.Open("@"+mem.Alias, x, y, false, items)
	m.activeModal = modalContextMenu
}

func (m *Model) openMessageContextMenu(msg appport.GroupMessageSummary, x, y int) {
	var items []kit.MenuItem
	if msg.RoundSeq > 0 {
		items = append(items, kit.MenuItem{
			ID:       "msg:focus_round",
			Label:    fmt.Sprintf("Focus round #%d", msg.RoundSeq),
			Icon:     "◎",
			Shortcut: "R",
			Data:     msg,
		})
	}
	items = append(items, kit.MenuItem{
		ID:       "msg:reply",
		Label:    fmt.Sprintf("Reply to #%d", msg.GroupSeq),
		Icon:     "↳",
		Shortcut: "r",
		Data:     msg,
	})
	if !isHumanSenderType(msg.SenderType) && !strings.EqualFold(msg.SenderType, "system") && strings.TrimSpace(msg.SenderAlias) != "" {
		items = append(items, kit.MenuItem{
			ID:       "msg:jump_sender",
			Label:    "Jump to @" + msg.SenderAlias,
			Icon:     "→",
			Shortcut: "o",
			Data:     msg,
		})
	}
	items = append(items, kit.MenuItem{
		ID:       "msg:copy",
		Label:    "Copy message body",
		Icon:     "⎘",
		Shortcut: "y",
		Data:     msg,
	})
	title := msg.Code
	if msg.GroupSeq > 0 {
		title = fmt.Sprintf("#%d · %s", msg.GroupSeq, msg.Code)
	}
	m.contextMenu.Open(title, x, y, false, items)
	m.activeModal = modalContextMenu
}
