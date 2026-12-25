package archcheck

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCoreArchitectureRatchets_DetectsViolations(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	coreDir := filepath.Join(dir, "internal", "core")
	agentDir := filepath.Join(coreDir, "agentctrl")
	if err := os.MkdirAll(agentDir, 0o755); err != nil {
		t.Fatal(err)
	}

	write := func(rel, content string) {
		t.Helper()
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	write("internal/core/agentctrl/ctrl.go", `package agentctrl
type AgentController struct {
	a, b, c int
}
func (c *AgentController) M1() {}
func (c *AgentController) M2() {}
func (c *AgentController) M3() {}
`)
	write("internal/core/a.go", `package core
import (
	_ "dodo/internal/terminal"
	_ "dodo/internal/config"
	_ "dodo/internal/git"
	_ "dodo/internal/core/events"
)
`)
	write("internal/core/b.go", `package core
import _ "dodo/internal/terminal"
`)

	vs, err := checkCoreArchitectureRatchetsWith(dir, []CoreStructCeiling{
		{
			RelDir:     "internal/core/agentctrl",
			StructName: "AgentController",
			MaxMethods: 2,
			MaxFields:  2,
		},
	}, CorePackageCeiling{
		MaxProdFiles:           1,
		MaxExternalDodoImports: 2,
		MaxTerminalImportFiles: 1,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	wantRules := map[string]bool{
		"core-struct-method-ratchet":   false,
		"core-struct-field-ratchet":    false,
		"core-prod-file-ratchet":       false,
		"core-fanout-ratchet":          false,
		"core-terminal-spread-ratchet": false,
	}
	for _, v := range vs {
		if _, ok := wantRules[v.Rule]; ok {
			wantRules[v.Rule] = true
		}
	}
	for rule, seen := range wantRules {
		if !seen {
			t.Errorf("expected violation rule %q, got %v", rule, vs)
		}
	}
	// Verify internal/core/events was NOT counted as an external dodo/* import.
	for _, v := range vs {
		if v.Rule == "core-fanout-ratchet" && strings.Contains(v.Target, "dodo/internal/core/events") {
			t.Errorf("core subpackage should not count as external FanOut: %s", v.Target)
		}
	}
}

func TestCoreArchitectureRatchets_RepoPasses(t *testing.T) {
	t.Parallel()
	root := filepath.Join("..", "..")
	vs, err := checkCoreArchitectureRatchets(root)
	if err != nil {
		t.Fatalf("checkCoreArchitectureRatchets: %v", err)
	}
	if len(vs) != 0 {
		t.Fatalf("expected 0 core ratchet violations on repo, got %v", vs)
	}
}
