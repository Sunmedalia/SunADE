// Package syntax provides zero-dependency lexical syntax highlighting and
// symbol outlining for the read-only Files viewer and Agent Outline/RepoMap.
package syntax

import (
	"path/filepath"
	"strings"
	"unicode"
)

// TokenKind classifies a highlighted syntax span without external lexer libraries.
type TokenKind uint8

const (
	TokenPlain TokenKind = iota
	TokenComment
	TokenKeyword
	TokenString
	TokenNumber
	TokenFunction
	TokenType
	TokenDecorator
	TokenOperator
)

// Span is a non-overlapping syntax highlight range in UTF-8 byte offsets.
type Span struct {
	Start, End int
	Token      TokenKind
}

type langProfile struct {
	lineComment string // e.g. "//" or "#" or "--"
	blockStart  string // e.g. "/*"
	blockEnd    string // e.g. "*/"
	backtickStr bool
	singleStr   bool
	hashAt      bool // @decorator / #directive
	keywords    map[string]bool
	types       map[string]bool
}

var (
	goKeywords = wordSet("break case chan const continue default defer else fallthrough for func go goto if import interface map package range return select struct switch type var nil true false iota")
	goTypes    = wordSet("bool byte complex64 complex128 error float32 float64 int int8 int16 int32 int64 rune string uint uint8 uint16 uint32 uint64 uintptr any comparable")

	jsKeywords = wordSet("async await break case catch class const continue debugger default delete do else enum export extends false finally for from function if implements import in instanceof interface let new null of package private protected public return static super switch this throw true try typeof undefined var void while with yield type namespace readonly keyof infer as satisfies")
	jsTypes    = wordSet("string number boolean object symbol bigint unknown never any void Promise Array Record Partial Required Readonly Map Set")

	pyKeywords = wordSet("False None True and as assert async await break class continue def del elif else except finally for from global if import in is lambda nonlocal not or pass raise return try while with yield match case")
	pyTypes    = wordSet("int float str bool bytes list dict set tuple object type Any Optional Union List Dict Set Tuple Callable")

	rsKeywords = wordSet("as async await break const continue crate dyn else enum extern false fn for if impl in let loop match mod move mut pub ref return self Self static struct super trait true type unsafe use where while")
	rsTypes    = wordSet("bool char str i8 i16 i32 i64 i128 isize u8 u16 u32 u64 u128 usize f32 f64 String Vec Option Result Box Arc Rc HashMap HashSet")

	cKeywords = wordSet("auto break case char class const constexpr continue default delete do double else enum explicit extern false float for friend goto if inline int long mutable namespace new nullptr operator private protected public register return short signed sizeof static struct switch template this throw true try typedef typename union unsigned using virtual void volatile while")
	cTypes    = wordSet("size_t ssize_t uint8_t uint16_t uint32_t uint64_t int8_t int16_t int32_t int64_t bool string vector map unique_ptr shared_ptr")

	shKeywords  = wordSet("if then else elif fi case esac for select while until do done in function time coproc local export readonly declare unset return exit break continue shift trap set")
	sqlKeywords = wordSet("SELECT FROM WHERE JOIN LEFT RIGHT INNER OUTER ON GROUP BY ORDER ASC DESC LIMIT OFFSET INSERT INTO VALUES UPDATE SET DELETE CREATE TABLE ALTER DROP INDEX VIEW AS AND OR NOT IN IS NULL TRUE FALSE DISTINCT UNION ALL HAVING CASE WHEN THEN ELSE END")
	rbKeywords  = wordSet("alias and begin break case class def defined? do else elsif end ensure false for if in module next nil not or redo rescue retry return self super then true undef unless until when while yield require require_relative include extend attr_reader attr_writer attr_accessor")
	hclKeywords = wordSet("resource data module variable output locals provider terraform backend for in if dynamic content true false null")
	protoKeys   = wordSet("syntax edition package import public weak option message enum service rpc returns oneof repeated optional required map reserved extensions extend")
	gqlKeywords = wordSet("query mutation subscription fragment on type interface union enum input scalar directive schema extend implements repeatable true false null")
)

func wordSet(s string) map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(s) {
		m[w] = true
	}
	return m
}

