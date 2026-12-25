package tui

import (
	"context"
	"fmt"
	"strings"
	"time"

	"dodo/internal/core"
	o "dodo/internal/orchestration"
)

func newTasksModal() *Modal {
	return &Modal{
		taskTable: &viewTable{}, mouseSelect: true, Loading: true,
		Title: "Tasks", Filterable: true, Wide: true, Placeholder: "Filter tasks",
		Hint: "Enter actions · Esc back · refreshes every second",
	}
}

func (c *modalController) openTasks() {
	a := c.a
	op := a.orchPort()
	if op == nil {
		a.ToastWarn("Orchestration service unavailable")
		return
	}
	m := newTasksModal()
	c.openModal(m)
	clientID := a.activeClientID
	live := make(chan bool, 1)
	a.spawnBG(func(ctx context.Context) {
		for {
			res, err := op.Orchestrate(ctx, o.Request{Op: "run.list"})
			a.Post(func() {
				ok := false
				c.runForModalClient(clientID, func() {
					if a.modal != m {
						return
					}
					c.updateTasks(m, res.Runs, err, time.Now())
					ok = true
				})
				live <- ok
			})
			select {
			case <-ctx.Done():
				return
			case ok := <-live:
				if !ok {
					return
				}
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Second):
			}
		}
	})
}

type taskRow struct {
	runID, agent, reason, elapsed string
}

func (c *modalController) updateTasks(m *Modal, runs []*o.Run, err error, now time.Time) {
	var previous ModalItem
	if m.Selected >= 0 && m.Selected < len(m.Visible) {
		previous = m.Visible[m.Selected]
	}
	m.Loading = false
	m.Items = nil
	m.BodyLines = nil
	if err != nil {
		m.BodyLines = []string{err.Error()}
	} else {
		for _, r := range runs {
			r := r
			runDetail := "Run actions"
			if r.Conflict != "" {
				runDetail = "CONFLICT · " + r.Conflict
			} else if r.Verification != nil {
				switch {
				case r.Verification.Stale:
					runDetail = "verified [STALE]"
				case r.Verification.Passed:
					runDetail = "verified ✓"
				default:
					runDetail = fmt.Sprintf("verify failed (exit %d)", r.Verification.ExitCode)
				}
			} else if r.Integration != "" {
				runDetail = "integrated · unverified"
			}
			m.Items = append(m.Items, ModalItem{task: &taskRow{runID: r.ID}, Label: r.Title + "  " + r.ID, Badge: r.Status, Detail: runDetail, Action: func() { c.runActions(r) }})
			for _, t := range r.Tasks {
				t := t
				row := &taskRow{runID: r.ID, agent: t.Agent, reason: t.Reason}
				if d := t.Current(); d != nil {
					end := now
					if d.Finished != nil {
						end = *d.Finished
					}
					row.elapsed = max(0, end.Sub(d.Started)).Round(time.Second).String()
				}
				m.Items = append(m.Items, ModalItem{task: row, Label: "    " + t.Title, Value: t.ID, Badge: t.Status, Detail: t.Agent + " " + t.Reason + "  " + row.elapsed, Action: func() { c.taskActions(r, t) }})
			}
		}
		if len(m.Items) == 0 {
			m.BodyLines = []string{"Start with dodo worker start --agent codex --task <prompt>"}
		}
	}
	m.refilter()
	if previous.task != nil {
		for i, item := range m.Visible {
			if item.task.runID == previous.task.runID && item.Value == previous.Value {
				m.Selected = i
				break
			}
		}
	}
}

func (c *modalController) taskActivity(run string) {
	a := c.a
	op := a.orchPort()
	if op == nil {
		a.ToastWarn("Orchestration service unavailable")
		return
	}
	clientID := a.activeClientID
	a.spawnBG(func(ctx context.Context) {
		out, err := op.Orchestrate(ctx, o.Request{Op: "run.events", ID: run})
		a.Post(func() {
			c.runForModalClient(clientID, func() {
				if err != nil {
					a.Toast(err.Error())
					return
				}
				lines := []string{}
				for _, e := range out.Events {
					lines = append(lines, fmt.Sprintf("%s  %s  %s", e.Time.Local().Format("15:04:05"), e.Type, e.Detail))
				}
				c.openModal(&Modal{Title: "Run activity", Wide: true, BodyLines: lines, ScrollableBody: true, Items: []ModalItem{{Label: "Tasks", Action: c.openTasks}}})
			})
		})
	})
}

