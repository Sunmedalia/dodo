package terminal

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPrepareShellIntegrationZeroConfig(t *testing.T) {
	// zsh: preserves original ZDOTDIR and writes shim files
	args, env := prepareShellIntegration("/bin/zsh", nil, []string{"ZDOTDIR=/custom/zdot"}, true)
	if len(args) != 0 {
		t.Fatalf("zsh should not alter args, got %v", args)
	}
	zdot, ok := envLookup(env, "ZDOTDIR")
	if !ok || !strings.HasSuffix(zdot, filepath.Join("zsh")) {
		t.Fatalf("expected shim ZDOTDIR, got %q", zdot)
	}
	if orig, _ := envLookup(env, "DODO_ORIG_ZDOTDIR"); orig != "/custom/zdot" {
		t.Fatalf("expected DODO_ORIG_ZDOTDIR=/custom/zdot, got %q", orig)
	}
	if _, err := os.Stat(filepath.Join(zdot, ".zshrc")); err != nil {
		t.Fatalf("expected .zshrc shim on disk: %v", err)
	}

	// zsh non-interactive -c must skip injection
	args, env = prepareShellIntegration("/bin/zsh", []string{"-c", "echo hi"}, []string{"ZDOTDIR=/orig"}, true)
	if z, _ := envLookup(env, "ZDOTDIR"); z != "/orig" {
		t.Fatalf("non-interactive zsh -c must not override ZDOTDIR, got %q", z)
	}

	// bash login shell: converts -l into DODO_BASH_LOGIN=1 + --rcfile
	args, env = prepareShellIntegration("/bin/bash", []string{"-l"}, nil, true)
	if len(args) < 2 || args[0] != "--rcfile" || !strings.HasSuffix(args[1], "dodo.bashrc") {
		t.Fatalf("expected bash --rcfile shim, got %v", args)
	}
	if loginFlag, _ := envLookup(env, "DODO_BASH_LOGIN"); loginFlag != "1" {
		t.Fatalf("expected DODO_BASH_LOGIN=1, got %q", loginFlag)
	}

	// fish: prepends vendor_conf.d root to XDG_DATA_DIRS
	args, env = prepareShellIntegration("/opt/homebrew/bin/fish", nil, []string{"XDG_DATA_DIRS=/usr/share"}, true)
	if len(args) != 0 {
		t.Fatalf("fish should not alter args, got %v", args)
	}
	xdg, _ := envLookup(env, "XDG_DATA_DIRS")
	parts := strings.Split(xdg, string(os.PathListSeparator))
	if len(parts) < 2 || parts[1] != "/usr/share" {
		t.Fatalf("expected fish XDG_DATA_DIRS prepended, got %q", xdg)
	}
	if _, err := os.Stat(filepath.Join(parts[0], "fish", "vendor_conf.d", "dodo-shell-integration.fish")); err != nil {
		t.Fatalf("expected fish vendor_conf.d script: %v", err)
	}

	// pwsh: injects -NoLogo -NoExit -File
	args, _ = prepareShellIntegration("pwsh", nil, nil, true)
	if len(args) < 4 || args[2] != "-File" || !strings.HasSuffix(args[3], "dodo-init.ps1") {
		t.Fatalf("expected pwsh -File init, got %v", args)
	}

	// Opt-out via env var or disabled flag
	_, env = prepareShellIntegration("/bin/zsh", nil, []string{"DODO_SHELL_INTEGRATION=0", "ZDOTDIR=/keep"}, true)
	if z, _ := envLookup(env, "ZDOTDIR"); z != "/keep" {
		t.Fatalf("DODO_SHELL_INTEGRATION=0 must disable injection, got ZDOTDIR=%q", z)
	}
	_, env = prepareShellIntegration("/bin/zsh", nil, []string{"ZDOTDIR=/keep"}, false)
	if z, _ := envLookup(env, "ZDOTDIR"); z != "/keep" {
		t.Fatalf("enabled=false must disable injection, got ZDOTDIR=%q", z)
	}
}

