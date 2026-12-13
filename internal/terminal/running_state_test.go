package terminal

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/vt"
)

func TestOSC133PromptClearsStaleOSC9Progress(t *testing.T) {
	s := &Session{
		VT:     vt.NewEmulator(80, 24),
		Width:  80,
		Height: 24,
	}
	s.registerHandlers()
	// Simulate Claude Code setting indeterminate OSC 9;4;3 progress.
	s.Feed([]byte("\x1b]9;4;3\x07"))
	if got := s.ProgressState().State; got != ProgressIndeterminate {
		t.Fatalf("expected ProgressIndeterminate, got %v", got)
	}
	// Returning to shell prompt via OSC 133;A must clear stale progress.
	s.Feed([]byte("\x1b]133;A\x07"))
	if got := s.ProgressState().State; got != ProgressHidden {
		t.Fatalf("expected OSC 133;A to clear stale progress, got %v", got)
	}
	// Same for OSC 133;D command finished.
	s.Feed([]byte("\x1b]9;4;3\x07"))
	s.Feed([]byte("\x1b]133;D;130\x07"))
	if got := s.ProgressState().State; got != ProgressHidden {
		t.Fatalf("expected OSC 133;D to clear stale progress, got %v", got)
	}
	if s.IsCommandRunning() {
		t.Fatal("expected IsCommandRunning=false after OSC 133;D")
	}
}

func TestBashShellIntegrationWrapsPromptCommand(t *testing.T) {
	script, err := ShellInitScript("bash")
	if err != nil {
		t.Fatalf("ShellInitScript(bash): %v", err)
	}
	if !strings.Contains(script, `PROMPT_COMMAND=$'__dodo_precmd_start\n'"${PROMPT_COMMAND}"$'\n__dodo_precmd_end'`) || !strings.Contains(script, `return "$ec"`) {
		t.Fatalf("expected bash integration to newline-bracket existing PROMPT_COMMAND and preserve exit code:\n%s", script)
	}
}
