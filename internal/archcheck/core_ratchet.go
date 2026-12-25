package archcheck

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// CoreStructCeiling defines strict zero-slack upper bounds on a core struct's
// direct method and field counts so God Objects cannot re-accumulate.
type CoreStructCeiling struct {
	RelDir     string
	StructName string
	MaxMethods int
	MaxFields  int
}

// CorePackageCeiling bounds internal/core root package sprawl and FanOut.
type CorePackageCeiling struct {
	MaxProdFiles           int
	MaxExternalDodoImports int // direct dodo/* imports outside dodo/internal/core/*
	MaxTerminalImportFiles int // prod files in internal/core importing dodo/internal/terminal
}

var defaultCoreStructCeilings = []CoreStructCeiling{
	{
		RelDir:     "internal/core/agentctrl",
		StructName: "AgentController",
		MaxMethods: 45,
		MaxFields:  20,
	},
	{
		RelDir:     "internal/core",
		StructName: "WorkspaceManager",
		MaxMethods: 155,
		MaxFields:  47,
	},
}

var defaultCorePackageCeiling = CorePackageCeiling{
	MaxProdFiles:           50,
	MaxExternalDodoImports: 11,
	MaxTerminalImportFiles: 17,
}

// checkCoreArchitectureRatchets enforces structural size, FanOut, and terminal
// containment ratchets across internal/core and internal/core/agentctrl.
func checkCoreArchitectureRatchets(root string) ([]Violation, error) {
	return checkCoreArchitectureRatchetsWith(root, defaultCoreStructCeilings, defaultCorePackageCeiling)
}

func checkCoreArchitectureRatchetsWith(root string, structCeilings []CoreStructCeiling, pkgCeiling CorePackageCeiling) ([]Violation, error) {
	var out []Violation
	for _, sc := range structCeilings {
		vs, err := checkStructCeiling(root, sc)
		if err != nil {
			return nil, err
		}
		out = append(out, vs...)
	}
	pkgVs, err := checkCorePackageCeiling(root, pkgCeiling)
	if err != nil {
		return nil, err
	}
	out = append(out, pkgVs...)
	return out, nil
}

func checkStructCeiling(root string, sc CoreStructCeiling) ([]Violation, error) {
	dir := filepath.Join(root, filepath.FromSlash(sc.RelDir))
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	fset := token.NewFileSet()
	methods := 0
	fields := 0
	structFile := sc.RelDir
	structLine := 1

	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		full := filepath.Join(dir, name)
		f, err := parser.ParseFile(fset, full, nil, 0)
		if err != nil {
			return nil, fmt.Errorf("parse %s: %w", full, err)
		}
		for _, decl := range f.Decls {
			switch d := decl.(type) {
			case *ast.GenDecl:
				if d.Tok != token.TYPE {
					continue
				}
				for _, spec := range d.Specs {
					ts, ok := spec.(*ast.TypeSpec)
					if !ok || ts.Name == nil || ts.Name.Name != sc.StructName {
						continue
					}
					st, ok := ts.Type.(*ast.StructType)
					if !ok || st.Fields == nil {
						continue
					}
					pos := fset.Position(ts.Pos())
					structFile = relFile(root, pos.Filename)
					structLine = pos.Line
					for _, fld := range st.Fields.List {
						if len(fld.Names) == 0 {
							fields++
						} else {
							fields += len(fld.Names)
						}
					}
				}
			case *ast.FuncDecl:
				if d.Recv == nil || len(d.Recv.List) == 0 {
					continue
				}
				if recvTypeName(d.Recv.List[0].Type) == sc.StructName {
					methods++
				}
			}
		}
	}

	var out []Violation
	if sc.MaxMethods > 0 && methods > sc.MaxMethods {
		out = append(out, Violation{
			Rule:        "core-struct-method-ratchet",
			File:        structFile,
			Line:        structLine,
			Target:      fmt.Sprintf("%s.%s has %d methods (> ceiling %d)", sc.RelDir, sc.StructName, methods, sc.MaxMethods),
			Recommended: "delegate cohesive responsibilities to collaborator structs or strict-DAG subpackages",
		})
	}
	if sc.MaxFields > 0 && fields > sc.MaxFields {
		out = append(out, Violation{
			Rule:        "core-struct-field-ratchet",
			File:        structFile,
			Line:        structLine,
			Target:      fmt.Sprintf("%s.%s has %d fields (> ceiling %d)", sc.RelDir, sc.StructName, fields, sc.MaxFields),
			Recommended: "group cohesive state into dedicated collaborator structs instead of expanding the aggregate struct",
		})
	}
	return out, nil
}

