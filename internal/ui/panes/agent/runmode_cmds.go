package agent

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"dodo/internal/appport"
	"dodo/internal/core/layout"
	"dodo/internal/textutil"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/render"
	uirt "dodo/internal/ui/runtime"
	"dodo/internal/ui/theme"
	"github.com/gdamore/tcell/v3"
)

type controlModalActionHit struct {
	kind   string
	action string
}

type goalControlAction struct {
	id    string
	label string
}

func (m *Model) executeGoalControlAction(action string) uirt.Cmd {
	m.depth.infoKind = infoNone
	m.depth.infoModal = nil
	switch action {
	case "new":
		m.openGoalForm()
		return nil
	case "pause", "resume", "stop":
		return m.runModeCmd(appport.AgentRunModeRequest{Target: m.paneUID, Kind: "goal", Action: action})
	}
	return nil
}

func (m *Model) executeLoopControlAction(action string) uirt.Cmd {
	m.depth.infoKind = infoNone
	m.depth.infoModal = nil
	switch action {
	case "new":
		m.openLoopForm()
		return nil
	case "pause", "resume", "trigger", "stop":
		return m.runModeCmd(appport.AgentRunModeRequest{Target: m.paneUID, Kind: "loop", Action: action})
	}
	return nil
}

func (m *Model) handleGoalSlash(arg string, ctx pane.Context) uirt.Cmd {
	trimmed := strings.TrimSpace(arg)
	if trimmed == "" {
		if g := m.depth.goal; g != nil && (g.Active || g.Resumable || len(g.Criteria) > 0) {
			m.openGoalControlModal()
			return nil
		}
		m.openGoalForm()
		return nil
	}
	req, action, err := parseGoalSlashCommand(trimmed, 8)
	if err != nil {
		m.setNotice(err.Error(), kit.ToneWarning, ctx)
		return nil
	}
	switch action {
	case "status":
		if m.depth.goal == nil {
			m.setNotice("No active /goal run", kit.ToneNeutral, ctx)
		} else {
			m.openGoalControlModal()
		}
		return nil
	case "pause", "resume", "stop":
		req.Target = m.paneUID
		return m.runModeCmd(req)
	default:
		req.Target = m.paneUID
		return m.runModeCmd(req)
	}
}

