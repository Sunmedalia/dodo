package client

import (
	"context"
	"encoding/json"
	"errors"

	"dodo/internal/appport"
	"dodo/internal/daemon"
)

func toReviewLines(lines []daemon.MuxReviewDiffLine) []appport.ReviewDiffLine {
	if len(lines) == 0 {
		return nil
	}
	out := make([]appport.ReviewDiffLine, 0, len(lines))
	for _, l := range lines {
		out = append(out, appport.ReviewDiffLine{
			Kind:    l.Kind,
			OldLine: l.OldLine,
			NewLine: l.NewLine,
			Text:    l.Text,
		})
	}
	return out
}

func (c *RPCClient) ListReviewFiles(ctx context.Context, workspaceID int) (appport.ReviewSnapshot, error) {
	resp, err := daemon.CollectReviewPages(ctx, workspaceID, func(req daemon.MuxReviewListRequest) (daemon.MuxReviewListResponse, error) {
		var page daemon.MuxReviewListResponse
		err := c.control(ctx, daemon.ActionMuxReviewList, req, &page)
		return page, err
	})
	if err != nil {
		return appport.ReviewSnapshot{}, mapRPCErr(err)
	}
	out := appport.ReviewSnapshot{WorkspaceID: resp.WorkspaceID, StateGen: resp.StateGen}
	for _, f := range resp.Files {
		hunks := make([]appport.ReviewHunk, 0, len(f.Hunks))
		for _, h := range f.Hunks {
			hunks = append(hunks, appport.ReviewHunk{
				Index:        h.Index,
				ID:           h.ID,
				Status:       h.Status,
				OldStart:     h.OldStart,
				OldCount:     h.OldCount,
				NewStart:     h.NewStart,
				NewCount:     h.NewCount,
				Added:        h.Added,
				Removed:      h.Removed,
				Header:       h.Header,
				Lines:        toReviewLines(h.Lines),
				ContextAbove: h.ContextAbove,
				ContextBelow: h.ContextBelow,
			})
		}
		out.Files = append(out.Files, appport.ReviewFileSummary{
			Path:          f.Path,
			RelPath:       f.RelPath,
			Status:        f.Status,
			Added:         f.Added,
			Removed:       f.Removed,
			Revision:      f.Revision,
			ContentHash:   f.ContentHash,
			Diff:          f.Diff,
			Hunks:         hunks,
			TotalOldLines: f.TotalOldLines,
			TotalNewLines: f.TotalNewLines,
			CanUndo:       f.CanUndo,
		})
	}
	return out, nil
}

func (c *RPCClient) DecideReviewFile(ctx context.Context, dec appport.ReviewDecision) (appport.ReviewDecisionResult, error) {
	return c.decideReview(ctx, daemon.MuxReviewDecideRequest{
		WorkspaceID:      dec.WorkspaceID,
		Path:             dec.Path,
		Action:           dec.Action,
		ExpectedRevision: dec.ExpectedRevision,
		ExpectedHash:     dec.ExpectedHash,
	})
}

func (c *RPCClient) ExpandReviewContext(ctx context.Context, req appport.ReviewContextRequest) (appport.ReviewHunkContext, error) {
	var resp daemon.MuxReviewContextResponse
	if err := c.control(ctx, daemon.ActionMuxReviewContext, daemon.MuxReviewContextRequest{
		WorkspaceID: req.WorkspaceID,
		Path:        req.Path,
		HunkIndex:   req.HunkIndex,
		Direction:   req.Direction,
		Lines:       req.Lines,
		Offset:      req.Offset,
	}, &resp); err != nil {
		return appport.ReviewHunkContext{}, mapRPCErr(err)
	}
	return appport.ReviewHunkContext{
		WorkspaceID:    resp.WorkspaceID,
		Path:           resp.Path,
		HunkIndex:      resp.HunkIndex,
		Direction:      resp.Direction,
		Above:          toReviewLines(resp.Above),
		Below:          toReviewLines(resp.Below),
		RemainingAbove: resp.RemainingAbove,
		RemainingBelow: resp.RemainingBelow,
	}, nil
}

func (c *RPCClient) DecideReviewHunk(ctx context.Context, dec appport.ReviewHunkDecision) (appport.ReviewDecisionResult, error) {
	return c.decideReview(ctx, daemon.MuxReviewDecideRequest{
		WorkspaceID:      dec.WorkspaceID,
		Path:             dec.Path,
		HunkIndex:        dec.HunkIndex,
		Action:           dec.Action,
		ExpectedRevision: dec.ExpectedRevision,
		ExpectedHash:     dec.ExpectedHash,
	})
}

