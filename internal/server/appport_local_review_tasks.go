package server

import (
	"context"

	"dodo/internal/appport"
	"dodo/internal/orchestration"
	"dodo/internal/server/muxrpc"
)

func (c *localAppClient) ListReviewFiles(ctx context.Context, workspaceID int) (appport.ReviewSnapshot, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.ReviewSnapshot{}, err
	}
	snap, err := c.disp.ListReviewSnapshot(workspaceID)
	if err != nil {
		return appport.ReviewSnapshot{}, mapControlErr(err)
	}
	for i := range snap.Files {
		if snap.Files[i].Hunks == nil {
			snap.Files[i].Hunks = []appport.ReviewHunk{}
		}
	}
	return snap, nil
}

func (c *localAppClient) DecideReviewFile(ctx context.Context, dec appport.ReviewDecision) (appport.ReviewDecisionResult, error) {
	return c.decideReview(ctx, appport.ReviewHunkDecision{
		WorkspaceID:      dec.WorkspaceID,
		Path:             dec.Path,
		Action:           dec.Action,
		ExpectedRevision: dec.ExpectedRevision,
		ExpectedHash:     dec.ExpectedHash,
	})
}

func (c *localAppClient) ExpandReviewContext(ctx context.Context, req appport.ReviewContextRequest) (appport.ReviewHunkContext, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.ReviewHunkContext{}, err
	}
	resp, err := c.disp.ExpandReviewContext(req)
	if err != nil {
		return appport.ReviewHunkContext{}, mapControlErr(err)
	}
	return resp, nil
}

func (c *localAppClient) DecideReviewHunk(ctx context.Context, dec appport.ReviewHunkDecision) (appport.ReviewDecisionResult, error) {
	return c.decideReview(ctx, dec)
}

func (c *localAppClient) decideReview(ctx context.Context, req appport.ReviewHunkDecision) (appport.ReviewDecisionResult, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.ReviewDecisionResult{}, err
	}
	out, err := c.disp.DecideReview(req)
	if err != nil {
		if out.Stale {
			return appport.ReviewDecisionResult{
				Applied: false,
				Path:    out.Path,
				Action:  out.Action,
				Message: out.Message,
			}, appport.WrapError(appport.CodeStalePrecondition, out.Message, err)
		}
		return appport.ReviewDecisionResult{
			Applied: false,
			Path:    req.Path,
			Action:  req.Action,
			Message: muxrpc.ErrorMessage(err),
		}, mapControlErr(err)
	}
	return appport.ReviewDecisionResult{
		Applied: out.Applied,
		Path:    out.Path,
		Action:  out.Action,
		Message: out.Message,
	}, nil
}

func (c *localAppClient) ListRuns(ctx context.Context) ([]appport.RunSummary, error) {
	if err := c.requireReady(ctx); err != nil {
		return nil, err
	}
	resp, err := c.m.Orchestration().Orchestrate(ctx, orchestration.Request{Op: "run.list"})
	if err != nil {
		return nil, mapOrchLocalErr(err)
	}
	return convertOrchRuns(resp.Runs), nil
}

func (c *localAppClient) CreateRun(ctx context.Context, title string) (string, error) {
	if err := c.requireReady(ctx); err != nil {
		return "", err
	}
	resp, err := c.m.Orchestration().Orchestrate(ctx, orchestration.Request{Op: "run.create", Title: title})
	if err != nil {
		return "", mapOrchLocalErr(err)
	}
	return resp.RunID, nil
}

func (c *localAppClient) CreateTask(ctx context.Context, req appport.CreateTaskRequest) (appport.RunActionResult, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.RunActionResult{}, err
	}
	resp, err := c.m.Orchestration().Orchestrate(ctx, orchestration.Request{
		Op:       "task.create",
		Run:      req.RunID,
		Title:    req.Title,
		Spec:     req.Spec,
		Agent:    req.Agent,
		Worktree: req.Worktree,
		Depends:  append([]string(nil), req.Depends...),
	})
	if err != nil {
		return appport.RunActionResult{}, mapOrchLocalErr(err)
	}
	return convertOrchActionResult(resp), nil
}

