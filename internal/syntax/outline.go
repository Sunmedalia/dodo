package syntax

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"regexp"
	"strings"
)

// OutlineSymbol describes a top-level or member declaration with 0-based inclusive line bounds.
type OutlineSymbol struct {
	Kind      string
	Name      string
	StartLine int
	EndLine   int
}

// CompletionSymbol describes a named declaration indexed for RepoMap.
type CompletionSymbol struct {
	Name    string
	Owner   string
	Detail  string
	IsLocal bool
}

// Document holds parsed outline information for one source file.
type Document struct {
	path    string
	source  []byte
	symbols []OutlineSymbol
}

// Open parses source declarations for path. Returns nil for unsupported binary/unknown formats.
func Open(path string, source []byte) *Document {
	if !IsOutlineSupported(path) {
		return nil
	}
	syms := outlineSource(path, source)
	return &Document{
		path:    path,
		source:  source,
		symbols: syms,
	}
}

func (d *Document) Close() {}

// Outline returns up to maxSymbols declarations and whether the result was truncated.
func (d *Document) Outline(maxSymbols int) ([]OutlineSymbol, bool) {
	if d == nil {
		return nil, false
	}
	if maxSymbols > 0 && len(d.symbols) > maxSymbols {
		out := make([]OutlineSymbol, maxSymbols)
		copy(out, d.symbols[:maxSymbols])
		return out, true
	}
	out := make([]OutlineSymbol, len(d.symbols))
	copy(out, d.symbols)
	return out, false
}

// ScanCodeDeclarations extracts top-level and member declarations for RepoMap indexing.
func ScanCodeDeclarations(path string, source []byte) []CompletionSymbol {
	syms := outlineSource(path, source)
	out := make([]CompletionSymbol, 0, len(syms))
	for _, s := range syms {
		owner, name := "", s.Name
		if dot := strings.LastIndexByte(s.Name, '.'); dot > 0 {
			owner = s.Name[:dot]
			name = s.Name[dot+1:]
		} else if sep := strings.LastIndex(s.Name, "::"); sep > 0 {
			owner = s.Name[:sep]
			name = s.Name[sep+2:]
		}
		out = append(out, CompletionSymbol{
			Name:   name,
			Owner:  owner,
			Detail: s.Kind,
		})
	}
	return out
}

// IsOutlineSupported reports whether path has a supported declaration outliner.
func IsOutlineSupported(path string) bool {
	ext := strings.ToLower(filepath.Ext(path))
	switch ext {
	case ".go", ".py", ".pyi", ".ts", ".tsx", ".js", ".jsx", ".mjs", ".cjs",
		".rs", ".c", ".cc", ".cpp", ".h", ".hpp", ".java", ".kt", ".cs", ".swift", ".rb", ".php", ".sh", ".bash", ".zsh":
		return true
	}
	return false
}

func outlineSource(path string, source []byte) []OutlineSymbol {
	ext := strings.ToLower(filepath.Ext(path))
	switch ext {
	case ".go":
		if syms, ok := outlineGo(path, source); ok {
			return syms
		}
	case ".py", ".pyi":
		return outlinePython(string(source))
	case ".rb":
		return outlineRuby(string(source))
	}
	return outlineBraceLanguage(ext, string(source))
}

