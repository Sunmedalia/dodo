package group

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"dodo/internal/appport"
	"dodo/internal/config"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/runtime"
)

// groupLaunchOptions mirrors internal/core/grouporch.GroupLaunchOptions without
// introducing a UI -> core/grouporch import cycle.
func groupLaunchOptions(agent string) (supportsModel bool, efforts []string) {
	switch strings.ToLower(strings.TrimSpace(agent)) {
	case config.NativeAgentID:
		return true, []string{"off", "low", "medium", "high", "max"}
	case "agy":
		return true, []string{"none", "low", "medium", "high", "xhigh", "max"}
	case "pi":
		return true, []string{"off", "minimal", "low", "medium", "high", "xhigh", "max"}
	case "claude":
		return true, []string{"low", "medium", "high", "xhigh", "max"}
	case "codex":
		return true, []string{"minimal", "low", "medium", "high", "xhigh"}
	case "grok":
		return true, []string{"low", "medium", "high"}
	case "copilot":
		return true, []string{"none", "minimal", "low", "medium", "high", "xhigh", "max"}
	case "omp":
		return true, []string{"off", "minimal", "low", "medium", "high", "xhigh", "max", "auto"}
	case "cline":
		return true, []string{"none", "low", "medium", "high", "xhigh"}
	case "amp":
		return true, []string{"low", "medium", "high", "xhigh", "max"}
	case "kimi":
		return true, []string{"on", "off"}
	case "droid":
		return true, []string{"low", "medium", "high"}
	case "opencode", "gemini", "aider", "qwen", "cursor", "kiro", "kilo", "goose":
		return true, nil
	}
	return false, nil
}

func groupEffortSupported(agent, level string) bool {
	_, levels := groupLaunchOptions(agent)
	if strings.EqualFold(agent, "codex") && (level == "max" || level == "ultra" || level == "persistent" || level == "none") {
		return true
	}
	return slices.Contains(levels, level)
}

