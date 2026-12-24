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

// stubImporter builds real go/types packages for dodo/* paths in memory and
// delegates stdlib imports (sync, sync/atomic, etc.) to the default compiler
// importer, so every fixture runs with 100% real Go type resolution in <5ms.
type stubImporter struct {
	fset   *token.FileSet
	cache  map[string]*types.Package
	stdlib types.Importer
}

func newStubImporter(t *testing.T) *stubImporter {
	t.Helper()
	si := &stubImporter{
		fset:   token.NewFileSet(),
		cache:  make(map[string]*types.Package),
		stdlib: importer.Default(),
	}
	stubs := map[string]string{
		"dodo/internal/group": `package group
type Store struct{}
func (s *Store) ListMembers(ref string) []string { return nil }
func (s *Store) Store(k string) {}
`,
		"dodo/internal/core": `package core
import "dodo/internal/group"
type WorkspaceManager struct{}
func (m *WorkspaceManager) GroupEngine() *group.Store { return nil }
func (m *WorkspaceManager) Backend() int { return 0 }
func (m *WorkspaceManager) HideGroupSessions(ref string, aliases []string) error { return nil }
func (m *WorkspaceManager) HideGroupSession(paneID int, groupID string) error { return nil }
func (m *WorkspaceManager) Groups() *GroupService { return nil }
type GroupService struct{}
func (g *GroupService) ListGroups() []string { return nil }
type LayoutNode struct {
	PaneID int
	Ratio  float64
}
func (n *LayoutNode) SwapLeaves(a, b int) bool { return true }
type AgentController struct{}
func (a *AgentController) Snapshot() int { return 0 }
type TerminalTab struct {
	VTMu int
}
`,
		"dodo/internal/git": `package git
func SnapshotWorktreeChanges(root string) (int, error) { return 0, nil }
`,
		"dodo/internal/agent/skills": `package skills
func Discover(root string) int { return 0 }
`,
		"dodo/internal/agent/tools": `package tools
func DiscoverWorkspaceMCP(root string) int { return 0 }
`,
		"dodo/internal/agent/llm": `package llm
func FetchModels(provider string) ([]string, error) { return nil, nil }
func ResolveModelInfo(id string) string { return id }
`,
	}
	for _, pkgPath := range []string{
		"dodo/internal/group",
		"dodo/internal/core",
		"dodo/internal/git",
		"dodo/internal/agent/skills",
		"dodo/internal/agent/tools",
		"dodo/internal/agent/llm",
	} {
		f, err := parser.ParseFile(si.fset, pkgPath+".go", stubs[pkgPath], 0)
		if err != nil {
			t.Fatalf("parse stub %s: %v", pkgPath, err)
		}
		cfg := types.Config{Importer: si}
		pkg, err := cfg.Check(pkgPath, si.fset, []*ast.File{f}, nil)
		if err != nil {
			t.Fatalf("type-check stub %s: %v", pkgPath, err)
		}
		si.cache[pkgPath] = pkg
	}
	return si
}

func (s *stubImporter) Import(path string) (*types.Package, error) {
	if pkg, ok := s.cache[path]; ok {
		return pkg, nil
	}
	return s.stdlib.Import(path)
}

func analyzeFixture(t *testing.T, pkgPath, filename, src string) []Violation {
	t.Helper()
	si := newStubImporter(t)
	f, err := parser.ParseFile(si.fset, filename, src, 0)
	if err != nil {
		t.Fatalf("parse fixture %s: %v", filename, err)
	}
	info := &types.Info{
		Types:      make(map[ast.Expr]types.TypeAndValue),
		Defs:       make(map[*ast.Ident]types.Object),
		Uses:       make(map[*ast.Ident]types.Object),
		Selections: make(map[*ast.SelectorExpr]*types.Selection),
	}
	cfg := types.Config{Importer: si}
	if _, err := cfg.Check(pkgPath, si.fset, []*ast.File{f}, info); err != nil {
		t.Fatalf("type-check fixture %s: %v", filename, err)
	}
	return AnalyzePackage(si.fset, "", pkgPath, []*ast.File{f}, info)
}

