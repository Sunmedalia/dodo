package tui

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"dodo/internal/agent/contract"
	"dodo/internal/config"
	"dodo/internal/core"
)

func formatRunModeBadge(snap core.AgentSnapshot) (text string, isGoal bool, active bool) {
	if g := snap.Goal; g != nil && (g.Status == contract.GoalRunning || g.Status == contract.GoalPaused || g.Status == contract.GoalBlocked) {
		verified := 0
		for _, c := range g.Criteria {
			if c.Status == "verified" {
				verified++
			}
		}
		if len(g.Criteria) > 0 {
			text = fmt.Sprintf("GOAL %d/%d · %d/%d", g.Iteration, g.Config.MaxIterations, verified, len(g.Criteria))
		} else {
			text = fmt.Sprintf("GOAL %d/%d", g.Iteration, g.Config.MaxIterations)
		}
		if g.Status == contract.GoalPaused {
			text += " paused"
		} else if g.Status == contract.GoalBlocked {
			text += " blocked"
		}
		return text, true, g.Status == contract.GoalRunning
	}
	if l := snap.Loop; l != nil && l.IsActive() {
		lbl := fmt.Sprintf("LOOP #%d", l.Iteration)
		if l.Config.MaxIterations > 0 {
			lbl = fmt.Sprintf("LOOP %d/%d", l.Iteration, l.Config.MaxIterations)
		}
		switch l.Status {
		case contract.LoopWaiting:
			rem := max(time.Duration(0), time.Until(l.NextRunAt)).Round(time.Second)
			lbl += fmt.Sprintf(" · %02d:%02d", int(rem.Minutes()), int(rem.Seconds())%60)
		case contract.LoopPaused:
			lbl += " paused"
		}
		return lbl, false, l.Status == contract.LoopRunning
	}
	return "", false, false
}

func (c *modalController) handleAgentGoalCmd(ag AgentPanePort, arg string) bool {
	a := c.a
	if strings.TrimSpace(arg) == "" {
		snap := ag.Snapshot()
		if snap.Goal != nil && (snap.Goal.IsActive() || snap.Goal.IsResumable()) {
			c.openGoalControlModal(ag)
		} else {
			c.openGoalCreateModal(ag)
		}
		return true
	}
	cmd, err := contract.ParseGoalCommand(arg, a.cfg.NativeAgent.EffectiveGoalMaxIterations())
	if err != nil {
		a.Toast(err.Error())
		return false
	}
	switch cmd.Action {
	case "status":
		c.openGoalControlModal(ag)
		return true
	case "pause":
		if err := ag.PauseGoal(); err != nil {
			a.Toast(err.Error())
			return false
		}
		a.Toast("Pausing goal…")
		return true
	case "resume":
		if err := ag.ResumeGoal(cmd.ExtraIters); err != nil {
			a.Toast(err.Error())
			return false
		}
		a.Toast("Resuming goal…")
		return true
	case "stop":
		if err := ag.StopGoal(); err != nil {
			a.Toast(err.Error())
			return false
		}
		a.Toast("Goal stopped")
		return true
	default:
		if err := ag.StartGoal(cmd.Config, nil); err != nil {
			a.Toast(err.Error())
			return false
		}
		a.Toast(fmt.Sprintf("Goal started (max %d iters)", cmd.Config.MaxIterations))
		return true
	}
}

func (c *modalController) handleAgentLoopCmd(ag AgentPanePort, arg string) bool {
	a := c.a
	if strings.TrimSpace(arg) == "" {
		snap := ag.Snapshot()
		if snap.Loop != nil && snap.Loop.IsActive() {
			c.openLoopControlModal(ag)
		} else {
			c.openLoopCreateModal(ag)
		}
		return true
	}
	cmd, err := contract.ParseLoopCommand(arg, a.cfg.NativeAgent.EffectiveLoopDefaultMaxIterations())
	if err != nil {
		a.Toast(err.Error())
		return false
	}
	switch cmd.Action {
	case "status":
		c.openLoopControlModal(ag)
		return true
	case "pause":
		if err := ag.PauseLoop(); err != nil {
			a.Toast(err.Error())
			return false
		}
		a.Toast("Loop paused")
		return true
	case "resume":
		if err := ag.ResumeLoop(); err != nil {
			a.Toast(err.Error())
			return false
		}
		a.Toast("Loop resumed")
		return true
	case "now":
		if err := ag.TriggerLoopNow(); err != nil {
			a.Toast(err.Error())
			return false
		}
		a.Toast("Triggered loop iteration")
		return true
	case "stop":
		if err := ag.StopLoop(); err != nil {
			a.Toast(err.Error())
			return false
		}
		a.Toast("Loop stopped")
		return true
	default:
		if err := ag.StartLoop(cmd.Config); err != nil {
			a.Toast(err.Error())
			return false
		}
		if cmd.Config.Kind == contract.LoopKindPeriodic {
			a.Toast(fmt.Sprintf("Loop started (every %s)", cmd.Config.Interval))
		} else {
			a.Toast(fmt.Sprintf("Loop started (max %d iters)", cmd.Config.MaxIterations))
		}
		return true
	}
}

