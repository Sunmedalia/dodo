package group

import (
	"fmt"
	"strconv"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/runtime"
)

func (m *Model) openSwitchGroupPicker() {
	p := kit.NewFuzzyPicker(m.paneUID+":switch", "Switch Group")
	p.Modal.FooterHints = []kit.KeyHint{
		{Key: "Enter", Label: "Open"},
		{Key: "Ctrl+A", Label: "Archive/Unarchive"},
		{Key: "Esc", Label: "Close"},
	}
	items := make([]kit.PickerItem, 0, len(m.groups)+3)
	items = append(items,
		kit.PickerItem{ID: "__new__", Title: "+ Create New Group…", Detail: "Create a new multi-agent channel (optional preset)", Category: "Action"},
		kit.PickerItem{ID: "__presets__", Title: "Presets…", Detail: "Create a group from a built-in or configured preset", Category: "Action"},
	)
	archLabel := "Show Archived Groups"
	if m.includeArchived {
		archLabel = "Hide Archived Groups"
	}
	items = append(items, kit.PickerItem{ID: "__toggle_archived__", Title: archLabel, Category: "Filter"})
	for _, g := range m.groups {
		sub := fmt.Sprintf("%d members · %d msgs", g.MemberCount, g.MsgCount)
		cat := "Group"
		if g.LoopGuard.Paused {
			sub = "⏸ paused · " + sub
			cat = "Paused"
		}
		if g.Archived {
			sub = "[archived] · " + sub
			cat = "Archived"
		}
		if g.Topic != "" {
			sub = g.Topic + " · " + sub
		}
		items = append(items, kit.PickerItem{
			ID:       g.ID,
			Title:    "#" + g.Name,
			Detail:   sub,
			Category: cat,
			Keywords: g.Name + " " + g.Topic,
			Data:     g,
		})
	}
	p.SetItems(items)
	m.picker = p
	m.activeModal = modalSwitchGroup
}

func (m *Model) openCreateGroupModal(presetID string) {
	presetOpts := []string{"(none)"}
	presetByID := make(map[string]appport.GroupPresetInfo, len(m.presets))
	for _, p := range m.presets {
		presetOpts = append(presetOpts, p.ID)
		presetByID[p.ID] = p
	}
	selPreset := "(none)"
	initTopic := ""
	initHops := "3"
	initMode := "parallel"
	if p, ok := presetByID[presetID]; ok {
		selPreset = p.ID
		initTopic = p.Topic
		if p.Policy != nil {
			if p.Policy.MaxAgentHops != nil {
				initHops = strconv.Itoa(*p.Policy.MaxAgentHops)
			}
			if p.Policy.DispatchMode != nil && *p.Policy.DispatchMode != "" {
				initMode = strings.ToLower(strings.TrimSpace(*p.Policy.DispatchMode))
			}
		}
	}
	fm := kit.NewFormModal(m.paneUID+":create", "Create Agent Group")
	fm.Open("Create Group", "Create", []kit.FormField{
		{ID: "name", Label: "Group Name", Kind: kit.FieldText, Required: true, Placeholder: "e.g. architecture, review-squad"},
		{ID: "preset", Label: "Preset", Kind: kit.FieldSelect, Value: selPreset, Options: presetOpts},
		{ID: "topic", Label: "Topic (optional)", Kind: kit.FieldText, Value: initTopic, Placeholder: "Goal or context for this room"},
		{ID: "hops", Label: "Max Agent Hops (0-10)", Kind: kit.FieldText, Value: initHops, Placeholder: "3"},
		{ID: "mode", Label: "Dispatch Mode", Kind: kit.FieldSelect, Value: initMode, Options: []string{"parallel", "sequential", "independent"}},
	}, nil)
	fm.OnChange = func(fieldID string, f *kit.FormModal) {
		if fieldID != "preset" {
			return
		}
		if p, ok := presetByID[f.FieldValue("preset")]; ok {
			f.SetFieldValue("topic", p.Topic)
			hops := "3"
			mode := "parallel"
			if p.Policy != nil {
				if p.Policy.MaxAgentHops != nil {
					hops = strconv.Itoa(*p.Policy.MaxAgentHops)
				}
				if p.Policy.DispatchMode != nil && *p.Policy.DispatchMode != "" {
					mode = strings.ToLower(strings.TrimSpace(*p.Policy.DispatchMode))
				}
			}
			f.SetFieldValue("hops", hops)
			f.SetFieldValue("mode", mode)
		} else {
			f.SetFieldValue("topic", "")
			f.SetFieldValue("hops", "3")
			f.SetFieldValue("mode", "parallel")
		}
	}
	fm.Validate = func(values map[string]string, _ map[string]bool) string {
		if raw := strings.TrimSpace(values["hops"]); raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil || n < 0 || n > 10 {
				return "Max Agent Hops must be an integer between 0 and 10"
			}
		}
		return ""
	}
	m.formModal = fm
	m.activeModal = modalCreateGroup
}

