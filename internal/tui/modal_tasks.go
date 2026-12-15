package tui

import (
	"context"
	"fmt"
	"time"

	"dodo/internal/core"
	o "dodo/internal/orchestration"
)

func (a *App) openTasks() {
	m := &Modal{Title: "Tasks", Filterable: true, Wide: true, Placeholder: "Filter tasks", Hint: "Enter actions · Esc back · refreshes every second"}
	a.openModal(m)
	live := make(chan bool, 1)
	a.spawnBG(func(ctx context.Context) {
		for {
			res, err := a.mgr.Orchestrate(ctx, o.Request{Op: "run.list"})
			a.Post(func() {
				if a.modal != m {
					live <- false
					return
				}
				m.Items = nil
				if err != nil {
					m.BodyLines = []string{err.Error()}
					live <- false
					return
				}
				for _, r := range res.Runs {
					m.Items = append(m.Items, ModalItem{Label: r.Title + "  " + r.ID, Badge: r.Status, Detail: "Activity", Action: func() { a.taskActivity(r.ID) }})
					for _, t := range r.Tasks {
						detail := t.Agent + " " + t.Reason
						if d := t.Current(); d != nil {
							end := time.Now()
							if d.Finished != nil {
								end = *d.Finished
							}
							detail += "  " + end.Sub(d.Started).Round(time.Second).String()
						}
						m.Items = append(m.Items, ModalItem{Label: "    " + t.Title, Value: t.ID, Badge: t.Status, Detail: detail, Action: func() { a.taskActions(r, t) }})
					}
				}
				if len(m.Items) == 0 {
					m.BodyLines = []string{"Start with dodo worker start --agent codex --task <prompt>"}
				} else {
					m.BodyLines = nil
				}
				m.refilter()
				live <- true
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

func (a *App) taskActivity(run string) {
	a.spawnBG(func(ctx context.Context) {
		out, err := a.mgr.Orchestrate(ctx, o.Request{Op: "run.events", ID: run})
		a.Post(func() {
			if err != nil {
				a.Toast(err.Error())
				return
			}
			lines := []string{}
			for _, e := range out.Events {
				lines = append(lines, fmt.Sprintf("%s  %s  %s", e.Time.Local().Format("15:04:05"), e.Type, e.Detail))
			}
			a.openModal(&Modal{Title: "Run activity", Wide: true, BodyLines: lines, ScrollableBody: true, Items: []ModalItem{{Label: "Tasks", Action: a.openTasks}}})
		})
	})
}

func (a *App) taskAction(q o.Request) {
	a.spawnBG(func(ctx context.Context) {
		_, err := a.mgr.Orchestrate(ctx, q)
		a.Post(func() {
			if err != nil {
				a.Toast(err.Error())
				return
			}
			a.openTasks()
		})
	})
}

func (a *App) taskActions(r *o.Run, t *o.Task) {
	m := &Modal{Title: t.Title + " · " + t.Status, Wide: true, ScrollableBody: true, BodyLines: []string{t.ID, t.Spec, t.Reason}}
	add := func(label string, action func()) { m.Items = append(m.Items, ModalItem{Label: label, Action: action}) }
	if d := t.Current(); d != nil {
		m.BodyLines = append(m.BodyLines, d.Agent+" "+d.Worker, d.Root)
		if d.Result != nil {
			m.BodyLines = append(m.BodyLines, d.Result.Summary)
			m.BodyLines = append(m.BodyLines, d.Result.Evidence...)
			m.BodyLines = append(m.BodyLines, d.Result.Artifacts...)
		}
		jump := func(diff bool) {
			id := a.mgr.WorkerPaneID(d.Pane)
			if id == 0 {
				a.Toast("Worker pane unavailable")
				return
			}
			a.focusAgentPane(id)
			if diff {
				a.focusKind(core.PaneDiff)
				a.SyncFocusWithActivePane()
			}
		}
		if d.Pane != "" {
			add("Jump to worker", func() { jump(false) })
			add("Review diff", func() { jump(true) })
			add("Message worker", func() {
				a.openModal(&Modal{Title: "Message worker", OnSubmit: func(body string) { a.postHumanInboxMessage("worker:"+d.Worker, body) }})
			})
		}
		if !o.Terminal(d.Status) {
			add("Stop worker", func() {
				a.openConfirmModal("Stop worker?", t.Title, "Stop", func() { a.taskAction(o.Request{Op: "worker.stop", ID: d.Worker}) })
			})
		}
		if d.Status == "failed" || d.Status == "cancelled" || d.Status == "unknown" {
			for _, agent := range []string{"codex", "claude", "dodo", "gemini"} {
				add("Retry with "+agent, func() {
					a.openConfirmModal("Retry task?", "Verify previous worker has stopped before retrying.", "Retry", func() { a.taskAction(o.Request{Op: "task.retry", ID: t.ID, Run: r.ID, Agent: agent}) })
				})
			}
		}
	}
	for _, g := range t.Gates {
		if g.Resolution != "" {
			continue
		}
		m.BodyLines = append(m.BodyLines, g.Question)
		answer := func(choice string) { a.taskAction(o.Request{Op: "gate.resolve", ID: g.ID, Choice: choice}) }
		for i, option := range g.Options {
			add("Resolve · "+option, func() { answer(fmt.Sprint(i + 1)) })
		}
		if len(g.Options) == 0 {
			add("Answer question", func() { a.openModal(&Modal{Title: g.Question, OnSubmit: answer}) })
		}
	}
	add("Refresh tasks", a.openTasks)
	a.openModal(m)
}
