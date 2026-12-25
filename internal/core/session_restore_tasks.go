package core

import (
	"context"
	"fmt"
	"os"

	o "dodo/internal/orchestration"
)

type agentRestoreTask struct {
	ag         *AgentController
	agentID    string
	sessionID  string
	providerID string
	model      string
	mode       string
	wsRoot     string
	wsID       int
	paneID     int
}

type fileOpenTask struct {
	fc     *FilesController
	path   string
	wsID   int
	paneID int
}

func (w managerSessionWorkbench) runRestorePostTasks(
	ctx context.Context,
	createdWS []*Workspace,
	fileTasks []fileOpenTask,
	agentTasks []agentRestoreTask,
	opts RestoreOptions,
	res *WorkbenchRestoreResult,
) {
	m := w.m
	// Reserve generations before returning so a late restore cannot supersede
	// a file the user opens immediately after attaching.
	var restoreGen uint64
	if m.sessionSvc != nil {
		restoreGen = m.sessionSvc.CurrentRestoreGen()
	}
	for _, fo := range fileTasks {
		if opts.AsyncViews {
			gen := fo.fc.NextOpenGen()
			fo := fo
			m.spawnBG(func(ctx context.Context) {
				err := fo.fc.OpenFileWithGen(ctx, fo.path, gen)
				if m.sessionSvc != nil {
					item := RestoreReportItem{
						Category:    "layout",
						ID:          fmt.Sprintf("file-%d-%s", fo.paneID, fo.path),
						Label:       fo.path,
						Status:      "succeeded",
						WorkspaceID: fo.wsID,
						PaneID:      fo.paneID,
						FilePath:    fo.path,
					}
					if err != nil {
						item.Status = "failed"
						item.Detail = err.Error()
						item.Retryable = true
					}
					m.sessionSvc.RecordAsyncRestoreItem(restoreGen, item)
				}
				if ctx.Err() == nil {
					m.emitChange()
				}
			})
		} else {
			if err := fo.fc.OpenFile(ctx, fo.path); err != nil {
				res.Warnings = append(res.Warnings, fmt.Sprintf("open file %s: %v", fo.path, err))
				res.Report.Add(RestoreReportItem{
					Category:    "layout",
					ID:          fmt.Sprintf("file-%d-%s", fo.paneID, fo.path),
					Label:       fo.path,
					Status:      "failed",
					Detail:      err.Error(),
					Retryable:   true,
					WorkspaceID: fo.wsID,
					PaneID:      fo.paneID,
					FilePath:    fo.path,
				})
			} else {
				res.Report.Add(RestoreReportItem{
					Category:    "layout",
					ID:          fmt.Sprintf("file-%d-%s", fo.paneID, fo.path),
					Label:       fo.path,
					Status:      "succeeded",
					WorkspaceID: fo.wsID,
					PaneID:      fo.paneID,
					FilePath:    fo.path,
				})
			}
		}
	}

	runSlowTasks := func(taskCtx context.Context, recordRes bool) {
		for _, ws := range createdWS {
			if m.termDrain.Closed() {
				return
			}
			if st, err := m.backend.GitReadStatus(taskCtx, ws.Root); err == nil && st.Branch != "" {
				m.SetWorkspaceBranch(ws.ID, st.Branch)
			}
		}
		for _, at := range agentTasks {
			if m.termDrain.Closed() {
				return
			}
			if at.agentID != "" && at.agentID != at.ag.Snapshot().AgentID {
				if err := at.ag.SwitchAgent(at.agentID); err != nil && recordRes {
					res.Warnings = append(res.Warnings, fmt.Sprintf("agent switch %q: %v", at.agentID, err))
				}
			}
			if at.mode != "" {
				_ = at.ag.SetMode(at.mode)
			}
			if at.providerID != "" && at.model != "" && at.ag.Snapshot().IsNative {
				_ = at.ag.SetNativeProviderModel(at.providerID, at.model)
			}
			if at.sessionID != "" {
				if at.ag.BackendCapabilities().SupportsResume {
					exists, existErr := at.ag.SessionExists(at.sessionID)
					if existErr != nil {
						item := RestoreReportItem{
							Category:    "session",
							ID:          fmt.Sprintf("session-%d", at.paneID),
							Label:       at.sessionID,
							Status:      "failed",
							Detail:      existErr.Error(),
							Retryable:   true,
							WorkspaceID: at.wsID,
							PaneID:      at.paneID,
							SessionID:   at.sessionID,
						}
						if recordRes {
							res.Warnings = append(res.Warnings, fmt.Sprintf("check agent session %s: %v", at.sessionID, existErr))
							res.Report.Add(item)
						} else if m.sessionSvc != nil {
							m.sessionSvc.RecordAsyncRestoreItem(restoreGen, item)
						}
						continue
					}
					if !exists {
						item := RestoreReportItem{
							Category:    "session",
							ID:          fmt.Sprintf("session-%d", at.paneID),
							Label:       at.sessionID,
							Status:      "skipped",
							Detail:      "saved agent session no longer exists in storage",
							WorkspaceID: at.wsID,
							PaneID:      at.paneID,
							SessionID:   at.sessionID,
						}
						if recordRes {
							res.Warnings = append(res.Warnings, fmt.Sprintf("agent session %s no longer exists in storage", at.sessionID))
							res.Report.Add(item)
						} else if m.sessionSvc != nil {
							m.sessionSvc.RecordAsyncRestoreItem(restoreGen, item)
						}
						continue
					}
				}
				if err := at.ag.ResumeSession(at.sessionID); err != nil {
					item := RestoreReportItem{
						Category:    "session",
						ID:          fmt.Sprintf("session-%d", at.paneID),
						Label:       at.sessionID,
						Status:      "failed",
						Detail:      err.Error(),
						Retryable:   true,
						WorkspaceID: at.wsID,
						PaneID:      at.paneID,
						SessionID:   at.sessionID,
					}
					if recordRes {
						res.Warnings = append(res.Warnings, fmt.Sprintf("resume agent session %s: %v", at.sessionID, err))
						res.Report.Add(item)
					} else if m.sessionSvc != nil {
						m.sessionSvc.RecordAsyncRestoreItem(restoreGen, item)
					}
				} else {
					item := RestoreReportItem{
						Category:    "session",
						ID:          fmt.Sprintf("session-%d", at.paneID),
						Label:       at.sessionID,
						Status:      "succeeded",
						WorkspaceID: at.wsID,
						PaneID:      at.paneID,
						SessionID:   at.sessionID,
					}
					if recordRes {
						res.ResumedAgent++
						res.Report.Add(item)
					} else if m.sessionSvc != nil {
						m.sessionSvc.RecordAsyncRestoreItem(restoreGen, item)
					}
				}
			}
		}
		if !recordRes {
			m.emitChange()
		}
	}

	if opts.AsyncAgents {
		m.spawnBG(func(ctx context.Context) { runSlowTasks(ctx, false) })
	} else {
		runSlowTasks(ctx, true)
	}
}

