package archcheck

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

// Violation describes a single architecture boundary violation with exact
// source location, resolved symbol target, and recommended entrypoint.
type Violation struct {
	Rule        string
	File        string
	Line        int
	Target      string
	Recommended string
}

func (v Violation) String() string {
	return fmt.Sprintf("%s:%d [%s] forbidden %s -> use %s", v.File, v.Line, v.Rule, v.Target, v.Recommended)
}

type forbiddenFuncRule struct {
	Rule        string
	Recommended string
}

var tuiForbiddenFuncs = map[string]forbiddenFuncRule{
	"dodo/internal/git.SnapshotWorktreeChanges": {
		Rule:        "tui-no-direct-infra",
		Recommended: "tui.GitWorktreePort.SnapshotWorktreeChanges (via a.gitWorktreePort())",
	},
	"dodo/internal/agent/skills.Discover": {
		Rule:        "tui-no-direct-infra",
		Recommended: "tui.CatalogPort.DiscoverSkills (via a.catalogPort())",
	},
	"dodo/internal/agent/tools.DiscoverWorkspaceMCP": {
		Rule:        "tui-no-direct-infra",
		Recommended: "tui.CatalogPort.DiscoverWorkspaceMCP (via a.catalogPort())",
	},
	"dodo/internal/agent/llm.FetchModels": {
		Rule:        "tui-no-direct-infra",
		Recommended: "tui.CatalogPort.FetchModels (via a.catalogPort())",
	},
	"dodo/internal/agent/llm.ResolveModelInfo": {
		Rule:        "tui-no-direct-infra",
		Recommended: "tui.CatalogPort.ResolveModelInfo (via a.catalogPort())",
	},
}

var tuiForbiddenCoreMethods = map[string]forbiddenFuncRule{
	"GroupEngine": {
		Rule:        "tui-no-core-escape",
		Recommended: "tui.GroupPort / tui.GroupMemberPort (via a.groupPort() / a.groupMemberPort())",
	},
	"Backend": {
		Rule:        "tui-no-core-escape",
		Recommended: "tui.GitPort / tui.GitWorktreePort / tui.GitStagingPort (via a.gitPort() / a.gitWorktreePort())",
	},
	"HideGroupSessions": {
		Rule:        "tui-no-core-escape",
		Recommended: "tui.GroupMemberPort.HideGroupSessions (via a.groupMemberPort())",
	},
	"HideGroupSession": {
		Rule:        "tui-no-core-escape",
		Recommended: "tui.GroupMemberPort.HideGroupSession (via a.groupMemberPort())",
	},
}

var cliForbiddenGlobalNames = map[string]bool{
	"runtimeHooks": true,
	"activeBuild":  true,
	"runtimeMu":    true,
}

var cliForbiddenGlobalTypes = map[string]bool{
	"dodo/internal/cli.RuntimeHooks": true,
	"dodo/internal/cli.BuildInfo":    true,
}

type listedPackage struct {
	ImportPath string   `json:"ImportPath"`
	Dir        string   `json:"Dir"`
	Export     string   `json:"Export"`
	GoFiles    []string `json:"GoFiles"`
}