func parseGoalSlashCommand(raw string, defaultMax int) (appport.AgentRunModeRequest, string, error) {
	args := textutil.ParseShellArgs(raw)
	if len(args) == 0 {
		return appport.AgentRunModeRequest{}, "", fmt.Errorf("goal objective is required")
	}
	sub := strings.ToLower(strings.TrimSpace(args[0]))
	switch sub {
	case "status", "pause":
		return appport.AgentRunModeRequest{Kind: "goal", Action: sub}, sub, nil
	case "stop", "cancel":
		return appport.AgentRunModeRequest{Kind: "goal", Action: "stop"}, "stop", nil
	case "resume":
		extra := 0
		for i := 1; i < len(args); i++ {
			if (args[i] == "--max" || args[i] == "-n") && i+1 < len(args) {
				i++
				n, err := strconv.Atoi(args[i])
				if err != nil || n < 1 || n > 100 {
					return appport.AgentRunModeRequest{}, "", fmt.Errorf("invalid --max %q", args[i])
				}
				extra = n
			} else if strings.HasPrefix(args[i], "--max=") {
				val := strings.TrimPrefix(args[i], "--max=")
				n, err := strconv.Atoi(val)
				if err != nil || n < 1 || n > 100 {
					return appport.AgentRunModeRequest{}, "", fmt.Errorf("invalid --max %q", val)
				}
				extra = n
			} else {
				return appport.AgentRunModeRequest{}, "", fmt.Errorf("unexpected argument %q after /goal resume", args[i])
			}
		}
		return appport.AgentRunModeRequest{Kind: "goal", Action: "resume", ExtraIters: extra}, "resume", nil
	}

	req := appport.AgentRunModeRequest{
		Kind:          "goal",
		Action:        "start",
		MaxIterations: defaultMax,
	}
	var obj []string
	for i := 0; i < len(args); i++ {
		tok := args[i]
		switch {
		case tok == "--max" || tok == "-n":
			if i+1 >= len(args) {
				return req, "", fmt.Errorf("%s requires a value", tok)
			}
			i++
			n, err := strconv.Atoi(args[i])
			if err != nil || n < 1 || n > 100 {
				return req, "", fmt.Errorf("--max must be between 1 and 100")
			}
			req.MaxIterations = n
		case strings.HasPrefix(tok, "--max="):
			val := strings.TrimPrefix(tok, "--max=")
			n, err := strconv.Atoi(val)
			if err != nil || n < 1 || n > 100 {
				return req, "", fmt.Errorf("--max must be between 1 and 100")
			}
			req.MaxIterations = n
		case tok == "--verify":
			if i+1 >= len(args) {
				return req, "", fmt.Errorf("--verify requires a command")
			}
			i++
			req.VerifyCmd = args[i]
		case strings.HasPrefix(tok, "--verify="):
			req.VerifyCmd = strings.TrimPrefix(tok, "--verify=")
		case tok == "--timeout":
			if i+1 >= len(args) {
				return req, "", fmt.Errorf("--timeout requires a duration")
			}
			i++
			d, err := time.ParseDuration(args[i])
			if err != nil || d <= 0 {
				return req, "", fmt.Errorf("invalid --timeout %q", args[i])
			}
			req.Timeout = args[i]
		case strings.HasPrefix(tok, "--timeout="):
			val := strings.TrimPrefix(tok, "--timeout=")
			d, err := time.ParseDuration(val)
			if err != nil || d <= 0 {
				return req, "", fmt.Errorf("invalid --timeout %q", val)
			}
			req.Timeout = val
		case tok == "--budget":
			if i+1 >= len(args) {
				return req, "", fmt.Errorf("--budget requires USD amount")
			}
			i++
			f, err := strconv.ParseFloat(args[i], 64)
			if err != nil || f <= 0 || f > 1000 {
				return req, "", fmt.Errorf("--budget must be between 0 and 1000")
			}
			req.MaxCostUSD = f
		case strings.HasPrefix(tok, "--budget="):
			val := strings.TrimPrefix(tok, "--budget=")
			f, err := strconv.ParseFloat(val, 64)
			if err != nil || f <= 0 || f > 1000 {
				return req, "", fmt.Errorf("--budget must be between 0 and 1000")
			}
			req.MaxCostUSD = f
		case tok == "--audit":
			req.VerifySubagent = true
		case strings.HasPrefix(tok, "-"):
			return req, "", fmt.Errorf("unknown /goal flag %q", tok)
		default:
			obj = append(obj, tok)
		}
	}
	req.Prompt = strings.TrimSpace(strings.Join(obj, " "))
	if req.Prompt == "" {
		return req, "", fmt.Errorf("goal objective is required")
	}
	return req, "start", nil
}

func (m *Model) handleLoopSlash(arg string, ctx pane.Context) uirt.Cmd {
	trimmed := strings.TrimSpace(arg)
	if trimmed == "" {
		if l := m.depth.loop; l != nil && l.Active {
			m.openLoopControlModal()
			return nil
		}
		m.openLoopForm()
		return nil
	}
	req, action, err := parseLoopSlashCommand(trimmed, 0)
	if err != nil {
		m.setNotice(err.Error(), kit.ToneWarning, ctx)
		return nil
	}
	switch action {
	case "status":
		if m.depth.loop == nil {
			m.setNotice("No active /loop run", kit.ToneNeutral, ctx)
		} else {
			m.openLoopControlModal()
		}
		return nil
	case "pause", "resume", "trigger", "stop":
		req.Target = m.paneUID
		return m.runModeCmd(req)
	default:
		req.Target = m.paneUID
		return m.runModeCmd(req)
	}
}