func profileForPath(path string) (langProfile, bool) {
	base := strings.ToLower(filepath.Base(path))
	ext := strings.ToLower(filepath.Ext(path))
	switch {
	case ext == ".go":
		return langProfile{lineComment: "//", blockStart: "/*", blockEnd: "*/", backtickStr: true, singleStr: true, keywords: goKeywords, types: goTypes}, true
	case ext == ".ts" || ext == ".tsx" || ext == ".js" || ext == ".jsx" || ext == ".mjs" || ext == ".cjs":
		return langProfile{lineComment: "//", blockStart: "/*", blockEnd: "*/", backtickStr: true, singleStr: true, hashAt: true, keywords: jsKeywords, types: jsTypes}, true
	case ext == ".py" || ext == ".pyi":
		return langProfile{lineComment: "#", singleStr: true, hashAt: true, keywords: pyKeywords, types: pyTypes}, true
	case ext == ".rs":
		return langProfile{lineComment: "//", blockStart: "/*", blockEnd: "*/", hashAt: true, keywords: rsKeywords, types: rsTypes}, true
	case ext == ".c" || ext == ".h" || ext == ".cc" || ext == ".cpp" || ext == ".hpp" || ext == ".java" || ext == ".kt" || ext == ".cs" || ext == ".swift":
		return langProfile{lineComment: "//", blockStart: "/*", blockEnd: "*/", singleStr: true, hashAt: true, keywords: cKeywords, types: cTypes}, true
	case ext == ".sh" || ext == ".bash" || ext == ".zsh" || ext == ".dockerfile" || base == "makefile" || base == "dockerfile":
		return langProfile{lineComment: "#", backtickStr: true, singleStr: true, keywords: shKeywords}, true
	case ext == ".rb":
		return langProfile{lineComment: "#", singleStr: true, backtickStr: true, hashAt: true, keywords: rbKeywords}, true
	case ext == ".tf" || ext == ".hcl":
		return langProfile{lineComment: "#", blockStart: "/*", blockEnd: "*/", keywords: hclKeywords}, true
	case ext == ".proto":
		return langProfile{lineComment: "//", blockStart: "/*", blockEnd: "*/", singleStr: true, keywords: protoKeys, types: wordSet("double float int32 int64 uint32 uint64 sint32 sint64 fixed32 fixed64 sfixed32 sfixed64 bool string bytes")}, true
	case ext == ".graphql" || ext == ".gql":
		return langProfile{lineComment: "#", hashAt: true, keywords: gqlKeywords, types: wordSet("Int Float String Boolean ID")}, true
	case ext == ".json" || ext == ".jsonc":
		return langProfile{lineComment: "//", keywords: wordSet("true false null")}, true
	case ext == ".yaml" || ext == ".yml" || ext == ".toml" || ext == ".ini" || ext == ".conf":
		return langProfile{lineComment: "#", singleStr: true, keywords: wordSet("true false null yes no")}, true
	case ext == ".sql":
		return langProfile{lineComment: "--", blockStart: "/*", blockEnd: "*/", singleStr: true, keywords: sqlKeywords}, true
	case ext == ".md" || ext == ".markdown":
		return langProfile{lineComment: "#", backtickStr: true}, true
	default:
		return langProfile{}, false
	}
}

// HighlightSource tokenizes source into non-overlapping byte-offset spans.
func HighlightSource(path string, source []byte) ([]Span, bool) {
	prof, ok := profileForPath(path)
	if !ok || len(source) == 0 {
		return nil, false
	}
	s := string(source)
	n := len(s)
	var spans []Span

	i := 0
	for i < n {
		c := s[i]

		// Block comment
		if prof.blockStart != "" && strings.HasPrefix(s[i:], prof.blockStart) {
			start := i
			i += len(prof.blockStart)
			if end := strings.Index(s[i:], prof.blockEnd); end >= 0 {
				i += end + len(prof.blockEnd)
			} else {
				i = n
			}
			spans = append(spans, Span{Start: start, End: i, Token: TokenComment})
			continue
		}

		// Line comment
		if prof.lineComment != "" && strings.HasPrefix(s[i:], prof.lineComment) {
			start := i
			for i < n && s[i] != '\n' {
				i++
			}
			spans = append(spans, Span{Start: start, End: i, Token: TokenComment})
			continue
		}

		// Strings: "...", '...', `...`
		if c == '"' || (prof.singleStr && c == '\'') || (prof.backtickStr && c == '`') {
			quote := c
			start := i
			i++
			for i < n {
				if s[i] == '\\' && quote != '`' && i+1 < n {
					i += 2
					continue
				}
				if s[i] == quote {
					i++
					break
				}
				if s[i] == '\n' && quote != '`' {
					break
				}
				i++
			}
			spans = append(spans, Span{Start: start, End: i, Token: TokenString})
			continue
		}

		// Decorator (@foo)
		if prof.hashAt && c == '@' && i+1 < n && isIdentStart(s[i+1]) {
			start := i
			i++
			for i < n && isIdentPart(s[i]) {
				i++
			}
			spans = append(spans, Span{Start: start, End: i, Token: TokenDecorator})
			continue
		}

		// Numbers
		if c >= '0' && c <= '9' && (i == 0 || !isIdentPart(s[i-1])) {
			start := i
			i++
			for i < n && (isIdentPart(s[i]) || s[i] == '.') {
				i++
			}
			spans = append(spans, Span{Start: start, End: i, Token: TokenNumber})
			continue
		}

		// Identifiers / Keywords / Types / Function calls
		if isIdentStart(c) {
			start := i
			i++
			for i < n && isIdentPart(s[i]) {
				i++
			}
			word := s[start:i]
			switch {
			case prof.keywords[word] || prof.keywords[strings.ToUpper(word)]:
				spans = append(spans, Span{Start: start, End: i, Token: TokenKeyword})
			case prof.types[word]:
				spans = append(spans, Span{Start: start, End: i, Token: TokenType})
			case i < n && s[i] == '(':
				spans = append(spans, Span{Start: start, End: i, Token: TokenFunction})
			}
			continue
		}

		// Operators & punctuation
		if isPunctByte(c) {
			spans = append(spans, Span{Start: i, End: i + 1, Token: TokenOperator})
			i++
			continue
		}

		// Advance past whitespace or UTF-8 rune
		if c < 128 {
			i++
		} else {
			_, size := decodeRuneAt(s, i)
			i += size
		}
	}
	return spans, true
}

func isIdentStart(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || b == '_'
}

func isIdentPart(b byte) bool {
	return isIdentStart(b) || (b >= '0' && b <= '9')
}

func isPunctByte(b byte) bool {
	switch b {
	case '+', '-', '*', '/', '%', '=', '!', '<', '>', '&', '|', '^', '~', ':', ';', ',', '.', '(', ')', '[', ']', '{', '}':
		return true
	}
	return false
}

func decodeRuneAt(s string, idx int) (rune, int) {
	for _, r := range s[idx:] {
		if r == unicode.ReplacementChar {
			return r, 1
		}
		return r, len(string(r))
	}
	return 0, 1
}
