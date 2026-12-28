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

// CheckModule type-checks production Go files in dodo/internal/cli using real
// Go compiler export data (`go list -export`) and runs core/retirement ratchets,
// returning all detected architecture violations sorted by file and line.
func CheckModule(root string) ([]Violation, error) {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	if realRoot, evalErr := filepath.EvalSymlinks(absRoot); evalErr == nil {
		absRoot = realRoot
	}
	cmd := exec.Command("go", "list", "-export", "-json", "-deps", "./internal/cli")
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
		if pkg.ImportPath == "dodo/internal/cli" {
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
	if spec, ok := targets["dodo/internal/cli"]; ok && len(spec.GoFiles) > 0 {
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
		cfg := types.Config{Importer: imp}
		if _, err := cfg.Check("dodo/internal/cli", fset, files, info); err != nil {
			return nil, fmt.Errorf("type-check dodo/internal/cli: %w", err)
		}
		all = append(all, AnalyzePackage(fset, absRoot, "dodo/internal/cli", files, info)...)
	}

	tuiRetiredVs, err := checkLegacyTUIRetired(absRoot)
	if err != nil {
		return nil, err
	}
	all = append(all, tuiRetiredVs...)

	nativeRetiredVs, err := checkNativeAgentRetired(absRoot)
	if err != nil {
		return nil, err
	}
	all = append(all, nativeRetiredVs...)

	coreDaemonVs, err := checkCoreDaemonImportAllowlist(absRoot)
	if err != nil {
		return nil, err
	}
	all = append(all, coreDaemonVs...)

	coreRatchetVs, err := checkCoreArchitectureRatchets(absRoot)
	if err != nil {
		return nil, err
	}
	all = append(all, coreRatchetVs...)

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
// type-checked Go package.
func AnalyzePackage(fset *token.FileSet, root, pkgPath string, files []*ast.File, info *types.Info) []Violation {
	var out []Violation
	if pkgPath == "dodo/internal/cli" {
		for _, file := range files {
			out = append(out, analyzeCLIFile(fset, root, file, info)...)
		}
	}
	sortViolations(out)
	return out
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