func parseLoopSlashCommand(raw string, defaultMax int) (appport.AgentRunModeRequest, string, error) {
	args := textutil.ParseShellArgs(raw)
	if len(args) == 0 {
		return appport.AgentRunModeRequest{}, "", fmt.Errorf("loop prompt is required")
	}
	sub := strings.ToLower(strings.TrimSpace(args[0]))
	switch sub {
	case "status", "pause", "resume":
		return appport.AgentRunModeRequest{Kind: "loop", Action: sub}, sub, nil
	case "trigger", "now":
		return appport.AgentRunModeRequest{Kind: "loop", Action: "trigger"}, "trigger", nil
	case "stop", "cancel":
		return appport.AgentRunModeRequest{Kind: "loop", Action: "stop"}, "stop", nil
	}

	req := appport.AgentRunModeRequest{
		Kind:          "loop",
		Action:        "start",
		LoopKind:      "continuous",
		MaxIterations: defaultMax,
	}
	i := 0
	if sub == "every" && len(args) >= 2 {
		d, err := time.ParseDuration(args[1])
		if err != nil || d <= 0 {
			return req, "", fmt.Errorf("invalid loop interval %q", args[1])
		}
		req.LoopKind = "periodic"
		req.Interval = args[1]
		i = 2
	} else if d, err := time.ParseDuration(args[0]); err == nil && d > 0 {
		req.LoopKind = "periodic"
		req.Interval = args[0]
		i = 1
	}

	var rest []string
	for ; i < len(args); i++ {
		tok := args[i]
		switch {
		case tok == "--max" || tok == "-n":
			if i+1 >= len(args) {
				return req, "", fmt.Errorf("%s requires a value", tok)
			}
			i++
			n, err := strconv.Atoi(args[i])
			if err != nil || n < 0 {
				return req, "", fmt.Errorf("invalid --max %q", args[i])
			}
			req.MaxIterations = n
		case strings.HasPrefix(tok, "--max="):
			val := strings.TrimPrefix(tok, "--max=")
			n, err := strconv.Atoi(val)
			if err != nil || n < 0 {
				return req, "", fmt.Errorf("invalid --max %q", val)
			}
			req.MaxIterations = n
		case tok == "--until":
			if i+1 >= len(args) {
				return req, "", fmt.Errorf("--until requires a command")
			}
			i++
			req.UntilCmd = args[i]
		case strings.HasPrefix(tok, "--until="):
			req.UntilCmd = strings.TrimPrefix(tok, "--until=")
		case tok == "--until-match":
			if i+1 >= len(args) {
				return req, "", fmt.Errorf("--until-match requires a regex")
			}
			i++
			if _, err := regexp.Compile(args[i]); err != nil {
				return req, "", fmt.Errorf("invalid --until-match regex: %v", err)
			}
			req.UntilMatch = args[i]
		case strings.HasPrefix(tok, "--until-match="):
			val := strings.TrimPrefix(tok, "--until-match=")
			if _, err := regexp.Compile(val); err != nil {
				return req, "", fmt.Errorf("invalid --until-match regex: %v", err)
			}
			req.UntilMatch = val
		case tok == "--fresh":
			req.FreshContext = true
		case strings.HasPrefix(tok, "-"):
			return req, "", fmt.Errorf("unknown /loop flag %q", tok)
		default:
			rest = append(rest, tok)
		}
	}
	req.Prompt = strings.TrimSpace(strings.Join(rest, " "))
	if req.Prompt == "" {
		return req, "", fmt.Errorf("loop prompt is required")
	}
	return req, "start", nil
}

func (m *Model) openGoalForm() {
	fm := kit.NewFormModal("agent:goal:"+m.paneUID, "Start Autonomous Goal (/goal)")
	fm.Open("Start Autonomous Goal", "Start Goal", []kit.FormField{
		{ID: "objective", Label: "Objective", Kind: kit.FieldMultiline, Required: true, Placeholder: "Describe the end-state goal to achieve and verify…"},
		{ID: "verify", Label: "Verify Command (optional)", Kind: kit.FieldText, Placeholder: "e.g. go test ./..."},
		{ID: "max_iters", Label: "Max Iterations", Kind: kit.FieldText, Value: "8", Placeholder: "e.g. 8"},
		{ID: "timeout", Label: "Timeout (optional)", Kind: kit.FieldText, Placeholder: "e.g. 30m, 2h"},
		{ID: "budget", Label: "Budget USD (optional)", Kind: kit.FieldText, Placeholder: "e.g. 5.0"},
		{ID: "audit", Label: "Independent Verification Subagent (--audit)", Kind: kit.FieldToggle, BoolValue: false},
	}, formGoal)
	m.depth.formKind = formGoal
	m.depth.formModal = fm
}

