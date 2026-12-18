package agent

import (
	"context"
	"os"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestParseDirectUnixCommand(t *testing.T) {
	valid := []struct {
		cmd  string
		prog string
		args []string
	}{
		{
			cmd:  "go test ./internal/agent",
			prog: "go",
			args: []string{"test", "./internal/agent"},
		},
		{
			cmd:  `rg -n 'foo bar' "baz\"qux" a\ b`,
			prog: "rg",
			args: []string{"-n", "foo bar", `baz"qux`, "a b"},
		},
		{
			cmd:  `/usr/bin/env --version`,
			prog: "/usr/bin/env",
			args: []string{"--version"},
		},
		{
			cmd:  `git log --format='%h %s' -n 5`,
			prog: "git",
			args: []string{"log", "--format=%h %s", "-n", "5"},
		},
		{
			cmd:  `python3 -c 'print("$HOME;a|b")'`,
			prog: "python3",
			args: []string{"-c", `print("$HOME;a|b")`},
		},
		{
			cmd:  `grep "" file.txt`,
			prog: "grep",
			args: []string{"", "file.txt"},
		},
	}
	for _, tc := range valid {
		prog, args, ok := ParseDirectUnixCommand(tc.cmd)
		if !ok || prog != tc.prog || !reflect.DeepEqual(args, tc.args) {
			t.Errorf("ParseDirectUnixCommand(%q) = (%q, %#v, %v), want (%q, %#v, true)",
				tc.cmd, prog, args, ok, tc.prog, tc.args)
		}
	}

	fallback := []string{
		"",
		"   ",
		"cd /tmp",
		"echo hello",
		"export FOO=1",
		"pwd",
		"true",
		"FOO=bar go test ./...",
		"go test ./... | head -n 20",
		"go test ./... && echo ok",
		"go test ./...; ls",
		"ls *.go",
		"ls ~/dir",
		"cat file > out.txt",
		"echo $HOME",
		`rg "$HOME" .`,
		"rg `whoami` .",
		"git status # comment",
		"ls 'unterminated",
		`ls "unterminated`,
		"go test\nls",
		"go test\\",
	}
	for _, cmd := range fallback {
		if prog, args, ok := ParseDirectUnixCommand(cmd); ok {
			t.Errorf("ParseDirectUnixCommand(%q) unexpectedly succeeded: prog=%q args=%#v", cmd, prog, args)
		}
	}
}

func TestRunHostCommandDirectProgramLiteralArgs(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix direct exec test")
	}
	root := t.TempDir()
	h := NewLocalHostEnv(root, false, true)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	// Invoking /bin/sh directly with -c and literal $1/$2 proves arguments are
	// passed straight through execve without an extra shell parsing layer.
	res, err := h.RunHostCommand(context.Background(), CommandRequest{
		Program: "/bin/sh",
		Args:    []string{"-c", `printf '[%s]|[%s]|[%s]\n' "$1" "$2" "$3"`, "--", "$HOME", "a;b|c", "spaces 'quote'"},
		CWD:     root,
		Timeout: 10 * time.Second,
	}, nil)
	if err != nil || res.ExitCode != 0 {
		t.Fatalf("direct exec failed: err=%v code=%d out=%q", err, res.ExitCode, res.Output)
	}
	want := "[$HOME]|[a;b|c]|[spaces 'quote']"
	if !strings.Contains(res.Output, want) {
		t.Fatalf("expected literal args %q, got %q", want, res.Output)
	}

	// Verify noise-suppression defaults are present and overridable.
	resEnv, err := h.RunHostCommand(context.Background(), CommandRequest{
		Command: `printf "nc=%s pip=%s py=%s\n" "$NO_COLOR" "$PIP_PROGRESS_BAR" "$PYTHONUTF8"`,
		CWD:     root,
		Timeout: 10 * time.Second,
	}, nil)
	if err != nil || !strings.Contains(resEnv.Output, "nc=1 pip=off py=1") {
		t.Fatalf("missing noise-suppression env defaults: err=%v out=%q", err, resEnv.Output)
	}
	_ = exe
}
