package archcheck

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"sort"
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