// CheckModule type-checks production Go files in dodo/internal/tui and
// dodo/internal/cli using real Go compiler export data (`go list -export`) and
// returns all detected architecture violations sorted by file and line.
func CheckModule(root string) ([]Violation, error) {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	if realRoot, evalErr := filepath.EvalSymlinks(absRoot); evalErr == nil {
		absRoot = realRoot
	}
	cmd := exec.Command("go", "list", "-export", "-json", "-deps", "./internal/tui", "./internal/cli")
	cmd.Dir = absRoot
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("go list -export failed: %w (%s)", err, strings.TrimSpace(stderr.String()))
	}

	exportMap := make(map[string]string)
	targets := make(map[string]listedPackage)
	dec := json.NewDecoder(&stdout)
	for {
		var pkg listedPackage
		if err := dec.Decode(&pkg); err != nil {
			if err == io.EOF {
				break
			}
			return nil, fmt.Errorf("decode go list output: %w", err)
		}
		if pkg.ImportPath != "" && pkg.Export != "" {
			exportMap[pkg.ImportPath] = pkg.Export
		}
		if pkg.ImportPath == "dodo/internal/tui" || pkg.ImportPath == "dodo/internal/cli" {
			targets[pkg.ImportPath] = pkg
		}
	}

	fset := token.NewFileSet()
	gcImp := importer.ForCompiler(fset, "gc", func(path string) (io.ReadCloser, error) {
		if exp, ok := exportMap[path]; ok && exp != "" {
			return os.Open(exp)
		}
		return nil, fmt.Errorf("no export data for %s", path)
	})
	imp := fallbackImporter{primary: gcImp, fallback: importer.Default()}

	var all []Violation
	for _, pkgPath := range []string{"dodo/internal/tui", "dodo/internal/cli"} {
		spec, ok := targets[pkgPath]
		if !ok || len(spec.GoFiles) == 0 {
			continue
		}
		files := make([]*ast.File, 0, len(spec.GoFiles))
		for _, name := range spec.GoFiles {
			full := filepath.Join(spec.Dir, name)
			f, err := parser.ParseFile(fset, full, nil, 0)
			if err != nil {
				return nil, fmt.Errorf("parse %s: %w", full, err)
			}
			files = append(files, f)
		}
		info := &types.Info{
			Types:      make(map[ast.Expr]types.TypeAndValue),
			Defs:       make(map[*ast.Ident]types.Object),
			Uses:       make(map[*ast.Ident]types.Object),
			Selections: make(map[*ast.SelectorExpr]*types.Selection),
		}
		cfg := types.Config{
			Importer: imp,
		}
		if _, err := cfg.Check(pkgPath, fset, files, info); err != nil {
			return nil, fmt.Errorf("type-check %s: %w", pkgPath, err)
		}
		all = append(all, AnalyzePackage(fset, absRoot, pkgPath, files, info)...)
	}

	sortViolations(all)
	return all, nil
}

type fallbackImporter struct {
	primary  types.Importer
	fallback types.Importer
}

func (f fallbackImporter) Import(path string) (*types.Package, error) {
	if pkg, err := f.primary.Import(path); err == nil {
		return pkg, nil
	}
	return f.fallback.Import(path)
}

// AnalyzePackage runs type-aware architecture rules on an already parsed and
// type-checked Go package using default production ratchet ceilings.
func AnalyzePackage(fset *token.FileSet, root, pkgPath string, files []*ast.File, info *types.Info) []Violation {
	return AnalyzePackageWithRatchet(fset, root, pkgPath, files, info, tuiDirectCoreRatchetCeilings)
}

// AnalyzePackageWithRatchet runs type-aware architecture rules with caller-supplied
// TUI core-coupling ratchet ceilings (used by unit tests to verify enforcement).
func AnalyzePackageWithRatchet(fset *token.FileSet, root, pkgPath string, files []*ast.File, info *types.Info, ceilings map[string]int) []Violation {
	var out []Violation
	switch pkgPath {
	case "dodo/internal/tui":
		for _, file := range files {
			out = append(out, analyzeTUIFile(fset, root, file, info)...)
		}
		out = append(out, checkTUIRatchet(fset, root, files, info, ceilings)...)
	case "dodo/internal/cli":
		for _, file := range files {
			out = append(out, analyzeCLIFile(fset, root, file, info)...)
		}
	}
	sortViolations(out)
	return out
}

var tuiGiantPortCompatFiles = map[string]bool{
	"internal/tui/ports.go":          true,
	"internal/tui/app.go":            true,
	"internal/tui/compat_manager.go": true,
}

func isTUIGiantPortCompatFile(rel string) bool {
	return tuiGiantPortCompatFiles[rel]
}

func isTUIManagerCompatFile(rel string) bool {
	return rel == "internal/tui/compat_manager.go"
}

