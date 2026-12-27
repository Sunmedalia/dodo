package group

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"dodo/internal/appport"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
)

type exportGroupPort struct {
	appport.GroupPort
	appport.GroupAdvancedPort
}

func (exportGroupPort) ExportGroupMarkdown(_ context.Context, id string) (string, error) {
	return "transcript for " + id, nil
}

func exportFixture(t *testing.T) (*Model, string) {
	t.Helper()
	m := New("pane", 1, exportGroupPort{}, nil, nil)
	m.initialized = true
	m.groups = []appport.GroupSummary{{ID: "a", Name: "Alpha"}, {ID: "b", Name: "Beta"}}
	m.activeGroup = m.groups[0]
	m.setActiveGroupID("a")
	root := t.TempDir()
	m.SetWorkspaceRoot(root)
	return m, filepath.Join(root, "chat.md")
}

func TestExportOverwritePrivacy(t *testing.T) {
	m, path := exportFixture(t)
	ctx := pane.Context{}
	if err := os.WriteFile(path, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, option := range []string{"cancel", "overwrite"} {
		cmd := m.exportMarkdownCmd("a", "chat.md")
		m.Update(cmd(context.Background()), ctx)
		if m.confirmModal == nil || !strings.Contains(m.confirmModal.Message, "#Alpha") {
			t.Fatal("expected overwrite prompt naming the original group")
		}
		if data, err := os.ReadFile(path); err != nil || string(data) != "old" {
			t.Fatalf("file changed before confirmation: %q, %v", data, err)
		}
		m.finishConfirmResult(kit.ConfirmResult{OptionID: option}, ctx)
		if m.confirmModal != nil || m.activeModal != modalNone {
			t.Fatal("export confirmation not released")
		}
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "transcript for a" {
		t.Fatalf("overwrite: %q, %v", data, err)
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && st.Mode().Perm() != 0o600 {
		t.Fatalf("overwrite retained permissions %04o", st.Mode().Perm())
	}
}

func TestExportInvalidatedOnGroupSwitch(t *testing.T) {
	for _, scenario := range []string{"new", "existing", "switch-back", "pending-confirmation"} {
		t.Run(scenario, func(t *testing.T) {
			m, path := exportFixture(t)
			ctx := pane.Context{}
			if scenario != "new" {
				if err := os.WriteFile(path, []byte("old"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			cmd := m.exportMarkdownCmd("a", "chat.md")
			if scenario == "pending-confirmation" {
				m.Update(cmd(context.Background()), ctx)
				if m.confirmModal == nil {
					t.Fatal("expected overwrite prompt before switch")
				}
			}
			m.switchActiveGroup("b", ctx)
			if scenario == "switch-back" {
				m.switchActiveGroup("a", ctx)
			}
			if scenario == "pending-confirmation" {
				if m.confirmModal != nil {
					t.Fatal("pending overwrite survived group switch")
				}
				m.finishConfirmResult(kit.ConfirmResult{OptionID: "overwrite"}, ctx)
			} else {
				m.Update(cmd(context.Background()), ctx)
			}
			if m.confirmModal != nil || m.activeModal == modalConfirmExportOverwrite {
				t.Fatal("late response opened overwrite prompt")
			}
			data, err := os.ReadFile(path)
			if scenario == "new" {
				if !os.IsNotExist(err) {
					t.Fatalf("unexpected stale export: %v", err)
				}
			} else if err != nil || string(data) != "old" {
				t.Fatalf("stale export changed file: %q, %v", data, err)
			}
		})
	}
}