func (c *modalController) openGoalCreateModal(ag AgentPanePort) {
	a := c.a
	defMax := a.cfg.NativeAgent.EffectiveGoalMaxIterations()
	fm := &FormModal{
		Title:       "Start Autonomous Goal",
		Subtitle:    "Runs iteratively until acceptance criteria and checks pass",
		SubmitLabel: "Start Goal",
		Fields: []FormField{
			newTextField("objective", "Objective", "Describe what should be completed and verified…", "", true),
			newTextField("verify", "Verify command (optional)", "e.g. go test ./...", "", false),
			newTextField("max", "Max iterations", strconv.Itoa(defMax), strconv.Itoa(defMax), false),
			newTextField("timeout", "Timeout (optional)", "e.g. 30m, 2h", "", false),
			newTextField("budget", "Budget USD (optional)", "e.g. 5.0", "", false),
			newToggleField("audit", "Independent verification subagent (--audit)", false),
		},
		OnSubmit: func(values map[string]string, bools map[string]bool) error {
			obj := strings.TrimSpace(values["objective"])
			if obj == "" {
				return fmt.Errorf("objective is required")
			}
			cfg := contract.GoalConfig{
				Objective:      obj,
				VerifyCmd:      strings.TrimSpace(values["verify"]),
				MaxIterations:  defMax,
				VerifySubagent: bools["audit"],
			}
			if rawMax := strings.TrimSpace(values["max"]); rawMax != "" {
				n, err := strconv.Atoi(rawMax)
				if err != nil || n < 1 || n > config.MaxGoalIterationsLimit {
					return fmt.Errorf("max iterations must be between 1 and %d", config.MaxGoalIterationsLimit)
				}
				cfg.MaxIterations = n
			}
			if rawTO := strings.TrimSpace(values["timeout"]); rawTO != "" {
				d, err := time.ParseDuration(rawTO)
				if err != nil || d <= 0 {
					return fmt.Errorf("invalid timeout %q (example: 30m)", rawTO)
				}
				cfg.Timeout = d
			}
			if rawB := strings.TrimSpace(values["budget"]); rawB != "" {
				b, err := strconv.ParseFloat(rawB, 64)
				if err != nil || b <= 0 || b > 1000 {
					return fmt.Errorf("budget must be between 0 and 1000 USD")
				}
				cfg.MaxCostUSD = b
			}
			if err := ag.StartGoal(cfg, nil); err != nil {
				return err
			}
			a.Toast(fmt.Sprintf("Goal started (max %d iters)", cfg.MaxIterations))
			return nil
		},
	}
	a.gitCtrl.openFormModal(fm)
}

func (ctrl *modalController) openGoalControlModal(ag AgentPanePort) {
	a := ctrl.a
	snap := ag.Snapshot()
	g := snap.Goal
	if g == nil {
		a.Toast("No goal run in this session")
		return
	}
	lines := []string{
		fmt.Sprintf("Status:    %s", g.Status),
		fmt.Sprintf("Iteration: %d / %d", g.Iteration, g.Config.MaxIterations),
		fmt.Sprintf("Objective: %s", g.Config.Objective),
	}
	if g.Config.VerifyCmd != "" {
		lines = append(lines, "Verify:    "+g.Config.VerifyCmd)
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
		for _, c := range g.Criteria {
			mark := "[ ]"
			switch c.Status {
			case "verified":
				mark = "[x]"
			case "in_progress":
				mark = "[~]"
			case "blocked":
				mark = "[!]"
			}
			lines = append(lines, fmt.Sprintf("  %s %s: %s", mark, c.ID, c.Text))
		}
	}
	var items []ModalItem
	if g.IsActive() {
		items = append(items, ModalItem{Label: "Pause goal", Action: func() {
			if err := ag.PauseGoal(); err != nil {
				a.Toast(err.Error())
			}
		}})
	} else if g.IsResumable() {
		items = append(items, ModalItem{Label: "Resume goal", Action: func() {
			if err := ag.ResumeGoal(0); err != nil {
				a.Toast(err.Error())
			}
		}})
	}
	if g.IsActive() || g.IsResumable() {
		items = append(items, ModalItem{Label: "Stop goal", Action: func() {
			if err := ag.StopGoal(); err != nil {
				a.Toast(err.Error())
			}
		}})
	}
	items = append(items, ModalItem{Label: "Start new goal…", Action: func() { ctrl.openGoalCreateModal(ag) }})
	ctrl.openModal(&Modal{
		Title:          "Autonomous Goal",
		Wide:           true,
		ScrollableBody: true,
		BodyLines:      lines,
		Items:          items,
		Hint:           "Enter select   Esc close",
		mouseSelect:    true,
	})
}

