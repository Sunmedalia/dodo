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
	items := make([]kit.PickerItem, 0, len(m.groups)+2)
	for _, g := range m.groups {
		sub := fmt.Sprintf("%d members · %d msgs", g.MemberCount, g.MsgCount)
		if g.LoopGuard.Paused {
			sub = "⏸ paused · " + sub
		}
		if g.Archived {
			sub = "[archived] · " + sub
		}
		if g.Topic != "" {
			sub = g.Topic + " · " + sub
		}
		items = append(items, kit.PickerItem{
			ID:       g.ID,
			Title:    "#" + g.Name,
			Detail:   sub,
			Category: "Group",
			Data:     g.ID,
		})
	}
	archLabel := "Show Archived Groups"
	if m.includeArchived {
		archLabel = "Hide Archived Groups"
	}
	items = append(items,
		kit.PickerItem{ID: "__toggle_archived__", Title: archLabel, Category: "Filter"},
		kit.PickerItem{ID: "__new__", Title: "+ Create New Group…", Category: "Action"},
	)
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
	if p, ok := presetByID[presetID]; ok {
		selPreset = p.ID
		initTopic = p.Topic
	}
	fm := kit.NewFormModal(m.paneUID+":create", "New Group")
	fm.Open("Create Group", "Create", []kit.FormField{
		{ID: "name", Label: "Group Name", Kind: kit.FieldText, Required: true, Placeholder: "e.g. architecture, review-squad"},
		{ID: "preset", Label: "Preset", Kind: kit.FieldSelect, Value: selPreset, Options: presetOpts},
		{ID: "topic", Label: "Topic (optional)", Kind: kit.FieldText, Value: initTopic, Placeholder: "Goal or context for this room"},
	}, nil)
	fm.OnChange = func(fieldID string, f *kit.FormModal) {
		if fieldID != "preset" {
			return
		}
		if p, ok := presetByID[f.FieldValue("preset")]; ok && p.Topic != "" {
			if strings.TrimSpace(f.FieldValue("topic")) == "" {
				f.SetFieldValue("topic", p.Topic)
			}
		}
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
	timeout := pol.ReplyTimeoutSec
	if timeout <= 0 {
		timeout = 300
	}
	fm := kit.NewFormModal(m.paneUID+":policy", "Group Policy — #"+m.activeGroup.Name)
	fm.Open("Group Policy", "Save Policy", []kit.FormField{
		{ID: "mode", Label: "Dispatch Mode", Kind: kit.FieldSelect, Value: mode, Options: []string{"parallel", "sequential", "independent"}},
		{ID: "requireMention", Label: "Require @mention", Kind: kit.FieldToggle, BoolValue: pol.RequireMention},
		{ID: "allowAgentMentions", Label: "Allow Agent-to-Agent Mentions", Kind: kit.FieldToggle, BoolValue: pol.AllowAgentMentions},
		{ID: "maxHops", Label: "Loop Guard Max Hops (0-10)", Kind: kit.FieldText, Value: strconv.Itoa(maxHops)},
		{ID: "maxParallel", Label: "Max Parallel Agents (1-16)", Kind: kit.FieldText, Value: strconv.Itoa(maxPar)},
		{ID: "maxDispatches", Label: "Max Dispatches / Round", Kind: kit.FieldText, Value: strconv.Itoa(maxDisp)},
		{ID: "replyTimeout", Label: "Reply Timeout (sec)", Kind: kit.FieldText, Value: strconv.Itoa(timeout)},
		{ID: "autoSummary", Label: "Auto Round Summary", Kind: kit.FieldToggle, BoolValue: pol.AutoRoundSummary},
		{ID: "autoCompact", Label: "Auto Compact Members", Kind: kit.FieldToggle, BoolValue: pol.AutoCompactMembers},
	}, nil)
	m.formModal = fm
	m.activeModal = modalPolicy
}

