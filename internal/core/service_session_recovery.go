package core

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"dodo/internal/config"
	"dodo/internal/core/session"
)

// LastSaveStatus returns the timestamp and error string (empty on success) of
// the most recent Save attempt.
func (s *SessionService) LastSaveStatus() (time.Time, string) {
	if s == nil {
		return time.Time{}, ""
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.lastSaveAt, s.lastSaveErr
}

// LastRestoreReport returns a snapshot copy of the most recent RestoreReport.
func (s *SessionService) LastRestoreReport() *RestoreReport {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.lastRestore == nil {
		return nil
	}
	cp := *s.lastRestore
	cp.Items = append([]RestoreReportItem(nil), s.lastRestore.Items...)
	return &cp
}

// LastDisposalOptions returns a copy of the active snapshot disposal options.
func (s *SessionService) LastDisposalOptions() []string {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]string(nil), s.lastDisposals...)
}

// LastRestoreState returns a snapshot copy of the latest restore report,
// disposal options, auto-save pause state, and snapshot error classification.
func (s *SessionService) LastRestoreState() (report *RestoreReport, disposals []string, pauseAutoSave bool, errKind string) {
	if s == nil {
		return nil, nil, false, ""
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.lastRestore != nil {
		cp := *s.lastRestore
		cp.Items = append([]RestoreReportItem(nil), s.lastRestore.Items...)
		report = &cp
	}
	return report, append([]string(nil), s.lastDisposals...), s.pauseAutoSave, s.lastErrKind
}

func (s *SessionService) setLastRestoreReport(r *RestoreReport, disposals []string) {
	s.setLastRestoreState(r, disposals, len(disposals) > 0, "")
}

func (s *SessionService) setLastRestoreState(r *RestoreReport, disposals []string, pauseAutoSave bool, errKind string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	if r != nil {
		cp := *r
		cp.Items = append([]RestoreReportItem(nil), r.Items...)
		s.lastRestore = &cp
	} else {
		s.lastRestore = nil
	}
	s.lastDisposals = append([]string(nil), disposals...)
	s.pauseAutoSave = pauseAutoSave
	s.lastErrKind = errKind
	s.restoreGen++
	s.mu.Unlock()
	if pauseAutoSave {
		if n, ok := s.wb.(sessionPausedNotifier); ok {
			n.NotifySessionPaused()
		}
	}
}

func (s *SessionService) currentRestoreGen() uint64 {
	if s == nil {
		return 0
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.restoreGen
}

// beginAsyncRestoreRun resets restore state before spawning async file/agent
// restore tasks so concurrent recordAsyncRestoreItem calls accumulate cleanly
// without being clobbered when RestoreWithOptions returns.
func (s *SessionService) beginAsyncRestoreRun() uint64 {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	s.restoreGen++
	gen := s.restoreGen
	s.lastRestore = &RestoreReport{}
	s.lastDisposals = nil
	s.pauseAutoSave = false
	s.lastErrKind = ""
	s.mu.Unlock()
	return gen
}

// mergeSyncRestoreReport merges synchronous restore items into s.lastRestore
// while preserving any asynchronous items already recorded concurrently.
func (s *SessionService) mergeSyncRestoreReport(syncReport *RestoreReport) RestoreReport {
	if s == nil {
		if syncReport == nil {
			return RestoreReport{}
		}
		return *syncReport
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var merged RestoreReport
	if syncReport != nil {
		merged.MigratedFrom = syncReport.MigratedFrom
		merged.MigrationBackup = syncReport.MigrationBackup
	}
	seen := make(map[string]bool)
	addUnique := func(it RestoreReportItem) {
		key := it.Category + "\x00" + it.ID + "\x00" + it.FilePath + "\x00" + it.SessionID
		if seen[key] {
			return
		}
		seen[key] = true
		merged.Add(it)
	}
	if syncReport != nil {
		for _, it := range syncReport.Items {
			addUnique(it)
		}
	}
	if s.lastRestore != nil {
		for _, it := range s.lastRestore.Items {
			addUnique(it)
		}
	}
	cp := merged
	cp.Items = append([]RestoreReportItem(nil), merged.Items...)
	s.lastRestore = &cp
	s.lastDisposals = nil
	s.pauseAutoSave = false
	s.lastErrKind = ""
	return merged
}

func (s *SessionService) recordAsyncRestoreItem(gen uint64, item RestoreReportItem) {
	if s == nil {
		return
	}
	s.mu.Lock()
	if gen != 0 && s.restoreGen != gen {
		s.mu.Unlock()
		return
	}
	if s.lastRestore == nil {
		s.lastRestore = &RestoreReport{}
	}
	s.lastRestore.Add(item)
	s.mu.Unlock()
}

// RetryFailedRestore re-attempts retryable failed items from the most recent
// RestoreReport and updates stored restore state.
func (s *SessionService) RetryFailedRestore(ctx context.Context) (RestoreReport, error) {
	if s == nil || s.wb == nil {
		return RestoreReport{}, fmt.Errorf("session workbench unavailable")
	}
	s.mu.RLock()
	gen := s.restoreGen
	if s.lastRestore == nil {
		s.mu.RUnlock()
		return RestoreReport{}, nil
	}
	report := *s.lastRestore
	report.Items = slices.Clone(report.Items)
	s.mu.RUnlock()

	updated := s.wb.RetryFailedRestoreItems(ctx, &report)
	s.mu.Lock()
	defer s.mu.Unlock()
	// Async restores append results. A different generation or a changed
	// prefix means a new restore or another retry has superseded this one.
	n := len(report.Items)
	if s.restoreGen != gen || s.lastRestore == nil || len(s.lastRestore.Items) < n ||
		!slices.Equal(report.Items, s.lastRestore.Items[:n]) {
		return RestoreReport{}, errors.New("restore report changed during retry")
	}
	for _, item := range s.lastRestore.Items[n:] {
		updated.Add(item)
	}
	cp := updated
	cp.Items = append([]RestoreReportItem(nil), updated.Items...)
	s.lastRestore = &cp
	return updated, nil
}

// Dispose executes a user-confirmed snapshot disposal action when startup or
// manual restore paused auto-save to protect an incompatible/unrestored snapshot.
func (s *SessionService) Dispose(action string) (backupPath string, pauseAutoSave bool, err error) {
	if s == nil {
		return "", false, fmt.Errorf("session service unavailable")
	}
	act := strings.ToLower(strings.TrimSpace(action))
	switch act {
	case "keep":
		s.mu.Lock()
		s.pauseAutoSave = true
		s.restoreGen++
		s.mu.Unlock()
		if n, ok := s.wb.(sessionPausedNotifier); ok {
			n.NotifySessionPaused()
		}
		return "", true, nil
	case "resume_autosave", "resume-autosave":
		s.mu.Lock()
		s.pauseAutoSave = false
		s.lastDisposals = nil
		s.lastErrKind = ""
		s.restoreGen++
		s.mu.Unlock()
		if n, ok := s.wb.(sessionResumedNotifier); ok {
			n.NotifySessionResumed()
		}
		return "", false, nil
	case "backup_and_clear", "backup-and-clear":
		s.saveMu.Lock()
		snapPath := s.Path()
		var bp string
		if snapPath != "" {
			if b, bErr := s.Repo().BackupCorrupt(snapPath, s.clock.Now()); bErr == nil {
				bp = b
			} else if !os.IsNotExist(bErr) {
				s.saveMu.Unlock()
				return "", true, fmt.Errorf("backup snapshot before clear: %w", bErr)
			}
			if rmErr := s.Repo().Remove(snapPath); rmErr != nil && !os.IsNotExist(rmErr) {
				s.saveMu.Unlock()
				return bp, true, fmt.Errorf("remove snapshot after backup: %w", rmErr)
			}
		}
		s.saveMu.Unlock()
		s.mu.Lock()
		s.pauseAutoSave = false
		s.lastDisposals = nil
		s.lastErrKind = ""
		s.restoreGen++
		s.mu.Unlock()
		if n, ok := s.wb.(sessionResumedNotifier); ok {
			n.NotifySessionResumed()
		}
		return bp, false, nil
	default:
		return "", true, fmt.Errorf("invalid disposal action %q (expected keep|resume_autosave|backup_and_clear)", action)
	}
}

func classifySnapshotLoadError(loadErr error, snapPath string, repo session.Repository, now time.Time) (errKind string, disposals []string, toast string) {
	switch {
	case errors.Is(loadErr, session.ErrFutureSnapshotVersion):
		return "future_version", []string{
			"Keep future-version snapshot intact (auto-save paused)",
			"Upgrade Dodo to restore this snapshot",
			"Start fresh with --no-session",
		}, fmt.Sprintf("Snapshot requires a newer Dodo version: %v (auto-save paused; original preserved)", loadErr)
	case errors.Is(loadErr, session.ErrUnsupportedSnapshotLayout):
		return "unsupported_layout", []string{
			"Keep snapshot intact (auto-save paused)",
			"Inspect or repair layout in " + snapPath,
			"Start fresh with --no-session",
		}, fmt.Sprintf("Unsupported snapshot layout: %v (auto-save paused; original preserved)", loadErr)
	case !errors.Is(loadErr, session.ErrInvalidSnapshot):
		return "unreadable", []string{
			"Keep snapshot intact (auto-save paused)",
			"Check file permissions on " + snapPath,
			"Start fresh with --no-session",
		}, fmt.Sprintf("Cannot read session snapshot: %v (auto-save paused)", loadErr)
	default:
		if repo != nil {
			if backupPath, renErr := repo.BackupCorrupt(snapPath, now); renErr == nil {
				return "corrupt", nil, fmt.Sprintf("Corrupt session snapshot backed up to %s", filepath.Base(backupPath))
			} else {
				return "corrupt", []string{
					"Keep corrupt snapshot intact (auto-save paused)",
					"Inspect or remove " + snapPath,
					"Start fresh with --no-session",
				}, fmt.Sprintf("Cannot back up corrupt session snapshot: %v (auto-save paused)", renErr)
			}
		}
		return "corrupt", []string{
			"Keep corrupt snapshot intact (auto-save paused)",
			"Inspect or remove " + snapPath,
			"Start fresh with --no-session",
		}, fmt.Sprintf("Corrupt session snapshot: %v (auto-save paused)", loadErr)
	}
}

// RestoreStartup executes startup snapshot loading, historical migration with
// pre-migration backup, corrupt-file backup, future/unsupported protection with
// disposal options, prompt-mode protection, and optional native agent resume.
func (s *SessionService) RestoreStartup(ctx context.Context, cfg config.Config, opts StartupRestoreOptions) StartupRestoreResult {
	var out StartupRestoreResult
	if s == nil || s.wb == nil {
		return out
	}
	if !opts.NoSession && (opts.ForceRestore || cfg.SessionRestore != "off") {
		snapPath := s.Path()
		repo := s.Repo()
		mode := cfg.SessionRestore
		if opts.ForceRestore {
			mode = "auto"
		}
		if snap, meta, loadErr := session.LoadWithMigrationWithOptions(repo, snapPath, s.clock.Now(), session.LoadWithMigrationOptions{
			SkipBackup: mode == "prompt",
		}); loadErr == nil {
			switch mode {
			case "prompt":
				out.PauseAutoSave = true
				out.Report.MigratedFrom = meta.MigratedFrom
				out.Report.MigrationBackup = meta.MigrationBackup
				out.DisposalOptions = []string{
					"Restore saved snapshot",
					"Keep snapshot intact (auto-save paused)",
					"Resume auto-save (overwrite saved snapshot on next save)",
				}
				s.setLastRestoreState(&out.Report, out.DisposalOptions, true, "prompt")
				out.StartupToast = "Saved session available — Ctrl+K -> Restore Last Snapshot (auto-save paused)"
			default: // "auto"
				s.beginAsyncRestoreRun()
				if res, restErr := s.RestoreWithOptions(ctx, snap, RestoreOptions{
					AsyncAgents: true,
					AsyncViews:  !opts.Headless,
				}); restErr == nil {
					res.Report.MigratedFrom = meta.MigratedFrom
					res.Report.MigrationBackup = meta.MigrationBackup
					out.Report = s.mergeSyncRestoreReport(&res.Report)
					out.SidebarOpen = res.SidebarOpen
					out.SidebarWidth = res.SidebarWidth
					out.StartupToast = fmt.Sprintf("Restored session (%d workspace(s), %d tab(s), %d pane(s))", res.Workspaces, res.Tabs, res.Panes)
					if meta.MigratedFrom > 0 && meta.MigrationBackup != "" {
						out.StartupToast += fmt.Sprintf(" · upgraded v%d (backup: %s)", meta.MigratedFrom, filepath.Base(meta.MigrationBackup))
					}
					if len(res.Warnings) > 0 {
						out.StartupToast += " · " + res.Warnings[0]
					}
				} else {
					out.PauseAutoSave = true
					out.DisposalOptions = []string{
						"Keep snapshot intact (auto-save paused)",
						"Retry restore after fixing missing workspace/layout",
						"Start fresh with --no-session",
					}
					s.setLastRestoreState(&out.Report, out.DisposalOptions, true, "restore_failed")
					out.StartupToast = fmt.Sprintf("Session restore failed: %v (auto-save paused)", restErr)
				}
			}
		} else if !os.IsNotExist(loadErr) {
			errKind, disposals, toast := classifySnapshotLoadError(loadErr, snapPath, repo, s.clock.Now())
			out.StartupToast = toast
			if len(disposals) > 0 {
				out.PauseAutoSave = true
				out.DisposalOptions = disposals
				s.setLastRestoreState(&out.Report, out.DisposalOptions, true, errKind)
			}
		}
	}

	if msg := s.ApplyStartupResume(opts.ResumeID); msg != "" {
		if out.StartupToast != "" {
			out.StartupToast += " · " + msg
		} else {
			out.StartupToast = msg
		}
	}
	return out
}

// ApplyStartupResume resumes a saved native agent session by ID or "latest".
func (s *SessionService) ApplyStartupResume(resumeID string) string {
	if s == nil || s.wb == nil {
		return ""
	}
	return s.wb.ResumePrimaryAgent(resumeID)
}