func TestRuleTUINoGroupStore_PositiveAndNegative(t *testing.T) {
	t.Parallel()

	// Positive: atomic.Pointer.Store, sync.Map.Store, and custom Store methods are ALLOWED.
	posSrc := `package tui
import (
	"sync"
	"sync/atomic"
)
type localStore struct{}
func (l *localStore) Store(v int) {}
func ok() {
	var p atomic.Pointer[int]
	v := 1
	p.Store(&v)
	var m sync.Map
	m.Store("k", "v")
	var l localStore
	l.Store(42)
}
`
	if vs := analyzeFixture(t, "dodo/internal/tui", "internal/tui/ok_store.go", posSrc); len(vs) != 0 {
		t.Fatalf("expected 0 violations for atomic.Pointer.Store / sync.Map.Store, got %v", vs)
	}

	// Negative: direct call and aliased import + type alias on (*group.Store) are BLOCKED.
	negSrc := `package tui
import g "dodo/internal/group"
type aliasStore = g.Store
func bad(s *g.Store, a *aliasStore) {
	_ = s.ListMembers("g1")
	a.Store("k")
}
`
	vs := analyzeFixture(t, "dodo/internal/tui", "internal/tui/bad_store.go", negSrc)
	if len(vs) != 2 {
		t.Fatalf("expected 2 violations, got %d: %v", len(vs), vs)
	}
	for _, v := range vs {
		if v.Rule != "tui-no-group-store" || v.File != "internal/tui/bad_store.go" || v.Line == 0 || v.Recommended == "" {
			t.Fatalf("unexpected violation metadata: %+v", v)
		}
		if !strings.Contains(v.Target, "dodo/internal/group.Store") {
			t.Fatalf("expected target to name dodo/internal/group.Store, got %q", v.Target)
		}
	}
}

func TestRuleTUINoCoreEscape_PositiveAndNegative(t *testing.T) {
	t.Parallel()

	// Positive: calling GroupEngine/Backend on unrelated receiver types in business files,
	// and calling Groups() on WorkspaceManager strictly inside compat_manager.go.
	posSrc := `package tui
type mockTerm struct{}
func (mockTerm) Backend() string { return "vt" }
func (mockTerm) GroupEngine() string { return "none" }
func ok(mt mockTerm) {
	_ = mt.Backend()
	_ = mt.GroupEngine()
}
`
	if vs := analyzeFixture(t, "dodo/internal/tui", "internal/tui/ok_core.go", posSrc); len(vs) != 0 {
		t.Fatalf("expected 0 violations for unrelated receivers, got %v", vs)
	}
	compatSrc := `package tui
import "dodo/internal/core"
func wire(m *core.WorkspaceManager) {
	_ = m.Groups().ListGroups()
}
`
	if vs := analyzeFixture(t, "dodo/internal/tui", "internal/tui/compat_manager.go", compatSrc); len(vs) != 0 {
		t.Fatalf("expected 0 violations for WorkspaceManager wiring in compat_manager.go, got %v", vs)
	}

	// Negative: direct WorkspaceManager call outside compat_manager.go triggers tui-no-direct-manager.
	directMgrSrc := `package tui
import "dodo/internal/core"
func badDirect(m *core.WorkspaceManager) {
	_ = m.Groups()
}
`
	if vs := analyzeFixture(t, "dodo/internal/tui", "internal/tui/business_panel.go", directMgrSrc); len(vs) != 1 || vs[0].Rule != "tui-no-direct-manager" {
		t.Fatalf("expected 1 tui-no-direct-manager violation, got %v", vs)
	}

	// Negative: calling escape hatches on *core.WorkspaceManager (via alias).
	negSrc := `package tui
import c "dodo/internal/core"
func bad(m *c.WorkspaceManager) {
	_ = m.GroupEngine()
	_ = m.Backend()
	_ = m.HideGroupSessions("g1", nil)
	_ = m.HideGroupSession(1, "g1")
}
`
	vs := analyzeFixture(t, "dodo/internal/tui", "internal/tui/bad_core.go", negSrc)
	if len(vs) != 4 {
		t.Fatalf("expected 4 core-escape violations, got %d: %v", len(vs), vs)
	}
	wantLines := []int{4, 5, 6, 7}
	for i, v := range vs {
		if v.Rule != "tui-no-core-escape" || v.Line != wantLines[i] || !strings.Contains(v.Target, "dodo/internal/core.WorkspaceManager") || v.Recommended == "" {
			t.Fatalf("violation[%d] mismatch: %+v", i, v)
		}
	}
}