func (c *RPCClient) decideReview(ctx context.Context, req daemon.MuxReviewDecideRequest) (appport.ReviewDecisionResult, error) {
	var resp daemon.MuxReviewDecideResponse
	err := c.control(ctx, daemon.ActionMuxReviewDecide, req, &resp)
	if err != nil {
		var ce *daemon.ControlError
		if errors.As(err, &ce) && ce != nil && len(ce.Payload) > 0 {
			var errResp daemon.MuxReviewDecideResponse
			if json.Unmarshal(ce.Payload, &errResp) == nil {
				path := errResp.Path
				if path == "" {
					path = req.Path
				}
				action := errResp.Action
				if action == "" {
					action = req.Action
				}
				msg := errResp.Message
				if msg == "" {
					msg = err.Error()
				}
				mappedErr := mapRPCErr(err)
				if errResp.Stale {
					mappedErr = appport.WrapError(appport.CodeStalePrecondition, msg, err)
				}
				return appport.ReviewDecisionResult{
					Applied: false,
					Path:    path,
					Action:  action,
					Message: msg,
				}, mappedErr
			}
		}
		return appport.ReviewDecisionResult{
			Applied: false,
			Path:    req.Path,
			Action:  req.Action,
			Message: err.Error(),
		}, mapRPCErr(err)
	}
	return appport.ReviewDecisionResult{
		Applied: resp.OK,
		Path:    resp.Path,
		Action:  resp.Action,
		Message: resp.Message,
	}, nil
}