func (m *Model) openEditTopicModal() {
	fm := kit.NewFormModal(m.paneUID+":topic", "Edit Group Topic")
	fm.Open("Edit Group Topic", "Save", []kit.FormField{
		{ID: "topic", Label: "Topic", Kind: kit.FieldText, Value: m.activeGroup.Topic, Placeholder: "Describe room focus"},
	}, nil)
	m.formModal = fm
	m.activeModal = modalEditTopic
}

func (m *Model) openPolicyModal(ctx pane.Context) {
	if m.activeGroupID == "" {
		m.setNotice(kit.ToneWarning, "No active group", ctx)
		return
	}
	pol := m.activeGroup.Policy
	mode := pol.DispatchMode
	if mode == "" {
		mode = "parallel"
	}
	maxHops := pol.MaxAgentHops
	if maxHops <= 0 {
		maxHops = 3
	}
	maxPar := pol.MaxParallelAgents
	if maxPar <= 0 {
		maxPar = 3
	}
	maxDisp := pol.MaxDispatchesPerRound
	if maxDisp <= 0 {
		maxDisp = 12
	}
	maxWaves := pol.MaxReportBackWaves
	if maxWaves < 0 {
		maxWaves = 3
	}
	roundTimeout := pol.RoundTimeoutSec
	if roundTimeout <= 0 {
		roundTimeout = 600
	}
	timeout := pol.ReplyTimeoutSec
	if timeout <= 0 {
		timeout = 300
	}
	fm := kit.NewFormModal(m.paneUID+":policy", "Group Policy — #"+m.activeGroup.Name)
	fm.Open("Group Policy", "Save Policy", []kit.FormField{
		{ID: "sec_routing", Label: "Routing & Dispatch", Kind: kit.FieldSection},
		{ID: "mode", Label: "Dispatch Mode", Kind: kit.FieldSelect, Value: mode, Options: []string{"parallel", "sequential", "independent"}},
		{ID: "requireMention", Label: "Require @mention to invoke agents", Kind: kit.FieldToggle, BoolValue: pol.RequireMention},
		{ID: "allowAgentPass", Label: "Allow agents to pass (stay silent)", Kind: kit.FieldToggle, BoolValue: pol.AllowAgentPass},
		{ID: "sec_handoff", Label: "Handoffs & Report-Back", Kind: kit.FieldSection},
		{ID: "allowAgentMentions", Label: "Allow agent handoffs", Kind: kit.FieldToggle, BoolValue: pol.AllowAgentMentions},
		{ID: "autoAgentMentions", Label: "Route plain @mentions in explicit replies", Kind: kit.FieldToggle, BoolValue: pol.AutoAgentMentions},
		{ID: "allowAgentBroadcast", Label: "Allow agent @all broadcasts", Kind: kit.FieldToggle, BoolValue: pol.AllowAgentBroadcast},
		{ID: "reportBackOnHandoff", Label: "Report back to delegating agent", Kind: kit.FieldToggle, BoolValue: pol.ReportBackOnHandoff},
		{ID: "maxReportBackWaves", Label: "Max report-back waves (0-20)", Kind: kit.FieldText, Value: strconv.Itoa(maxWaves)},
		{ID: "maxHops", Label: "Loop Guard Max Hops (0-10)", Kind: kit.FieldText, Value: strconv.Itoa(maxHops)},
		{ID: "sec_limits", Label: "Budgets & Automation", Kind: kit.FieldSection},
		{ID: "maxParallel", Label: "Max Parallel Agents (1-16)", Kind: kit.FieldText, Value: strconv.Itoa(maxPar), Required: true},
		{ID: "maxDispatches", Label: "Max Dispatches / Round", Kind: kit.FieldText, Value: strconv.Itoa(maxDisp), Required: true},
		{ID: "roundTimeout", Label: "Round Deadline (sec)", Kind: kit.FieldText, Value: strconv.Itoa(roundTimeout), Required: true},
		{ID: "replyTimeout", Label: "Reply Timeout (sec)", Kind: kit.FieldText, Value: strconv.Itoa(timeout)},
		{ID: "autoSummary", Label: "Auto Round Summary", Kind: kit.FieldToggle, BoolValue: pol.AutoRoundSummary},
		{ID: "autoCompact", Label: "Auto Compact Members", Kind: kit.FieldToggle, BoolValue: pol.AutoCompactMembers},
	}, nil)
	fm.Validate = func(values map[string]string, _ map[string]bool) string {
		checkRange := func(id, label string, minV, maxV int, optional bool) string {
			raw := strings.TrimSpace(values[id])
			if raw == "" && optional {
				return ""
			}
			n, err := strconv.Atoi(raw)
			if err != nil || n < minV || (maxV > 0 && n > maxV) {
				if maxV > 0 {
					return fmt.Sprintf("%s must be between %d and %d", label, minV, maxV)
				}
				return fmt.Sprintf("%s must be >= %d", label, minV)
			}
			return ""
		}
		if msg := checkRange("maxReportBackWaves", "Max report-back waves", 0, 20, true); msg != "" {
			return msg
		}
		if msg := checkRange("maxDispatches", "Max dispatches / round", 1, 0, false); msg != "" {
			return msg
		}
		if msg := checkRange("maxParallel", "Max parallel agents", 1, 16, false); msg != "" {
			return msg
		}
		if msg := checkRange("roundTimeout", "Round deadline", 1, 0, false); msg != "" {
			return msg
		}
		if msg := checkRange("maxHops", "Max agent hops", 0, 10, true); msg != "" {
			return msg
		}
		if msg := checkRange("replyTimeout", "Reply timeout", 1, 0, true); msg != "" {
			return msg
		}
		return ""
	}
	m.formModal = fm
	m.activeModal = modalPolicy
}

