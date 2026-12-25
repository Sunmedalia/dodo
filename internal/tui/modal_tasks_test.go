package tui

import (
	"strings"
	"testing"

	o "dodo/internal/orchestration"
)

func TestTaskDecisionModal(t *testing.T) {
	for _, width := range []int{60, 140} {
		a, screen, _, _ := newTestApp(t, width, 24)
		a.modalCtrl.openCommandPalette()
		found := false
		for _, item := range a.modal.Items {
			if item.Label == "Tasks" {
				found = true
			}
		}
		if !found {
			t.Fatal("Tasks missing from palette")
		}
		a.modalCtrl.taskActions(&o.Run{ID: "test"}, &o.Task{ID: "api", Title: "API decision", Status: "blocked", Gates: []*o.Gate{{Question: "Which version?", Options: []string{"v1", "v2"}}}})
		a.Draw()
		if !strings.Contains(screenText(screen), "API decision") || len(a.modal.Items) != 3 {
			t.Fatal(screenText(screen))
		}
		a.modalCtrl.runActions(&o.Run{
			ID:          "run_1",
			Title:       "Release check",
			Status:      "running",
			Integration: "/tmp/int-1",
			Verification: &o.VerificationRecord{
				Command:      "go test ./...",
				ExitCode:     1,
				Passed:       false,
				WhitespaceOK: true,
				Stale:        true,
				StaleReason:  "worktree edited",
				Output:       "FAIL pkg",
			},
		})
		a.Draw()
		txt := screenText(screen)
		if !strings.Contains(txt, "Verify Integration with Project Tests") || !strings.Contains(txt, "STALE") {
			t.Fatalf("expected run verification actions and STALE badge:\n%s", txt)
		}
	}
}
