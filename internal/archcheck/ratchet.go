package archcheck

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// tuiMgrFieldCompatFiles are the only production files in dodo/internal/tui
// permitted to access (*tui.App).mgr directly (for compatibility port wiring
// and default DaemonHost fallback).
var tuiMgrFieldCompatFiles = map[string]bool{
	"internal/tui/app.go":            true,
	"internal/tui/app_daemon.go":     true,
	"internal/tui/ports.go":          true,
	"internal/tui/ports_extended.go": true,
	"internal/tui/compat_manager.go": true,
}

// tuiDirectCoreRatchetCeilings locks the maximum allowed count of direct
// field/method selections on concrete core/terminal types across all production
// files of dodo/internal/tui (excluding compat_manager.go). Ceilings are pinned
// to the exact current baseline (zero slack) and should only move downward as
// workflows migrate to narrow ports or internal/tui/clientapp.
var tuiDirectCoreRatchetCeilings = map[string]int{
	"dodo/internal/core.AgentController":  78,
	"dodo/internal/core.ReviewController": 39,
	"dodo/internal/core.FilesController":  17,
	"dodo/internal/core.TerminalTab":      230,
	"dodo/internal/core.TerminalTab.VTMu": 68,
	"dodo/internal/terminal.Session":      64,
	"dodo/internal/core.Workspace":        190,
	"dodo/internal/core.Pane":             296,
}

type ratchetHit struct {
	file string
	line int
}

// CountTUICoreSelections counts direct field and method selections on tracked
// concrete core/terminal types across production files of dodo/internal/tui.
func CountTUICoreSelections(fset *token.FileSet, root string, files []*ast.File, info *types.Info) map[string]int {
	counts, _ := collectTUIRatchetHits(fset, root, files, info, tuiDirectCoreRatchetCeilings)
	return counts
}