func (m *Model) openGoalModal(ctx pane.Context) {
	if len(m.members) == 0 {
		m.setNotice(kit.ToneWarning, "Add at least one member first · use /add", ctx)
		return
	}
	coord := m.members[0].Alias
	for _, mem := range m.members {
		if mem.Admin || strings.EqualFold(mem.AgentID, "dodo") {
			coord = mem.Alias
		}
	}
	m.openGoalModalWith(coord, 6, "")
}

func (m *Model) openGoalModalWith(coord string, maxWaves int, objective string) {
	opts := make([]string, 0, len(m.members))
	for _, mem := range m.members {
		opts = append(opts, mem.Alias)
	}
	if len(opts) == 0 {
		opts = []string{"dodo"}
	}
	if coord == "" {
		coord = opts[0]
	}
	if maxWaves <= 0 {
		maxWaves = 6
	}
	fm := kit.NewFormModal(m.paneUID+":goal", "Start Group Goal")
	fm.Open("Start Goal Round", "Start Goal", []kit.FormField{
		{ID: "coordinator", Label: "Coordinator", Kind: kit.FieldSelect, Value: coord, Options: opts},
		{ID: "maxWaves", Label: "Max Waves (1-20)", Kind: kit.FieldText, Value: strconv.Itoa(maxWaves)},
		{ID: "objective", Label: "Objective", Kind: kit.FieldMultiline, Required: true, Value: objective, Placeholder: "Describe goal & verification criteria…"},
	}, nil)
	fm.Validate = func(values map[string]string, _ map[string]bool) string {
		if raw := strings.TrimSpace(values["maxWaves"]); raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil || n < 1 || n > 20 {
				return "Max Waves must be between 1 and 20"
			}
		}
		return ""
	}
	m.formModal = fm
	m.activeModal = modalGoal
}

func (m *Model) openCouncilModal(ctx pane.Context) {
	if len(m.members) < 2 {
		m.setNotice(kit.ToneWarning, "Council requires at least 2 members · use /add first", ctx)
		return
	}
	chairIdx := len(m.members) - 1
	for i, mem := range m.members {
		if strings.EqualFold(mem.Alias, "dodo") || strings.EqualFold(mem.AgentID, "dodo") {
			chairIdx = i
			break
		}
	}
	chair := m.members[chairIdx].Alias
	var revs []string
	for i, mem := range m.members {
		if i == chairIdx && len(m.members) > 2 {
			continue
		}
		revs = append(revs, "@"+mem.Alias)
		if len(revs) == 2 {
			break
		}
	}
	m.openCouncilModalWith(revs, chair, true, "")
}

