package tui

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"dodo/internal/core"
)

func shouldPromptStartupRestoreModal(report *core.RestoreReport, disposals []string) bool {
	if len(disposals) > 0 {
		return true
	}
	if report != nil && (report.Failed > 0 || report.NeedsVerifyWorkers > 0) {
		return true
	}
	return false
}

func (c *modalController) openCurrentRestoreReportModal() {
	a := c.a
	sp := a.sessionPort()
	if sp == nil {
		a.Toast("Session service unavailable")
		return
	}
	report, disposals, paused, errKind := sp.LastRestoreState()
	summary := ""
	if paused && errKind != "" {
		summary = fmt.Sprintf("Auto-save is paused (%s) to protect the saved snapshot.", errKind)
	}
	c.openRestoreReportModal(report, disposals, summary)
}

func (c *modalController) openRestoreReportModal(report *core.RestoreReport, disposals []string, headline string) {
	a := c.a
	sp := a.sessionPort()
	var body []string
	if strings.TrimSpace(headline) != "" {
		body = append(body, strings.TrimSpace(headline))
	}
	hasRetryable := false
	hasNeedsVerify := false
	if report != nil {
		body = append(body, fmt.Sprintf(
			"Summary: %d succeeded · %d skipped · %d failed · %d worker(s) need verification",
			report.Succeeded, report.Skipped, report.Failed, report.NeedsVerifyWorkers,
		))
		if report.MigratedFrom > 0 {
			mig := fmt.Sprintf("Migrated snapshot from v%d", report.MigratedFrom)
			if report.MigrationBackup != "" {
				mig += " (backup: " + filepath.Base(report.MigrationBackup) + ")"
			}
			body = append(body, mig)
		}
		if report.NeedsVerifyWorkers > 0 {
			hasNeedsVerify = true
		}
		for _, it := range report.Items {
			if it.Status == "failed" && it.Retryable {
				hasRetryable = true
			}
			line := fmt.Sprintf("[%s/%s] %s", it.Category, it.Status, it.Label)
			if it.Detail != "" {
				line += " — " + it.Detail
			}
			body = append(body, line)
		}
	}
	if len(disposals) > 0 {
		body = append(body, "", "Snapshot disposal guidance:")
		for i, opt := range disposals {
			body = append(body, fmt.Sprintf("  %d. %s", i+1, opt))
		}
	}
	if len(body) == 0 {
		body = []string{"No restore report recorded in this session yet."}
	}

	var items []ModalItem
	if hasRetryable && sp != nil {
		items = append(items, ModalItem{
			Label:     "Retry Failed Restore Items",
			Detail:    "Re-attempt failed file previews and agent session resumes",
			Badge:     "retry",
			BadgeTone: toneWarning,
			Action: func() {
				clientID := a.activeClientID
				a.spawnBG(func(ctx context.Context) {
					callCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
					defer cancel()
					updated, err := sp.RetryFailedRestore(callCtx)
					a.Post(func() {
						c.runForModalClient(clientID, func() {
							if err != nil {
								a.Toast("Retry restore failed: " + err.Error())
								return
							}
							msg := fmt.Sprintf("Retried restore items: %d succeeded, %d failed", updated.Succeeded, updated.Failed)
							a.Toast(msg)
							c.openRestoreReportModal(&updated, sp.LastDisposalOptions(), msg)
						})
					})
				})
			},
		})
	}
	if hasNeedsVerify {
		items = append(items, ModalItem{
			Label:     "Inspect & Verify Restored Workers",
			Detail:    "Open Tasks modal to verify, retry, or cancel restored workers",
			Badge:     "tasks",
			BadgeTone: toneInfo,
			Action: func() {
				c.openTasks()
			},
		})
	}
	if len(disposals) > 0 && sp != nil {
		items = append(items,
			ModalItem{
				Label:     "Restore Saved Snapshot Now",
				Detail:    "Attempt to load and restore the saved workbench snapshot",
				Badge:     "restore",
				BadgeTone: toneAccent,
				Action: func() {
					a.restoreSessionSnapshotNow()
				},
			},
			ModalItem{
				Label:     "Keep Snapshot Intact (Auto-Save Paused)",
				Detail:    "Continue working without overwriting the existing snapshot file",
				Badge:     "keep",
				BadgeTone: toneMuted,
				Action: func() {
					_, _, err := sp.Dispose("keep")
					if err != nil {
						a.Toast(err.Error())
						return
					}
					a.Toast("Keeping saved snapshot intact (auto-save remains paused)")
				},
			},
			ModalItem{
				Label:     "Backup & Clear Snapshot, Resume Auto-Save",
				Detail:    "Save a timestamped backup copy first, then clear and resume auto-save",
				Badge:     "backup",
				BadgeTone: toneWarning,
				Action: func() {
					bp, _, err := sp.Dispose("backup_and_clear")
					if err != nil {
						a.Toast("Backup & clear failed: " + err.Error())
						return
					}
					a.resumeSessionAutoSave()
					if bp != "" {
						a.Toast("Backed up snapshot to " + filepath.Base(bp) + " and resumed auto-save")
					} else {
						a.Toast("Cleared snapshot and resumed auto-save")
					}
				},
			},
			ModalItem{
				Label:     "Resume Auto-Save (Overwrite on Next Save)",
				Detail:    "Unpause session auto-save for the current workbench",
				Badge:     "resume",
				BadgeTone: toneDanger,
				Action: func() {
					_, _, err := sp.Dispose("resume_autosave")
					if err != nil {
						a.Toast(err.Error())
						return
					}
					a.resumeSessionAutoSave()
					a.Toast("Session auto-save resumed")
				},
			},
		)
	}
	items = append(items, ModalItem{
		Label:  "Close",
		Detail: "Dismiss restore report",
		Action: func() {},
	})

	c.openModal(&Modal{
		Title:          "Session Restore & Snapshot Status",
		Hint:           "↑/↓ select action · PgUp/PgDn scroll details · Enter run · Esc close",
		BodyLines:      body,
		ScrollableBody: true,
		Wide:           true,
		Items:          items,
	})
}
