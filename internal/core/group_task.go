package core

import (
	"context"
	"errors"
	"fmt"
	"time"

	"dodo/internal/group"
	o "dodo/internal/orchestration"
)

// StartGroupTask records the creation receipt first. Orchestration schedules
// the worker asynchronously and may fail even after returning valid IDs.
func (m *WorkspaceManager) StartGroupTask(ctx context.Context, id, root string, q o.Request) (o.Response, error) {
	if q.Op != "worker.start" || q.Worktree != "new" || !o.SupportsWorkerAgent(q.Agent) {
		return o.Response{}, errors.New("invalid group worker request")
	}
	eng, err := m.GroupEngine()
	if err != nil {
		return o.Response{}, err
	}
	msg, err := eng.Store().GetMessageByRef(id, root)
	if err != nil {
		return o.Response{}, err
	}
	out, err := m.Orchestrate(ctx, q)
	if err != nil {
		return out, err
	}
	post := func(status string) error {
		_, err := eng.PostMessage(group.PostInput{GroupRef: msg.GroupID, ReplyToRef: msg.Code, SenderType: group.SenderSystem, Intent: "task", Body: fmt.Sprintf("%s · %s · run %s · task %s. Open /tasks for details.", status, q.Agent, out.RunID, out.TaskID)})
		return err
	}
	if err = post("Created"); err != nil {
		return out, fmt.Errorf("created task %s but could not link it: %w", out.TaskID, err)
	}
	m.spawnBG(func(ctx context.Context) {
		// Stop monitoring once we have a startup receipt. The task journal owns
		// subsequent progress, including results after restarting the daemon.
		watch, cancel := context.WithTimeout(ctx, 3*time.Minute)
		defer cancel()
		tick := time.NewTicker(500 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-watch.Done():
				if ctx.Err() == nil {
					_ = post("Startup unconfirmed")
				}
				return
			case <-tick.C:
				res, err := m.Orchestrate(watch, o.Request{Op: "task.show", Run: out.RunID, ID: out.TaskID})
				if err != nil || len(res.Tasks) != 1 {
					continue
				}
				status := res.Tasks[0].Status
				switch status {
				case "running":
					_ = post("Started")
				case "failed", "cancelled", "succeeded", "unknown", "blocked":
					_ = post("Worker " + status)
				default:
					continue
				}
				return
			}
		}
	})
	return out, nil
}
