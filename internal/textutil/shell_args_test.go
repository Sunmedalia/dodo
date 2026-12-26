package textutil

import (
	"slices"
	"testing"
)

func TestShellArgsParseSplitAndFormat(t *testing.T) {
	t.Parallel()

	cases := []struct {
		raw      string
		wantCmd  string
		wantArgs []string
	}{
		{raw: "", wantCmd: "", wantArgs: nil},
		{raw: "   ", wantCmd: "", wantArgs: nil},
		{raw: "gofmt", wantCmd: "gofmt", wantArgs: nil},
		{raw: "gofmt -w .", wantCmd: "gofmt", wantArgs: []string{"-w", "."}},
		{raw: `sh -c "go test ./..."`, wantCmd: "sh", wantArgs: []string{"-c", "go test ./..."}},
		{raw: `'/path/with spaces/hook.sh' --flag 'a b'`, wantCmd: "/path/with spaces/hook.sh", wantArgs: []string{"--flag", "a b"}},
		{raw: `cmd foo\ bar`, wantCmd: "cmd", wantArgs: []string{"foo bar"}},
	}

	for _, tc := range cases {
		gotCmd, gotArgs := SplitShellCommand(tc.raw)
		if gotCmd != tc.wantCmd || !slices.Equal(gotArgs, tc.wantArgs) {
			t.Fatalf("SplitShellCommand(%q) = (%q, %v), want (%q, %v)", tc.raw, gotCmd, gotArgs, tc.wantCmd, tc.wantArgs)
		}
		if tc.wantCmd != "" {
			formatted := FormatShellCommand(gotCmd, gotArgs)
			roundCmd, roundArgs := SplitShellCommand(formatted)
			if roundCmd != tc.wantCmd || !slices.Equal(roundArgs, tc.wantArgs) {
				t.Fatalf("Format/Split roundtrip failed for %q via %q: got (%q, %v)", tc.raw, formatted, roundCmd, roundArgs)
			}
		}
	}
}