func toVerificationSummary(v *daemon.MuxOrchestrationVerification) *appport.VerificationSummary {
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

func toRunActionResult(resp daemon.MuxOrchestrationResponse) appport.RunActionResult {
	return appport.RunActionResult{
		RunID:        resp.RunID,
		TaskID:       resp.TaskID,
		DispatchID:   resp.DispatchID,
		WorkerID:     resp.WorkerID,
		Output:       resp.Output,
		TreeHash:     resp.TreeHash,
		Verification: toVerificationSummary(resp.Verification),
	}
}

func decodeOrchErrPayload(err error) daemon.MuxOrchestrationResponse {
	var ce *daemon.ControlError
	var resp daemon.MuxOrchestrationResponse
	if errors.As(err, &ce) && ce != nil && len(ce.Payload) > 0 {
		_ = json.Unmarshal(ce.Payload, &resp)
	}
	return resp
}

func (c *RPCClient) ListRuns(ctx context.Context) ([]appport.RunSummary, error) {
	var resp daemon.MuxOrchestrationResponse
	if err := c.control(ctx, daemon.ActionOrchestrate, daemon.MuxOrchestrationRequest{Op: "run.list"}, &resp); err != nil {
		return nil, mapRPCErr(err)
	}
	out := make([]appport.RunSummary, 0, len(resp.Runs))
	for _, r := range resp.Runs {
		rs := appport.RunSummary{
			ID:           r.ID,
			Title:        r.Title,
			Status:       r.Status,
			Integration:  r.Integration,
			Conflict:     r.Conflict,
			Verification: toVerificationSummary(r.Verification),
		}
		for _, t := range r.Tasks {
			ts := appport.TaskSummary{
				ID:       t.ID,
				Title:    t.Title,
				Spec:     t.Spec,
				Status:   t.Status,
				Agent:    t.Agent,
				Worktree: t.Worktree,
				Reason:   t.Reason,
			}
			if n := len(t.Attempts); n > 0 {
				last := t.Attempts[n-1]
				ts.WorkerID = last.Worker
				ts.PaneUID = last.Pane
				if last.Result != nil {
					var ec *int
					if last.Result.ExitCode != nil {
						v := *last.Result.ExitCode
						ec = &v
					}
					ts.Result = &appport.TaskResultSummary{
						Status:         last.Result.Status,
						Summary:        last.Result.Summary,
						BaseCommit:     last.Result.BaseCommit,
						ChangedPaths:   append([]string(nil), last.Result.ChangedPaths...),
						TestCommand:    last.Result.TestCommand,
						ExitCode:       ec,
						Evidence:       append([]string(nil), last.Result.Evidence...),
						Artifacts:      append([]string(nil), last.Result.Artifacts...),
						Unresolved:     append([]string(nil), last.Result.Unresolved...),
						SelfReported:   last.Result.SelfReported,
						SystemVerified: toVerificationSummary(last.Result.SystemVerified),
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
	return out, nil
}

func (c *RPCClient) CreateRun(ctx context.Context, title string) (string, error) {
	var resp daemon.MuxOrchestrationResponse
	if err := c.control(ctx, daemon.ActionOrchestrate, daemon.MuxOrchestrationRequest{Op: "run.create", Title: title}, &resp); err != nil {
		return "", mapRPCErr(err)
	}
	return resp.RunID, nil
}

func (c *RPCClient) CreateTask(ctx context.Context, req appport.CreateTaskRequest) (appport.RunActionResult, error) {
	var resp daemon.MuxOrchestrationResponse
	if err := c.control(ctx, daemon.ActionOrchestrate, daemon.MuxOrchestrationRequest{
		Op:       "task.create",
		Run:      req.RunID,
		Title:    req.Title,
		Spec:     req.Spec,
		Agent:    req.Agent,
		Worktree: req.Worktree,
		Depends:  append([]string(nil), req.Depends...),
	}, &resp); err != nil {
		return appport.RunActionResult{}, mapRPCErr(err)
	}
	return toRunActionResult(resp), nil
}

func (c *RPCClient) StartWorker(ctx context.Context, req appport.StartWorkerRequest) (appport.RunActionResult, error) {
	var resp daemon.MuxOrchestrationResponse
	if err := c.control(ctx, daemon.ActionOrchestrate, daemon.MuxOrchestrationRequest{
		Op:       "worker.start",
		Run:      req.RunID,
		ID:       req.TaskID,
		Title:    req.Title,
		Spec:     req.Spec,
		Agent:    req.Agent,
		Worktree: req.Worktree,
	}, &resp); err != nil {
		return appport.RunActionResult{}, mapRPCErr(err)
	}
	return toRunActionResult(resp), nil
}

func (c *RPCClient) RunEvents(ctx context.Context, runID string, since int64) ([]appport.TaskEventSummary, error) {
	var resp daemon.MuxOrchestrationResponse
	if err := c.control(ctx, daemon.ActionOrchestrate, daemon.MuxOrchestrationRequest{
		Op:    "run.events",
		ID:    runID,
		Run:   runID,
		Since: since,
	}, &resp); err != nil {
		return nil, mapRPCErr(err)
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

func (c *RPCClient) DiffRun(ctx context.Context, runID string) (appport.RunActionResult, error) {
	var resp daemon.MuxOrchestrationResponse
	if err := c.control(ctx, daemon.ActionOrchestrate, daemon.MuxOrchestrationRequest{Op: "run.diff", ID: runID, Run: runID}, &resp); err != nil {
		return toRunActionResult(decodeOrchErrPayload(err)), mapRPCErr(err)
	}
	return toRunActionResult(resp), nil
}

func (c *RPCClient) IntegrateRun(ctx context.Context, runID, confirmedTreeHash string) (appport.RunActionResult, error) {
	var resp daemon.MuxOrchestrationResponse
	if err := c.control(ctx, daemon.ActionOrchestrate, daemon.MuxOrchestrationRequest{Op: "run.integrate", ID: runID, Run: runID, ConfirmedTreeHash: confirmedTreeHash}, &resp); err != nil {
		return toRunActionResult(decodeOrchErrPayload(err)), mapRPCErr(err)
	}
	return toRunActionResult(resp), nil
}

func (c *RPCClient) VerifyRun(ctx context.Context, req appport.VerifyRunRequest) (appport.RunActionResult, error) {
	var resp daemon.MuxOrchestrationResponse
	if err := c.control(ctx, daemon.ActionOrchestrate, daemon.MuxOrchestrationRequest{
		Op:                "run.verify",
		ID:                req.RunID,
		Run:               req.RunID,
		TestCommand:       req.TestCommand,
		Confirmed:         req.Confirmed,
		ConfirmedTreeHash: req.ConfirmedTreeHash,
	}, &resp); err != nil {
		return toRunActionResult(decodeOrchErrPayload(err)), mapRPCErr(err)
	}
	return toRunActionResult(resp), nil
}

func (c *RPCClient) ResolveGate(ctx context.Context, gateID, choice string) error {
	return mapRPCErr(c.control(ctx, daemon.ActionOrchestrate, daemon.MuxOrchestrationRequest{Op: "gate.resolve", ID: gateID, Choice: choice}, nil))
}

func (c *RPCClient) StopWorker(ctx context.Context, workerID string) error {
	return mapRPCErr(c.control(ctx, daemon.ActionOrchestrate, daemon.MuxOrchestrationRequest{Op: "worker.stop", ID: workerID}, nil))
}

func (c *RPCClient) RetryTask(ctx context.Context, runID, taskID, agent string) error {
	return mapRPCErr(c.control(ctx, daemon.ActionOrchestrate, daemon.MuxOrchestrationRequest{Op: "task.retry", Run: runID, ID: taskID, Agent: agent}, nil))
}
