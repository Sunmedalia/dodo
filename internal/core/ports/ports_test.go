package ports

import (
	"context"
	"os"
	"runtime"
	"strings"
	"testing"

	"dodo/internal/daemon"
)

// Compile-time port conformance assertions.
var (
	_ Clock            = RealClock{}
	_ CommandRunner    = ExecCommandRunner{}
	_ ProcessInspector = OSProcessInspector{}
	_ ControlServer    = (*daemon.Server)(nil)
)

func TestRealClockAndOSProcessInspector(t *testing.T) {
	t.Parallel()
	if (RealClock{}).Now().IsZero() {
		t.Fatal("RealClock returned zero time")
	}
	insp := OSProcessInspector{}
	if !insp.Alive(os.Getpid()) {
		t.Fatal("OSProcessInspector reported current PID as dead")
	}
	if insp.Alive(-1) {
		t.Fatal("OSProcessInspector reported invalid PID -1 as alive")
	}
}

func TestExecCommandRunner(t *testing.T) {
	t.Parallel()
	runner := ExecCommandRunner{}
	bin := "echo"
	if runtime.GOOS == "windows" {
		bin = "cmd"
	}
	if _, err := runner.LookPath(bin); err != nil {
		t.Fatalf("LookPath(%q): %v", bin, err)
	}
	var out []byte
	var err error
	if runtime.GOOS == "windows" {
		out, err = runner.Output(context.Background(), t.TempDir(), "cmd", "/c", "echo ok")
	} else {
		out, err = runner.Output(context.Background(), t.TempDir(), "echo", "ok")
	}
	if err != nil {
		t.Fatalf("Output: %v", err)
	}
	if got := strings.TrimSpace(string(out)); got != "ok" {
		t.Fatalf("Output = %q, want ok", got)
	}
}