func (m *Model) openLoopForm() {
	fm := kit.NewFormModal("agent:loop:"+m.paneUID, "Start Agent Loop (/loop)")
	fm.Open("Start Agent Loop", "Start Loop", []kit.FormField{
		{ID: "prompt", Label: "Prompt", Kind: kit.FieldMultiline, Required: true, Placeholder: "Task to execute on each iteration…"},
		{ID: "interval", Label: "Interval (empty = continuous)", Kind: kit.FieldText, Placeholder: "e.g. 5m, 30s, 1h"},
		{ID: "max_iters", Label: "Max Iterations (0=unlimited)", Kind: kit.FieldText, Value: "10", Placeholder: "e.g. 10"},
		{ID: "until", Label: "Until Command Exits 0 (optional)", Kind: kit.FieldText, Placeholder: "e.g. go test ./..."},
		{ID: "until_match", Label: "Until Reply Matches Regex (optional)", Kind: kit.FieldText, Placeholder: "e.g. ALL GREEN"},
		{ID: "fresh", Label: "Fresh Context per Iteration (--fresh)", Kind: kit.FieldToggle, BoolValue: false},
	}, formLoop)
	m.depth.formKind = formLoop
	m.depth.formModal = fm
}

func (m *Model) openPasteEditorForm(p kit.FoldedPaste) {
	fm := kit.NewFormModal("agent:paste_edit:"+m.paneUID, fmt.Sprintf("Edit Folded Paste #%d", p.ID))
	fm.Open(fmt.Sprintf("Edit Paste #%d (%d lines)", p.ID, p.Lines), "Save Paste", []kit.FormField{
		{ID: "text", Label: "Content", Kind: kit.FieldMultiline, Value: p.Text},
	}, formPasteEdit)
	m.depth.pasteEditID = p.ID
	m.depth.formKind = formPasteEdit
	m.depth.formModal = fm
}

func (m *Model) openGoalControlModal() {
	mod := kit.NewModal("agent:goal:ctrl:"+m.paneUID, "Autonomous Goal")
	mod.WidthPct = 78
	mod.HeightPct = 72
	mod.FooterHints = []kit.KeyHint{
		{Key: "↑/↓", Label: "Action"},
		{Key: "Enter", Label: "Run"},
		{Key: "Esc", Label: "Close"},
	}
	m.depth.infoModal = mod
	m.depth.infoKind = infoGoal
	m.depth.controlSel = 0
	m.depth.infoScroll = 0
}

func (m *Model) openLoopControlModal() {
	mod := kit.NewModal("agent:loop:ctrl:"+m.paneUID, "Agent Loop")
	mod.WidthPct = 78
	mod.HeightPct = 70
	mod.FooterHints = []kit.KeyHint{
		{Key: "↑/↓", Label: "Action"},
		{Key: "Enter", Label: "Run"},
		{Key: "Esc", Label: "Close"},
	}
	m.depth.infoModal = mod
	m.depth.infoKind = infoLoop
	m.depth.controlSel = 0
	m.depth.infoScroll = 0
}

func (m *Model) goalControlActions() []goalControlAction {
	var acts []goalControlAction
	if g := m.depth.goal; g != nil {
		if g.Active {
			acts = append(acts, goalControlAction{id: "pause", label: "Pause goal"})
		} else if g.Resumable {
			acts = append(acts, goalControlAction{id: "resume", label: "Resume goal"})
		}
		if g.Active || g.Resumable {
			acts = append(acts, goalControlAction{id: "stop", label: "Stop goal"})
		}
	}
	acts = append(acts, goalControlAction{id: "new", label: "Start new goal…"})
	return acts
}