func analyzeTUIFile(fset *token.FileSet, root string, file *ast.File, info *types.Info) []Violation {
	var out []Violation
	filePath := relFile(root, fset.Position(file.Package).Filename)
	allowGiantPorts := isTUIGiantPortCompatFile(filePath)
	allowDirectManager := isTUIManagerCompatFile(filePath)
	allowMgrField := tuiMgrFieldCompatFiles[filePath]
	ast.Inspect(file, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.AssignStmt:
			out = append(out, checkTUILayoutMutation(fset, root, node, info)...)
		case *ast.IncDecStmt:
			out = append(out, checkTUILayoutIncDec(fset, root, node, info)...)
		case *ast.UnaryExpr:
			out = append(out, checkTUILayoutAddrOf(fset, root, node, info)...)
		case *ast.KeyValueExpr:
			if !allowMgrField {
				if keyIdent, ok := node.Key.(*ast.Ident); ok && keyIdent.Name == "mgr" {
					if obj, ok := info.Uses[keyIdent].(*types.Var); ok && obj.IsField() && obj.Pkg() != nil && obj.Pkg().Path() == "dodo/internal/tui" {
						pos := fset.Position(keyIdent.Pos())
						out = append(out, Violation{
							Rule:        "tui-no-direct-manager-field",
							File:        relFile(root, pos.Filename),
							Line:        pos.Line,
							Target:      "(*dodo/internal/tui.App).mgr",
							Recommended: "check or call the corresponding narrow port accessor (e.g. a.workspaceQueryPort(), a.inboxPort(), a.layoutPort())",
						})
					}
				}
			}
		case *ast.SelectorExpr:
			if sel, ok := info.Selections[node]; ok {
				if sel.Kind() == types.MethodVal || sel.Kind() == types.MethodExpr {
					if v, bad := checkTUIMethodSelection(fset, root, node, sel, allowGiantPorts, allowDirectManager); bad {
						out = append(out, v)
					}
					return true
				}
				if sel.Kind() == types.FieldVal {
					if decl := fieldDeclaringNamed(sel); decl != nil && decl.Obj() != nil && decl.Obj().Pkg() != nil {
						declPkg := decl.Obj().Pkg().Path()
						declName := decl.Obj().Name()
						fieldName := sel.Obj().Name()
						if !allowMgrField && declPkg == "dodo/internal/tui" && declName == "App" && fieldName == "mgr" {
							pos := fset.Position(node.Sel.Pos())
							out = append(out, Violation{
								Rule:        "tui-no-direct-manager-field",
								File:        relFile(root, pos.Filename),
								Line:        pos.Line,
								Target:      "(*dodo/internal/tui.App).mgr",
								Recommended: "check or call the corresponding narrow port accessor (e.g. a.workspaceQueryPort(), a.inboxPort(), a.layoutPort())",
							})
						} else if !allowGiantPorts && declPkg == "dodo/internal/tui" && declName == "App" && (fieldName == "groups" || fieldName == "git") {
							pos := fset.Position(node.Sel.Pos())
							rec := "a.groupQueryPort() / a.groupMemberPort() / a.groupMessagingPort() / a.groupDispatchPort()"
							if fieldName == "git" {
								rec = "a.gitBranchPort() / a.gitStagingPort() / a.gitHistoryPort() / a.gitPRPort() / a.gitIssuePort() / a.gitWorktreePort()"
							}
							out = append(out, Violation{
								Rule:        "tui-no-composed-giant-port",
								File:        relFile(root, pos.Filename),
								Line:        pos.Line,
								Target:      "(*dodo/internal/tui.App)." + fieldName,
								Recommended: rec,
							})
						} else if declPkg == "dodo/internal/group" && declName == "Store" {
							pos := fset.Position(node.Sel.Pos())
							out = append(out, Violation{
								Rule:        "tui-no-group-store",
								File:        relFile(root, pos.Filename),
								Line:        pos.Line,
								Target:      "(*dodo/internal/group.Store)." + fieldName,
								Recommended: "tui.GroupPort / tui.GroupQueryPort / tui.GroupMemberPort (via core.GroupService)",
							})
						} else if !allowDirectManager && declPkg == "dodo/internal/core" && declName == "WorkspaceManager" {
							pos := fset.Position(node.Sel.Pos())
							out = append(out, Violation{
								Rule:        "tui-no-direct-manager",
								File:        relFile(root, pos.Filename),
								Line:        pos.Line,
								Target:      "(*dodo/internal/core.WorkspaceManager)." + fieldName,
								Recommended: "narrow consumer-owned TUI ports (ports.go / ports_extended.go, wired via compat_manager.go)",
							})
						}
					}
					return true
				}
			}
			// Package-qualified function or symbol reference (immune to import aliases).
			if obj := info.Uses[node.Sel]; obj != nil {
				if v, bad := checkTUIPackageObject(fset, root, node.Sel.Pos(), obj); bad {
					out = append(out, v)
				}
			}
		case *ast.Ident:
			// Also catches dot-imported package functions and direct references to
			// composed giant GroupPort/GitPort outside compatibility adapter files.
			obj := info.Uses[node]
			if obj == nil {
				return true
			}
			if fn, ok := obj.(*types.Func); ok && fn.Type() != nil {
				if sig, ok := fn.Type().(*types.Signature); ok && sig.Recv() == nil {
					if v, bad := checkTUIPackageObject(fset, root, node.Pos(), fn); bad {
						out = append(out, v)
					}
				}
			}
			if !allowGiantPorts {
				if tn, ok := obj.(*types.TypeName); ok && tn.Pkg() != nil && tn.Pkg().Path() == "dodo/internal/tui" {
					if tn.Name() == "GroupPort" || tn.Name() == "GitPort" {
						pos := fset.Position(node.Pos())
						rec := "narrow GroupQueryPort / GroupMemberPort / GroupMessagingPort / GroupDispatchPort"
						if tn.Name() == "GitPort" {
							rec = "narrow GitBranchPort / GitStagingPort / GitHistoryPort / GitPRPort / GitIssuePort / GitWorktreePort"
						}
						out = append(out, Violation{
							Rule:        "tui-no-composed-giant-port",
							File:        relFile(root, pos.Filename),
							Line:        pos.Line,
							Target:      "dodo/internal/tui." + tn.Name(),
							Recommended: rec,
						})
					}
				}
			}
		}
		return true
	})
	return dedupeViolations(out)
}

