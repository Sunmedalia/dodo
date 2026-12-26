package archcheck

import (
	"fmt"
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func analyzeFixture(t *testing.T, pkgPath, filename, src string) []Violation {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, filename, src, 0)
	if err != nil {
		t.Fatalf("parse fixture %s: %v", filename, err)
	}
	info := &types.Info{
		Types:      make(map[ast.Expr]types.TypeAndValue),
		Defs:       make(map[*ast.Ident]types.Object),
		Uses:       make(map[*ast.Ident]types.Object),
		Selections: make(map[*ast.SelectorExpr]*types.Selection),
	}
	cfg := types.Config{Importer: importer.Default()}
	if _, err := cfg.Check(pkgPath, fset, []*ast.File{f}, info); err != nil {
		t.Fatalf("type-check fixture %s: %v", filename, err)
	}
	return AnalyzePackage(fset, "", pkgPath, []*ast.File{f}, info)
}

func TestRuleCLINoMutableGlobals_PositiveAndNegative(t *testing.T) {
	t.Parallel()

	// Positive: struct fields, local variables, and ordinary sentinel errors are ALLOWED.
	posSrc := `package cli
import "errors"
type RuntimeHooks struct{}
type BuildInfo struct{ Version string }
type App struct {
	hooks RuntimeHooks
	build BuildInfo
}
var ErrNotFound = errors.New("not found")
func ok() App {
	var runtimeHooks RuntimeHooks
	var activeBuild BuildInfo
	return App{hooks: runtimeHooks, build: activeBuild}
}
`
	if vs := analyzeFixture(t, "dodo/internal/cli", "internal/cli/ok_cli.go", posSrc); len(vs) != 0 {
		t.Fatalf("expected 0 violations for local/struct usage, got %v", vs)
	}

	// Negative: package-level vars matching forbidden names OR RuntimeHooks/BuildInfo types.
	negSrc := `package cli
import "sync"
type RuntimeHooks struct{}
type BuildInfo struct{ Version string }
var (
	runtimeHooks RuntimeHooks
	activeBuild  BuildInfo
	runtimeMu    sync.Mutex
	customHooks  RuntimeHooks
)
`
	vs := analyzeFixture(t, "dodo/internal/cli", "internal/cli/bad_cli.go", negSrc)
	if len(vs) != 4 {
		t.Fatalf("expected 4 mutable-global violations, got %d: %v", len(vs), vs)
	}
	for _, v := range vs {
		if v.Rule != "cli-no-mutable-globals" || v.File != "internal/cli/bad_cli.go" || v.Line == 0 || !strings.Contains(v.Recommended, "cli.New") {
			t.Fatalf("unexpected violation: %+v", v)
		}
	}
}

func TestCheckModuleLiveRepo(t *testing.T) {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot resolve caller path")
	}
	repoRoot := filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
	vs, err := CheckModule(repoRoot)
	if err != nil {
		t.Fatalf("CheckModule(%q) error: %v", repoRoot, err)
	}
	if len(vs) != 0 {
		var lines []string
		for _, v := range vs {
			lines = append(lines, v.String())
		}
		t.Fatalf("live repo has %d architecture violation(s):\n%s", len(vs), strings.Join(lines, "\n"))
	}
	sample := Violation{
		Rule:        "cli-no-mutable-globals",
		File:        "internal/cli/example.go",
		Line:        42,
		Target:      "var runtimeHooks",
		Recommended: "inject via cli.Options",
	}
	want := fmt.Sprintf("%s:%d [%s] forbidden %s -> use %s", sample.File, sample.Line, sample.Rule, sample.Target, sample.Recommended)
	if sample.String() != want {
		t.Fatalf("Violation.String() = %q, want %q", sample.String(), want)
	}
}
