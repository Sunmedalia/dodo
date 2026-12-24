package cli

import (
	"strings"
	"testing"
)

func TestNestedInteractiveLaunch(t *testing.T) {
	t.Setenv("DODO_PANE_REF", "")
	t.Setenv("DODO_PANE_UID", "")
	t.Setenv("DODO_DAEMON_SOCK", "/tmp/example.sock")
	if err := checkInteractiveLaunch(); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"DODO_PANE_REF", "DODO_PANE_UID"} {
		t.Setenv(key, "pane")
		for _, argv := range [][]string{{}, {"--no-daemon", "."}, {"--remote", "example.org"}, {"mux", "attach"}, {"mx", "a"}} {
			code, err := Run(argv, defaultBuildInfo(), RuntimeHooks{})
			if code == 0 || err == nil || !strings.Contains(err.Error(), "nested") {
				t.Fatalf("%s %v = %d, %v", key, argv, code, err)
			}
		}
		t.Setenv(key, "")
	}
}
