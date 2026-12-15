//go:build darwin

package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBuildDarwinSandboxProfilePreservesProtectionsWithExtraRoots(t *testing.T) {
	base := t.TempDir()
	ws := filepath.Join(base, "ws")
	other := filepath.Join(base, "other")
	if err := os.MkdirAll(ws, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	otherReal, err := filepath.EvalSymlinks(other)
	if err != nil {
		otherReal = other
	}
	home, _ := os.UserHomeDir()

	profile := buildDarwinSandboxProfile(ws, []string{
		other,
		"/",
		home,
		filepath.Join(home, ".ssh", "id_rsa"),
		filepath.Join(other, ".git", "config"),
	})

	if !strings.Contains(profile, "(deny file-write*)") {
		t.Fatalf("sandbox profile missing default deny file-write*:\n%s", profile)
	}
	if !strings.Contains(profile, `(subpath "`+otherReal+`")`) {
		t.Fatalf("sandbox profile missing approved external root %q:\n%s", otherReal, profile)
	}
	if !strings.Contains(profile, `(deny file-write* (subpath "`+otherReal+`/.git"))`) {
		t.Fatalf("sandbox profile missing .git protection for external root:\n%s", profile)
	}
	if !strings.Contains(profile, `(deny file-write* (regex #"(^|/)\.git(/|$)"))`) {
		t.Fatalf("sandbox profile missing regex .git write protection:\n%s", profile)
	}
	if home != "" {
		homeReal := home
		if r, err := filepath.EvalSymlinks(home); err == nil {
			homeReal = r
		}
		if !strings.Contains(profile, `(deny file-read* (subpath "`+filepath.Join(homeReal, ".ssh")+`"))`) {
			t.Fatalf("sandbox profile missing .ssh credential read deny:\n%s", profile)
		}
		if strings.Contains(profile, `(subpath "`+homeReal+`")`) {
			t.Fatalf("sandbox profile must never widen file-write* to $HOME:\n%s", profile)
		}
		if strings.Contains(profile, `(subpath "`+filepath.Join(homeReal, ".ssh")+`")`) &&
			strings.Index(profile, `(subpath "`+filepath.Join(homeReal, ".ssh")+`")`) < strings.Index(profile, "(deny file-read*") {
			t.Fatalf("sandbox profile must never allow file-write* under .ssh:\n%s", profile)
		}
	}
	if strings.Contains(profile, `(subpath "/")`) {
		t.Fatalf("sandbox profile must never allow file-write* on /:\n%s", profile)
	}
}