func TestRuleTUINoDirectInfra_PositiveAndNegative(t *testing.T) {
	t.Parallel()

	// Positive: calling similarly named methods via injected ports or local helpers.
	posSrc := `package tui
type gitWorktreePort interface{ SnapshotWorktreeChanges(root string) (int, error) }
type catalogPort interface{ DiscoverSkills(root string) int }
func Discover(root string) int { return 0 }
func ok(wt gitWorktreePort, cat catalogPort) {
	_, _ = wt.SnapshotWorktreeChanges(".")
	_ = cat.DiscoverSkills(".")
	_ = Discover(".")
}
`
	if vs := analyzeFixture(t, "dodo/internal/tui", "internal/tui/ok_infra.go", posSrc); len(vs) != 0 {
		t.Fatalf("expected 0 violations for port/local calls, got %v", vs)
	}

	// Negative: calling forbidden infra functions through renamed import aliases and func values.
	negSrc := `package tui
import (
	gs "dodo/internal/git"
	sk "dodo/internal/agent/skills"
	tl "dodo/internal/agent/tools"
	lm "dodo/internal/agent/llm"
)
func bad() {
	_, _ = gs.SnapshotWorktreeChanges(".")
	_ = sk.Discover(".")
	_ = tl.DiscoverWorkspaceMCP(".")
	fn := lm.FetchModels
	_, _ = fn("openai")
	_ = lm.ResolveModelInfo("gpt-5")
}
`
	vs := analyzeFixture(t, "dodo/internal/tui", "internal/tui/bad_infra.go", negSrc)
	if len(vs) != 5 {
		t.Fatalf("expected 5 direct-infra violations, got %d: %v", len(vs), vs)
	}
	for _, v := range vs {
		if v.Rule != "tui-no-direct-infra" || v.File != "internal/tui/bad_infra.go" || v.Line == 0 || v.Recommended == "" {
			t.Fatalf("unexpected violation: %+v", v)
		}
		if !strings.Contains(v.String(), "-> use ") {
			t.Fatalf("violation string missing recommendation: %q", v.String())
		}
	}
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
	// Sanity-check formatted violation string structure.
	sample := Violation{
		Rule:        "tui-no-group-store",
		File:        "internal/tui/example.go",
		Line:        42,
		Target:      "(*dodo/internal/group.Store).ListMembers",
		Recommended: "tui.GroupMemberPort",
	}
	want := fmt.Sprintf("%s:%d [%s] forbidden %s -> use %s", sample.File, sample.Line, sample.Rule, sample.Target, sample.Recommended)
	if sample.String() != want {
		t.Fatalf("Violation.String() = %q, want %q", sample.String(), want)
	}
}