func (m *Model) openCouncilModalWith(reviewers []string, chair string, anonymous bool, prompt string) {
	opts := make([]string, 0, len(m.members))
	for _, mem := range m.members {
		opts = append(opts, mem.Alias)
	}
	if len(opts) == 0 {
		opts = []string{"dodo"}
	}
	if chair == "" {
		chair = opts[0]
	}
	fm := kit.NewFormModal(m.paneUID+":council", "Start 3-Stage Council")
	fm.Open("Start Council Review", "Start Council", []kit.FormField{
		{ID: "reviewers", Label: "Reviewers (≥2 @aliases)", Kind: kit.FieldText, Required: true, Value: strings.Join(reviewers, " "), Placeholder: "@claude @codex"},
		{ID: "chair", Label: "Chair", Kind: kit.FieldSelect, Value: chair, Options: opts},
		{ID: "anonymous", Label: "Blind / Anonymous Stage 1-2", Kind: kit.FieldToggle, BoolValue: anonymous},
		{ID: "prompt", Label: "Review Prompt", Kind: kit.FieldMultiline, Required: true, Value: prompt, Placeholder: "Question or design for independent review…"},
	}, nil)
	fm.Validate = func(values map[string]string, _ map[string]bool) string {
		rawRevs := strings.FieldsFunc(values["reviewers"], func(r rune) bool { return r == ' ' || r == ',' || r == '\t' })
		count := 0
		for _, r := range rawRevs {
			if strings.TrimPrefix(strings.TrimSpace(r), "@") != "" {
				count++
			}
		}
		if count < 2 {
			return "Specify at least 2 reviewers"
		}
		return ""
	}
	m.formModal = fm
	m.activeModal = modalCouncil
}

func (m *Model) openTaskModal(agentID, spec string) {
	if agentID == "" {
		agentID = "dodo"
	}
	fm := kit.NewFormModal(m.paneUID+":task", "Launch Worktree Task")
	fm.Open("Start Group Task", "Launch Task", []kit.FormField{
		{ID: "agent", Label: "Worker Agent", Kind: kit.FieldSelect, Value: agentID, Options: []string{"dodo", "codex", "claude", "gemini"}},
		{ID: "title", Label: "Task Title (optional)", Kind: kit.FieldText, Placeholder: "Short task label"},
		{ID: "spec", Label: "Instructions / Spec", Kind: kit.FieldMultiline, Required: true, Value: spec, Placeholder: "Concrete coding/verification instructions…"},
	}, nil)
	m.formModal = fm
	m.activeModal = modalTask
}

func (m *Model) openDecisionsModalCmd() runtime.Cmd {
	if m.activeGroupID == "" {
		return nil
	}
	p := kit.NewFuzzyPicker(m.paneUID+":decisions", "Confirmed Decisions — #"+m.activeGroup.Name)
	p.Placeholder = "Loading decisions…"
	p.Modal.FooterHints = []kit.KeyHint{
		{Key: "Enter", Label: "Focus Round"},
		{Key: "Ctrl+N", Label: "Record Decision"},
		{Key: "Esc", Label: "Close"},
	}
	m.picker = p
	m.activeModal = modalDecisions
	if m.advPort() == nil {
		m.populateDecisionsPicker()
		return nil
	}
	return m.loadDecisionsCmd(m.activeGroupID, m.focusedRoundRef, m.includeSup, true)
}