func (w managerSessionWorkbench) recordRestoredWorkerVerification(ctx context.Context, report *RestoreReport) {
	m := w.m
	if m == nil || report == nil {
		return
	}
	orch := m.Orchestration()
	orch.state.mu.Lock()
	eng := orch.state.engine
	orch.state.mu.Unlock()
	var out o.Response
	var err error
	if eng != nil {
		out, err = eng.Do(ctx, o.Request{Op: "run.active"})
	} else if path := orch.orchestrationPath(); path != "" {
		if _, statErr := os.Stat(path); statErr == nil {
			if st, openErr := o.OpenReadOnly(path); openErr == nil {
				defer st.Close()
				out, err = st.Do(ctx, o.Request{Op: "run.active"})
			} else {
				return
			}
		} else {
			return
		}
	} else {
		return
	}
	if err != nil {
		return
	}
	for _, r := range out.Runs {
		for _, t := range r.Tasks {
			d := t.Current()
			if d == nil {
				continue
			}
			if d.Status == "unknown" || d.Status == "running" || d.Status == "dispatching" {
				report.Add(RestoreReportItem{
					Category: "worker",
					ID:       d.ID,
					Label:    fmt.Sprintf("%s/%s (%s)", r.ID, t.ID, d.Agent),
					Status:   "needs_verify",
					Detail:   "verify external worker status before retrying or cancelling",
				})
			}
		}
	}
}

// RetryFailedRestoreItems re-attempts every retryable failed item in report
// (such as reopened file previews or agent session resumes) and returns an
// updated RestoreReport.
func (w managerSessionWorkbench) RetryFailedRestoreItems(ctx context.Context, report *RestoreReport) RestoreReport {
	m := w.m
	var updated RestoreReport
	if report == nil {
		return updated
	}
	updated.MigratedFrom = report.MigratedFrom
	updated.MigrationBackup = report.MigrationBackup
	for _, item := range report.Items {
		if item.Status != "failed" || !item.Retryable {
			updated.Add(item)
			continue
		}
		var err error
		wsByIDLocked := func(wsID int) *Workspace {
			for _, ws := range m.workspaces {
				if ws.ID == wsID {
					return ws
				}
			}
			return nil
		}
		switch {
		case item.Category == "layout" && item.FilePath != "":
			m.mu.RLock()
			var fc *FilesController
			if ws := wsByIDLocked(item.WorkspaceID); ws != nil {
				if p := ws.Panes[item.PaneID]; p != nil && p.Files != nil {
					fc = p.Files
				} else {
					fc = ws.Files
				}
			}
			m.mu.RUnlock()
			if fc == nil {
				err = fmt.Errorf("files controller unavailable for pane %d", item.PaneID)
			} else {
				err = fc.OpenFile(ctx, item.FilePath)
			}
		case item.Category == "session" && item.SessionID != "":
			m.mu.RLock()
			var ag *AgentController
			if ws := wsByIDLocked(item.WorkspaceID); ws != nil {
				if p := ws.Panes[item.PaneID]; p != nil {
					ag = p.Agent
				}
			}
			m.mu.RUnlock()
			if ag == nil {
				err = fmt.Errorf("agent pane %d unavailable", item.PaneID)
			} else {
				err = ag.ResumeSession(item.SessionID)
			}
		default:
			updated.Add(item)
			continue
		}
		next := item
		if err != nil {
			next.Status = "failed"
			next.Detail = err.Error()
		} else {
			next.Status = "succeeded"
			next.Detail = "retried successfully"
			next.Retryable = false
		}
		updated.Add(next)
	}
	m.emitChange()
	return updated
}
