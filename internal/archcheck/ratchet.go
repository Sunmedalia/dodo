package archcheck

import (
	"fmt"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// coreDaemonImportAllowlist enumerates the only internal/core production files
// permitted to directly import dodo/internal/daemon transport DTOs.
// Driven down to zero: all daemon wire DTOs live in internal/core/muxrpc,
// internal/core/session, or internal/core/ports.
var coreDaemonImportAllowlist = map[string]bool{}

func isCoreDaemonImportPath(pathVal string) bool {
	return pathVal == "dodo/internal/daemon" || strings.HasPrefix(pathVal, "dodo/internal/daemon/")
}

// checkCoreDaemonImportAllowlist uses Go's AST parser (ImportsOnly) to verify
// that no non-allowlisted internal/core production file imports dodo/internal/daemon
// (or any subpackage under dodo/internal/daemon/).
func checkCoreDaemonImportAllowlist(root string) ([]Violation, error) {
	coreDir := filepath.Join(root, "internal", "core")
	entries, err := os.ReadDir(coreDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	fset := token.NewFileSet()
	var out []Violation
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		full := filepath.Join(coreDir, name)
		f, err := parser.ParseFile(fset, full, nil, parser.ImportsOnly)
		if err != nil {
			return nil, fmt.Errorf("parse imports %s: %w", full, err)
		}
		rel := relFile(root, full)
		for _, imp := range f.Imports {
			if imp.Path == nil {
				continue
			}
			pathVal, err := strconv.Unquote(imp.Path.Value)
			if err != nil || !isCoreDaemonImportPath(pathVal) {
				continue
			}
			if strings.HasPrefix(name, "service_") || !coreDaemonImportAllowlist[rel] {
				pos := fset.Position(imp.Pos())
				out = append(out, Violation{
					Rule:        "core-no-direct-daemon-import",
					File:        rel,
					Line:        pos.Line,
					Target:      "import " + pathVal,
					Recommended: "keep transport DTOs in mux/appport adapter files, not core business/service files",
				})
			}
		}
	}
	return out, nil
}

// checkLegacyTUIRetired guarantees the retired legacy internal/tui/ tree cannot
// be resurrected after migration to internal/ui/ + internal/term/.
func checkLegacyTUIRetired(root string) ([]Violation, error) {
	tuiDir := filepath.Join(root, "internal", "tui")
	info, err := os.Stat(tuiDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	if !info.IsDir() {
		return nil, nil
	}
	var out []Violation
	walkErr := filepath.WalkDir(tuiDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(d.Name(), ".go") {
			return nil
		}
		out = append(out, Violation{
			Rule:        "legacy-tui-retired",
			File:        relFile(root, path),
			Line:        1,
			Target:      "legacy internal/tui package",
			Recommended: "internal/ui/* or internal/term/*",
		})
		return nil
	})
	return out, walkErr
}

var retiredNativeAgentDirs = []string{
	"cmd/dodo-agent",
	"sdk/agent",
	"internal/agent",
	"internal/agentbackend/native",
	"internal/agentport",
	"internal/acp",
	"internal/core/agentctrl",
	"internal/ui/panes/agent",
}

// checkNativeAgentRetired guarantees the retired built-in Go coding agent trees
// cannot be resurrected after separation into external CLIs + Dodo Operator Bot.
func checkNativeAgentRetired(root string) ([]Violation, error) {
	var out []Violation
	for _, relDir := range retiredNativeAgentDirs {
		dir := filepath.Join(root, filepath.FromSlash(relDir))
		info, err := os.Stat(dir)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return nil, err
		}
		if !info.IsDir() {
			continue
		}
		walkErr := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(d.Name(), ".go") {
				return nil
			}
			out = append(out, Violation{
				Rule:        "native-agent-retired",
				File:        relFile(root, path),
				Line:        1,
				Target:      "retired built-in coding agent package " + relDir,
				Recommended: "external CLI agent hosting or internal/bot for Dodo framework operations",
			})
			return nil
		})
		if walkErr != nil {
			return nil, walkErr
		}
	}
	return out, nil
}