func (m *Model) populateDecisionsPicker() {
	if m.picker == nil {
		return
	}
	items := make([]kit.PickerItem, 0, len(m.decisions)+2)
	items = append(items, kit.PickerItem{
		ID:       "__record__",
		Title:    "+ Record New Decision…",
		Detail:   "Pin confirmed operator decision to current round",
		Category: "Action",
	})
	supLbl := "Include Superseded Decisions"
	if m.includeSup {
		supLbl = "Hide Superseded Decisions"
	}
	items = append(items, kit.PickerItem{ID: "__toggle_sup__", Title: supLbl, Category: "Filter"})
	// Newest-first order matching legacy decisions list.
	for i := len(m.decisions) - 1; i >= 0; i-- {
		msg := m.decisions[i]
		first := strings.Join(strings.Fields(msg.Body), " ")
		det := fmt.Sprintf("Round #%d · %s · %s", msg.RoundSeq, msg.CreatedAt.Format("01-02 15:04"), msg.Code)
		items = append(items, kit.PickerItem{
			ID:       msg.Code,
			Title:    fmt.Sprintf("#%d · %s", msg.GroupSeq, first),
			Detail:   det,
			Category: "Decision",
			Keywords: msg.Body + " " + msg.Code + fmt.Sprintf(" #%d", msg.GroupSeq),
			Data:     msg,
		})
	}
	m.picker.Placeholder = "Filter decisions…"
	m.picker.SetItems(items)
}

func (m *Model) openRecordDecisionModal(supersede string) {
	fm := kit.NewFormModal(m.paneUID+":record_decision", "Record Confirmed Decision")
	fm.Open("Record Decision", "Pin Decision", []kit.FormField{
		{ID: "supersede", Label: "Supersede Refs (optional)", Kind: kit.FieldText, Value: supersede, Placeholder: "#12 gmsg_abc"},
		{ID: "body", Label: "Decision Outcome", Kind: kit.FieldMultiline, Required: true, Placeholder: "Final decision ratified by operator…"},
	}, nil)
	m.formModal = fm
	m.activeModal = modalRecordDecision
}

func (m *Model) openSearchModalCmd(query string) runtime.Cmd {
	if m.activeGroupID == "" {
		return nil
	}
	p := kit.NewFuzzyPicker(m.paneUID+":search", "Search Group History — #"+m.activeGroup.Name)
	p.Placeholder = "Search text, @alias, or gmsg_…"
	p.DisableLocalFilter = m.advPort() != nil
	if query != "" {
		p.Input.SetValue(query)
	}
	m.picker = p
	m.activeModal = modalSearch
	if m.advPort() == nil {
		// Fallback to loaded messages when GroupAdvancedPort unavailable (e.g. minimal mocks).
		m.searchQuery = query
		m.rebuildFiltered()
		m.searchResults = append([]appport.GroupMessageSummary(nil), m.filtered...)
		m.populateSearchPicker()
		return nil
	}
	return m.searchMessagesCmd(m.activeGroupID, query)
}

func (m *Model) populateSearchPicker() {
	if m.picker == nil {
		return
	}
	items := make([]kit.PickerItem, 0, len(m.searchResults))
	for _, msg := range m.searchResults {
		first := strings.Join(strings.Fields(msg.Body), " ")
		if rs := []rune(first); len(rs) > 96 {
			first = string(rs[:95]) + "…"
		}
		det := fmt.Sprintf("Round #%d · %s · %s", msg.RoundSeq, msg.CreatedAt.Format("01-02 15:04"), msg.Code)
		// Include full message body in Keywords so FuzzyPicker.Refilter() never drops
		// server-side matches that appear on line 2+ of a multiline message.
		kw := msg.Body + " " + msg.SenderAlias + " " + msg.Code + fmt.Sprintf(" #%d", msg.GroupSeq)
		items = append(items, kit.PickerItem{
			ID:       msg.Code,
			Title:    fmt.Sprintf("#%d · %s", msg.GroupSeq, first),
			Detail:   det,
			Category: "@" + msg.SenderAlias,
			Keywords: kw,
			Data:     msg,
		})
	}
	m.picker.SetItems(items)
}

func (m *Model) openRoundsPickerModalCmd() runtime.Cmd {
	if m.activeGroupID == "" {
		return nil
	}
	p := kit.NewFuzzyPicker(m.paneUID+":rounds", "Focus Round — #"+m.activeGroup.Name)
	p.Placeholder = "Loading recent rounds…"
	m.picker = p
	m.activeModal = modalRounds
	return m.loadRecentRoundsCmd(m.activeGroupID)
}

