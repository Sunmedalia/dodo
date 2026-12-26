package group

import (
	"fmt"
	"slices"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/runtime"
)

var defaultEffortOptions = []string{"Default", "minimal", "low", "medium", "high", "max", "off"}

func (m *Model) openAddMemberPickerCmd(ctx pane.Context) runtime.Cmd {
	if m.activeGroupID == "" {
		m.setNotice(kit.ToneWarning, "Create or select a group first", ctx)
		return nil
	}
	if m.membersPort == nil {
		m.setNotice(kit.ToneError, "Group member port unavailable", ctx)
		return nil
	}
	p := kit.NewFuzzyPicker(m.paneUID+":add_member", "Add Member to #"+m.activeGroup.Name)
	p.Placeholder = "Loading available agents…"
	m.picker = p
	m.activeModal = modalAddMember
	return m.listCandidatesCmd(m.activeGroupID)
}

func (m *Model) handleCandidatesLoaded(msg groupCandidatesLoadedMsg, ctx pane.Context) {
	if msg.err != nil {
		m.setNotice(kit.ToneError, "Candidates load failed: "+msg.err.Error(), ctx)
		m.activeModal = modalNone
		m.picker = nil
		return
	}
	m.candidates = msg.cands
	if m.activeModal != modalAddMember || m.picker == nil {
		return
	}
	items := make([]kit.PickerItem, 0, len(msg.cands))
	for _, c := range msg.cands {
		if c.Unavailable != "" {
			continue
		}
		sub := c.AgentID
		if c.PaneRef != "" {
			sub += " · " + c.PaneRef
		}
		if c.AlreadyInGroup != "" {
			sub += " (already in group)"
		}
		items = append(items, kit.PickerItem{
			ID:       c.AgentID + ":" + c.PaneUID,
			Title:    c.DisplayName + " (@" + c.SuggestedAlias + ")",
			Detail:   sub,
			Category: c.Kind,
			Data:     c,
		})
	}
	m.picker.Placeholder = "Select agent to configure & add…"
	m.picker.SetItems(items)
}

func (m *Model) openAddMemberConfigForm(cand appport.GroupCandidate) runtime.Cmd {
	cp := cand
	m.pendingAddCand = &cp
	isSpawned := cand.Kind != "running_pane" && cand.PaneUID == ""

	fields := []kit.FormField{
		{ID: "alias", Label: "Alias", Kind: kit.FieldText, Required: true, Value: cand.SuggestedAlias, Placeholder: "e.g. reviewer"},
		{ID: "role", Label: "Role (optional)", Kind: kit.FieldText, Placeholder: "e.g. Security Reviewer"},
		{ID: "history", Label: "Include Group History", Kind: kit.FieldToggle, BoolValue: true},
		{ID: "admin", Label: "Admin (can wake peers)", Kind: kit.FieldToggle, BoolValue: false},
	}
	if isSpawned {
		modelOpts := m.modelOptionsFor(cand.AgentID)
		if len(modelOpts) > 1 {
			fields = append(fields, kit.FormField{ID: "model", Label: "Model Override", Kind: kit.FieldSelect, Value: modelOpts[0], Options: modelOpts})
		} else {
			fields = append(fields, kit.FormField{ID: "model", Label: "Model Override (blank=default)", Kind: kit.FieldText, Placeholder: "provider/model or CLI model ID"})
		}
		fields = append(fields,
			kit.FormField{ID: "effort", Label: "Reasoning Effort", Kind: kit.FieldSelect, Value: "Default", Options: append([]string(nil), defaultEffortOptions...)},
			kit.FormField{ID: "privilege", Label: "Privilege Mode", Kind: kit.FieldSelect, Value: "default", Options: []string{"default", "yolo", "readonly"}},
			kit.FormField{ID: "worktree", Label: "Workspace Mode", Kind: kit.FieldSelect, Value: "shared", Options: []string{"shared", "worktree"}},
			kit.FormField{ID: "hidden", Label: "Start Hidden (background)", Kind: kit.FieldToggle, BoolValue: true},
		)
	}

	fm := kit.NewFormModal(m.paneUID+":add_member_cfg", "Configure Member — "+cand.DisplayName)
	fm.Open("Add Member: "+cand.DisplayName, "Add Member", fields, cand)
	if isSpawned {
		agentID := cand.AgentID
		fm.OnChange = func(fieldID string, f *kit.FormModal) {
			if fieldID == "model" {
				m.restrictEffortOptions(f, agentID)
			}
		}
	}
	m.formModal = fm
	m.activeModal = modalAddMemberConfig

	if !isSpawned {
		return nil
	}
	if cand.AgentID == "dodo" {
		return m.loadNativeModelsCmd()
	}
	return m.loadMemberModelsCmd(m.activeGroupID, cand.AgentID, cand.BinaryPath)
}