func checkTUIMethodSelection(fset *token.FileSet, root string, node *ast.SelectorExpr, sel *types.Selection, allowGiantPorts, allowDirectManager bool) (Violation, bool) {
	// Promoted methods are selected on the outer struct, but the declared
	// receiver still identifies the package and type owning the operation.
	sig, ok := sel.Obj().Type().(*types.Signature)
	if !ok || sig.Recv() == nil {
		return Violation{}, false
	}
	named, isPtr := unwrapNamedType(sig.Recv().Type())
	if named == nil || named.Obj() == nil || named.Obj().Pkg() == nil {
		return Violation{}, false
	}
	recvPkg := named.Obj().Pkg().Path()
	recvName := named.Obj().Name()
	methodName := sel.Obj().Name()

	recvFmt := recvPkg + "." + recvName
	if isPtr {
		recvFmt = "*" + recvFmt
	}

	// Rule 0: forbid calling composed giant port accessors a.groupPort()/a.gitPort()
	// outside compatibility adapter files (ports.go, app.go).
	if !allowGiantPorts && recvPkg == "dodo/internal/tui" && recvName == "App" && (methodName == "groupPort" || methodName == "gitPort") {
		pos := fset.Position(node.Sel.Pos())
		rec := "a.groupQueryPort() / a.groupMemberPort() / a.groupMessagingPort() / a.groupDispatchPort()"
		if methodName == "gitPort" {
			rec = "a.gitBranchPort() / a.gitStagingPort() / a.gitHistoryPort() / a.gitPRPort() / a.gitIssuePort() / a.gitWorktreePort()"
		}
		return Violation{
			Rule:        "tui-no-composed-giant-port",
			File:        relFile(root, pos.Filename),
			Line:        pos.Line,
			Target:      fmt.Sprintf("(%s).%s", recvFmt, methodName),
			Recommended: rec,
		}, true
	}

	// Rule 1: forbid ANY method call on (*dodo/internal/group.Store) while
	// allowing unrelated Store methods such as atomic.Pointer.Store / sync.Map.Store.
	if recvPkg == "dodo/internal/group" && recvName == "Store" {
		pos := fset.Position(node.Sel.Pos())
		return Violation{
			Rule:        "tui-no-group-store",
			File:        relFile(root, pos.Filename),
			Line:        pos.Line,
			Target:      fmt.Sprintf("(%s).%s", recvFmt, methodName),
			Recommended: "tui.GroupPort / tui.GroupQueryPort / tui.GroupMemberPort (via core.GroupService)",
		}, true
	}

	// Rule 2: forbid core WorkspaceManager escape hatches and direct manager calls in TUI.
	if recvPkg == "dodo/internal/core" && recvName == "WorkspaceManager" {
		if rule, forbidden := tuiForbiddenCoreMethods[methodName]; forbidden {
			pos := fset.Position(node.Sel.Pos())
			return Violation{
				Rule:        rule.Rule,
				File:        relFile(root, pos.Filename),
				Line:        pos.Line,
				Target:      fmt.Sprintf("(%s).%s", recvFmt, methodName),
				Recommended: rule.Recommended,
			}, true
		}
		if !allowDirectManager {
			pos := fset.Position(node.Sel.Pos())
			return Violation{
				Rule:        "tui-no-direct-manager",
				File:        relFile(root, pos.Filename),
				Line:        pos.Line,
				Target:      fmt.Sprintf("(%s).%s", recvFmt, methodName),
				Recommended: "narrow consumer-owned TUI ports (ports.go / ports_extended.go, wired via compat_manager.go)",
			}, true
		}
	}
	return Violation{}, false
}