func (m *Model) loopControlActions() []goalControlAction {
	var acts []goalControlAction
	if l := m.depth.loop; l != nil && l.Active {
		acts = append(acts, goalControlAction{id: "trigger", label: "Run iteration now"})
		if l.Paused {
			acts = append(acts, goalControlAction{id: "resume", label: "Resume loop"})
		} else {
			acts = append(acts, goalControlAction{id: "pause", label: "Pause loop"})
		}
		acts = append(acts, goalControlAction{id: "stop", label: "Stop loop"})
	}
	acts = append(acts, goalControlAction{id: "new", label: "Start new loop…"})
	return acts
}

func (m *Model) openVerifyPicker() {
	m.closeComposerPopups()
	m.search.active = false
	m.activePicker = pickerVerify
	p := kit.NewFuzzyPicker("agent-verify:"+m.paneUID, "Post-Edit Verification Policy")
	p.Placeholder = "Choose verification mode…"
	p.Modal.WidthPct = 64
	p.Modal.HeightPct = 46
	cur := strings.ToLower(strings.TrimSpace(m.depth.verification))
	if cur == "" {
		cur = "off"
	}
	items := []kit.PickerItem{
		{ID: "off", Title: "off", Detail: "Never run automatic verification", Category: boolBadge(cur == "off", "active")},
		{ID: "on_failure", Title: "on_failure", Detail: "Verify when build/tests previously failed", Category: boolBadge(cur == "on_failure", "active")},
		{ID: "always", Title: "always", Detail: "Always run verification after file edits", Category: boolBadge(cur == "always", "active")},
	}
	p.SetItems(items)
	m.picker = p
}

func (m *Model) openThinkingPicker() {
	m.closeComposerPopups()
	m.search.active = false
	m.activePicker = pickerThinking
	p := kit.NewFuzzyPicker("agent-thinking:"+m.paneUID, "Thinking Display Mode")
	p.Placeholder = "Filter thinking display modes…"
	p.Modal.WidthPct = 68
	p.Modal.HeightPct = 50
	cur := strings.ToLower(strings.TrimSpace(m.depth.thinkingDisplay))
	if cur == "" {
		cur = "stream_collapse"
	}
	p.SetItems([]kit.PickerItem{
		{ID: "stream_collapse", Title: "stream_collapse", Detail: "Stream live 6-line tail window, collapse when done", Category: boolBadge(cur == "stream_collapse", "active")},
		{ID: "expanded", Title: "expanded", Detail: "Keep thinking blocks expanded", Category: boolBadge(cur == "expanded", "active")},
		{ID: "collapsed", Title: "collapsed", Detail: "Start thinking blocks collapsed", Category: boolBadge(cur == "collapsed", "active")},
		{ID: "hidden", Title: "hidden", Detail: "Hide thinking blocks unless toggled", Category: boolBadge(cur == "hidden", "active")},
	})
	m.picker = p
}

func (m *Model) openModelPickerCmd() uirt.Cmd {
	m.closeComposerPopups()
	m.search.active = false
	m.activePicker = pickerModel
	p := kit.NewFuzzyPicker("agent-model:"+m.paneUID, "Select Model")
	p.Placeholder = "Fuzzy filter models by ID, name, or provider…"
	p.Modal.WidthPct = 82
	p.Modal.HeightPct = 74
	p.Modal.MaxWidth = 104
	p.Modal.FooterHints = []kit.KeyHint{
		{Key: "Tab", Label: "Provider"},
		{Key: "Ctrl+F", Label: "Fetch /models"},
		{Key: "Ctrl+O", Label: "Manage"},
		{Key: "Enter", Label: "Select"},
		{Key: "Esc", Label: "Close"},
	}
	m.picker = p
	if len(m.cachedModels) > 0 {
		m.ensureModelMRULoaded()
		m.populateModelPickerItems()
		if !m.cfgOverlay.hasSnap && m.config != nil {
			port := m.config
			return func(ctx context.Context) uirt.Msg {
				snap, err := port.GetConfig(ensureCtx(ctx))
				return configLoadedMsg{snap: snap, err: err}
			}
		}
		return nil
	}
	p.EmptyText = "Loading configured models…"
	if m.config == nil {
		p.EmptyText = "No models configured (use /provider or /model <provider/id>)"
		return nil
	}
	port := m.config
	return func(ctx context.Context) uirt.Msg {
		snap, err := port.GetConfig(ensureCtx(ctx))
		return configLoadedMsg{snap: snap, err: err}
	}
}