func TestRuleMethodExprEmbeddingShadowingAndGiantPortCompat(t *testing.T) {
	t.Parallel()

	// 1. Method expressions: (*group.Store).ListMembers & (*core.WorkspaceManager).GroupEngine caught;
	//    (*sync.Map).Store & (*atomic.Pointer[int]).Store allowed.
	methodExprPos := `package tui
import (
	"sync"
	"sync/atomic"
)
func ok() {
	f1 := (*sync.Map).Store
	f2 := (*atomic.Pointer[int]).Store
	var m sync.Map
	var p atomic.Pointer[int]
	v := 7
	f1(&m, "k", "v")
	f2(&p, &v)
}
`
	if vs := analyzeFixture(t, "dodo/internal/tui", "internal/tui/ok_expr.go", methodExprPos); len(vs) != 0 {
		t.Fatalf("expected 0 violations for stdlib method expressions, got %v", vs)
	}

	methodExprNeg := `package tui
import (
	c "dodo/internal/core"
	g "dodo/internal/group"
)
func bad(s *g.Store, m *c.WorkspaceManager) {
	f1 := (*g.Store).ListMembers
	f2 := (*c.WorkspaceManager).GroupEngine
	_ = f1(s, "g1")
	_ = f2(m)
}
`
	if vs := analyzeFixture(t, "dodo/internal/tui", "internal/tui/bad_expr.go", methodExprNeg); len(vs) != 2 {
		t.Fatalf("expected 2 method-expression violations, got %d: %v", len(vs), vs)
	}

	// 2. Anonymous embedding vs same-name method override (shadowing).
	shadowPos := `package tui
import g "dodo/internal/group"
type safeWrapper struct{ *g.Store }
func (safeWrapper) ListMembers(ref string) []string { return nil }
func ok(w safeWrapper) {
	// Resolves to safeWrapper.ListMembers (same-name override), NOT (*group.Store).ListMembers.
	_ = w.ListMembers("g1")
}
`
	if vs := analyzeFixture(t, "dodo/internal/tui", "internal/tui/ok_shadow.go", shadowPos); len(vs) != 0 {
		t.Fatalf("same-name override on outer receiver should be allowed, got %v", vs)
	}

	embedNeg := `package tui
import (
	c "dodo/internal/core"
	g "dodo/internal/group"
)
type badWrap struct {
	*g.Store
	*c.WorkspaceManager
}
func bad(w badWrap) {
	_ = w.ListMembers("g1")
	_ = w.Backend()
}
`
	if vs := analyzeFixture(t, "dodo/internal/tui", "internal/tui/bad_embed.go", embedNeg); len(vs) != 2 {
		t.Fatalf("expected 2 anonymous-embedding violations, got %d: %v", len(vs), vs)
	}

	// 3. Giant composed ports (GroupPort / GitPort) allowed ONLY in ports.go & app.go, forbidden in feature files.
	si := newStubImporter(t)
	portsSrc := `package tui
type GroupQueryPort interface{}
type GroupPort interface{ GroupQueryPort }
type GitWorktreePort interface{}
type GitPort interface{ GitWorktreePort }
type App struct {
	groups GroupPort
	git    GitPort
}
func (a *App) groupPort() GroupPort { return a.groups }
func (a *App) gitPort() GitPort     { return a.git }
func (a *App) groupQueryPort() GroupQueryPort { return a.groupPort() }
func (a *App) gitWorktreePort() GitWorktreePort { return a.gitPort() }
`
	okFeatureSrc := `package tui
func okFeature(a *App, q GroupQueryPort, wt GitWorktreePort) {
	_ = a.groupQueryPort()
	_ = a.gitWorktreePort()
	_ = q
	_ = wt
}
`
	badFeatureSrc := `package tui
type aliasGP = GroupPort
func badFeature(a *App, gp GroupPort, gitp GitPort, agp aliasGP) {
	_ = a.groupPort()
	_ = a.gitPort()
	_, _, _ = gp, gitp, agp
}
`
	fPorts, err := parser.ParseFile(si.fset, "internal/tui/ports.go", portsSrc, 0)
	if err != nil {
		t.Fatal(err)
	}
	fOk, err := parser.ParseFile(si.fset, "internal/tui/ok_feature.go", okFeatureSrc, 0)
	if err != nil {
		t.Fatal(err)
	}
	fBad, err := parser.ParseFile(si.fset, "internal/tui/bad_feature.go", badFeatureSrc, 0)
	if err != nil {
		t.Fatal(err)
	}
	info := &types.Info{
		Types:      make(map[ast.Expr]types.TypeAndValue),
		Defs:       make(map[*ast.Ident]types.Object),
		Uses:       make(map[*ast.Ident]types.Object),
		Selections: make(map[*ast.SelectorExpr]*types.Selection),
	}
	cfg := types.Config{Importer: si}
	if _, err := cfg.Check("dodo/internal/tui", si.fset, []*ast.File{fPorts, fOk, fBad}, info); err != nil {
		t.Fatalf("type-check giant-port fixture: %v", err)
	}
	vs := AnalyzePackage(si.fset, "", "dodo/internal/tui", []*ast.File{fPorts, fOk, fBad}, info)
	if len(vs) != 5 {
		t.Fatalf("expected 5 giant-port violations strictly in bad_feature.go (0 in ports.go/ok_feature.go), got %d: %v", len(vs), vs)
	}
	for _, v := range vs {
		if v.Rule != "tui-no-composed-giant-port" || v.File != "internal/tui/bad_feature.go" || v.Recommended == "" {
			t.Fatalf("unexpected giant-port violation: %+v", v)
		}
	}
}

