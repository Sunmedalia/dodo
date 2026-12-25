package tui

import (
	"strings"
	"testing"
)

func TestDiagnosticsModalRendersRedactedSummary(t *testing.T) {
	a, screen, _, _ := newTestApp(t, 120, 32)
	a.modalCtrl.openDiagnosticsModal()
	a.Draw()
	txt := screenText(screen)
	if !strings.Contains(txt, "Workbench Diagnostics (Redacted)") {
		t.Fatalf("missing diagnostics modal title:\n%s", txt)
	}
	if !strings.Contains(txt, "Refresh Diagnostics") {
		t.Fatalf("missing refresh action:\n%s", txt)
	}
}