func (c *modalController) runActions(r *o.Run) {
	a := c.a
	if r == nil {
		return
	}
	body := []string{
		fmt.Sprintf("Run: %s (%s) · Status: %s", r.Title, r.ID, r.Status),
	}
	if r.Integration != "" {
		body = append(body, "Integration worktree: "+r.Integration)
	}
	if r.Conflict != "" {
		body = append(body, "Integration conflict: "+r.Conflict)
	}
	if v := r.Verification; v != nil {
		line := fmt.Sprintf("Verification: whitespace_ok=%v passed=%v exit=%d", v.WhitespaceOK, v.Passed, v.ExitCode)
		if v.Command != "" {
			line += fmt.Sprintf(" cmd=%q", v.Command)
		}
		if v.Stale {
			line += " [STALE: " + v.StaleReason + "]"
		}
		body = append(body, line)
		if v.Output != "" {
			body = append(body, "Output:", v.Output)
		}
	}
	items := []ModalItem{
		{
			Label:     "Integrate Run into Isolated Worktree",
			Detail:    "Detect overlapping paths and apply worker patches without touching main workspace",
			Badge:     "integrate",
			BadgeTone: toneAccent,
			Action: func() {
				c.reviewIntegration(r.ID)
			},
		},
		{
			Label:     "Verify Integration (Whitespace Check)",
			Detail:    "Run git diff --cached --check HEAD in integration worktree",
			Badge:     "verify",
			BadgeTone: toneInfo,
			Action: func() {
				c.runVerifyOrIntegrate(o.Request{Op: "run.verify", ID: r.ID}, "Whitespace verification passed for "+r.ID)
			},
		},
		{
			Label:     "Verify Integration with Project Tests…",
			Detail:    "Run a user-confirmed project test command in the integration worktree",
			Badge:     "test",
			BadgeTone: toneWarning,
			Action: func() {
				if strings.TrimSpace(r.Integration) == "" {
					a.ToastWarn("No integration worktree yet — integrate the run first")
					return
				}
				c.openModal(&Modal{
					Title:       "Project Test Command for " + r.ID,
					Placeholder: "e.g. go test ./...",
					Hint:        "Enter command to review and confirm · Esc cancel",
					OnSubmit: func(cmd string) {
						cmd = strings.TrimSpace(cmd)
						if cmd == "" {
							return
						}
						snapCtx, snapCancel := context.WithTimeout(context.Background(), 3*time.Second)
						confirmedHash, err := core.WorktreeTreeFingerprint(snapCtx, r.Integration)
						snapCancel()
						if err != nil {
							a.ToastWarn("Cannot inspect integration worktree: " + err.Error())
							return
						}
						c.openConfirmModal(
							"Run confirmed project tests?",
							fmt.Sprintf("Execute %q in integration worktree %s?", cmd, r.Integration),
							"Run Tests",
							func() {
								c.runVerifyOrIntegrate(o.Request{
									Op:                "run.verify",
									ID:                r.ID,
									TestCommand:       cmd,
									Confirmed:         true,
									ConfirmedTreeHash: confirmedHash,
								}, fmt.Sprintf("Project test %q passed for %s", cmd, r.ID))
							},
						)
					},
				})
			},
		},
		{
			Label:  "View Run Activity Events",
			Detail: "Inspect chronological orchestration events",
			Action: func() { c.taskActivity(r.ID) },
		},
		{
			Label:  "Back to Tasks",
			Action: c.openTasks,
		},
	}
	c.openModal(&Modal{
		Title:          "Run · " + r.Title,
		Hint:           "↑/↓ select · PgUp/PgDn scroll · Enter run · Esc back",
		Wide:           true,
		ScrollableBody: true,
		BodyLines:      body,
		Items:          items,
	})
}