func (m *Model) populateRoundsPicker() {
	if m.picker == nil {
		return
	}
	items := make([]kit.PickerItem, 0, len(m.recentRounds)+1)
	items = append(items, kit.PickerItem{
		ID:       "__all__",
		Title:    "Show All Rounds",
		Detail:   "Clear round focus and return to full timeline",
		Category: "View",
	})
	for _, r := range m.recentRounds {
		first := strings.SplitN(strings.TrimSpace(r.Body), "\n", 2)[0]
		det := fmt.Sprintf("%d msgs · %d replied · %d active · %d failed", r.MessageCount, r.Replied, r.Active, r.Failed)
		if r.DecisionCount > 0 {
			det += fmt.Sprintf(" · %d decisions", r.DecisionCount)
		}
		items = append(items, kit.PickerItem{
			ID:       r.RootCode,
			Title:    fmt.Sprintf("Round #%d · @%s · %s", r.RootSeq, r.SenderAlias, first),
			Detail:   det,
			Category: r.Intent,
			Data:     r.RootCode,
		})
	}
	m.picker.Placeholder = "Filter rounds…"
	m.picker.SetItems(items)
}

func (m *Model) openPresetsModalCmd() runtime.Cmd {
	p := kit.NewFuzzyPicker(m.paneUID+":presets", "Group Presets")
	p.Placeholder = "Select preset to create group…"
	m.picker = p
	m.activeModal = modalPresets
	m.refreshPresetsModalIfOpen()
	return m.loadPresetsCmd()
}

func (m *Model) refreshPresetsModalIfOpen() {
	if m.activeModal != modalPresets || m.picker == nil {
		return
	}
	items := make([]kit.PickerItem, 0, len(m.presets))
	for _, pr := range m.presets {
		det := pr.Description
		if det == "" {
			det = pr.Topic
		}
		if len(pr.Members) > 0 {
			det += fmt.Sprintf(" (%d members)", len(pr.Members))
		}
		items = append(items, kit.PickerItem{
			ID:       pr.ID,
			Title:    pr.ID,
			Detail:   det,
			Category: pr.Source,
			Data:     pr,
		})
	}
	m.picker.SetItems(items)
}

func (m *Model) openPausedRoundsPicker() {
	p := kit.NewFuzzyPicker(m.paneUID+":paused", "Focus Loop-Guard Paused Round")
	items := make([]kit.PickerItem, 0, len(m.activeGroup.LoopGuard.Pending))
	seen := make(map[int64]bool)
	for _, pt := range m.activeGroup.LoopGuard.Pending {
		if seen[pt.RoundSeq] {
			continue
		}
		seen[pt.RoundSeq] = true
		items = append(items, kit.PickerItem{
			ID:       fmt.Sprintf("#%d", pt.RoundSeq),
			Title:    fmt.Sprintf("Round #%d · @%s → @%s", pt.RoundSeq, pt.SenderAlias, strings.Join(pt.TargetAliases, ", @")),
			Detail:   "Focus to review before resuming · " + pt.Reason,
			Category: fmt.Sprintf("hop %d", pt.HopDepth),
			Data:     fmt.Sprintf("#%d", pt.RoundSeq),
		})
	}
	p.SetItems(items)
	m.picker = p
	m.activeModal = modalPausedRounds
}

func (m *Model) openHelpModal() {
	p := kit.NewFuzzyPicker(m.paneUID+":help", "Group Commands & Shortcuts")
	p.Modal.WidthPct = 82
	p.Modal.HeightPct = 78
	items := make([]kit.PickerItem, 0, len(groupSlashCommands)+14)
	for _, cat := range groupCmdCategories {
		for _, sc := range groupSlashCommands {
			if sc.category != cat.key || sc.cmd == "/help" {
				continue
			}
			badge := cat.title
			if sc.secondary {
				badge = cat.title + " · alias"
			}
			items = append(items, kit.PickerItem{
				ID:       sc.cmd,
				Title:    strings.TrimSpace(sc.cmd + " " + sc.args),
				Detail:   sc.desc,
				Category: badge,
				Keywords: sc.cmd + " " + sc.args + " " + sc.desc + " " + cat.title,
				Data:     sc,
			})
		}
	}
	shortcuts := []struct{ k, d string }{
		{"Tab / Shift+Tab / i / Esc", "Cycle Composer / Timeline / Members focus"},
		{"Enter / r / R / o / y", "Message menu / Reply (@auto) / Focus round / Jump / Copy"},
		{"f / /", "Cycle scope (All → Key → Tasks) / Search history"},
		{"m / ] / Space", "Filter members / Toggle right rail / Member menu"},
		{"a / p / s / n", "Add member / Edit policy / Switch group / New group"},
		{"g / G", "Jump to top / Jump to latest"},
		{"Ctrl+R / Ctrl+V / Alt+E", "History search / Paste clipboard / Edit folded paste"},
	}
	for _, sc := range shortcuts {
		items = append(items, kit.PickerItem{ID: "key:" + sc.k, Title: sc.k, Detail: sc.d, Category: "Shortcuts"})
	}
	p.SetItems(items)
	m.picker = p
	m.activeModal = modalHelp
}