func supportsWorkerAgent(agent string) bool {
	switch strings.ToLower(strings.TrimSpace(agent)) {
	case config.NativeAgentID, "codex", "claude", "gemini":
		return true
	default:
		return false
	}
}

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
		title := c.DisplayName
		var detailParts []string
		badge := c.Kind
		switch c.Kind {
		case "running_pane":
			title = fmt.Sprintf("Attach · %s", c.DisplayName)
			if c.PaneRef != "" {
				detailParts = append(detailParts, c.PaneRef)
			}
			if c.WorkspaceTitle != "" {
				detailParts = append(detailParts, c.WorkspaceTitle)
			}
			if c.State != "" {
				detailParts = append(detailParts, c.State)
			}
			badge = "attach"
		case "native":
			title = "Launch · Dodo (Built-in)"
			detailParts = append(detailParts, "native agent")
			badge = "hooked"
		default:
			title = fmt.Sprintf("Launch · %s", c.DisplayName)
			detailParts = append(detailParts, c.AgentID)
			if c.Hooked {
				badge = "hooked"
			} else if c.SupportsHook {
				badge = "unhooked"
			} else {
				badge = "pty"
			}
		}
		if c.Unavailable != "" {
			badge = "unavailable"
			detailParts = append([]string{c.Unavailable}, detailParts...)
		}
		if c.AlreadyInGroup != "" {
			detailParts = append(detailParts, "joined as @"+c.AlreadyInGroup)
		}
		items = append(items, kit.PickerItem{
			ID:       c.AgentID + ":" + c.PaneUID,
			Title:    title,
			Detail:   strings.Join(detailParts, " · "),
			Category: badge,
			Keywords: c.AgentID + " " + c.DisplayName + " " + c.SuggestedAlias + " " + c.PaneRef,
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
		{ID: "alias", Label: "Alias (@handle)", Kind: kit.FieldText, Required: true, Value: cand.SuggestedAlias, Placeholder: "e.g. reviewer"},
		{ID: "role", Label: "Role (optional)", Kind: kit.FieldText, Placeholder: "e.g. Security Reviewer"},
		{ID: "history", Label: "Send chat history", Kind: kit.FieldToggle, BoolValue: true},
		{ID: "admin", Label: "Group admin (can dispatch tasks & @all)", Kind: kit.FieldToggle, BoolValue: false},
	}
	if isSpawned {
		supportsModel, efforts := groupLaunchOptions(cand.AgentID)
		if cand.AgentID == config.NativeAgentID {
			modelOpts := m.modelOptionsFor(cand.AgentID)
			fields = append(fields, kit.FormField{ID: "model", Label: "Model", Kind: kit.FieldSelect, Value: modelOpts[0], Options: modelOpts})
		} else if supportsModel {
			modelOpts := m.modelOptionsFor(cand.AgentID)
			fields = append(fields, kit.FormField{
				ID:          "model",
				Label:       "Model",
				Kind:        kit.FieldCombo,
				Value:       "Default",
				Options:     modelOpts,
				Placeholder: "CLI default (or enter model ID)",
			})
		}
		if len(efforts) > 0 {
			effortOpts := append([]string{"Default"}, efforts...)
			fields = append(fields, kit.FormField{ID: "effort", Label: "Reasoning Effort", Kind: kit.FieldSelect, Value: "Default", Options: effortOpts})
		}
		if modes := config.GroupPrivilegeModes(cand.AgentID); len(modes) > 0 {
			fields = append(fields, kit.FormField{
				ID:      "privilege",
				Label:   "Privilege Mode (full = bypass where supported)",
				Kind:    kit.FieldSelect,
				Value:   modes[0],
				Options: append([]string(nil), modes...),
			})
		}
		fields = append(fields,
			kit.FormField{ID: "worktree", Label: "Workspace Mode", Kind: kit.FieldSelect, Value: "shared", Options: []string{"shared", "worktree"}},
			kit.FormField{ID: "hidden", Label: "Keep pane hidden (background)", Kind: kit.FieldToggle, BoolValue: true},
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
	if cand.AgentID == config.NativeAgentID {
		return m.loadNativeModelsCmd()
	}
	if supportsModel, _ := groupLaunchOptions(cand.AgentID); supportsModel {
		return m.loadMemberModelsCmd(m.activeGroupID, cand.AgentID, cand.BinaryPath)
	}
	return nil
}

func (m *Model) openEditMemberForm(mem appport.GroupMemberSummary) runtime.Cmd {
	cp := mem
	m.pendingEditMember = &cp
	isSpawned := mem.Source != "attached"
	isOnline := !strings.EqualFold(mem.Status, "offline") && strings.TrimSpace(mem.PaneUID) != ""

	fields := []kit.FormField{
		{ID: "alias", Label: "Alias", Kind: kit.FieldText, Required: true, Value: mem.Alias},
		{ID: "role", Label: "Role (blank clears)", Kind: kit.FieldText, Value: mem.Role},
		{ID: "history", Label: "Send chat history", Kind: kit.FieldToggle, BoolValue: !mem.SkipHistory},
		{ID: "admin", Label: "Group admin (can dispatch tasks & @all)", Kind: kit.FieldToggle, BoolValue: mem.Admin},
	}
	if isSpawned {
		supportsModel, efforts := groupLaunchOptions(mem.AgentID)
		curModel := mem.ModelOverride
		if mem.ProviderOverride != "" && mem.ModelOverride != "" && !strings.Contains(mem.ModelOverride, "/") {
			curModel = mem.ProviderOverride + "/" + mem.ModelOverride
		}
		if mem.AgentID == config.NativeAgentID {
			modelOpts := m.modelOptionsFor(mem.AgentID)
			if curModel != "" && !slices.Contains(modelOpts, curModel) {
				modelOpts = append(modelOpts, curModel)
			}
			val := "Default"
			if curModel != "" {
				val = curModel
			}
			fields = append(fields, kit.FormField{ID: "model", Label: "Model", Kind: kit.FieldSelect, Value: val, Options: modelOpts})
		} else if supportsModel {
			modelOpts := m.modelOptionsFor(mem.AgentID)
			val := curModel
			if val == "" {
				val = "Default"
			}
			fields = append(fields, kit.FormField{
				ID:          "model",
				Label:       "Model",
				Kind:        kit.FieldCombo,
				Value:       val,
				Options:     modelOpts,
				Placeholder: "CLI default (or enter model ID)",
			})
		}
		if len(efforts) > 0 {
			effortOpts := append([]string{"Default"}, efforts...)
			curEffort := mem.ReasoningEffort
			if curEffort == "" {
				curEffort = "Default"
			} else if !slices.Contains(effortOpts, curEffort) {
				effortOpts = append(effortOpts, curEffort)
			}
			fields = append(fields, kit.FormField{ID: "effort", Label: "Reasoning Effort", Kind: kit.FieldSelect, Value: curEffort, Options: effortOpts})
		}
		if modes := config.GroupPrivilegeModes(mem.AgentID); len(modes) > 0 {
			curPriv := mem.PrivilegeMode
			if curPriv == "" || !slices.Contains(modes, curPriv) {
				curPriv = modes[0]
			}
			fields = append(fields, kit.FormField{
				ID:      "privilege",
				Label:   "Privilege Mode (full = bypass where supported)",
				Kind:    kit.FieldSelect,
				Value:   curPriv,
				Options: append([]string(nil), modes...),
			})
		}
		curWT := mem.WorktreeMode
		if curWT == "" {
			curWT = "shared"
		}
		fields = append(fields,
			kit.FormField{ID: "worktree", Label: "Workspace Mode", Kind: kit.FieldSelect, Value: curWT, Options: []string{"shared", "worktree"}},
		)
		if isOnline {
			fields = append(fields, kit.FormField{
				ID:      "apply",
				Label:   "Apply Changes",
				Kind:    kit.FieldSelect,
				Value:   "Save (next reopen)",
				Options: []string{"Save (next reopen)", "Save & Restart now"},
			})
		}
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
	if mem.AgentID == config.NativeAgentID {
		return m.loadNativeModelsCmd()
	}
	if supportsModel, _ := groupLaunchOptions(mem.AgentID); supportsModel {
		return m.loadMemberModelsCmd(m.activeGroupID, mem.AgentID, "")
	}
	return nil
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
				// Preserve FieldCombo for external CLIs so custom model IDs remain editable.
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
	opts := m.modelOptionsFor(config.NativeAgentID)
	if len(opts) <= 1 {
		return
	}
	for i := range m.formModal.Fields {
		if m.formModal.Fields[i].ID == "model" {
			m.formModal.SetFieldOptions("model", opts, true)
			break
		}
	}
}

func (m *Model) restrictEffortOptions(fm *kit.FormModal, agentID string) {
	if fm == nil {
		return
	}
	_, baseEfforts := groupLaunchOptions(agentID)
	if len(baseEfforts) == 0 {
		return
	}
	baseOpts := append([]string{"Default"}, baseEfforts...)
	cat, ok := m.modelCatalogs[agentID]
	if !ok || len(cat.ModelLevels) == 0 {
		fm.SetFieldOptions("effort", baseOpts, true)
		return
	}
	mdl := strings.TrimSpace(fm.FieldValue("model"))
	if allowed, exists := cat.ModelLevels[mdl]; exists && len(allowed) > 0 {
		opts := []string{"Default"}
		for _, lvl := range allowed {
			if groupEffortSupported(agentID, lvl) && !slices.Contains(opts, lvl) {
				opts = append(opts, lvl)
			}
		}
		fm.SetFieldOptions("effort", opts, true)
		return
	}
	fm.SetFieldOptions("effort", baseOpts, true)
}

func (m *Model) openSummarizePickerModal(ctx pane.Context) {
	if len(m.members) == 0 {
		m.setNotice(kit.ToneWarning, "No members in group · use /add first", ctx)
		return
	}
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

type retryCandidate struct {
	disp appport.GroupDispatch
	msg  *appport.GroupMessageSummary
}

func (m *Model) messageByCode(code string) *appport.GroupMessageSummary {
	for i := range m.messages {
		if m.messages[i].Code == code {
			cp := m.messages[i]
			return &cp
		}
	}
	return nil
}

func isHumanSenderType(senderType string) bool {
	s := strings.ToLower(strings.TrimSpace(senderType))
	return s == "human" || s == "user" || s == ""
}

func (m *Model) handleRetryRoundLoaded(ev groupRetryRoundLoadedMsg, ctx pane.Context) {
	if ev.groupID != m.activeGroupID {
		return
	}
	if ev.err != nil {
		// Fallback to local cache if mock/old server returned error.
		if ev.alias != "" {
			if disp, ok := m.findLatestFailedDispatch(ev.alias, ev.roundRef); ok {
				m.confirmRetryDispatch(disp, m.messageByCode(disp.TriggerMsgCode))
				return
			}
		} else {
			m.openRetryPickerModal(ctx)
			return
		}
		m.setNotice(kit.ToneWarning, "No failed or timed-out dispatches to retry", ctx)
		return
	}
	msgByCode := make(map[string]appport.GroupMessageSummary, len(ev.round.Messages))
	for _, msg := range ev.round.Messages {
		msgByCode[msg.Code] = msg
	}
	normAlias := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(ev.alias), "@"))
	seenKey := make(map[string]bool)
	var cands []retryCandidate
	for i := len(ev.round.Dispatches) - 1; i >= 0; i-- {
		d := ev.round.Dispatches[i]
		if normAlias != "" && !strings.EqualFold(d.MemberAlias, normAlias) {
			continue
		}
		key := d.MemberID + ":" + d.PaneUID
		if d.MemberID == "" && d.PaneUID == "" {
			key = "alias:" + strings.ToLower(d.MemberAlias)
		}
		if seenKey[key] {
			continue
		}
		seenKey[key] = true
		st := strings.ToLower(strings.TrimSpace(d.Status))
		if st != "failed" && st != "timeout" {
			continue
		}
		msg, hasMsg := msgByCode[d.TriggerMsgCode]
		if hasMsg && !isHumanSenderType(msg.SenderType) {
			if normAlias != "" {
				m.setNotice(kit.ToneWarning, "Start a new request to retry a peer handoff", ctx)
				return
			}
			continue
		}
		var msgPtr *appport.GroupMessageSummary
		if hasMsg {
			cp := msg
			msgPtr = &cp
		}
		cands = append(cands, retryCandidate{disp: d, msg: msgPtr})
	}
	// Fallback for minimal mock ports whose GetGroupRound omits Dispatches.
	if len(cands) == 0 && len(ev.round.Dispatches) == 0 {
		if normAlias != "" {
			if disp, ok := m.findLatestFailedDispatch(normAlias, ev.roundRef); ok {
				m.confirmRetryDispatch(disp, m.messageByCode(disp.TriggerMsgCode))
				return
			}
		} else {
			m.openRetryPickerModal(ctx)
			return
		}
	}
	if len(cands) == 0 {
		m.setNotice(kit.ToneInfo, "No failed or timed-out dispatches to retry", ctx)
		return
	}
	if len(cands) == 1 {
		m.confirmRetryDispatch(cands[0].disp, cands[0].msg)
		return
	}
	items := make([]kit.PickerItem, 0, len(cands))
	for _, c := range cands {
		det := c.disp.TriggerMsgCode + " · " + c.disp.ErrorText
		if c.msg != nil {
			snip := strings.Join(strings.Fields(c.msg.Body), " ")
			if rs := []rune(snip); len(rs) > 64 {
				snip = string(rs[:63]) + "…"
			}
			det = fmt.Sprintf("#%d: %s", c.msg.GroupSeq, snip)
		}
		items = append(items, kit.PickerItem{
			ID:       c.disp.ID,
			Title:    fmt.Sprintf("@%s · %s", c.disp.MemberAlias, c.disp.Status),
			Detail:   det,
			Category: "Retry",
			Data:     c,
		})
	}
	title := "Retry Failed Dispatch"
	if ev.round.Root > 0 {
		title = fmt.Sprintf("Retry Failed Member · Round #%d", ev.round.Root)
	}
	p := kit.NewFuzzyPicker(m.paneUID+":retry", title)
	p.SetItems(items)
	m.picker = p
	m.activeModal = modalRetryPicker
}

func (m *Model) openRetryPickerModal(ctx pane.Context) {
	var all []appport.GroupDispatch
	for _, list := range m.historyDisp {
		all = append(all, list...)
	}
	all = append(all, m.dispatches...)
	seenKey := map[string]bool{}
	var cands []retryCandidate
	for i := len(all) - 1; i >= 0; i-- {
		d := all[i]
		key := d.MemberID + ":" + d.PaneUID
		if d.MemberID == "" && d.PaneUID == "" {
			key = "alias:" + strings.ToLower(d.MemberAlias)
		}
		if seenKey[key] {
			continue
		}
		seenKey[key] = true
		st := strings.ToLower(strings.TrimSpace(d.Status))
		if st != "failed" && st != "timeout" {
			continue
		}
		msg := m.messageByCode(d.TriggerMsgCode)
		if msg != nil && !isHumanSenderType(msg.SenderType) {
			continue
		}
		cands = append(cands, retryCandidate{disp: d, msg: msg})
	}
	if len(cands) == 0 {
		m.setNotice(kit.ToneInfo, "No failed or timed-out dispatches to retry", ctx)
		return
	}
	if len(cands) == 1 {
		m.confirmRetryDispatch(cands[0].disp, cands[0].msg)
		return
	}
	items := make([]kit.PickerItem, 0, len(cands))
	for _, c := range cands {
		det := c.disp.TriggerMsgCode + " · " + c.disp.ErrorText
		if c.msg != nil {
			snip := strings.Join(strings.Fields(c.msg.Body), " ")
			det = fmt.Sprintf("#%d: %s", c.msg.GroupSeq, snip)
		}
		items = append(items, kit.PickerItem{
			ID:       c.disp.ID,
			Title:    fmt.Sprintf("@%s (%s)", c.disp.MemberAlias, c.disp.Status),
			Detail:   det,
			Category: "Retry",
			Data:     c,
		})
	}
	p := kit.NewFuzzyPicker(m.paneUID+":retry", "Retry Failed Dispatch")
	p.SetItems(items)
	m.picker = p
	m.activeModal = modalRetryPicker
}

func (m *Model) handleTaskRoundLoaded(ev groupTaskRoundLoadedMsg, ctx pane.Context) {
	if ev.groupID != m.activeGroupID {
		return
	}
	if ev.err != nil {
		m.setNotice(kit.ToneError, "Round load failed: "+ev.err.Error(), ctx)
		return
	}
	rootCode := ""
	if len(ev.round.Messages) > 0 {
		rootCode = ev.round.Messages[0].Code
	}
	var decisions []appport.GroupMessageSummary
	seenDec := make(map[string]bool)
	for _, msg := range ev.decisions {
		if isHumanSenderType(msg.SenderType) && strings.EqualFold(msg.Intent, "decision") && strings.TrimSpace(msg.Body) != "" && !seenDec[msg.Code] {
			seenDec[msg.Code] = true
			decisions = append(decisions, msg)
		}
	}
	for _, msg := range ev.round.Messages {
		if isHumanSenderType(msg.SenderType) && strings.EqualFold(msg.Intent, "decision") && strings.TrimSpace(msg.Body) != "" && !seenDec[msg.Code] {
			seenDec[msg.Code] = true
			decisions = append(decisions, msg)
		}
	}
	m.openTaskConfirmModal(ev.agentID, ev.round.Root, rootCode, ev.spec, decisions)
}

func (m *Model) openTaskConfirmModal(agentID string, roundRoot int64, rootCode, spec string, decisions []appport.GroupMessageSummary) {
	m.pendingTask = &pendingTaskConfirm{
		agentID:   agentID,
		roundRoot: roundRoot,
		rootCode:  rootCode,
		spec:      spec,
		decisions: decisions,
	}
	details := []string{
		"Agent: " + agentID + " · new Git worktree from project HEAD",
	}
	if rootCode != "" {
		details = append(details, fmt.Sprintf("Source: Round #%d (%s)", roundRoot, rootCode))
	}
	details = append(details, "Instructions:", spec)
	opts := []kit.ConfirmOption{
		{ID: "start", Key: "y", Label: "Start task", Tone: kit.ToneAccent, Primary: true},
	}
	if len(decisions) > 0 {
		details = append(details, "Confirmed human /decision record(s) in this round (optional):")
		for _, d := range decisions {
			details = append(details, fmt.Sprintf("  [%s] %s", d.Code, strings.TrimSpace(d.Body)))
		}
		details = append(details, "Peer messages are never included.")
		opts = []kit.ConfirmOption{
			{ID: "start", Key: "y", Label: "Start (instructions only)", Tone: kit.ToneAccent, Primary: true},
			{ID: "start_decisions", Key: "d", Label: fmt.Sprintf("Start + %d decision(s)", len(decisions)), Tone: kit.ToneInfo},
		}
	} else {
		details = append(details, "Only these instructions will be sent. Peer messages are never included.")
	}
	opts = append(opts, kit.ConfirmOption{ID: "cancel", Key: "n", Label: "Cancel", Tone: kit.ToneNeutral})
	cm := kit.NewConfirmModal(m.paneUID+":confirm_task", "Start a separate worker?", "Launch isolated worktree worker for this round?", opts...)
	cm.Details = details
	m.confirmModal = cm
	m.activeModal = modalConfirmTask
}

func formatGroupTaskSpec(spec string, decisions []appport.GroupMessageSummary) string {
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

func newTaskRequestID() string {
	return fmt.Sprintf("gtask_%d", time.Now().UnixNano())
}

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
	// Read-only member metadata summary header (matching legacy member detail modal).
	items = append(items, kit.MenuItem{Label: "Agent: " + mem.AgentID, Disabled: true})
	if mdl := effectiveMemberModel(mem); mdl != "" {
		items = append(items, kit.MenuItem{Label: "Model: " + mdl, Disabled: true})
	}
	if mem.LaunchWarning != "" {
		items = append(items, kit.MenuItem{Label: "Warning: " + mem.LaunchWarning, Tone: kit.ToneWarning, Disabled: true})
	}
	if mem.PrivilegeMode != "" {
		items = append(items, kit.MenuItem{Label: "Privilege: " + mem.PrivilegeMode, Disabled: true})
	}
	if eff := effectiveMemberEffort(mem); eff != "" {
		items = append(items, kit.MenuItem{Label: "Effort: " + eff, Disabled: true})
	}
	if role := strings.TrimSpace(mem.Role); role != "" {
		items = append(items, kit.MenuItem{Label: "Role: " + role, Disabled: true})
	}
	if mem.Admin {
		items = append(items, kit.MenuItem{Label: "Admin: yes (tasks & @all)", Tone: kit.ToneAccent, Disabled: true})
	}
	var sessParts []string
	if mem.Source != "" {
		sessParts = append(sessParts, mem.Source)
	}
	if mem.Hidden {
		sessParts = append(sessParts, "hidden (bg)")
	}
	if mem.WorktreeMode == "worktree" {
		sessParts = append(sessParts, "worktree")
	}
	if len(sessParts) > 0 {
		items = append(items, kit.MenuItem{Label: "Session: " + strings.Join(sessParts, " · "), Disabled: true})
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