func (c *localAppClient) StartWorker(ctx context.Context, req appport.StartWorkerRequest) (appport.RunActionResult, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.RunActionResult{}, err
	}
	resp, err := c.m.Orchestration().Orchestrate(ctx, orchestration.Request{
		Op:       "worker.start",
		Run:      req.RunID,
		ID:       req.TaskID,
		Title:    req.Title,
		Spec:     req.Spec,
		Agent:    req.Agent,
		Worktree: req.Worktree,
	})
	if err != nil {
		return appport.RunActionResult{}, mapOrchLocalErr(err)
	}
	return convertOrchActionResult(resp), nil
}

func (c *localAppClient) RunEvents(ctx context.Context, runID string, since int64) ([]appport.TaskEventSummary, error) {
	if err := c.requireReady(ctx); err != nil {
		return nil, err
	}
	resp, err := c.m.Orchestration().Orchestrate(ctx, orchestration.Request{
		Op:    "run.events",
		ID:    runID,
		Run:   runID,
		Since: since,
	})
	if err != nil {
		return nil, mapOrchLocalErr(err)
	}
	out := make([]appport.TaskEventSummary, 0, len(resp.Events))
	for _, ev := range resp.Events {
		out = append(out, appport.TaskEventSummary{
			Seq:    ev.Seq,
			RunID:  ev.Run,
			Type:   ev.Type,
			Detail: ev.Detail,
			Time:   ev.Time,
		})
	}
	return out, nil
}

func (c *localAppClient) DiffRun(ctx context.Context, runID string) (appport.RunActionResult, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.RunActionResult{}, err
	}
	resp, err := c.m.Orchestration().Orchestrate(ctx, orchestration.Request{Op: "run.diff", ID: runID, Run: runID})
	res := convertOrchActionResult(resp)
	if err != nil {
		return res, mapOrchLocalErr(err)
	}
	return res, nil
}

func (c *localAppClient) IntegrateRun(ctx context.Context, runID, confirmedTreeHash string) (appport.RunActionResult, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.RunActionResult{}, err
	}
	resp, err := c.m.Orchestration().Orchestrate(ctx, orchestration.Request{Op: "run.integrate", ID: runID, Run: runID, ConfirmedTreeHash: confirmedTreeHash})
	res := convertOrchActionResult(resp)
	if err != nil {
		return res, mapOrchLocalErr(err)
	}
	return res, nil
}

func (c *localAppClient) VerifyRun(ctx context.Context, req appport.VerifyRunRequest) (appport.RunActionResult, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.RunActionResult{}, err
	}
	resp, err := c.m.Orchestration().Orchestrate(ctx, orchestration.Request{
		Op:                "run.verify",
		ID:                req.RunID,
		Run:               req.RunID,
		TestCommand:       req.TestCommand,
		Confirmed:         req.Confirmed,
		ConfirmedTreeHash: req.ConfirmedTreeHash,
	})
	res := convertOrchActionResult(resp)
	if err != nil {
		return res, mapOrchLocalErr(err)
	}
	return res, nil
}

func (c *localAppClient) ResolveGate(ctx context.Context, gateID, choice string) error {
	if err := c.requireReady(ctx); err != nil {
		return err
	}
	_, err := c.m.Orchestration().Orchestrate(ctx, orchestration.Request{Op: "gate.resolve", ID: gateID, Choice: choice})
	return mapOrchLocalErr(err)
}

func (c *localAppClient) StopWorker(ctx context.Context, workerID string) error {
	if err := c.requireReady(ctx); err != nil {
		return err
	}
	_, err := c.m.Orchestration().Orchestrate(ctx, orchestration.Request{Op: "worker.stop", ID: workerID})
	return mapOrchLocalErr(err)
}