func (m *Model) openDispatchModeMenu(anchorX, anchorY int) {
	if m.activeGroupID == "" {
		return
	}
	cur := strings.TrimSpace(m.activeGroup.Policy.DispatchMode)
	if cur == "" {
		cur = "parallel"
	}
	items := []kit.MenuItem{
		{Label: "Dispatch Mode", Header: true},
		{ID: "mode:parallel", Label: "parallel", Detail: "Concurrent runs", Checked: cur == "parallel"},
		{ID: "mode:sequential", Label: "sequential", Detail: "Ordered, sees prior replies", Checked: cur == "sequential"},
		{ID: "mode:independent", Label: "independent", Detail: "Blind review (isolated)", Checked: cur == "independent"},
		{Divider: true},
		{ID: "mode:policy", Label: "Edit full policy…", Icon: "⚙", Shortcut: "p"},
	}
	m.contextMenu.MaxHeight = 18
	m.contextMenu.Open("Mode", anchorX, anchorY, true, items)
	m.activeModal = modalContextMenu
}

func (m *Model) openGroupActionsMenu(anchorX, anchorY int) {
	if m.activeGroupID == "" {
		return
	}
	offline, visible := m.memberVisibilityCounts()
	decLbl := "Confirmed decisions"
	if m.decisionsCount > 0 {
		decLbl = fmt.Sprintf("Confirmed decisions (%d)", m.decisionsCount)
	}
	items := []kit.MenuItem{
		{ID: "grp_act:add", Label: "Add member…", Icon: "+", Shortcut: "a"},
		{ID: "grp_act:search", Label: "Search history…", Icon: "⌕", Shortcut: "/"},
		{ID: "grp_act:rounds", Label: "Focus round…", Icon: "◎"},
		{ID: "grp_act:decisions", Label: decLbl, Icon: "★"},
		{Divider: true},
		{ID: "grp_act:goal", Label: "Start /goal…", Icon: "◎"},
		{ID: "grp_act:council", Label: "Start /council…", Icon: "◆"},
		{ID: "grp_act:task", Label: "Launch /task…", Icon: "⚙"},
		{Divider: true},
		{ID: "grp_act:topic", Label: "Edit topic…", Icon: "✎"},
		{ID: "grp_act:policy", Label: "Group policy…", Icon: "⚙", Shortcut: "p"},
	}
	if offline > 0 {
		items = append(items, kit.MenuItem{ID: "grp_act:wake", Label: fmt.Sprintf("Wake offline (%d)", offline), Icon: "⚡", Shortcut: "w"})
	}
	if visible > 0 {
		items = append(items, kit.MenuItem{ID: "grp_act:hide", Label: fmt.Sprintf("Hide visible panes (%d)", visible), Icon: "◌"})
	}
	items = append(items,
		kit.MenuItem{ID: "grp_act:export", Label: "Export Markdown", Icon: "⤓"},
		kit.MenuItem{ID: "grp_act:compact", Label: "Compact member sessions", Icon: "↻"},
		kit.MenuItem{ID: "grp_act:help", Label: "Commands & shortcuts", Icon: "?"},
		kit.MenuItem{Divider: true},
		kit.MenuItem{ID: "grp_act:clear", Label: "Clear chat history…", Icon: "⌫", Tone: kit.ToneWarning},
	)
	if m.activeGroup.Archived {
		items = append(items, kit.MenuItem{ID: "grp_act:unarchive", Label: "Unarchive group", Icon: "↺"})
	} else {
		items = append(items, kit.MenuItem{ID: "grp_act:archive", Label: "Archive group…", Icon: "▤", Tone: kit.ToneWarning})
	}
	items = append(items, kit.MenuItem{ID: "grp_act:delete", Label: "Delete group…", Icon: "×", Tone: kit.ToneError})
	m.contextMenu.MaxHeight = 22
	m.contextMenu.Open("#"+m.activeGroup.Name, anchorX, anchorY, false, items)
	m.activeModal = modalContextMenu
}