func (c *modalController) reviewIntegration(runID string) {
	a := c.a
	op := a.orchPort()
	if op == nil {
		a.ToastWarn("Orchestration service unavailable")
		return
	}
	clientID := a.activeClientID
	loading := &Modal{Title: "Review integration " + runID, Loading: true}
	c.openModal(loading)
	a.spawnBG(func(ctx context.Context) {
		diff, err := op.Orchestrate(ctx, o.Request{Op: "run.diff", ID: runID})
		a.Post(func() {
			c.runForModalClient(clientID, func() {
				if a.modal != loading {
					return
				}
				if err != nil {
					c.openTasks()
					a.ToastWarn(err.Error())
					return
				}
				c.openModal(&Modal{
					Title: "Review integration " + runID, Wide: true, ScrollableBody: true,
					Hint:      "PgUp/PgDn scroll patch · Enter select · Esc cancel",
					BodyLines: strings.Split(diff.Output, "\n"),
					Items: []ModalItem{
						{Label: "Cancel", Action: c.openTasks},
						{Label: "Integrate reviewed changes", Action: func() {
							c.runVerifyOrIntegrate(o.Request{Op: "run.integrate", ID: runID, ConfirmedTreeHash: diff.TreeHash}, "Integrated run "+runID)
						}},
					},
				})
			})
		})
	})
}

func (c *modalController) runVerifyOrIntegrate(q o.Request, successMsg string) {
	a := c.a
	op := a.orchPort()
	if op == nil {
		a.ToastWarn("Orchestration service unavailable")
		return
	}
	clientID := a.activeClientID
	a.spawnBG(func(ctx context.Context) {
		out, err := op.Orchestrate(ctx, q)
		a.Post(func() {
			c.runForModalClient(clientID, func() {
				shouldRefreshTasks := a.modal != nil && (strings.HasPrefix(a.modal.Title, "Tasks") || strings.HasPrefix(a.modal.Title, "Run ·"))
				if err != nil {
					if out.Verification != nil {
						a.Toast(fmt.Sprintf("Verification failed (exit %d): %v", out.Verification.ExitCode, err))
					} else {
						a.Toast(err.Error())
					}
					if shouldRefreshTasks {
						c.openTasks()
					}
					return
				}
				if out.Output != "" {
					a.Toast(out.Output)
				} else {
					a.Toast(successMsg)
				}
				if shouldRefreshTasks {
					c.openTasks()
				}
			})
		})
	})
}

func (c *modalController) taskAction(q o.Request) {
	a := c.a
	op := a.orchPort()
	if op == nil {
		a.ToastWarn("Orchestration service unavailable")
		return
	}
	clientID := a.activeClientID
	a.spawnBG(func(ctx context.Context) {
		_, err := op.Orchestrate(ctx, q)
		a.Post(func() {
			c.runForModalClient(clientID, func() {
				if err != nil {
					a.Toast(err.Error())
					return
				}
				c.openTasks()
			})
		})
	})
}