func TestPromotedMethodsUseDeclaringReceiver(t *testing.T) {
	src := `package tui
import ("dodo/internal/group"; "dodo/internal/core")
type wrapper struct{*group.Store;*core.WorkspaceManager}
func bad(w wrapper){w.ListMembers("g");w.Backend()}
type safe struct{*group.Store}
func (safe) ListMembers(ref string) []string {return nil}
func ok(w safe){w.ListMembers("g")}`
	vs := analyzeFixture(t, "dodo/internal/tui", "internal/tui/embed.go", src)
	if len(vs) != 2 || vs[0].Line != 4 || vs[1].Line != 4 {
		t.Fatalf("expected two promoted-method violations, got %v", vs)
	}
}

func TestRuleCLINoMutableGlobals_AtomicGenericAndComposite(t *testing.T) {
	t.Parallel()
	src := `package cli
import "sync/atomic"
type RuntimeHooks struct{}
type BuildInfo struct{}
var hookPtr atomic.Pointer[RuntimeHooks]
var buildSlice []BuildInfo
var safeCounter atomic.Pointer[int]
`
	vs := analyzeFixture(t, "dodo/internal/cli", "internal/cli/bad_atomic.go", src)
	if len(vs) != 2 {
		t.Fatalf("expected 2 cli-no-mutable-globals violations (atomic.Pointer[RuntimeHooks] and []BuildInfo), got %d: %v", len(vs), vs)
	}
}

func TestPromotedGiantPortFieldAccessBlocked(t *testing.T) {
	t.Parallel()
	si := newStubImporter(t)
	portsSrc := `package tui
type GroupPort interface{}
type GitPort interface{}
type App struct {
	groups GroupPort
	git    GitPort
}
`
	embedBadSrc := `package tui
type wrappedApp struct{ *App }
func bad(w wrappedApp) {
	_ = w.groups
	_ = w.git
}
`
	fPorts, err := parser.ParseFile(si.fset, "internal/tui/ports.go", portsSrc, 0)
	if err != nil {
		t.Fatal(err)
	}
	fBad, err := parser.ParseFile(si.fset, "internal/tui/bad_promoted_field.go", embedBadSrc, 0)
	if err != nil {
		t.Fatal(err)
	}
	info := &types.Info{
		Types:      make(map[ast.Expr]types.TypeAndValue),
		Defs:       make(map[*ast.Ident]types.Object),
		Uses:       make(map[*ast.Ident]types.Object),
		Selections: make(map[*ast.SelectorExpr]*types.Selection),
	}
	cfg := types.Config{Importer: si}
	if _, err := cfg.Check("dodo/internal/tui", si.fset, []*ast.File{fPorts, fBad}, info); err != nil {
		t.Fatalf("type-check promoted field fixture: %v", err)
	}
	vs := AnalyzePackage(si.fset, "", "dodo/internal/tui", []*ast.File{fPorts, fBad}, info)
	if len(vs) != 2 {
		t.Fatalf("expected 2 tui-no-composed-giant-port violations for promoted fields, got %d: %v", len(vs), vs)
	}
	for _, v := range vs {
		if v.Rule != "tui-no-composed-giant-port" {
			t.Fatalf("unexpected rule %+v", v)
		}
	}
}

