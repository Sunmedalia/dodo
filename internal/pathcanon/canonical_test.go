package pathcanon

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestCanonicalCaseInsensitiveAndNonExistentLeaf(t *testing.T) {
	base := Canonical(t.TempDir())
	mixedDir := filepath.Join(base, "MyProject", "SubDir")
	if err := os.MkdirAll(mixedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	mixedFile := filepath.Join(mixedDir, "Config.JSON")
	if err := os.WriteFile(mixedFile, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	lowerDir := filepath.Join(base, "myproject", "subdir")
	if _, err := os.Stat(lowerDir); err != nil {
		t.Skipf("filesystem is case-sensitive (%v)", err)
	}

	if got := Canonical(lowerDir); got != mixedDir {
		t.Fatalf("Canonical(%q) = %q, want %q", lowerDir, got, mixedDir)
	}
	lowerFile := filepath.Join(lowerDir, "config.json")
	if got := Canonical(lowerFile); got != mixedFile {
		t.Fatalf("Canonical(%q) = %q, want %q", lowerFile, got, mixedFile)
	}
	missingUnderLower := filepath.Join(lowerDir, "missing", "Leaf.txt")
	wantMissing := filepath.Join(mixedDir, "missing", "Leaf.txt")
	if got := Canonical(missingUnderLower); got != wantMissing {
		t.Fatalf("Canonical(%q) = %q, want %q", missingUnderLower, got, wantMissing)
	}
	if got := Resolve(lowerDir); got != mixedDir {
		t.Fatalf("Resolve(%q) = %q, want %q", lowerDir, got, mixedDir)
	}
}

func TestCanonicalDarwinSpecialCases(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("darwin-specific test")
	}
	if got := Canonical("/"); got != "/" {
		t.Fatalf("Canonical(\"/\") = %q, want \"/\"", got)
	}
	if _, err := os.Stat("/volumes"); err == nil {
		if got := Canonical("/volumes"); got != "/Volumes" {
			t.Fatalf("Canonical(\"/volumes\") = %q, want \"/Volumes\"", got)
		}
	}

	base := Canonical(t.TempDir())
	sub := filepath.Join(base, "CaseDir")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(base, "casedir")); err != nil {
		t.Skipf("temp volume is case-sensitive (%v)", err)
	}

	// Trailing space preserved alongside canonical case.
	spaced := filepath.Join(sub, "Trailing.txt ")
	if err := os.WriteFile(spaced, []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}
	lowerSpaced := filepath.Join(base, "casedir", "trailing.txt ")
	if got := Canonical(lowerSpaced); got != spaced {
		t.Fatalf("Canonical(%q) = %q, want %q", lowerSpaced, got, spaced)
	}

	// 0000-mode file resolves without needing read permission.
	noPerm := filepath.Join(sub, "Secret.txt")
	if err := os.WriteFile(noPerm, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(noPerm, 0); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(noPerm, 0o600)
	if got := Canonical(filepath.Join(base, "casedir", "secret.txt")); got != noPerm {
		t.Fatalf("Canonical(0000 file) = %q, want %q", got, noPerm)
	}

	// Hardlink preserves its own basename instead of switching to sibling link.
	hlA := filepath.Join(sub, "HardA.txt")
	hlB := filepath.Join(sub, "HardB.txt")
	if err := os.WriteFile(hlA, []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(hlA, hlB); err != nil {
		t.Fatal(err)
	}
	if got := Canonical(filepath.Join(base, "casedir", "hardb.txt")); got != hlB {
		t.Fatalf("Canonical(hardlink B) = %q, want %q", got, hlB)
	}

	// Cross-directory hardlink with identical basename must stay in its own directory.
	dirA := filepath.Join(base, "DirA")
	dirB := filepath.Join(base, "DirB")
	if err := os.Mkdir(dirA, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(dirB, 0o755); err != nil {
		t.Fatal(err)
	}
	sameA := filepath.Join(dirA, "Config.JSON")
	sameB := filepath.Join(dirB, "Config.JSON")
	if err := os.WriteFile(sameA, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(sameA, sameB); err != nil {
		t.Fatal(err)
	}
	// Prime vnode cache via sameA, then verify sameB resolves to DirB, not DirA.
	if got := Canonical(filepath.Join(base, "dira", "config.json")); got != sameA {
		t.Fatalf("Canonical(cross-dir hardlink A) = %q, want %q", got, sameA)
	}
	if got := Canonical(filepath.Join(base, "dirb", "config.json")); got != sameB {
		t.Fatalf("Canonical(cross-dir hardlink B) = %q, want %q", got, sameB)
	}

	// Symlink to mixed-case target resolves to canonical target case.
	link := filepath.Join(base, "LinkToCase")
	if err := os.Symlink(filepath.Join(base, "casedir"), link); err != nil {
		t.Fatal(err)
	}
	if got := Canonical(filepath.Join(base, "linktocase")); got != sub {
		t.Fatalf("Canonical(symlink) = %q, want %q", got, sub)
	}

	// Relative non-existent path stays relative under Resolve.
	rel := filepath.Join("rel", "nonexistent")
	if got := Resolve(rel); strings.HasPrefix(got, "/") || got != rel {
		t.Fatalf("Resolve(%q) = %q, want %q", rel, got, rel)
	}
}