func recvTypeName(expr ast.Expr) string {
	switch t := expr.(type) {
	case *ast.Ident:
		return t.Name
	case *ast.StarExpr:
		return recvTypeName(t.X)
	case *ast.IndexExpr:
		return recvTypeName(t.X)
	case *ast.IndexListExpr:
		return recvTypeName(t.X)
	default:
		return ""
	}
}

func checkCorePackageCeiling(root string, ceiling CorePackageCeiling) ([]Violation, error) {
	coreDir := filepath.Join(root, "internal", "core")
	entries, err := os.ReadDir(coreDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	fset := token.NewFileSet()
	prodFiles := 0
	externalDodoImports := make(map[string]struct{})
	termFiles := 0

	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		prodFiles++
		full := filepath.Join(coreDir, name)
		f, err := parser.ParseFile(fset, full, nil, parser.ImportsOnly)
		if err != nil {
			return nil, fmt.Errorf("parse imports %s: %w", full, err)
		}
		importsTerminal := false
		for _, imp := range f.Imports {
			if imp.Path == nil {
				continue
			}
			pathVal, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				continue
			}
			if pathVal == "dodo/internal/terminal" {
				importsTerminal = true
			}
			if strings.HasPrefix(pathVal, "dodo/") && !strings.HasPrefix(pathVal, "dodo/internal/core/") {
				externalDodoImports[pathVal] = struct{}{}
			}
		}
		if importsTerminal {
			termFiles++
		}
	}

	var out []Violation
	if ceiling.MaxProdFiles > 0 && prodFiles > ceiling.MaxProdFiles {
		out = append(out, Violation{
			Rule:        "core-prod-file-ratchet",
			File:        "internal/core",
			Line:        1,
			Target:      fmt.Sprintf("internal/core has %d production files (> ceiling %d)", prodFiles, ceiling.MaxProdFiles),
			Recommended: "place new vertical capabilities in strict-DAG internal/core/* subpackages or internal/server",
		})
	}
	if ceiling.MaxExternalDodoImports > 0 && len(externalDodoImports) > ceiling.MaxExternalDodoImports {
		names := make([]string, 0, len(externalDodoImports))
		for k := range externalDodoImports {
			names = append(names, k)
		}
		sort.Strings(names)
		out = append(out, Violation{
			Rule:        "core-fanout-ratchet",
			File:        "internal/core",
			Line:        1,
			Target:      fmt.Sprintf("internal/core imports %d external dodo/* packages (> ceiling %d): %s", len(names), ceiling.MaxExternalDodoImports, strings.Join(names, ", ")),
			Recommended: "isolate external dependencies inside dedicated internal/core/* subpackages or internal/server",
		})
	}
	if ceiling.MaxTerminalImportFiles > 0 && termFiles > ceiling.MaxTerminalImportFiles {
		out = append(out, Violation{
			Rule:        "core-terminal-spread-ratchet",
			File:        "internal/core",
			Line:        1,
			Target:      fmt.Sprintf("%d internal/core prod files import dodo/internal/terminal (> ceiling %d)", termFiles, ceiling.MaxTerminalImportFiles),
			Recommended: "route terminal operations through internal/core/termctrl instead of spreading internal/terminal imports",
		})
	}
	return out, nil
}