func (m *Model) openEditMemberForm(mem appport.GroupMemberSummary) runtime.Cmd {
	cp := mem
	m.pendingEditMember = &cp
	isSpawned := mem.Source != "attached"

	fields := []kit.FormField{
		{ID: "alias", Label: "Alias", Kind: kit.FieldText, Required: true, Value: mem.Alias},
		{ID: "role", Label: "Role (blank clears)", Kind: kit.FieldText, Value: mem.Role},
		{ID: "history", Label: "Include Group History", Kind: kit.FieldToggle, BoolValue: !mem.SkipHistory},
		{ID: "admin", Label: "Admin", Kind: kit.FieldToggle, BoolValue: mem.Admin},
	}
	if isSpawned {
		curModel := mem.ModelOverride
		if mem.ProviderOverride != "" && mem.ModelOverride != "" && !strings.Contains(mem.ModelOverride, "/") {
			curModel = mem.ProviderOverride + "/" + mem.ModelOverride
		}
		modelOpts := m.modelOptionsFor(mem.AgentID)
		if curModel != "" && !slices.Contains(modelOpts, curModel) {
			modelOpts = append(modelOpts, curModel)
		}
		if len(modelOpts) > 1 {
			val := "Default"
			if curModel != "" {
				val = curModel
			}
			fields = append(fields, kit.FormField{ID: "model", Label: "Model Override", Kind: kit.FieldSelect, Value: val, Options: modelOpts})
		} else {
			fields = append(fields, kit.FormField{ID: "model", Label: "Model Override (blank=default)", Kind: kit.FieldText, Value: curModel})
		}
		curEffort := mem.ReasoningEffort
		if curEffort == "" {
			curEffort = "Default"
		}
		curPriv := mem.PrivilegeMode
		if curPriv == "" {
			curPriv = "default"
		}
		curWT := mem.WorktreeMode
		if curWT == "" {
			curWT = "shared"
		}
		fields = append(fields,
			kit.FormField{ID: "effort", Label: "Reasoning Effort", Kind: kit.FieldSelect, Value: curEffort, Options: append([]string(nil), defaultEffortOptions...)},
			kit.FormField{ID: "privilege", Label: "Privilege Mode", Kind: kit.FieldSelect, Value: curPriv, Options: []string{"default", "yolo", "readonly"}},
			kit.FormField{ID: "worktree", Label: "Workspace Mode", Kind: kit.FieldSelect, Value: curWT, Options: []string{"shared", "worktree"}},
			kit.FormField{ID: "apply", Label: "Apply Changes", Kind: kit.FieldSelect, Value: "Save (next reopen)", Options: []string{"Save (next reopen)", "Save & Restart now"}},
		)
	}

	fm := kit.NewFormModal(m.paneUID+":edit_member", "Edit Member — @"+mem.Alias)
	fm.Open("Edit @"+mem.Alias, "Save", fields, mem)
	if isSpawned {
		agentID := mem.AgentID
		fm.OnChange = func(fieldID string, f *kit.FormModal) {
			if fieldID == "model" {
				m.restrictEffortOptions(f, agentID)
			}
		}
	}
	m.formModal = fm
	m.activeModal = modalEditMember

	if !isSpawned {
		return nil
	}
	if mem.AgentID == "dodo" {
		return m.loadNativeModelsCmd()
	}
	return m.loadMemberModelsCmd(m.activeGroupID, mem.AgentID, "")
}

func (m *Model) modelOptionsFor(agentID string) []string {
	opts := []string{"Default"}
	if agentID == "dodo" {
		for _, id := range m.nativeModels {
			if !slices.Contains(opts, id) {
				opts = append(opts, id)
			}
		}
		return opts
	}
	if cat, ok := m.modelCatalogs[agentID]; ok {
		for _, id := range cat.Models {
			if !slices.Contains(opts, id) {
				opts = append(opts, id)
			}
		}
	}
	return opts
}

func (m *Model) handleMemberModelsLoaded(ev groupMemberModelsLoadedMsg) {
	if ev.err != nil {
		return
	}
	m.modelCatalogs[ev.agentID] = ev.res
	if m.formModal == nil || (m.activeModal != modalAddMemberConfig && m.activeModal != modalEditMember) {
		return
	}
	opts := m.modelOptionsFor(ev.agentID)
	if len(opts) > 1 {
		for i := range m.formModal.Fields {
			if m.formModal.Fields[i].ID == "model" {
				prev := m.formModal.FieldValue("model")
				if prev != "" && prev != "Default" && !slices.Contains(opts, prev) {
					opts = append(opts, prev)
				}
				m.formModal.Fields[i].Kind = kit.FieldSelect
				m.formModal.SetFieldOptions("model", opts, true)
				break
			}
		}
	}
	if ev.res.Warning != "" && m.formModal.Modal != nil {
		m.formModal.Modal.Subtitle = ev.res.Warning
	}
	m.restrictEffortOptions(m.formModal, ev.agentID)
}