func checkTUIRatchet(fset *token.FileSet, root string, files []*ast.File, info *types.Info, ceilings map[string]int) []Violation {
	if len(ceilings) == 0 {
		return nil
	}
	counts, lastHits := collectTUIRatchetHits(fset, root, files, info, ceilings)
	keys := make([]string, 0, len(ceilings))
	for k := range ceilings {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var out []Violation
	for _, k := range keys {
		ceiling := ceilings[k]
		if count := counts[k]; count > ceiling {
			hit := lastHits[k]
			out = append(out, Violation{
				Rule:        "tui-core-coupling-ratchet",
				File:        hit.file,
				Line:        hit.line,
				Target:      fmt.Sprintf("%s direct selections (%d > ceiling %d)", k, count, ceiling),
				Recommended: "route through narrow tui ports or migrate view to internal/tui/clientapp + internal/appport",
			})
		}
	}
	return out
}

func collectTUIRatchetHits(fset *token.FileSet, root string, files []*ast.File, info *types.Info, ceilings map[string]int) (map[string]int, map[string]ratchetHit) {
	counts := make(map[string]int, len(ceilings))
	lastHits := make(map[string]ratchetHit, len(ceilings))

	record := func(key string, pos token.Position) {
		if _, tracked := ceilings[key]; !tracked {
			return
		}
		counts[key]++
		lastHits[key] = ratchetHit{
			file: relFile(root, pos.Filename),
			line: pos.Line,
		}
	}

	for _, file := range files {
		filePath := relFile(root, fset.Position(file.Package).Filename)
		if isTUIManagerCompatFile(filePath) {
			continue
		}
		ast.Inspect(file, func(n ast.Node) bool {
			node, ok := n.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			sel, ok := info.Selections[node]
			if !ok {
				return true
			}
			var pkgPath, typeName string
			switch sel.Kind() {
			case types.MethodVal, types.MethodExpr:
				sig, ok := sel.Obj().Type().(*types.Signature)
				if !ok || sig.Recv() == nil {
					return true
				}
				named, _ := unwrapNamedType(sig.Recv().Type())
				if named == nil || named.Obj() == nil || named.Obj().Pkg() == nil {
					return true
				}
				pkgPath = named.Obj().Pkg().Path()
				typeName = named.Obj().Name()
			case types.FieldVal:
				decl := fieldDeclaringNamed(sel)
				if decl == nil || decl.Obj() == nil || decl.Obj().Pkg() == nil {
					return true
				}
				pkgPath = decl.Obj().Pkg().Path()
				typeName = decl.Obj().Name()
			default:
				return true
			}
			pos := fset.Position(node.Sel.Pos())
			typeKey := pkgPath + "." + typeName
			record(typeKey, pos)
			if sel.Kind() == types.FieldVal {
				record(typeKey+"."+sel.Obj().Name(), pos)
			}
			return true
		})
	}
	return counts, lastHits
}

func isCoreLayoutNodeStructuralField(sel *types.Selection) (string, bool) {
	if sel == nil || sel.Kind() != types.FieldVal {
		return "", false
	}
	decl := fieldDeclaringNamed(sel)
	if decl == nil || decl.Obj() == nil || decl.Obj().Pkg() == nil {
		return "", false
	}
	if decl.Obj().Pkg().Path() != "dodo/internal/core" || decl.Obj().Name() != "LayoutNode" {
		return "", false
	}
	field := sel.Obj().Name()
	switch field {
	case "Ratio", "Left", "Right", "Axis", "PaneID":
		return field, true
	}
	return "", false
}

func layoutMutationViolation(fset *token.FileSet, root string, pos token.Pos, target string) Violation {
	p := fset.Position(pos)
	return Violation{
		Rule:        "tui-no-direct-layout-mutation",
		File:        relFile(root, p.Filename),
		Line:        p.Line,
		Target:      target,
		Recommended: "tui.LayoutCommandPort.SetDividerRatio / ResizeActiveIn (via a.layoutPort())",
	}
}

func checkLayoutTargetExpr(fset *token.FileSet, root string, expr ast.Expr, info *types.Info) (Violation, bool) {
	expr = ast.Unparen(expr)
	switch e := expr.(type) {
	case *ast.SelectorExpr:
		if field, ok := isCoreLayoutNodeStructuralField(info.Selections[e]); ok {
			return layoutMutationViolation(fset, root, e.Sel.Pos(), "(*dodo/internal/core.LayoutNode)."+field), true
		}
	case *ast.StarExpr:
		if tv, ok := info.Types[e]; ok {
			if named, _ := unwrapNamedType(tv.Type); named != nil && named.Obj() != nil && named.Obj().Pkg() != nil &&
				named.Obj().Pkg().Path() == "dodo/internal/core" && named.Obj().Name() == "LayoutNode" {
				return layoutMutationViolation(fset, root, e.Pos(), "*dodo/internal/core.LayoutNode"), true
			}
		}
	}
	return Violation{}, false
}

// checkTUILayoutMutation rejects direct mutations or address-of aliases on
// (*core.LayoutNode) structural fields from internal/tui so layout tree
// mutations stay under core's lock.
func checkTUILayoutMutation(fset *token.FileSet, root string, assign *ast.AssignStmt, info *types.Info) []Violation {
	var out []Violation
	for _, lhs := range assign.Lhs {
		if v, bad := checkLayoutTargetExpr(fset, root, lhs, info); bad {
			out = append(out, v)
		}
	}
	return out
}

func checkTUILayoutIncDec(fset *token.FileSet, root string, inc *ast.IncDecStmt, info *types.Info) []Violation {
	if v, bad := checkLayoutTargetExpr(fset, root, inc.X, info); bad {
		return []Violation{v}
	}
	return nil
}

func checkTUILayoutAddrOf(fset *token.FileSet, root string, unary *ast.UnaryExpr, info *types.Info) []Violation {
	if unary.Op != token.AND {
		return nil
	}
	inner, ok := ast.Unparen(unary.X).(*ast.SelectorExpr)
	if !ok {
		return nil
	}
	if field, bad := isCoreLayoutNodeStructuralField(info.Selections[inner]); bad {
		return []Violation{layoutMutationViolation(fset, root, inner.Sel.Pos(), "&(*dodo/internal/core.LayoutNode)."+field)}
	}
	return nil
}

// checkTUIAppCompositeLit blocks initializing restricted fields (mgr, groups, git)
// on dodo/internal/tui.App composite literals outside compatibility files, without
// false-positiving on unrelated structs that happen to have a field named mgr.
func checkTUIAppCompositeLit(fset *token.FileSet, root string, lit *ast.CompositeLit, info *types.Info, allowMgrField, allowGiantPorts bool) []Violation {
	tv, ok := info.Types[lit]
	if !ok || tv.Type == nil {
		return nil
	}
	named, _ := unwrapNamedType(tv.Type)
	if named == nil || named.Obj() == nil || named.Obj().Pkg() == nil {
		return nil
	}
	if named.Obj().Pkg().Path() != "dodo/internal/tui" || named.Obj().Name() != "App" {
		return nil
	}
	st, _ := named.Underlying().(*types.Struct)
	var out []Violation
	checkField := func(fieldName string, pos token.Pos) {
		if !allowMgrField && fieldName == "mgr" {
			p := fset.Position(pos)
			out = append(out, Violation{
				Rule:        "tui-no-direct-manager-field",
				File:        relFile(root, p.Filename),
				Line:        p.Line,
				Target:      "(*dodo/internal/tui.App).mgr",
				Recommended: "check or call the corresponding narrow port accessor (e.g. a.workspaceQueryPort(), a.inboxPort(), a.layoutPort())",
			})
		} else if !allowGiantPorts && (fieldName == "groups" || fieldName == "git") {
			p := fset.Position(pos)
			rec := "a.groupQueryPort() / a.groupMemberPort() / a.groupMessagingPort() / a.groupDispatchPort()"
			if fieldName == "git" {
				rec = "a.gitBranchPort() / a.gitStagingPort() / a.gitHistoryPort() / a.gitPRPort() / a.gitIssuePort() / a.gitWorktreePort()"
			}
			out = append(out, Violation{
				Rule:        "tui-no-composed-giant-port",
				File:        relFile(root, p.Filename),
				Line:        p.Line,
				Target:      "(*dodo/internal/tui.App)." + fieldName,
				Recommended: rec,
			})
		}
	}
	for i, elt := range lit.Elts {
		if kv, ok := elt.(*ast.KeyValueExpr); ok {
			if ident, ok := kv.Key.(*ast.Ident); ok {
				checkField(ident.Name, ident.Pos())
			}
			continue
		}
		if st != nil && i < st.NumFields() {
			checkField(st.Field(i).Name(), elt.Pos())
		}
	}
	return out
}

// coreDaemonImportAllowlist enumerates the only internal/core production files
// permitted to directly import dodo/internal/daemon transport DTOs.
var coreDaemonImportAllowlist = map[string]bool{
	"internal/core/appport_local.go":              true,
	"internal/core/appport_local_domains.go":      true,
	"internal/core/appport_local_layout.go":       true,
	"internal/core/appport_local_review_tasks.go": true,
	"internal/core/appport_local_system.go":       true,
	"internal/core/daemon_host.go":                true,
	"internal/core/diagnostics.go":                true,
	"internal/core/external_hook.go":              true,
	"internal/core/external_hook_dispatch.go":     true,
	"internal/core/group_dispatch.go":             true,
	"internal/core/group_dispatch_run.go":         true,
	"internal/core/group_rpc.go":                  true,
	"internal/core/group_terminal.go":             true,
	"internal/core/inbox_rpc.go":                  true,
	"internal/core/mux_agent.go":                  true,
	"internal/core/mux_capture.go":                true,
	"internal/core/mux_events.go":                 true,
	"internal/core/mux_exec.go":                   true,
	"internal/core/mux_ids.go":                    true,
	"internal/core/mux_layout_spec.go":            true,
	"internal/core/mux_pane.go":                   true,
	"internal/core/mux_ports.go":                  true,
	"internal/core/mux_prompt.go":                 true,
	"internal/core/mux_ps.go":                     true,
	"internal/core/mux_review_rpc.go":             true,
	"internal/core/mux_rpc.go":                    true,
	"internal/core/mux_scripts.go":                true,
	"internal/core/mux_send.go":                   true,
	"internal/core/mux_session_rpc.go":            true,
	"internal/core/mux_structured_rpc.go":         true,
	"internal/core/mux_wait.go":                   true,
	"internal/core/mux_workspace.go":              true,
	"internal/core/session_restore.go":            true,
	"internal/core/session_snapshot.go":           true,
}

// checkCoreDaemonImportAllowlist uses Go's AST parser (ImportsOnly) to verify
// that no non-allowlisted internal/core production file imports dodo/internal/daemon.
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
			if err != nil || pathVal != "dodo/internal/daemon" {
				continue
			}
			if strings.HasPrefix(name, "service_") || !coreDaemonImportAllowlist[rel] {
				pos := fset.Position(imp.Pos())
				out = append(out, Violation{
					Rule:        "core-no-direct-daemon-import",
					File:        rel,
					Line:        pos.Line,
					Target:      "import dodo/internal/daemon",
					Recommended: "keep transport DTOs in mux/appport adapter files, not core business/service files",
				})
			}
		}
	}
	return out, nil
}