func (c *modalController) taskActions(r *o.Run, t *o.Task) {
	a := c.a
	m := &Modal{Title: t.Title + " · " + t.Status, Wide: true, ScrollableBody: true, BodyLines: []string{t.ID, t.Spec, t.Reason}}
	add := func(label string, action func()) { m.Items = append(m.Items, ModalItem{Label: label, Action: action}) }
	if d := t.Current(); d != nil {
		m.BodyLines = append(m.BodyLines, d.Agent+" "+d.Worker, d.Root)
		if d.Result != nil {
			m.BodyLines = append(m.BodyLines, d.Result.Summary)
			if d.Result.BaseCommit != "" {
				m.BodyLines = append(m.BodyLines, "Base commit: "+d.Result.BaseCommit)
			}
			if len(d.Result.ChangedPaths) > 0 {
				m.BodyLines = append(m.BodyLines, "Changed: "+strings.Join(d.Result.ChangedPaths, ", "))
			}
			if d.Result.TestCommand != "" || d.Result.ExitCode != nil {
				line := "Worker self-reported test:"
				if d.Result.TestCommand != "" {
					line += fmt.Sprintf(" cmd=%q", d.Result.TestCommand)
				}
				if d.Result.ExitCode != nil {
					line += fmt.Sprintf(" exit=%d", *d.Result.ExitCode)
				}
				m.BodyLines = append(m.BodyLines, line)
			}
			ver := d.Result.SystemVerified
			if ver == nil && r != nil {
				ver = r.Verification
			}
			if d.Result.SelfReported && ver == nil {
				m.BodyLines = append(m.BodyLines, "Verification: worker self-reported only (not yet system-verified)")
			}
			if ver != nil {
				state := fmt.Sprintf("System verification: whitespace_ok=%v passed=%v exit=%d cmd=%q", ver.WhitespaceOK, ver.Passed, ver.ExitCode, ver.Command)
				if ver.Stale {
					state += " [STALE: " + ver.StaleReason + "]"
				}
				m.BodyLines = append(m.BodyLines, state)
				if ver.Output != "" {
					m.BodyLines = append(m.BodyLines, "Verification output: "+ver.Output)
				}
			}
			if len(d.Result.Unresolved) > 0 {
				m.BodyLines = append(m.BodyLines, "Unresolved: "+strings.Join(d.Result.Unresolved, "; "))
			}
			m.BodyLines = append(m.BodyLines, d.Result.Evidence...)
			m.BodyLines = append(m.BodyLines, d.Result.Artifacts...)
		}
		jump := func(diff bool) {
			q := a.workspaceQueryPort()
			if q == nil {
				a.ToastWarn("Workspace query unavailable")
				return
			}
			id := q.WorkerPaneID(d.Pane)
			if id == 0 {
				a.ToastWarn(fmt.Sprintf("Target pane %s was deleted or closed (worktree: %s)", d.Pane, d.Root))
				return
			}
			a.agentCtrl.focusAgentPane(id)
			if diff {
				a.focusKind(core.PaneDiff)
				a.SyncFocusWithActivePane()
			}
		}
		if d.Pane != "" {
			add("Jump to worker", func() { jump(false) })
			add("Review diff", func() { jump(true) })
			add("Message worker", func() {
				c.openModal(&Modal{Title: "Message worker", OnSubmit: func(body string) { c.postHumanInboxMessage("worker:"+d.Worker, body) }})
			})
		}
		if !o.Terminal(d.Status) {
			add("Stop worker", func() {
				c.openConfirmModal("Stop worker?", t.Title, "Stop", func() { c.taskAction(o.Request{Op: "worker.stop", ID: d.Worker}) })
			})
		}
		if d.Status == "failed" || d.Status == "cancelled" || d.Status == "unknown" {
			for _, agent := range []string{"codex", "claude", "dodo", "gemini"} {
				add("Retry with "+agent, func() {
					c.openConfirmModal("Retry task?", "Verify previous worker has stopped before retrying.", "Retry", func() { c.taskAction(o.Request{Op: "task.retry", ID: t.ID, Run: r.ID, Agent: agent}) })
				})
			}
		}
	}
	for _, g := range t.Gates {
		if g.Resolution != "" {
			continue
		}
		m.BodyLines = append(m.BodyLines, g.Question)
		answer := func(choice string) { c.taskAction(o.Request{Op: "gate.resolve", ID: g.ID, Choice: choice}) }
		for i, option := range g.Options {
			add("Resolve · "+option, func() { answer(fmt.Sprint(i + 1)) })
		}
		if len(g.Options) == 0 {
			add("Answer question", func() { c.openModal(&Modal{Title: g.Question, OnSubmit: answer}) })
		}
	}
	if t.SourceGroupID != "" {
		gid := t.SourceGroupID
		label := "Back to group discussion"
		if t.SourceGroupRootCode != "" {
			label += " (" + t.SourceGroupRootCode + ")"
		}
		add(label, func() {
			if gp := a.groupQueryPort(); gp != nil {
				if _, err := gp.GetGroup(gid); err != nil {
					a.ToastWarn(fmt.Sprintf("Source group %s was deleted or is unavailable", gid))
					return
				}
			}
			a.groupCtrl.openGroupPaneWithID(gid)
		})
	}
	add("Refresh tasks", c.openTasks)
	c.openModal(m)
}