func (m *Model) openGoalModal() {
	m.openGoalModalWith("", 6, "")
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
		{ID: "maxWaves", Label: "Max Waves", Kind: kit.FieldText, Value: strconv.Itoa(maxWaves)},
		{ID: "objective", Label: "Objective", Kind: kit.FieldMultiline, Required: true, Value: objective, Placeholder: "Describe goal & verification criteria…"},
	}, nil)
	m.formModal = fm
	m.activeModal = modalGoal
}

func (m *Model) openCouncilModal() {
	var revs []string
	chair := ""
	for _, mem := range m.members {
		if chair == "" && mem.Admin {
			chair = mem.Alias
			continue
		}
		revs = append(revs, mem.Alias)
	}
	if chair == "" && len(revs) > 0 {
		chair = revs[len(revs)-1]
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
		{ID: "reviewers", Label: "Reviewers (space/comma aliases)", Kind: kit.FieldText, Required: true, Value: strings.Join(reviewers, " "), Placeholder: "@claude @codex"},
		{ID: "chair", Label: "Chair", Kind: kit.FieldSelect, Value: chair, Options: opts},
		{ID: "anonymous", Label: "Blind / Anonymous Stage 1-2", Kind: kit.FieldToggle, BoolValue: anonymous},
		{ID: "prompt", Label: "Review Prompt", Kind: kit.FieldMultiline, Required: true, Value: prompt, Placeholder: "Question or design for independent review…"},
	}, nil)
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
	for _, msg := range m.decisions {
		first := strings.SplitN(strings.TrimSpace(msg.Body), "\n", 2)[0]
		det := fmt.Sprintf("Round #%d · %s · %s", msg.RoundSeq, msg.CreatedAt.Format("01-02 15:04"), msg.Code)
		items = append(items, kit.PickerItem{
			ID:       msg.Code,
			Title:    fmt.Sprintf("#%d · %s", msg.GroupSeq, first),
			Detail:   det,
			Category: "Decision",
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
		first := strings.SplitN(strings.TrimSpace(msg.Body), "\n", 2)[0]
		det := fmt.Sprintf("Round #%d · %s · %s", msg.RoundSeq, msg.CreatedAt.Format("01-02 15:04"), msg.Code)
		items = append(items, kit.PickerItem{
			ID:       msg.Code,
			Title:    fmt.Sprintf("#%d · %s", msg.GroupSeq, first),
			Detail:   det,
			Category: "@" + msg.SenderAlias,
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
	p := kit.NewFuzzyPicker(m.paneUID+":paused", "Resume Loop-Guard Paused Round")
	items := make([]kit.PickerItem, 0, len(m.activeGroup.LoopGuard.Pending))
	for _, pt := range m.activeGroup.LoopGuard.Pending {
		items = append(items, kit.PickerItem{
			ID:       fmt.Sprintf("#%d", pt.RoundSeq),
			Title:    fmt.Sprintf("Round #%d · @%s → @%s", pt.RoundSeq, pt.SenderAlias, strings.Join(pt.TargetAliases, ", @")),
			Detail:   pt.Reason,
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
	items := make([]kit.PickerItem, 0, len(groupSlashCommands)+6)
	shortcuts := []struct{ k, d string }{
		{"i / Esc", "Toggle composer / browse timeline"},
		{"f", "Cycle timeline filter (All → Key → Tasks)"},
		{"/", "Search group history across all messages"},
		{"m / ]", "Open Manage members / Toggle right rail"},
		{"a / p / s", "Add member / Edit policy / Switch group"},
		{"r / y / G", "Reply to selected / Copy message / Latest"},
	}
	for _, sc := range shortcuts {
		items = append(items, kit.PickerItem{ID: "key:" + sc.k, Title: sc.k, Detail: sc.d, Category: "Key"})
	}
	for _, sc := range groupSlashCommands {
		items = append(items, kit.PickerItem{
			ID:       sc.cmd,
			Title:    strings.TrimSpace(sc.cmd + " " + sc.args),
			Detail:   sc.desc,
			Category: sc.category,
			Data:     sc,
		})
	}
	p.SetItems(items)
	m.picker = p
	m.activeModal = modalHelp
}
