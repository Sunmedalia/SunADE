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
	if !isOutlineSupported(path) {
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

// ScanCodeDeclarations extracts top-level declarations for RepoMap indexing.
func ScanCodeDeclarations(path string, source []byte) []CompletionSymbol {
	syms := outlineSource(path, source)
	out := make([]CompletionSymbol, 0, len(syms))
	for _, s := range syms {
		owner, name := "", s.Name
		if dot := strings.IndexByte(s.Name, '.'); dot > 0 {
			owner = s.Name[:dot]
			name = s.Name[dot+1:]
		}
		out = append(out, CompletionSymbol{
			Name:   name,
			Owner:  owner,
			Detail: s.Kind,
		})
	}
	return out
}

func isOutlineSupported(path string) bool {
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
	if ext == ".go" {
		if syms, ok := outlineGo(path, source); ok {
			return syms
		}
	}
	if ext == ".py" || ext == ".pyi" {
		return outlinePython(string(source))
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
	lines := strings.Split(strings.ReplaceAll(src, "\r\n", "\n"), "\n")
	var out []OutlineSymbol
	curClass := ""
	curClassIndent := -1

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

	for i, line := range lines {
		if m := rePyClass.FindStringSubmatch(line); m != nil {
			ind := len(m[1])
			curClass = m[2]
			curClassIndent = ind
			out = append(out, OutlineSymbol{
				Kind:      "class",
				Name:      m[2],
				StartLine: i,
				EndLine:   findEnd(i, ind),
			})
			continue
		}
		if m := rePyDef.FindStringSubmatch(line); m != nil {
			ind := len(m[1])
			kind := "func"
			name := m[2] + "()"
			if curClass != "" && ind > curClassIndent {
				kind = "method"
				name = curClass + "." + m[2] + "()"
			} else {
				curClass = ""
				curClassIndent = -1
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

var (
	reTSFunc  = regexp.MustCompile(`^\s*(?:export\s+)?(?:default\s+)?(?:async\s+)?function\s+([A-Za-z_$][A-Za-z0-9_$]*)`)
	reTSClass = regexp.MustCompile(`^\s*(?:export\s+)?(?:abstract\s+)?(?:class|interface|type|enum)\s+([A-Za-z_$][A-Za-z0-9_$]*)`)
	reRsDecl  = regexp.MustCompile(`^\s*(?:pub(?:\([^)]*\))?\s+)?(?:async\s+)?(fn|struct|enum|trait|impl)\s+([A-Za-z_][A-Za-z0-9_]*)`)
	reShFunc  = regexp.MustCompile(`^\s*(?:function\s+)?([A-Za-z_][A-Za-z0-9_-]*)\s*\(\s*\)\s*\{`)
)

func outlineBraceLanguage(ext, src string) []OutlineSymbol {
	lines := strings.Split(strings.ReplaceAll(src, "\r\n", "\n"), "\n")
	var out []OutlineSymbol

	findBraceEnd := func(start int) int {
		depth := 0
		seen := false
		for j := start; j < len(lines); j++ {
			for k := 0; k < len(lines[j]); k++ {
				if lines[j][k] == '{' {
					depth++
					seen = true
				} else if lines[j][k] == '}' {
					depth--
					if seen && depth <= 0 {
						return j
					}
				}
			}
		}
		return start
	}

	for i, line := range lines {
		switch ext {
		case ".rs":
			if m := reRsDecl.FindStringSubmatch(line); m != nil {
				name := m[2]
				if m[1] == "fn" {
					name += "()"
				}
				out = append(out, OutlineSymbol{Kind: m[1], Name: name, StartLine: i, EndLine: findBraceEnd(i)})
			}
		case ".sh", ".bash", ".zsh":
			if m := reShFunc.FindStringSubmatch(line); m != nil {
				out = append(out, OutlineSymbol{Kind: "func", Name: m[1] + "()", StartLine: i, EndLine: findBraceEnd(i)})
			}
		default:
			if m := reTSFunc.FindStringSubmatch(line); m != nil {
				out = append(out, OutlineSymbol{Kind: "func", Name: m[1] + "()", StartLine: i, EndLine: findBraceEnd(i)})
			} else if m := reTSClass.FindStringSubmatch(line); m != nil {
				out = append(out, OutlineSymbol{Kind: "type", Name: m[1], StartLine: i, EndLine: findBraceEnd(i)})
			}
		}
	}
	return out
}