func TestModernOSC9_99_777_8AndPromptRows(t *testing.T) {
	sess := newTestVTOnlySession(80, 24)
	var gotProgress []ProgressInfo
	var gotNotifs []Notification
	sess.onProgress = func(p ProgressInfo) { gotProgress = append(gotProgress, p) }
	sess.onNotification = func(n Notification) { gotNotifs = append(gotNotifs, n) }

	// OSC 9;4 progress normal (65%), indeterminate (3), hidden (0)
	sess.Feed([]byte("\x1b]9;4;1;65\x1b\\\x1b]9;4;3\x1b\\\x1b]9;4;0\x1b\\"))
	if len(gotProgress) != 3 || gotProgress[0] != (ProgressInfo{State: ProgressNormal, Percent: 65}) ||
		gotProgress[1].State != ProgressIndeterminate || gotProgress[2].State != ProgressHidden {
		t.Fatalf("unexpected OSC 9;4 progress sequence: %+v", gotProgress)
	}
	if FormatOSC9Progress(ProgressInfo{State: ProgressNormal, Percent: 42}) != "\x1b]9;4;1;42\x1b\\" {
		t.Fatalf("unexpected formatted OSC 9;4: %q", FormatOSC9Progress(ProgressInfo{State: ProgressNormal, Percent: 42}))
	}

	// OSC 9 iTerm2 notification + OSC 777 notification
	sess.Feed([]byte("\x1b]9;Build finished\x07\x1b]777;notify;Cargo;Tests passed\x1b\\"))
	// OSC 99 Kitty multi-chunk notification (title + base64 body)
	b64Body := base64.StdEncoding.EncodeToString([]byte("All 42 checks green"))
	sess.Feed([]byte("\x1b]99;i=job1:d=0:p=title:u=2;CI Pipeline\x1b\\"))
	sess.Feed([]byte("\x1b]99;i=job1:d=1:p=body:e=1;" + b64Body + "\x1b\\"))

	if len(gotNotifs) != 3 {
		t.Fatalf("expected 3 notifications (osc9, osc777, osc99), got %+v", gotNotifs)
	}
	if gotNotifs[0].Source != "osc9" || gotNotifs[0].Body != "Build finished" {
		t.Fatalf("unexpected osc9 notification: %+v", gotNotifs[0])
	}
	if gotNotifs[1].Source != "osc777" || gotNotifs[1].Title != "Cargo" || gotNotifs[1].Body != "Tests passed" {
		t.Fatalf("unexpected osc777 notification: %+v", gotNotifs[1])
	}
	if gotNotifs[2].Source != "osc99" || gotNotifs[2].Title != "CI Pipeline" || gotNotifs[2].Body != "All 42 checks green" || gotNotifs[2].Urgency != 2 {
		t.Fatalf("unexpected osc99 notification: %+v", gotNotifs[2])
	}

	// OSC 8 hyperlink + ParseOSC8ID
	if id := ParseOSC8ID("foo=1:id=link-42:bar=2"); id != "link-42" {
		t.Fatalf("ParseOSC8ID mismatch: %q", id)
	}
	sess.Feed([]byte("\x1b]8;id=doc1;https://example.com/docs\x1b\\Docs\x1b]8;;\x1b\\\r\n"))
	cell := sess.VT.CellAt(0, 0)
	if cell == nil || cell.Link.URL != "https://example.com/docs" {
		t.Fatalf("expected OSC 8 hyperlink on cell (0,0), got %+v", cell)
	}

	// OSC 133;A prompt row markers
	sess.Feed([]byte("\x1b]133;A\x1b\\prompt1\r\nline1\r\n\x1b]133;A\x1b\\prompt2\r\n"))
	rows := sess.PromptRows()
	if len(rows) < 2 || rows[1] <= rows[0] {
		t.Fatalf("expected >=2 ascending prompt rows, got %v", rows)
	}
}
