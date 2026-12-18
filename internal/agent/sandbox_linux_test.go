package agent

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestBuildLinuxBwrapArgsMasksDirsAndCredentialFiles(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))

	if err := os.MkdirAll(filepath.Join(home, ".ssh"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".netrc"), []byte("machine example login u password p\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".npmrc"), []byte("//registry.npmjs.org/:_authToken=secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(home, ".config", "Dodo"), 0o700); err != nil {
		t.Fatal(err)
	}

	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	args := buildLinuxBwrapArgsForArgv(root, root, []string{"/usr/bin/go", "test", "./..."}, nil)

	hasPair := func(flag, val string) bool {
		for i := 0; i+1 < len(args); i++ {
			if args[i] == flag && args[i+1] == val {
				return true
			}
		}
		return false
	}
	hasTriple := func(flag, a, b string) bool {
		for i := 0; i+2 < len(args); i++ {
			if args[i] == flag && args[i+1] == a && args[i+2] == b {
				return true
			}
		}
		return false
	}

	realHome, _ := filepath.EvalSymlinks(home)
	if realHome == "" {
		realHome = home
	}
	realRoot, _ := filepath.EvalSymlinks(root)
	if realRoot == "" {
		realRoot = root
	}

	if !hasTriple("--bind", realRoot, realRoot) {
		t.Fatalf("missing workspace --bind: %v", args)
	}
	if !hasTriple("--ro-bind", filepath.Join(realRoot, ".git"), filepath.Join(realRoot, ".git")) {
		t.Fatalf("missing .git --ro-bind: %v", args)
	}
	if !hasPair("--tmpfs", filepath.Join(realHome, ".ssh")) {
		t.Fatalf("expected .ssh masked with --tmpfs: %v", args)
	}
	if !hasTriple("--ro-bind", "/dev/null", filepath.Join(realHome, ".netrc")) {
		t.Fatalf("expected .netrc file masked with --ro-bind /dev/null: %v", args)
	}
	if !hasTriple("--ro-bind", "/dev/null", filepath.Join(realHome, ".npmrc")) {
		t.Fatalf("expected .npmrc file masked with --ro-bind /dev/null: %v", args)
	}
	idx := slices.Index(args, "--")
	if idx < 0 || !slices.Equal(args[idx+1:], []string{"/usr/bin/go", "test", "./..."}) {
		t.Fatalf("unexpected argv tail in bwrap args: %v", args)
	}
}

func TestProbeLinuxBwrapCachingAndDegradation(t *testing.T) {
	calls := 0
	prev := linuxBwrapProbeOverride
	linuxBwrapProbeOverride = func() linuxBwrapProbeResult {
		calls++
		return linuxBwrapProbeResult{
			path:      "/usr/bin/bwrap",
			available: false,
			reason:    "bubblewrap (bwrap) cannot create user namespaces in this environment (Permission denied)",
		}
	}
	resetLinuxBwrapProbeForTest()
	t.Cleanup(func() {
		linuxBwrapProbeOverride = prev
		resetLinuxBwrapProbeForTest()
	})

	r1 := probeLinuxBwrap()
	r2 := probeLinuxBwrap()
	if calls != 1 {
		t.Fatalf("expected probe to be cached once, got %d calls", calls)
	}
	if r1.available || r2.available || !strings.Contains(r1.reason, "Permission denied") {
		t.Fatalf("unexpected probe results: r1=%+v r2=%+v", r1, r2)
	}
}