func (c *localAppClient) RetryTask(ctx context.Context, runID, taskID, agent string) error {
	if err := c.requireReady(ctx); err != nil {
		return err
	}
	_, err := c.m.Orchestration().Orchestrate(ctx, orchestration.Request{Op: "task.retry", Run: runID, ID: taskID, Agent: agent})
	return mapOrchLocalErr(err)
}

func convertOrchVerification(v *orchestration.VerificationRecord) *appport.VerificationSummary {
	if v == nil {
		return nil
	}
	return &appport.VerificationSummary{
		Command:          v.Command,
		ExitCode:         v.ExitCode,
		Passed:           v.Passed,
		WhitespaceOK:     v.WhitespaceOK,
		Output:           v.Output,
		VerifiedTreeHash: v.VerifiedTreeHash,
		VerifiedAt:       v.VerifiedAt,
		Stale:            v.Stale,
		StaleReason:      v.StaleReason,
	}
}

func convertOrchActionResult(resp orchestration.Response) appport.RunActionResult {
	return appport.RunActionResult{
		RunID:        resp.RunID,
		TaskID:       resp.TaskID,
		DispatchID:   resp.DispatchID,
		WorkerID:     resp.WorkerID,
		Output:       resp.Output,
		TreeHash:     resp.TreeHash,
		Verification: convertOrchVerification(resp.Verification),
	}
}

func convertOrchRuns(runs []*orchestration.Run) []appport.RunSummary {
	out := make([]appport.RunSummary, 0, len(runs))
	for _, r := range runs {
		rs := appport.RunSummary{
			ID:           r.ID,
			Title:        r.Title,
			Coordinator:  r.Coordinator,
			Status:       r.Status,
			Integration:  r.Integration,
			Conflict:     r.Conflict,
			Verification: convertOrchVerification(r.Verification),
		}
		for _, t := range r.Tasks {
			ts := appport.TaskSummary{
				ID:                  t.ID,
				Title:               t.Title,
				Spec:                t.Spec,
				Status:              t.Status,
				Agent:               t.Agent,
				Worktree:            t.Worktree,
				Reason:              t.Reason,
				SourceGroupID:       t.SourceGroupID,
				SourceGroupRootCode: t.SourceGroupRootCode,
			}
			if cur := t.Current(); cur != nil {
				ts.WorkerID = cur.Worker
				ts.PaneUID = cur.Pane
				ts.StartedAt = cur.Started
				if cur.Finished != nil {
					fin := *cur.Finished
					ts.FinishedAt = &fin
				}
				if cur.Result != nil {
					var ec *int
					if cur.Result.ExitCode != nil {
						v := *cur.Result.ExitCode
						ec = &v
					}
					ts.Result = &appport.TaskResultSummary{
						Status:         cur.Result.Status,
						Summary:        cur.Result.Summary,
						BaseCommit:     cur.Result.BaseCommit,
						ChangedPaths:   append([]string(nil), cur.Result.ChangedPaths...),
						TestCommand:    cur.Result.TestCommand,
						ExitCode:       ec,
						Evidence:       append([]string(nil), cur.Result.Evidence...),
						Artifacts:      append([]string(nil), cur.Result.Artifacts...),
						Unresolved:     append([]string(nil), cur.Result.Unresolved...),
						SelfReported:   cur.Result.SelfReported,
						SystemVerified: convertOrchVerification(cur.Result.SystemVerified),
					}
				}
			}
			for _, g := range t.Gates {
				ts.Gates = append(ts.Gates, appport.GateSummary{
					ID:         g.ID,
					Question:   g.Question,
					Options:    append([]string(nil), g.Options...),
					Resolution: g.Resolution,
				})
			}
			rs.Tasks = append(rs.Tasks, ts)
		}
		out = append(out, rs)
	}
	return out
}