func outlineGo(path string, source []byte) ([]OutlineSymbol, bool) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, source, 0)
	if err != nil && file == nil {
		return nil, false
	}
	var out []OutlineSymbol
	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			start := fset.Position(d.Pos()).Line - 1
			end := fset.Position(d.End()).Line - 1
			if d.Recv != nil && len(d.Recv.List) > 0 {
				recv := exprTypeName(d.Recv.List[0].Type)
				out = append(out, OutlineSymbol{
					Kind:      "method",
					Name:      fmt.Sprintf("%s.%s()", recv, d.Name.Name),
					StartLine: start,
					EndLine:   end,
				})
			} else {
				out = append(out, OutlineSymbol{
					Kind:      "func",
					Name:      d.Name.Name + "()",
					StartLine: start,
					EndLine:   end,
				})
			}
		case *ast.GenDecl:
			if d.Tok != token.TYPE {
				continue
			}
			for _, spec := range d.Specs {
				ts, ok := spec.(*ast.TypeSpec)
				if !ok {
					continue
				}
				kind := "type"
				switch ts.Type.(type) {
				case *ast.StructType:
					kind = "struct"
				case *ast.InterfaceType:
					kind = "interface"
				}
				start := fset.Position(ts.Pos()).Line - 1
				end := fset.Position(ts.End()).Line - 1
				out = append(out, OutlineSymbol{
					Kind:      kind,
					Name:      ts.Name.Name,
					StartLine: start,
					EndLine:   end,
				})
			}
		}
	}
	return out, true
}

func exprTypeName(e ast.Expr) string {
	switch t := e.(type) {
	case *ast.Ident:
		return t.Name
	case *ast.StarExpr:
		return exprTypeName(t.X)
	case *ast.IndexExpr:
		return exprTypeName(t.X)
	case *ast.IndexListExpr:
		return exprTypeName(t.X)
	case *ast.SelectorExpr:
		return t.Sel.Name
	}
	return ""
}

var (
	rePyClass = regexp.MustCompile(`^(\s*)class\s+([A-Za-z_][A-Za-z0-9_]*)`)
	rePyDef   = regexp.MustCompile(`^(\s*)(?:async\s+)?def\s+([A-Za-z_][A-Za-z0-9_]*)`)
)

func outlinePython(src string) []OutlineSymbol {
	lines := splitLines(src)
	var out []OutlineSymbol
	type classFrame struct {
		name   string
		indent int
	}
	var stack []classFrame

	findEnd := func(start, indent int) int {
		end := start
		for j := start + 1; j < len(lines); j++ {
			t := strings.TrimSpace(lines[j])
			if t == "" || strings.HasPrefix(t, "#") {
				continue
			}
			ind := leadingIndent(lines[j])
			if ind <= indent {
				break
			}
			end = j
		}
		return end
	}

	popToIndent := func(ind int) {
		for len(stack) > 0 && ind <= stack[len(stack)-1].indent {
			stack = stack[:len(stack)-1]
		}
	}
	qualify := func(name string) string {
		if len(stack) == 0 {
			return name
		}
		parts := make([]string, 0, len(stack)+1)
		for _, f := range stack {
			parts = append(parts, f.name)
		}
		parts = append(parts, name)
		return strings.Join(parts, ".")
	}

	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if m := rePyClass.FindStringSubmatch(line); m != nil {
			ind := leadingIndent(line)
			popToIndent(ind)
			qname := qualify(m[2])
			out = append(out, OutlineSymbol{
				Kind:      "class",
				Name:      qname,
				StartLine: i,
				EndLine:   findEnd(i, ind),
			})
			stack = append(stack, classFrame{name: m[2], indent: ind})
			continue
		}
		if m := rePyDef.FindStringSubmatch(line); m != nil {
			ind := leadingIndent(line)
			popToIndent(ind)
			kind := "func"
			name := m[2] + "()"
			if len(stack) > 0 {
				kind = "method"
				name = qualify(m[2]) + "()"
			}
			out = append(out, OutlineSymbol{
				Kind:      kind,
				Name:      name,
				StartLine: i,
				EndLine:   findEnd(i, ind),
			})
		}
	}
	return out
}