func (m *Model) populateModelPickerItems() {
	if m.activePicker != pickerModel || m.picker == nil {
		return
	}
	m.ensureModelMRULoaded()
	provMissingKey := make(map[string]bool, len(m.cfgOverlay.snap.Providers))
	provNames := make(map[string]string, len(m.cfgOverlay.snap.Providers))
	for _, p := range m.cfgOverlay.snap.Providers {
		key := strings.ToLower(p.ID)
		provNames[key] = nonEmpty(p.Name, p.ID)
		if providerMissingAPIKey(p) {
			provMissingKey[key] = true
		}
	}

	// Build provider filter tabs: [All] + distinct providers present in cachedModels/snap.
	tabLabels := []string{"All"}
	tabProvIDs := []string{""}
	seenTab := map[string]bool{}
	for _, mod := range m.cachedModels {
		if mod.Disabled {
			continue
		}
		pk := strings.ToLower(strings.TrimSpace(mod.ProviderID))
		if pk == "" || seenTab[pk] {
			continue
		}
		seenTab[pk] = true
		tabLabels = append(tabLabels, nonEmpty(provNames[pk], mod.ProviderID))
		tabProvIDs = append(tabProvIDs, mod.ProviderID)
	}
	if len(tabLabels) > 1 {
		m.picker.Tabs = tabLabels
		m.modelPickerProvTabs = tabProvIDs
		if m.picker.ActiveTab < 0 || m.picker.ActiveTab >= len(tabLabels) {
			m.picker.ActiveTab = 0
		}
	} else {
		m.picker.Tabs = nil
		m.modelPickerProvTabs = nil
		m.picker.ActiveTab = 0
	}

	activeProvFilter := ""
	if m.picker.ActiveTab > 0 && m.picker.ActiveTab < len(m.modelPickerProvTabs) {
		activeProvFilter = m.modelPickerProvTabs[m.picker.ActiveTab]
	}

	isCurrent := func(mod appport.ModelSummary) bool {
		return strings.EqualFold(mod.ModelID, m.model) &&
			(m.providerID == "" || strings.EqualFold(mod.ProviderID, m.providerID))
	}

	var candidates []appport.ModelSummary
	for _, mod := range m.cachedModels {
		if mod.Disabled {
			continue
		}
		if activeProvFilter != "" && !strings.EqualFold(mod.ProviderID, activeProvFilter) {
			continue
		}
		candidates = append(candidates, mod)
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		ci, cj := isCurrent(candidates[i]), isCurrent(candidates[j])
		if ci != cj {
			return ci
		}
		ri := m.modelMRURank(candidates[i].ProviderID, candidates[i].ModelID)
		rj := m.modelMRURank(candidates[j].ProviderID, candidates[j].ModelID)
		if ri != rj {
			return ri < rj
		}
		if candidates[i].IsDefault != candidates[j].IsDefault {
			return candidates[i].IsDefault
		}
		return false
	})

	var items []kit.PickerItem
	for _, mod := range candidates {
		title := mod.ModelID
		if mod.Name != "" && mod.Name != mod.ModelID {
			title = mod.Name
		}
		ctxW, maxIn, maxOut, think, explicit := effectiveModelLimits(mod)
		caps := formatModelCapsSummary(ctxW, maxIn, maxOut, think, mod.InputPricePerMTok, mod.OutputPricePerMTok, explicit, true)
		var detParts []string
		if activeProvFilter == "" && mod.ProviderID != "" {
			detParts = append(detParts, mod.ProviderID)
		}
		if mod.Name != "" && mod.Name != mod.ModelID {
			detParts = append(detParts, mod.ModelID)
		}
		if caps != "" {
			detParts = append(detParts, caps)
		}
		cat := ""
		tone := kit.ToneNeutral
		if isCurrent(mod) {
			cat = "★ active"
			tone = kit.ToneSuccess
		} else if provMissingKey[strings.ToLower(mod.ProviderID)] {
			cat = "no API key"
			tone = kit.ToneWarning
		} else if m.modelMRURank(mod.ProviderID, mod.ModelID) < maxModelMRUEntries {
			cat = "recent"
			tone = kit.ToneInfo
		}
		items = append(items, kit.PickerItem{
			ID:           mod.ProviderID + "/" + mod.ModelID,
			Title:        title,
			Category:     cat,
			CategoryTone: tone,
			Detail:       strings.Join(detParts, " · "),
			Keywords:     mod.ProviderID + " " + mod.ModelID + " " + mod.Name,
			Data:         modelChoiceData{providerID: mod.ProviderID, modelID: mod.ModelID},
		})
	}
	if m.cfgAdvPort() != nil {
		items = append(items,
			kit.PickerItem{ID: "__fetch_models", Title: "↻ Fetch /models from Provider…", Category: "FETCH", CategoryTone: kit.ToneInfo, Shortcut: "Ctrl+F"},
			kit.PickerItem{ID: "__add_provider", Title: "+ Add Provider…", Category: "CFG", CategoryTone: kit.ToneAccent},
			kit.PickerItem{ID: "__add_model", Title: "+ Add Model…", Category: "CFG", CategoryTone: kit.ToneAccent},
			kit.PickerItem{ID: "__manage_cfg", Title: "⚙ Manage Providers & Models…", Category: "CFG", CategoryTone: kit.ToneNeutral, Shortcut: "Ctrl+O"},
		)
	}
	m.picker.EmptyText = "No matching models"
	m.picker.SetItems(items)
}