func checkTUIPackageObject(fset *token.FileSet, root string, posTok token.Pos, obj types.Object) (Violation, bool) {
	fn, ok := obj.(*types.Func)
	if !ok || fn.Pkg() == nil {
		return Violation{}, false
	}
	if sig, ok := fn.Type().(*types.Signature); ok && sig.Recv() != nil {
		return Violation{}, false
	}
	full := fn.Pkg().Path() + "." + fn.Name()
	rule, forbidden := tuiForbiddenFuncs[full]
	if !forbidden {
		return Violation{}, false
	}
	pos := fset.Position(posTok)
	return Violation{
		Rule:        rule.Rule,
		File:        relFile(root, pos.Filename),
		Line:        pos.Line,
		Target:      full,
		Recommended: rule.Recommended,
	}, true
}

func analyzeCLIFile(fset *token.FileSet, root string, file *ast.File, info *types.Info) []Violation {
	var out []Violation
	for _, decl := range file.Decls {
		gd, ok := decl.(*ast.GenDecl)
		if !ok || gd.Tok != token.VAR {
			continue
		}
		for _, spec := range gd.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			for _, ident := range vs.Names {
				if ident.Name == "_" {
					continue
				}
				varObj, _ := info.Defs[ident].(*types.Var)
				badByName := cliForbiddenGlobalNames[ident.Name]
				typeDesc := ""
				badByType := false
				if varObj != nil {
					if desc, bad := findForbiddenCLIGlobalType(varObj.Type(), map[types.Type]bool{}); bad {
						typeDesc = desc
						badByType = true
					}
				}
				if !badByName && !badByType {
					continue
				}
				pos := fset.Position(ident.Pos())
				target := "var " + ident.Name
				if typeDesc != "" {
					target += " (" + typeDesc + ")"
				}
				out = append(out, Violation{
					Rule:        "cli-no-mutable-globals",
					File:        relFile(root, pos.Filename),
					Line:        pos.Line,
					Target:      target,
					Recommended: "inject via cli.Options / cli.New(Options{Build, Hooks, Client, Env})",
				})
			}
		}
	}
	return out
}