var (
	reRbModule = regexp.MustCompile(`^\s*module\s+([A-Z][A-Za-z0-9_:]*)`)
	reRbClass  = regexp.MustCompile(`^\s*class\s+([A-Z][A-Za-z0-9_:]*)`)
	reRbDef    = regexp.MustCompile(`^\s*def\s+((?:self\.)?[A-Za-z_][A-Za-z0-9_]*[!?=]?)`)
	reRbOpener = regexp.MustCompile(`^\s*(?:module|class|def|if|unless|case|while|until|for|begin)\b`)
	reRbDo     = regexp.MustCompile(`\bdo(?:\s*\|[^|]*\|)?\s*(?:#.*)?$`)
	reRbEnd    = regexp.MustCompile(`^\s*end\b`)
)

func outlineRuby(src string) []OutlineSymbol {
	lines := splitLines(src)
	var out []OutlineSymbol
	type rbFrame struct {
		name   string
		endRow int
	}
	var owners []rbFrame

	findRubyEnd := func(start int) int {
		depth := 0
		for j := start; j < len(lines); j++ {
			code := stripHashComment(lines[j])
			if strings.TrimSpace(code) == "" {
				continue
			}
			// Ruby single-line endless method: def foo = expr
			if j == start && reRbDef.MatchString(code) && strings.Contains(code, "=") && !strings.Contains(code, "==") && !strings.HasSuffix(strings.TrimSpace(code), "do") {
				if idx := strings.Index(code, ")"); idx >= 0 && strings.Contains(code[idx:], "=") {
					return start
				}
			}
			if reRbOpener.MatchString(code) {
				depth++
			}
			if reRbDo.MatchString(code) {
				depth++
			}
			if reRbEnd.MatchString(code) {
				depth--
				if depth <= 0 {
					return j
				}
			}
		}
		return start
	}

	popExpired := func(row int) {
		for len(owners) > 0 && row > owners[len(owners)-1].endRow {
			owners = owners[:len(owners)-1]
		}
	}
	qualify := func(name string) string {
		if len(owners) == 0 {
			return name
		}
		return owners[len(owners)-1].name + "." + name
	}

	for i, line := range lines {
		popExpired(i)
		code := stripHashComment(line)
		if strings.TrimSpace(code) == "" {
			continue
		}
		if m := reRbModule.FindStringSubmatch(code); m != nil {
			end := findRubyEnd(i)
			q := qualify(m[1])
			out = append(out, OutlineSymbol{Kind: "module", Name: q, StartLine: i, EndLine: end})
			owners = append(owners, rbFrame{name: q, endRow: end})
			continue
		}
		if m := reRbClass.FindStringSubmatch(code); m != nil {
			end := findRubyEnd(i)
			q := qualify(m[1])
			out = append(out, OutlineSymbol{Kind: "class", Name: q, StartLine: i, EndLine: end})
			owners = append(owners, rbFrame{name: q, endRow: end})
			continue
		}
		if m := reRbDef.FindStringSubmatch(code); m != nil {
			end := findRubyEnd(i)
			kind := "func"
			name := m[1] + "()"
			if len(owners) > 0 {
				kind = "method"
				name = qualify(m[1]) + "()"
			}
			out = append(out, OutlineSymbol{Kind: kind, Name: name, StartLine: i, EndLine: end})
		}
	}
	return out
}

func leadingIndent(line string) int {
	n := 0
	for i := 0; i < len(line); i++ {
		if line[i] == ' ' {
			n++
		} else if line[i] == '\t' {
			n += 4
		} else {
			break
		}
	}
	return n
}

func splitLines(src string) []string {
	return strings.Split(strings.ReplaceAll(src, "\r\n", "\n"), "\n")
}

func stripHashComment(line string) string {
	inSingle, inDouble, esc := false, false, false
	for i := 0; i < len(line); i++ {
		ch := line[i]
		if esc {
			esc = false
			continue
		}
		if (inSingle || inDouble) && ch == '\\' {
			esc = true
			continue
		}
		if ch == '\'' && !inDouble {
			inSingle = !inSingle
		} else if ch == '"' && !inSingle {
			inDouble = !inDouble
		} else if ch == '#' && !inSingle && !inDouble {
			return line[:i]
		}
	}
	return line
}