func (m *Model) setThinkingDisplayCmd(raw string, ctx pane.Context) uirt.Cmd {
	norm := strings.ToLower(strings.TrimSpace(raw))
	switch norm {
	case "stream_collapse", "expanded", "collapsed", "hidden":
	default:
		m.setNotice("Usage: /thinking stream_collapse|expanded|collapsed|hidden", kit.ToneWarning, ctx)
		return nil
	}
	m.depth.thinkingDisplay = norm
	m.invalidateAllCards()
	if m.search.active && m.search.query != "" {
		m.search.dirty = true
	}
	m.setNotice("Thinking display: "+norm, kit.ToneSuccess, ctx)
	adv := m.cfgAdvPort()
	if adv == nil {
		return nil
	}
	return func(ctx context.Context) uirt.Msg {
		eco, err := adv.MutateEcosystem(ensureCtx(ctx), appport.EcosystemMutationRequest{
			Op:    "set_agent_pref",
			Key:   "thinking_display",
			Value: norm,
		})
		return agentCfgEcoLoadedMsg{op: "thinking_display", eco: eco, err: err}
	}
}

func boolBadge(cond bool, lbl string) string {
	if cond {
		return lbl
	}
	return ""
}

func (m *Model) renderGoalModalBody(c *render.Canvas, hits *render.HitMap, rect layout.Rect, th theme.Theme) {
	if c == nil || rect.W <= 0 || rect.H <= 0 {
		return
	}
	bg := th.PopupBG()
	baseSt := tcell.StyleDefault.Foreground(th.TextPrimary).Background(bg)
	mutedSt := tcell.StyleDefault.Foreground(th.TextMuted).Background(bg)
	g := m.depth.goal
	if g == nil {
		c.DrawTextEllipsis(rect.X+1, rect.Y+1, max(1, rect.W-2), "No active /goal run", mutedSt)
		return
	}
	var lines []string
	lines = append(lines,
		fmt.Sprintf("Status:    %s (%d / %d iterations)", g.Status, g.Iteration, g.MaxIterations),
		fmt.Sprintf("Objective: %s", g.Objective),
	)
	if g.BlockerReason != "" {
		lines = append(lines, "Reason:    "+g.BlockerReason)
	}
	if g.BlockerQuestion != "" {
		lines = append(lines, "Question:  "+g.BlockerQuestion)
	}
	if g.Summary != "" {
		lines = append(lines, "Summary:   "+g.Summary)
	}
	if len(g.Criteria) > 0 {
		lines = append(lines, "", "Acceptance Criteria:")
		for _, cr := range g.Criteria {
			mark := "[ ]"
			switch strings.ToLower(strings.TrimSpace(cr.Status)) {
			case "verified":
				mark = "[x]"
			case "in_progress":
				mark = "[~]"
			case "blocked":
				mark = "[!]"
			}
			lines = append(lines, fmt.Sprintf("  %s %s: %s", mark, cr.ID, cr.Text))
		}
	}
	m.renderRunModeControlBody(c, hits, rect, lines, m.goalControlActions(), "goal", baseSt, th)
}