func (c *modalController) openLoopCreateModal(ag AgentPanePort) {
	a := c.a
	defMax := a.cfg.NativeAgent.EffectiveLoopDefaultMaxIterations()
	fm := &FormModal{
		Title:       "Start Agent Loop",
		Subtitle:    "Continuous iterations or periodic scheduled runs (manual chat stays usable while waiting)",
		SubmitLabel: "Start Loop",
		Fields: []FormField{
			newTextField("prompt", "Prompt", "What should each loop iteration do?", "", true),
			newTextField("interval", "Interval (empty = continuous)", "e.g. 5m, 30s, 1h", "", false),
			newTextField("max", "Max iterations (0 = unlimited for periodic)", strconv.Itoa(defMax), strconv.Itoa(defMax), false),
			newTextField("until", "Until command exits 0 (optional)", "e.g. go test ./...", "", false),
			newTextField("untilMatch", "Until reply matches regex (optional)", "e.g. ALL GREEN", "", false),
			newToggleField("fresh", "Fresh context per iteration (carry-over digest)", false),
		},
		OnSubmit: func(values map[string]string, bools map[string]bool) error {
			prompt := strings.TrimSpace(values["prompt"])
			if prompt == "" {
				return fmt.Errorf("prompt is required")
			}
			cfg := contract.LoopConfig{
				Prompt:       prompt,
				UntilCmd:     strings.TrimSpace(values["until"]),
				UntilMatch:   strings.TrimSpace(values["untilMatch"]),
				FreshContext: bools["fresh"],
			}
			if rawInt := strings.TrimSpace(values["interval"]); rawInt != "" {
				d, err := time.ParseDuration(rawInt)
				if err != nil || d <= 0 {
					return fmt.Errorf("invalid interval %q (example: 5m)", rawInt)
				}
				cfg.Interval = d
			}
			if rawMax := strings.TrimSpace(values["max"]); rawMax != "" {
				n, err := strconv.Atoi(rawMax)
				if err != nil || n < 0 {
					return fmt.Errorf("invalid max iterations %q", rawMax)
				}
				cfg.MaxIterations = n
			}
			if err := ag.StartLoop(cfg); err != nil {
				return err
			}
			a.Toast("Loop started")
			return nil
		},
	}
	a.gitCtrl.openFormModal(fm)
}

func (c *modalController) openLoopControlModal(ag AgentPanePort) {
	a := c.a
	snap := ag.Snapshot()
	l := snap.Loop
	if l == nil {
		a.Toast("No loop run in this session")
		return
	}
	maxLbl := "∞"
	if l.Config.MaxIterations > 0 {
		maxLbl = strconv.Itoa(l.Config.MaxIterations)
	}
	lines := []string{
		fmt.Sprintf("Status:    %s (%s)", l.Status, l.Config.Kind),
		fmt.Sprintf("Iteration: %d / %s", l.Iteration, maxLbl),
		fmt.Sprintf("Prompt:    %s", l.Config.Prompt),
	}
	if l.Config.Kind == contract.LoopKindPeriodic {
		lines = append(lines, fmt.Sprintf("Interval:  %s", l.Config.Interval))
		if !l.NextRunAt.IsZero() && l.Status == contract.LoopWaiting {
			lines = append(lines, fmt.Sprintf("Next run:  in %s", max(time.Duration(0), time.Until(l.NextRunAt)).Round(time.Second)))
		}
	}
	if l.Config.UntilCmd != "" {
		lines = append(lines, "Until cmd: "+l.Config.UntilCmd)
	}
	if l.Config.UntilMatch != "" {
		lines = append(lines, "Until re:  "+l.Config.UntilMatch)
	}
	if l.LastError != "" {
		lines = append(lines, "Last err:  "+l.LastError)
	}
	var items []ModalItem
	if l.IsActive() {
		items = append(items, ModalItem{Label: "Run iteration now", Action: func() {
			if err := ag.TriggerLoopNow(); err != nil {
				a.Toast(err.Error())
			}
		}})
		if l.Status == contract.LoopPaused {
			items = append(items, ModalItem{Label: "Resume loop", Action: func() {
				if err := ag.ResumeLoop(); err != nil {
					a.Toast(err.Error())
				}
			}})
		} else {
			items = append(items, ModalItem{Label: "Pause loop", Action: func() {
				if err := ag.PauseLoop(); err != nil {
					a.Toast(err.Error())
				}
			}})
		}
		items = append(items, ModalItem{Label: "Stop loop", Action: func() {
			if err := ag.StopLoop(); err != nil {
				a.Toast(err.Error())
			}
		}})
	}
	items = append(items, ModalItem{Label: "Start new loop…", Action: func() { c.openLoopCreateModal(ag) }})
	c.openModal(&Modal{
		Title:          "Agent Loop",
		Wide:           true,
		ScrollableBody: true,
		BodyLines:      lines,
		Items:          items,
		Hint:           "Enter select   Esc close",
		mouseSelect:    true,
	})
}