func TestRuleTUILayoutMutationMgrFieldAndCoreRatchet(t *testing.T) {
	t.Parallel()
	si := newStubImporter(t)

	// 1. Direct LayoutNode mutations (including parens, ++, &field, *node) are blocked; SwapLeaves is allowed.
	layoutBad := `package tui
import "dodo/internal/core"
func ok(n *core.LayoutNode) { _ = n.SwapLeaves(1, 2) }
func bad(n *core.LayoutNode) {
	n.Ratio = 0.4
	(n.PaneID) = 9
	n.PaneID++
	_ = &n.Ratio
	*n = core.LayoutNode{}
}
`
	if vs := analyzeFixture(t, "dodo/internal/tui", "internal/tui/bad_layout.go", layoutBad); len(vs) != 5 {
		t.Fatalf("expected 5 tui-no-direct-layout-mutation violations, got %d: %v", len(vs), vs)
	} else {
		for _, v := range vs {
			if v.Rule != "tui-no-direct-layout-mutation" {
				t.Fatalf("unexpected rule: %+v", v)
			}
		}
	}

	// 2. (*tui.App).mgr direct field read or struct literal init allowed in ports.go, blocked in business_panel.go.
	portsSrc := `package tui
import "dodo/internal/core"
type App struct { mgr *core.WorkspaceManager }
func (a *App) okPort() bool { return a.mgr != nil }
`
	bizSrc := `package tui
type helper struct { mgr int }
func (a *App) badBiz() bool {
	_ = &helper{mgr: 1}
	_ = &App{mgr: nil}
	return a.mgr != nil
}
`
	fPorts, err := parser.ParseFile(si.fset, "internal/tui/ports.go", portsSrc, 0)
	if err != nil {
		t.Fatal(err)
	}
	fBiz, err := parser.ParseFile(si.fset, "internal/tui/business_panel.go", bizSrc, 0)
	if err != nil {
		t.Fatal(err)
	}
	info := &types.Info{
		Types:      make(map[ast.Expr]types.TypeAndValue),
		Defs:       make(map[*ast.Ident]types.Object),
		Uses:       make(map[*ast.Ident]types.Object),
		Selections: make(map[*ast.SelectorExpr]*types.Selection),
	}
	cfg := types.Config{Importer: si}
	if _, err := cfg.Check("dodo/internal/tui", si.fset, []*ast.File{fPorts, fBiz}, info); err != nil {
		t.Fatal(err)
	}
	vs := AnalyzePackage(si.fset, "", "dodo/internal/tui", []*ast.File{fPorts, fBiz}, info)
	if len(vs) != 2 {
		t.Fatalf("expected 2 tui-no-direct-manager-field violations in business_panel.go, got %v", vs)
	}
	for _, v := range vs {
		if v.Rule != "tui-no-direct-manager-field" || v.File != "internal/tui/business_panel.go" {
			t.Fatalf("unexpected manager-field violation: %+v", v)
		}
	}

	// 3. Core-coupling ratchet passes at exact ceiling and fails when exceeded.
	ratchetSrc := `package tui
import "dodo/internal/core"
func touch(ag *core.AgentController, tab *core.TerminalTab) {
	_ = ag.Snapshot()
	_ = ag.Snapshot()
	_ = tab.VTMu
}
`
	fRatchet, err := parser.ParseFile(si.fset, "internal/tui/ratchet_panel.go", ratchetSrc, 0)
	if err != nil {
		t.Fatal(err)
	}
	rInfo := &types.Info{
		Types:      make(map[ast.Expr]types.TypeAndValue),
		Defs:       make(map[*ast.Ident]types.Object),
		Uses:       make(map[*ast.Ident]types.Object),
		Selections: make(map[*ast.SelectorExpr]*types.Selection),
	}
	if _, err := cfg.Check("dodo/internal/tui", si.fset, []*ast.File{fRatchet}, rInfo); err != nil {
		t.Fatal(err)
	}
	okCeilings := map[string]int{
		"dodo/internal/core.AgentController":  2,
		"dodo/internal/core.TerminalTab":      1,
		"dodo/internal/core.TerminalTab.VTMu": 1,
	}
	if rvs := AnalyzePackageWithRatchet(si.fset, "", "dodo/internal/tui", []*ast.File{fRatchet}, rInfo, okCeilings); len(rvs) != 0 {
		t.Fatalf("expected 0 ratchet violations at exact ceiling, got %v", rvs)
	}
	tightCeilings := map[string]int{
		"dodo/internal/core.AgentController":  1,
		"dodo/internal/core.TerminalTab.VTMu": 0,
	}
	rvs := AnalyzePackageWithRatchet(si.fset, "", "dodo/internal/tui", []*ast.File{fRatchet}, rInfo, tightCeilings)
	if len(rvs) != 2 {
		t.Fatalf("expected 2 ratchet violations when ceilings exceeded, got %v", rvs)
	}
	for _, v := range rvs {
		if v.Rule != "tui-core-coupling-ratchet" {
			t.Fatalf("unexpected rule %+v", v)
		}
	}
}