func findForbiddenCLIGlobalType(t types.Type, seen map[types.Type]bool) (string, bool) {
	if t == nil || seen[t] {
		return "", false
	}
	seen[t] = true
	t = types.Unalias(t)
	switch cur := t.(type) {
	case *types.Pointer:
		return findForbiddenCLIGlobalType(cur.Elem(), seen)
	case *types.Slice:
		return findForbiddenCLIGlobalType(cur.Elem(), seen)
	case *types.Array:
		return findForbiddenCLIGlobalType(cur.Elem(), seen)
	case *types.Chan:
		return findForbiddenCLIGlobalType(cur.Elem(), seen)
	case *types.Map:
		if desc, ok := findForbiddenCLIGlobalType(cur.Key(), seen); ok {
			return desc, true
		}
		return findForbiddenCLIGlobalType(cur.Elem(), seen)
	case *types.Struct:
		for i := 0; i < cur.NumFields(); i++ {
			if desc, ok := findForbiddenCLIGlobalType(cur.Field(i).Type(), seen); ok {
				return desc, true
			}
		}
		return "", false
	case *types.Named:
		if cur.Obj() != nil && cur.Obj().Pkg() != nil {
			desc := cur.Obj().Pkg().Path() + "." + cur.Obj().Name()
			if cliForbiddenGlobalTypes[desc] {
				return desc, true
			}
		}
		if args := cur.TypeArgs(); args != nil {
			for i := 0; i < args.Len(); i++ {
				if desc, ok := findForbiddenCLIGlobalType(args.At(i), seen); ok {
					return desc, true
				}
			}
		}
		return findForbiddenCLIGlobalType(cur.Underlying(), seen)
	default:
		return "", false
	}
}

func fieldDeclaringNamed(sel *types.Selection) *types.Named {
	if sel == nil || sel.Kind() != types.FieldVal {
		return nil
	}
	t := sel.Recv()
	idx := sel.Index()
	for i := 0; i < len(idx)-1; i++ {
		t = types.Unalias(t)
		if ptr, ok := t.(*types.Pointer); ok {
			t = types.Unalias(ptr.Elem())
		}
		st, ok := t.Underlying().(*types.Struct)
		if !ok || idx[i] < 0 || idx[i] >= st.NumFields() {
			return nil
		}
		t = st.Field(idx[i]).Type()
	}
	named, _ := unwrapNamedType(t)
	return named
}

func unwrapNamedType(t types.Type) (*types.Named, bool) {
	if t == nil {
		return nil, false
	}
	t = types.Unalias(t)
	isPtr := false
	if ptr, ok := t.(*types.Pointer); ok {
		isPtr = true
		t = types.Unalias(ptr.Elem())
	}
	named, ok := t.(*types.Named)
	return named, ok && isPtr
}

func relFile(root, filename string) string {
	if root != "" && filename != "" {
		candFile := filename
		if realFile, err := filepath.EvalSymlinks(filename); err == nil {
			candFile = realFile
		}
		candRoot := root
		if realRoot, err := filepath.EvalSymlinks(root); err == nil {
			candRoot = realRoot
		}
		if rel, err := filepath.Rel(candRoot, candFile); err == nil && !strings.HasPrefix(rel, "..") {
			return filepath.ToSlash(rel)
		}
		if rel, err := filepath.Rel(root, filename); err == nil && !strings.HasPrefix(rel, "..") {
			return filepath.ToSlash(rel)
		}
	}
	return filepath.ToSlash(filename)
}

func dedupeViolations(in []Violation) []Violation {
	if len(in) <= 1 {
		return in
	}
	seen := make(map[string]bool, len(in))
	out := make([]Violation, 0, len(in))
	for _, v := range in {
		key := fmt.Sprintf("%s|%d|%s|%s", v.File, v.Line, v.Rule, v.Target)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, v)
	}
	return out
}

func sortViolations(vs []Violation) {
	sort.Slice(vs, func(i, j int) bool {
		if vs[i].File != vs[j].File {
			return vs[i].File < vs[j].File
		}
		if vs[i].Line != vs[j].Line {
			return vs[i].Line < vs[j].Line
		}
		if vs[i].Rule != vs[j].Rule {
			return vs[i].Rule < vs[j].Rule
		}
		return vs[i].Target < vs[j].Target
	})
}