func (m *Model) applyNativeModelsToOpenForm() {
	if m.formModal == nil || (m.activeModal != modalAddMemberConfig && m.activeModal != modalEditMember) {
		return
	}
	opts := m.modelOptionsFor("dodo")
	if len(opts) <= 1 {
		return
	}
	for i := range m.formModal.Fields {
		if m.formModal.Fields[i].ID == "model" {
			m.formModal.Fields[i].Kind = kit.FieldSelect
			m.formModal.SetFieldOptions("model", opts, true)
			break
		}
	}
}

func (m *Model) restrictEffortOptions(fm *kit.FormModal, agentID string) {
	if fm == nil {
		return
	}
	cat, ok := m.modelCatalogs[agentID]
	if !ok || len(cat.ModelLevels) == 0 {
		return
	}
	mdl := strings.TrimSpace(fm.FieldValue("model"))
	if allowed, exists := cat.ModelLevels[mdl]; exists && len(allowed) > 0 {
		opts := append([]string{"Default"}, allowed...)
		fm.SetFieldOptions("effort", opts, true)
		return
	}
	fm.SetFieldOptions("effort", defaultEffortOptions, true)
}

func (m *Model) openSummarizePickerModal() {
	p := kit.NewFuzzyPicker(m.paneUID+":summarize", "Choose Member to Summarize")
	items := make([]kit.PickerItem, 0, len(m.members))
	for _, mem := range m.members {
		items = append(items, kit.PickerItem{
			ID:       mem.Alias,
			Title:    "@" + mem.Alias,
			Detail:   mem.DisplayName + " · " + mem.Status,
			Category: mem.AgentID,
			Data:     mem.Alias,
		})
	}
	p.SetItems(items)
	m.picker = p
	m.activeModal = modalSummarize
}

func (m *Model) openRetryPickerModal(ctx pane.Context) {
	var items []kit.PickerItem
	seen := map[string]bool{}
	addList := func(list []appport.GroupDispatch) {
		for _, d := range list {
			st := strings.ToLower(d.Status)
			if (st != "failed" && st != "timeout") || seen[d.ID] {
				continue
			}
			seen[d.ID] = true
			items = append(items, kit.PickerItem{
				ID:       d.ID,
				Title:    fmt.Sprintf("@%s (%s)", d.MemberAlias, st),
				Detail:   d.TriggerMsgCode + " · " + d.ErrorText,
				Category: "Retry",
				Data:     d,
			})
		}
	}
	for _, list := range m.historyDisp {
		addList(list)
	}
	addList(m.dispatches)
	if len(items) == 0 {
		m.setNotice(kit.ToneInfo, "No failed or timed-out dispatches to retry", ctx)
		return
	}
	p := kit.NewFuzzyPicker(m.paneUID+":retry", "Retry Failed Dispatch")
	p.SetItems(items)
	m.picker = p
	m.activeModal = modalRetryPicker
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

func (m *Model) openAdminPickerModal() {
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

func (m *Model) confirmRetryDispatch(disp appport.GroupDispatch) {
	cp := disp
	m.pendingRetryDispatch = &cp
	m.activeModal = modalConfirmRetryDispatch
	m.confirmModal = kit.NewConfirmModal(
		m.paneUID+":retry_disp",
		"Retry Dispatch?",
		fmt.Sprintf("Retry @%s on %s? (%s)", disp.MemberAlias, disp.TriggerMsgCode, disp.ErrorText),
		kit.ConfirmOption{ID: "retry", Key: "y", Label: "Retry", Tone: kit.ToneWarning, Primary: true},
		kit.ConfirmOption{ID: "cancel", Key: "n", Label: "Cancel", Tone: kit.ToneNeutral},
	)
}

func (m *Model) openMemberContextMenu(mem appport.GroupMemberSummary, x, y int) {
	isOffline := strings.EqualFold(mem.Status, "offline") || strings.TrimSpace(mem.PaneUID) == ""
	var items []kit.MenuItem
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
			ID:    "msg:focus_round",
			Label: fmt.Sprintf("Focus round #%d", msg.RoundSeq),
			Icon:  "◎",
			Data:  msg,
		})
	}
	items = append(items,
		kit.MenuItem{ID: "msg:reply", Label: fmt.Sprintf("Reply to #%d", msg.GroupSeq), Icon: "↳", Data: msg},
		kit.MenuItem{ID: "msg:copy", Label: "Copy message body", Icon: "⎘", Data: msg},
	)
	m.contextMenu.Open(msg.Code, x, y, false, items)
	m.activeModal = modalContextMenu
}