func (m *Model) renderLoopModalBody(c *render.Canvas, hits *render.HitMap, rect layout.Rect, th theme.Theme) {
	if c == nil || rect.W <= 0 || rect.H <= 0 {
		return
	}
	bg := th.PopupBG()
	baseSt := tcell.StyleDefault.Foreground(th.TextPrimary).Background(bg)
	mutedSt := tcell.StyleDefault.Foreground(th.TextMuted).Background(bg)
	l := m.depth.loop
	if l == nil {
		c.DrawTextEllipsis(rect.X+1, rect.Y+1, max(1, rect.W-2), "No active /loop run", mutedSt)
		return
	}
	maxLbl := "∞"
	if l.MaxIterations > 0 {
		maxLbl = strconv.Itoa(l.MaxIterations)
	}
	lines := []string{
		fmt.Sprintf("Status:    %s (%s)", l.Status, l.Kind),
		fmt.Sprintf("Iteration: %d / %s", l.Iteration, maxLbl),
		fmt.Sprintf("Prompt:    %s", l.Prompt),
	}
	if l.Interval != "" {
		lines = append(lines, "Interval:  "+l.Interval)
	}
	if l.LastOutcome != "" {
		lines = append(lines, "Outcome:   "+l.LastOutcome)
	}
	m.renderRunModeControlBody(c, hits, rect, lines, m.loopControlActions(), "loop", baseSt, th)
}

func (m *Model) renderRunModeControlBody(c *render.Canvas, hits *render.HitMap, rect layout.Rect, lines []string, acts []goalControlAction, kind string, baseSt tcell.Style, th theme.Theme) {
	y := rect.Y
	maxInfoY := rect.Y + max(1, rect.H-len(acts)-1)
	for _, ln := range lines {
		if y >= maxInfoY {
			break
		}
		c.DrawTextEllipsis(rect.X+1, y, max(1, rect.W-2), ln, baseSt)
		y++
	}
	if len(acts) == 0 || y >= rect.Y+rect.H {
		return
	}
	if y < rect.Y+rect.H-len(acts) {
		y++
	}
	for i, act := range acts {
		if y >= rect.Y+rect.H {
			break
		}
		rowRect := layout.Rect{X: rect.X, Y: y, W: rect.W, H: 1}
		st := baseSt
		prefix := "  "
		if i == m.depth.controlSel {
			st = th.SelectionStyle().Bold(true)
			c.Fill(rowRect, ' ', st)
			prefix = "▸ "
		}
		c.DrawTextEllipsis(rect.X+1, y, max(1, rect.W-2), prefix+act.label, st)
		if hits != nil {
			hits.Add(render.HitTarget{
				Rect:   rowRect,
				Kind:   render.HitButton,
				ID:     fmt.Sprintf("agent:%s:ctrl:%s", kind, act.id),
				Index:  i,
				Data:   controlModalActionHit{kind: kind, action: act.id},
				ZIndex: 65,
			})
		}
		y++
	}
}
