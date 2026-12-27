package agent

import (
	"context"
	"fmt"
	"regexp"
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

func (m *Model) defaultGoalMaxIterations() int {
	if m != nil && m.depth.goalMaxIters > 0 {
		return m.depth.goalMaxIters
	}
	return 8
}

func (m *Model) defaultLoopMaxIterations() int {
	if m != nil && m.depth.loopMaxIters > 0 {
		return m.depth.loopMaxIters
	}
	return 10
}

func (m *Model) handleGoalSlash(arg string, ctx pane.Context) (uirt.Cmd, bool) {
	trimmed := strings.TrimSpace(arg)
	if trimmed == "" {
		if g := m.depth.goal; g != nil && (g.Active || g.Resumable || len(g.Criteria) > 0) {
			m.openGoalControlModal()
			return nil, true
		}
		m.openGoalForm()
		return nil, true
	}
	req, action, err := parseGoalSlashCommand(trimmed, m.defaultGoalMaxIterations())
	if err != nil {
		m.setNotice(err.Error(), kit.ToneWarning, ctx)
		return nil, false
	}
	switch action {
	case "status":
		if m.depth.goal == nil {
			m.setNotice("No active /goal run", kit.ToneNeutral, ctx)
		} else {
			m.openGoalControlModal()
		}
		return nil, true
	case "pause", "resume", "stop":
		req.Target = m.paneUID
		return m.runModeCmd(req), true
	default:
		req.Target = m.paneUID
		return m.runModeCmd(req), true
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

func (m *Model) handleLoopSlash(arg string, ctx pane.Context) (uirt.Cmd, bool) {
	trimmed := strings.TrimSpace(arg)
	if trimmed == "" {
		if l := m.depth.loop; l != nil && l.Active {
			m.openLoopControlModal()
			return nil, true
		}
		m.openLoopForm()
		return nil, true
	}
	req, action, err := parseLoopSlashCommand(trimmed, m.defaultLoopMaxIterations())
	if err != nil {
		m.setNotice(err.Error(), kit.ToneWarning, ctx)
		return nil, false
	}
	switch action {
	case "status":
		if m.depth.loop == nil {
			m.setNotice("No active /loop run", kit.ToneNeutral, ctx)
		} else {
			m.openLoopControlModal()
		}
		return nil, true
	case "pause", "resume", "trigger", "stop":
		req.Target = m.paneUID
		return m.runModeCmd(req), true
	default:
		req.Target = m.paneUID
		return m.runModeCmd(req), true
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
	defMax := strconv.Itoa(m.defaultGoalMaxIterations())
	fm := kit.NewFormModal("agent:goal:"+m.paneUID, "Start Autonomous Goal (/goal)")
	fm.Open("Start Autonomous Goal", "Start Goal", []kit.FormField{
		{ID: "objective", Label: "Objective", Kind: kit.FieldMultiline, Required: true, Placeholder: "Describe the end-state goal to achieve and verify…"},
		{ID: "verify", Label: "Verify Command (optional)", Kind: kit.FieldText, Placeholder: "e.g. go test ./..."},
		{ID: "max_iters", Label: "Max Iterations", Kind: kit.FieldText, Value: defMax, Placeholder: "e.g. " + defMax},
		{ID: "timeout", Label: "Timeout (optional)", Kind: kit.FieldText, Placeholder: "e.g. 30m, 2h"},
		{ID: "budget", Label: "Budget USD (optional)", Kind: kit.FieldText, Placeholder: "e.g. 5.0"},
		{ID: "audit", Label: "Independent Verification Subagent (--audit)", Kind: kit.FieldToggle, BoolValue: false},
	}, formGoal)
	m.depth.formKind = formGoal
	m.depth.formModal = fm
}

func (m *Model) openLoopForm() {
	defMax := strconv.Itoa(m.defaultLoopMaxIterations())
	fm := kit.NewFormModal("agent:loop:"+m.paneUID, "Start Agent Loop (/loop)")
	fm.Open("Start Agent Loop", "Start Loop", []kit.FormField{
		{ID: "prompt", Label: "Prompt", Kind: kit.FieldMultiline, Required: true, Placeholder: "Task to execute on each iteration…"},
		{ID: "interval", Label: "Interval (empty = continuous)", Kind: kit.FieldText, Placeholder: "e.g. 5m, 30s, 1h"},
		{ID: "max_iters", Label: "Max Iterations (0=unlimited)", Kind: kit.FieldText, Value: defMax, Placeholder: "e.g. " + defMax},
		{ID: "until", Label: "Until Command Exits 0 (optional)", Kind: kit.FieldText, Placeholder: "e.g. go test ./..."},
		{ID: "until_match", Label: "Until Reply Matches Regex (optional)", Kind: kit.FieldText, Placeholder: "e.g. ALL GREEN"},
		{ID: "fresh", Label: "Fresh Context per Iteration (--fresh)", Kind: kit.FieldToggle, BoolValue: false},
	}, formLoop)
	m.depth.formKind = formLoop
	m.depth.formModal = fm
}

func (m *Model) openPasteEditorForm(p kit.FoldedPaste) {
	origText := p.Text
	formatTitle := func(txt string) string {
		lines := strings.Count(strings.TrimSuffix(txt, "\n"), "\n") + 1
		if txt == "" {
			lines = 0
		}
		mod := ""
		if txt != origText {
			mod = " · modified"
		}
		return fmt.Sprintf("Edit Paste #%d (%d lines, %d chars%s)", p.ID, lines, len([]rune(txt)), mod)
	}
	fm := kit.NewFormModal("agent:paste_edit:"+m.paneUID, formatTitle(p.Text))
	fm.OnChange = func(_ string, cur *kit.FormModal) {
		if cur != nil && cur.Modal != nil {
			cur.Modal.Title = formatTitle(cur.FieldValue("text"))
		}
	}
	fm.Open(formatTitle(p.Text), "Save Paste", []kit.FormField{
		{ID: "text", Label: "Content", Kind: kit.FieldMultiline, Value: p.Text},
	}, formPasteEdit)
	fm.ExtraActions = []kit.FormAction{
		{ID: "unwrap", Label: "Unwrap (Alt+U)", Key: "alt+u", Tone: kit.ToneInfo},
		{ID: "copy", Label: "Copy (Alt+C)", Key: "alt+c", Tone: kit.ToneNeutral},
	}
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
	cur := strings.ToLower(strings.TrimSpace(m.depth.autoVerify))
	if cur == "" {
		cur = "on_failure"
	}
	items := []kit.PickerItem{
		{ID: "on_failure", Title: "on_failure", Detail: "Verify once only when a check previously failed", Category: boolBadge(cur == "on_failure", "active")},
		{ID: "off", Title: "off", Detail: "Never run automatic verification", Category: boolBadge(cur == "off", "active")},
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

func normalizeThinkingDisplayArg(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "stream_collapse", "stream":
		return "stream_collapse", true
	case "expanded", "expand":
		return "expanded", true
	case "collapsed", "collapse":
		return "collapsed", true
	case "hidden", "hide", "off":
		return "hidden", true
	default:
		return "", false
	}
}

func (m *Model) setThinkingDisplayCmd(raw string, ctx pane.Context) (uirt.Cmd, bool) {
	norm, ok := normalizeThinkingDisplayArg(raw)
	if !ok {
		m.setNotice("Usage: /thinking stream_collapse|expanded|collapsed|hidden", kit.ToneWarning, ctx)
		return nil, false
	}
	m.depth.thinkingDisplay = norm
	for i, it := range m.items {
		if it.Kind == "thinking" {
			delete(m.expandedItems, itemKey(i, it))
		}
	}
	m.invalidateAllCards()
	if m.search.active && m.search.query != "" {
		m.search.dirty = true
	}
	m.setNotice("Thinking display: "+norm, kit.ToneSuccess, ctx)
	var cmds []uirt.Cmd
	if parity := m.parityPort(); parity != nil {
		target := m.paneUID
		cmds = append(cmds, func(bgCtx context.Context) uirt.Msg {
			_, _ = parity.SetThinkingDisplay(ensureCtx(bgCtx), target, norm)
			return nil
		})
	}
	if adv := m.cfgAdvPort(); adv != nil {
		cmds = append(cmds, func(bgCtx context.Context) uirt.Msg {
			eco, err := adv.MutateEcosystem(ensureCtx(bgCtx), appport.EcosystemMutationRequest{
				Op:    "set_agent_pref",
				Key:   "thinking_display",
				Value: norm,
			})
			return agentCfgEcoLoadedMsg{op: "thinking_display", eco: eco, err: err}
		})
	}
	return uirt.Batch(cmds...), true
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
	if g.VerifyCmd != "" {
		lines = append(lines, "Verify:    "+g.VerifyCmd)
	}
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
	if !l.Paused && strings.EqualFold(l.Status, "waiting") && strings.TrimSpace(l.NextRunAt) != "" {
		if ts, err := time.Parse(time.RFC3339, l.NextRunAt); err == nil {
			rem := max(time.Duration(0), ts.Sub(m.nowTime())).Round(time.Second)
			lines = append(lines, fmt.Sprintf("Next run:  in %s", rem))
		}
	}
	if l.UntilCmd != "" {
		lines = append(lines, "Until cmd: "+l.UntilCmd)
	}
	if l.UntilMatch != "" {
		lines = append(lines, "Until re:  "+l.UntilMatch)
	}
	if l.LastOutcome != "" {
		lines = append(lines, "Outcome:   "+l.LastOutcome)
	}
	if l.LastError != "" {
		lines = append(lines, "Last err:  "+l.LastError)
	}
	m.renderRunModeControlBody(c, hits, rect, lines, m.loopControlActions(), "loop", baseSt, th)
}

func (m *Model) renderRunModeControlBody(c *render.Canvas, hits *render.HitMap, rect layout.Rect, lines []string, acts []goalControlAction, kind string, baseSt tcell.Style, th theme.Theme) {
	actH := len(acts)
	if actH > rect.H-1 {
		actH = max(0, rect.H-1)
	}
	infoH := max(1, rect.H-actH-1)
	bodyW := max(1, rect.W-3)
	var wrapped []string
	for _, ln := range lines {
		if ln == "" {
			wrapped = append(wrapped, "")
			continue
		}
		wrapped = append(wrapped, render.WrapText(ln, bodyW)...)
	}
	maxScroll := max(0, len(wrapped)-infoH)
	if m.depth.infoScroll > maxScroll {
		m.depth.infoScroll = maxScroll
	}
	if m.depth.infoScroll < 0 {
		m.depth.infoScroll = 0
	}
	y := rect.Y
	for row := 0; row < infoH && m.depth.infoScroll+row < len(wrapped); row++ {
		c.DrawTextEllipsis(rect.X+1, y, bodyW, wrapped[m.depth.infoScroll+row], baseSt)
		y++
	}
	if len(wrapped) > infoH && rect.W > 2 {
		bg := th.PopupBG()
		sbRect := layout.Rect{X: rect.X + rect.W - 1, Y: rect.Y, W: 1, H: infoH}
		c.DrawScrollbar(sbRect, len(wrapped), infoH, m.depth.infoScroll, tcell.StyleDefault.Foreground(th.BorderSubtle).Background(bg), tcell.StyleDefault.Foreground(th.Accent).Background(bg))
	}
	if len(acts) == 0 {
		return
	}
	actStartY := rect.Y + rect.H - len(acts)
	if actStartY < rect.Y+infoH {
		actStartY = rect.Y + infoH
	}
	y = actStartY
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
