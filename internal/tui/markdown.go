package tui

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"dodo/internal/syntax"
	"github.com/gdamore/tcell/v3"
)

type mdRenderOpts struct {
	Streaming        bool
	AllowFrontmatter bool
	ShowCodeLineNums bool
}

type tableAlign uint8

const (
	alignLeft tableAlign = iota
	alignCenter
	alignRight
)

func markdownCodeLangExt(lang string) string {
	l := strings.ToLower(strings.TrimSpace(lang))
	if i := strings.IndexAny(l, " \t{,"); i >= 0 {
		l = l[:i]
	}
	switch l {
	case "golang", "go":
		return "go"
	case "python", "py", "python3":
		return "py"
	case "typescript", "ts", "tsx":
		return "ts"
	case "javascript", "js", "jsx", "mjs", "cjs":
		return "js"
	case "rust", "rs":
		return "rs"
	case "bash", "sh", "zsh", "shell", "console":
		return "sh"
	case "yaml", "yml":
		return "yaml"
	case "markdown", "md":
		return "md"
	case "cpp", "c++", "cxx", "cc", "hpp":
		return "cpp"
	case "c", "h":
		return "c"
	case "java":
		return "java"
	case "kotlin", "kt":
		return "kt"
	case "swift":
		return "swift"
	case "csharp", "c#", "cs":
		return "cs"
	case "ruby", "rb":
		return "rb"
	case "json", "jsonc", "jsonl":
		return "json"
	case "sql", "postgres", "postgresql", "sqlite", "mysql":
		return "sql"
	case "toml":
		return "toml"
	case "ini", "conf", "cfg", "env":
		return "ini"
	case "html", "xml", "svg":
		return "html"
	case "css", "scss":
		return "css"
	case "dockerfile", "docker":
		return "dockerfile"
	case "makefile", "make":
		return "sh"
	case "protobuf", "proto":
		return "proto"
	case "terraform", "tf", "hcl":
		return "tf"
	case "graphql", "gql":
		return "graphql"
	case "diff", "patch":
		return "diff"
	default:
		return l
	}
}

func (a *App) renderSimpleMarkdown(md string, w int) []renderedLine {
	return a.renderMarkdown(md, w, mdRenderOpts{ShowCodeLineNums: true})
}

func (a *App) renderMarkdown(md string, w int, opts mdRenderOpts) []renderedLine {
	if w < 1 {
		w = 1
	}
	lines := strings.Split(strings.ReplaceAll(md, "\r\n", "\n"), "\n")
	var rows []renderedLine
	appendBlank := func() {
		if len(rows) > 0 && strings.TrimSpace(rows[len(rows)-1].text) != "" {
			rows = append(rows, renderedLine{text: "", style: a.styles.Base})
		}
	}

	n := 0
	if opts.AllowFrontmatter {
		if fmRows, consumed := a.tryRenderFrontmatter(lines, w); consumed > 0 {
			rows = append(rows, fmRows...)
			n = consumed
		}
	}

	for n < len(lines) {
		raw := lines[n]
		t := strings.TrimSpace(raw)

		// Collapse repeated blank lines to a single breathing line.
		if t == "" {
			appendBlank()
			n++
			continue
		}

		// 1. Fenced code block (``` or ~~~, 3+ chars, up to 3 leading spaces).
		if fenceChar, fenceLen, lang, ok := parseFenceOpen(raw); ok {
			appendBlank()
			var block []string
			n++
			unclosed := true
			for n < len(lines) {
				if isFenceClose(lines[n], fenceChar, fenceLen) {
					unclosed = false
					n++
					break
				}
				block = append(block, lines[n])
				n++
			}
			rows = append(rows, a.renderFencedCodeBlock(lang, block, w, unclosed && opts.Streaming, opts.ShowCodeLineNums)...)
			continue
		}

		// 2. Horizontal rule (---, ***, ___, - - -, etc.) - check before Setext.
		if isHorizontalRule(t) && w >= 4 {
			appendBlank()
			hr := "─"
			if a.ascii {
				hr = "-"
			}
			rows = append(rows, renderedLine{
				text:  strings.Repeat(hr, max(4, w-1)),
				style: a.styles.Border,
			})
			n++
			continue
		}

		// 3. ATX Heading (# .. ######).
		if level, body, ok := parseATXHeading(t); ok {
			if len(rows) > 0 && level <= 3 {
				appendBlank()
			}
			rows = append(rows, a.renderHeading(level, body, w)...)
			n++
			continue
		}

		// 4. Setext Heading (next line is === or ---), excluding list items, blockquotes, and tables.
		if n+1 < len(lines) && !strings.HasPrefix(t, ">") && !strings.HasPrefix(t, "|") {
			if _, _, _, _, isList := a.parseListItem(raw); !isList {
				if level, ok := parseSetextUnderline(lines[n+1]); ok {
					if len(rows) > 0 {
						appendBlank()
					}
					rows = append(rows, a.renderHeading(level, t, w)...)
					n += 2
					continue
				}
			}
		}

		// 5. GFM Table (header + separator + body rows).
		if tbl, endIdx, ok := tryParseMarkdownTable(lines, n); ok {
			appendBlank()
			rows = append(rows, a.renderMarkdownTable(tbl, w)...)
			n = endIdx
			continue
		}

		// 6. Blockquote (> / >> ...).
		if depth, body, ok := parseBlockquoteLine(raw); ok {
			rows = append(rows, a.renderBlockquoteLine(depth, body, w)...)
			n++
			continue
		}

		// 7. Task list, Unordered list, or Ordered list item.
		if prefixRuns, contW, body, textBase, ok := a.parseListItem(raw); ok {
			contPref := []styledRun{{text: strings.Repeat(" ", contW), style: a.styles.Base}}
			rows = append(rows, a.renderPrefixedInlineLine(prefixRuns, contPref, body, textBase, w)...)
			n++
			continue
		}

		// 8. Normal paragraph line.
		rows = append(rows, a.renderPrefixedInlineLine(nil, nil, raw, a.styles.Base, w)...)
		n++
	}

	// Trim trailing blank lines for clean block edges.
	for len(rows) > 0 && rows[len(rows)-1].text == "" && len(rows[len(rows)-1].runs) == 0 {
		rows = rows[:len(rows)-1]
	}
	return rows
}

func (a *App) tryRenderFrontmatter(lines []string, w int) ([]renderedLine, int) {
	if len(lines) < 3 || strings.TrimSpace(lines[0]) != "---" {
		return nil, 0
	}
	end := -1
	limit := min(len(lines), 42)
	for i := 1; i < limit; i++ {
		tr := strings.TrimSpace(lines[i])
		if tr == "---" || tr == "..." {
			end = i
			break
		}
	}
	if end <= 1 {
		return nil, 0
	}
	type kv struct{ key, val string }
	var pairs []kv
	title := "frontmatter"
	for _, raw := range lines[1:end] {
		tr := strings.TrimSpace(raw)
		if tr == "" || strings.HasPrefix(tr, "#") {
			continue
		}
		k, v, hasColon := strings.Cut(tr, ":")
		if !hasColon {
			if len(pairs) > 0 && strings.HasPrefix(tr, "-") {
				val := strings.TrimSpace(strings.TrimPrefix(tr, "-"))
				if val != "" {
					if pairs[len(pairs)-1].val != "" {
						pairs[len(pairs)-1].val += ", " + val
					} else {
						pairs[len(pairs)-1].val = val
					}
				}
				continue
			}
			return nil, 0
		}
		k = strings.TrimSpace(k)
		v = strings.Trim(strings.TrimSpace(v), `"'`)
		if k == "" {
			return nil, 0
		}
		if (k == "name" || k == "title") && v != "" && title == "frontmatter" {
			title = v
		}
		pairs = append(pairs, kv{key: k, val: v})
	}
	if len(pairs) == 0 {
		return nil, 0
	}

	tl, bl, h, vBar := "╭", "╰", "─", "│"
	if a.ascii {
		tl, bl, h, vBar = "+", "+", "-", "|"
	}
	var rows []renderedLine
	headerLabel := " " + fitLabel(title, max(4, w-8)) + " "
	rem := max(1, w-displayWidth(tl+h+headerLabel))
	rows = append(rows, newRunsLine(a.styles.Surface, true,
		styledRun{text: tl + h, style: a.styles.Surface.Foreground(a.palette.Border)},
		styledRun{text: headerLabel, style: a.styles.Surface.Foreground(a.palette.Accent).Bold(true)},
		styledRun{text: strings.Repeat(h, rem), style: a.styles.Surface.Foreground(a.palette.Border)},
	))
	for _, p := range pairs {
		if p.val == "" {
			continue
		}
		keyStr := p.key + ": "
		keyW := displayWidth(keyStr)
		if 2+keyW+4 > w {
			rows = append(rows, newRunsLine(a.styles.Surface, true,
				styledRun{text: vBar + " ", style: a.styles.Surface.Foreground(a.palette.Border)},
				styledRun{text: fitLabel(keyStr, max(1, w-2)), style: a.styles.Surface.Foreground(a.palette.Info).Bold(true)},
			))
			for _, wl := range wrapWordText(p.val, max(1, w-4)) {
				rows = append(rows, newRunsLine(a.styles.Surface, true,
					styledRun{text: vBar + "   ", style: a.styles.Surface.Foreground(a.palette.Border)},
					styledRun{text: wl, style: a.styles.Surface.Foreground(a.palette.Muted)},
				))
			}
			continue
		}
		valW := max(1, w-2-keyW)
		wrapped := wrapWordText(p.val, valW)
		for idx, wl := range wrapped {
			if idx == 0 {
				rows = append(rows, newRunsLine(a.styles.Surface, true,
					styledRun{text: vBar + " ", style: a.styles.Surface.Foreground(a.palette.Border)},
					styledRun{text: keyStr, style: a.styles.Surface.Foreground(a.palette.Info).Bold(true)},
					styledRun{text: wl, style: a.styles.Surface.Foreground(a.palette.Muted)},
				))
			} else {
				rows = append(rows, newRunsLine(a.styles.Surface, true,
					styledRun{text: vBar + " ", style: a.styles.Surface.Foreground(a.palette.Border)},
					styledRun{text: strings.Repeat(" ", keyW) + wl, style: a.styles.Surface.Foreground(a.palette.Muted)},
				))
			}
		}
	}
	rows = append(rows, newRunsLine(a.styles.Surface, true,
		styledRun{text: bl + strings.Repeat(h, max(1, w-1)), style: a.styles.Surface.Foreground(a.palette.Border)},
	))
	rows = append(rows, renderedLine{text: "", style: a.styles.Base})
	return rows, end + 1
}

func parseFenceOpen(raw string) (fenceChar byte, fenceLen int, lang string, ok bool) {
	trimmedLeft := strings.TrimLeft(raw, " ")
	if len(raw)-len(trimmedLeft) > 3 {
		return 0, 0, "", false
	}
	if len(trimmedLeft) < 3 {
		return 0, 0, "", false
	}
	ch := trimmedLeft[0]
	if ch != '`' && ch != '~' {
		return 0, 0, "", false
	}
	cnt := 0
	for cnt < len(trimmedLeft) && trimmedLeft[cnt] == ch {
		cnt++
	}
	if cnt < 3 {
		return 0, 0, "", false
	}
	rest := strings.TrimSpace(trimmedLeft[cnt:])
	// CommonMark: backtick fence info string cannot contain backticks.
	if ch == '`' && strings.ContainsRune(rest, '`') {
		return 0, 0, "", false
	}
	return ch, cnt, rest, true
}

func isFenceClose(raw string, fenceChar byte, minLen int) bool {
	trimmedLeft := strings.TrimLeft(raw, " ")
	if len(raw)-len(trimmedLeft) > 3 {
		return false
	}
	cnt := 0
	for cnt < len(trimmedLeft) && trimmedLeft[cnt] == fenceChar {
		cnt++
	}
	if cnt < minLen {
		return false
	}
	return strings.TrimSpace(trimmedLeft[cnt:]) == ""
}

func isHorizontalRule(t string) bool {
	if len(t) < 3 {
		return false
	}
	var marker byte
	count := 0
	for i := 0; i < len(t); i++ {
		c := t[i]
		if c == ' ' || c == '\t' {
			continue
		}
		if c != '-' && c != '*' && c != '_' {
			return false
		}
		if marker == 0 {
			marker = c
		} else if c != marker {
			return false
		}
		count++
	}
	return count >= 3
}

func parseATXHeading(t string) (level int, body string, ok bool) {
	i := 0
	for i < len(t) && i < 6 && t[i] == '#' {
		i++
	}
	if i == 0 || i >= len(t) || (t[i] != ' ' && t[i] != '\t') {
		return 0, "", false
	}
	body = strings.TrimSpace(t[i+1:])
	// Strip optional closing ATX hashes (e.g. "## Title ##").
	body = strings.TrimRight(body, " \t")
	if trimmed := strings.TrimRight(body, "#"); len(trimmed) < len(body) && (trimmed == "" || strings.HasSuffix(trimmed, " ") || strings.HasSuffix(trimmed, "\t")) {
		body = strings.TrimSpace(trimmed)
	}
	return i, body, true
}

func parseSetextUnderline(raw string) (int, bool) {
	t := strings.TrimSpace(raw)
	if len(t) < 3 {
		return 0, false
	}
	ch := t[0]
	if ch != '=' && ch != '-' {
		return 0, false
	}
	for i := 1; i < len(t); i++ {
		if t[i] != ch {
			return 0, false
		}
	}
	if ch == '=' {
		return 1, true
	}
	return 2, true
}

func (a *App) renderHeading(level int, body string, w int) []renderedLine {
	var baseSt tcell.Style
	var prefix []styledRun
	contW := 0
	switch level {
	case 1:
		baseSt = a.styles.Accent.Bold(true)
	case 2:
		baseSt = a.styles.Accent.Bold(true)
		mark := "▌ "
		if a.ascii {
			mark = "## "
		}
		prefix = []styledRun{{text: mark, style: a.styles.Accent.Bold(true)}}
		contW = displayWidth(mark)
	case 3:
		baseSt = a.styles.Info.Bold(true)
	default:
		baseSt = a.styles.Base.Bold(true)
	}

	var contPrefix []styledRun
	if contW > 0 {
		contPrefix = []styledRun{{text: strings.Repeat(" ", contW), style: a.styles.Base}}
	}
	rows := a.renderPrefixedInlineLine(prefix, contPrefix, body, baseSt, w)
	if level == 1 && len(rows) > 0 {
		ul := "═"
		if a.ascii {
			ul = "="
		}
		ruleW := min(max(1, w-1), max(16, displayWidth(rows[0].text)))
		rows = append(rows, renderedLine{
			text:  strings.Repeat(ul, ruleW),
			style: a.styles.Border,
		})
	}
	return rows
}

func parseBlockquoteLine(raw string) (depth int, body string, ok bool) {
	s := strings.TrimLeft(raw, " ")
	if len(raw)-len(s) > 3 || !strings.HasPrefix(s, ">") {
		return 0, "", false
	}
	for strings.HasPrefix(s, ">") {
		depth++
		s = s[1:]
		if strings.HasPrefix(s, " ") {
			s = s[1:]
		}
	}
	return depth, s, true
}

func (a *App) renderBlockquoteLine(depth int, body string, w int) []renderedLine {
	bar := "│ "
	if a.ascii {
		bar = "| "
	}
	barText := strings.Repeat(bar, depth)
	prefix := []styledRun{{text: barText, style: a.styles.QuoteBar}}

	t := strings.TrimSpace(body)
	if t == "" {
		return []renderedLine{newRunsLine(a.styles.Base, false, prefix...)}
	}
	if level, hBody, ok := parseATXHeading(t); ok {
		hSt := a.styles.Accent.Bold(true)
		if level >= 3 {
			hSt = a.styles.Info.Bold(true)
		}
		return a.renderPrefixedInlineLine(prefix, prefix, hBody, hSt, w)
	}
	if listPref, listContW, listBody, listBase, ok := a.parseListItem(body); ok {
		first := make([]styledRun, 0, len(prefix)+len(listPref))
		first = append(first, prefix...)
		first = append(first, listPref...)
		cont := make([]styledRun, 0, len(prefix)+1)
		cont = append(cont, prefix...)
		if listContW > 0 {
			cont = append(cont, styledRun{text: strings.Repeat(" ", listContW), style: a.styles.Base})
		}
		return a.renderPrefixedInlineLine(first, cont, listBody, listBase.Italic(true), w)
	}
	return a.renderPrefixedInlineLine(prefix, prefix, body, a.styles.Muted.Italic(true), w)
}

func (a *App) parseListItem(raw string) (prefix []styledRun, contW int, body string, textBase tcell.Style, ok bool) {
	expanded := expandTabs(raw, 2)
	trimmed := strings.TrimLeft(expanded, " ")
	indentCols := len(expanded) - len(trimmed)
	indent := strings.Repeat(" ", indentCols)
	depth := indentCols / 2

	// Task list: - [x] / - [X] / - [ ] (also supports * and +).
	if len(trimmed) >= 6 && (trimmed[0] == '-' || trimmed[0] == '*' || trimmed[0] == '+') && trimmed[1] == ' ' && trimmed[2] == '[' && trimmed[4] == ']' && trimmed[5] == ' ' {
		state := trimmed[3]
		if state == 'x' || state == 'X' {
			mark := "☑ "
			if a.ascii {
				mark = "[x] "
			}
			pref := []styledRun{
				{text: indent, style: a.styles.Base},
				{text: mark, style: a.styles.Success.Bold(true)},
			}
			return pref, displayWidth(indent + mark), trimmed[6:], a.styles.Muted, true
		}
		if state == ' ' {
			mark := "☐ "
			if a.ascii {
				mark = "[ ] "
			}
			pref := []styledRun{
				{text: indent, style: a.styles.Base},
				{text: mark, style: a.styles.Muted},
			}
			return pref, displayWidth(indent + mark), trimmed[6:], a.styles.Base, true
		}
	}

	// Unordered list: -, *, +.
	if len(trimmed) >= 2 && (trimmed[0] == '-' || trimmed[0] == '*' || trimmed[0] == '+') && trimmed[1] == ' ' {
		var bullet string
		if a.ascii {
			bullets := []string{"- ", "* ", "+ "}
			bullet = bullets[depth%len(bullets)]
		} else {
			bullets := []string{"• ", "◦ ", "▪ "}
			bullet = bullets[depth%len(bullets)]
		}
		markerSt := a.styles.Accent
		if depth > 0 {
			markerSt = a.styles.Muted
		}
		pref := []styledRun{
			{text: indent, style: a.styles.Base},
			{text: bullet, style: markerSt},
		}
		return pref, displayWidth(indent + bullet), trimmed[2:], a.styles.Base, true
	}

	// Ordered list: 1. / 2) / 10.
	i := 0
	for i < len(trimmed) && i < 6 && trimmed[i] >= '0' && trimmed[i] <= '9' {
		i++
	}
	if i > 0 && i+1 < len(trimmed) && (trimmed[i] == '.' || trimmed[i] == ')') && trimmed[i+1] == ' ' {
		marker := trimmed[:i+2]
		pref := []styledRun{
			{text: indent, style: a.styles.Base},
			{text: marker, style: a.styles.Accent},
		}
		return pref, displayWidth(indent + marker), trimmed[i+2:], a.styles.Base, true
	}
	return nil, 0, "", a.styles.Base, false
}

func (a *App) renderPrefixedInlineLine(prefix, contPrefix []styledRun, body string, baseSt tcell.Style, w int) []renderedLine {
	prefW := runsDisplayWidth(prefix)
	contW := runsDisplayWidth(contPrefix)
	firstAvail := max(1, w-prefW)
	contAvail := max(1, w-contW)
	runs := a.parseInlineMarkdownRuns(body, baseSt)
	wrapped := wrapStyledRuns(runs, firstAvail, contAvail)

	rows := make([]renderedLine, 0, len(wrapped))
	for idx, lineRuns := range wrapped {
		var full []styledRun
		if idx == 0 {
			full = append(full, prefix...)
		} else if len(contPrefix) > 0 {
			full = append(full, contPrefix...)
		}
		full = append(full, lineRuns...)
		rows = append(rows, newRunsLine(baseSt, false, full...))
	}
	return rows
}

func (a *App) renderFencedCodeBlock(lang string, codeLines []string, w int, streamingUnclosed bool, showLineNums bool) []renderedLine {
	var rows []renderedLine
	tl, bl, h, rail := "╭", "╰", "─", "│ "
	if a.ascii {
		tl, bl, h, rail = "+", "+", "-", "| "
	}

	borderSt := a.styles.CodeBorder
	codeSt := a.styles.CodeBlock
	railW := displayWidth(rail)

	// Top header frame with language pill and optional streaming indicator.
	headerLang := strings.TrimSpace(lang)
	if i := strings.IndexAny(headerLang, " \t{"); i >= 0 {
		headerLang = headerLang[:i]
	}
	topRuns := []styledRun{{text: tl + h, style: borderSt}}
	usedW := displayWidth(tl + h)
	if headerLang != "" {
		lbl := " " + fitLabel(headerLang, max(4, w-16)) + " "
		topRuns = append(topRuns, styledRun{text: lbl, style: codeSt.Foreground(a.palette.Accent).Bold(true)})
		usedW += displayWidth(lbl)
	}
	streamLbl := ""
	if streamingUnclosed {
		streamLbl = " streaming… "
		if a.ascii {
			streamLbl = " streaming... "
		}
	}
	streamW := displayWidth(streamLbl)
	fillW := max(1, w-usedW-streamW)
	topRuns = append(topRuns, styledRun{text: strings.Repeat(h, fillW), style: borderSt})
	if streamLbl != "" && usedW+streamW < w {
		topRuns = append(topRuns, styledRun{text: streamLbl, style: codeSt.Foreground(a.palette.Accent).Italic(true)})
	}
	rows = append(rows, newRunsLine(codeSt, true, topRuns...))

	// Prepare normalized lines & syntax highlighting.
	normLines := make([]string, len(codeLines))
	for i, raw := range codeLines {
		normLines[i] = expandTabs(raw, 2)
	}
	ext := markdownCodeLangExt(lang)
	isDiff := ext == "diff"

	var allSpans []syntax.Span
	if !isDiff && ext != "" && len(normLines) > 0 {
		full := strings.Join(normLines, "\n")
		if full != "" {
			allSpans, _ = syntax.HighlightSource("source."+ext, []byte(full))
		}
	}

	useNums := showLineNums && len(normLines) >= 6 && w >= 48
	numDigits := len(strconv.Itoa(max(1, len(normLines))))
	numGutterW := 0
	if useNums {
		numGutterW = numDigits + 2 // "<num>  "
	}
	codeAvailW := max(1, w-railW-numGutterW)
	numSt := codeSt.Foreground(a.palette.Disabled)

	offset := 0
	spanIdx := 0
	for idx, line := range normLines {
		lineStart := offset
		lineEnd := offset + len(line)
		offset = lineEnd + 1

		var lineRuns []styledRun
		lineBaseSt := codeSt
		if isDiff {
			switch {
			case strings.HasPrefix(line, "+++") || strings.HasPrefix(line, "---"):
				lineBaseSt = codeSt.Foreground(a.palette.Muted).Bold(true)
			case strings.HasPrefix(line, "@@"):
				lineBaseSt = codeSt.Foreground(a.palette.Accent).Bold(true)
			case strings.HasPrefix(line, "+"):
				lineBaseSt = a.styles.DiffAdd
			case strings.HasPrefix(line, "-"):
				lineBaseSt = a.styles.DiffDel
			}
			lineRuns = []styledRun{{text: line, style: lineBaseSt}}
		} else {
			for spanIdx < len(allSpans) && allSpans[spanIdx].End <= lineStart {
				spanIdx++
			}
			pos := lineStart
			for k := spanIdx; k < len(allSpans) && allSpans[k].Start < lineEnd; k++ {
				sp := allSpans[k]
				s := max(sp.Start, pos)
				e := min(sp.End, lineEnd)
				if s > pos {
					lineRuns = append(lineRuns, styledRun{text: line[pos-lineStart : s-lineStart], style: codeSt})
				}
				if e > s {
					lineRuns = append(lineRuns, styledRun{
						text:  line[s-lineStart : e-lineStart],
						style: a.palette.syntaxStyle(sp.Token, a.palette.CodeBG),
					})
					pos = e
				}
			}
			if pos < lineEnd {
				lineRuns = append(lineRuns, styledRun{text: line[pos-lineStart:], style: codeSt})
			}
			if len(lineRuns) == 0 {
				lineRuns = []styledRun{{text: "", style: codeSt}}
			}
		}

		wrapped := wrapStyledRunsPreserveSpace(lineRuns, codeAvailW, codeAvailW)
		for wIdx, wl := range wrapped {
			var full []styledRun
			full = append(full, styledRun{text: rail, style: borderSt})
			if useNums {
				if wIdx == 0 {
					full = append(full, styledRun{text: fmt.Sprintf("%*d  ", numDigits, idx+1), style: numSt})
				} else {
					full = append(full, styledRun{text: strings.Repeat(" ", numGutterW), style: numSt})
				}
			}
			full = append(full, wl...)
			rows = append(rows, newRunsLine(lineBaseSt, true, full...))
		}
	}

	// Bottom border frame.
	rows = append(rows, newRunsLine(codeSt, true,
		styledRun{text: bl + strings.Repeat(h, max(1, w-1)), style: borderSt},
	))
	return rows
}

type parsedTable struct {
	headers []string
	aligns  []tableAlign
	rows    [][]string
}

func splitTableCells(line string) []string {
	t := strings.TrimSpace(line)
	if strings.HasPrefix(t, "|") {
		t = t[1:]
	}
	if strings.HasSuffix(t, "|") {
		bs := 0
		for j := len(t) - 2; j >= 0 && t[j] == '\\'; j-- {
			bs++
		}
		if bs%2 == 0 {
			t = t[:len(t)-1]
		}
	}
	var cells []string
	var sb strings.Builder
	codeTicks := 0
	for i := 0; i < len(t); {
		if t[i] == '\\' && i+1 < len(t) && t[i+1] == '|' {
			sb.WriteByte('|')
			i += 2
			continue
		}
		if t[i] == '`' {
			j := i
			for j < len(t) && t[j] == '`' {
				j++
			}
			runLen := j - i
			if codeTicks == 0 {
				codeTicks = runLen
			} else if runLen == codeTicks {
				codeTicks = 0
			}
			sb.WriteString(t[i:j])
			i = j
			continue
		}
		if t[i] == '|' && codeTicks == 0 {
			cells = append(cells, strings.TrimSpace(sb.String()))
			sb.Reset()
			i++
			continue
		}
		sb.WriteByte(t[i])
		i++
	}
	cells = append(cells, strings.TrimSpace(sb.String()))
	return cells
}

func parseTableAlignments(line string) ([]tableAlign, bool) {
	if !strings.Contains(line, "|") || !strings.Contains(line, "-") {
		return nil, false
	}
	cells := splitTableCells(line)
	if len(cells) == 0 {
		return nil, false
	}
	aligns := make([]tableAlign, 0, len(cells))
	for _, c := range cells {
		c = strings.TrimSpace(c)
		if len(c) < 1 {
			return nil, false
		}
		leftColon := strings.HasPrefix(c, ":")
		rightColon := strings.HasSuffix(c, ":")
		inner := strings.Trim(c, ":")
		if len(inner) == 0 || strings.Trim(inner, "-") != "" {
			return nil, false
		}
		switch {
		case leftColon && rightColon:
			aligns = append(aligns, alignCenter)
		case rightColon:
			aligns = append(aligns, alignRight)
		default:
			aligns = append(aligns, alignLeft)
		}
	}
	return aligns, true
}

func tryParseMarkdownTable(lines []string, start int) (parsedTable, int, bool) {
	if start+1 >= len(lines) {
		return parsedTable{}, start, false
	}
	hdrLine := strings.TrimSpace(lines[start])
	if !strings.Contains(hdrLine, "|") {
		return parsedTable{}, start, false
	}
	aligns, ok := parseTableAlignments(lines[start+1])
	if !ok {
		return parsedTable{}, start, false
	}
	headers := splitTableCells(hdrLine)
	if len(headers) != len(aligns) || len(headers) == 0 {
		return parsedTable{}, start, false
	}
	cols := len(headers)
	var body [][]string
	j := start + 2
	for j < len(lines) {
		tr := strings.TrimSpace(lines[j])
		if tr == "" || !strings.Contains(tr, "|") {
			break
		}
		cells := splitTableCells(tr)
		if len(cells) < cols {
			for len(cells) < cols {
				cells = append(cells, "")
			}
		} else if len(cells) > cols {
			cells = cells[:cols]
		}
		body = append(body, cells)
		j++
	}
	return parsedTable{headers: headers, aligns: aligns, rows: body}, j, true
}

func allocateTableColumnWidths(natural []int, avail int) []int {
	cols := len(natural)
	widths := make([]int, cols)
	sumNat := 0
	for i, n := range natural {
		if n < 3 {
			natural[i] = 3
		}
		sumNat += natural[i]
	}
	if sumNat <= avail {
		copy(widths, natural)
		return widths
	}
	// Start from fair share capped at each column's natural width, then
	// redistribute leftover space from short columns proportionally.
	minCol := 4
	remaining := avail
	for i := range widths {
		widths[i] = min(natural[i], max(minCol, avail/cols))
		remaining -= widths[i]
	}
	// If rounding pushed us slightly over avail, trim widest columns.
	for remaining < 0 {
		widest := -1
		for i, w := range widths {
			if w > minCol && (widest < 0 || w > widths[widest]) {
				widest = i
			}
		}
		if widest < 0 {
			break
		}
		widths[widest]--
		remaining++
	}
	// Greedily give spare columns to columns still shorter than natural width.
	for remaining > 0 {
		best := -1
		bestDeficit := 0
		for i := range widths {
			if d := natural[i] - widths[i]; d > bestDeficit {
				bestDeficit = d
				best = i
			}
		}
		if best < 0 {
			break
		}
		widths[best]++
		remaining--
	}
	return widths
}

func alignCellRuns(runs []styledRun, colW int, align tableAlign, baseSt tcell.Style) []styledRun {
	rw := runsDisplayWidth(runs)
	pad := max(0, colW-rw)
	if pad == 0 {
		return runs
	}
	var out []styledRun
	switch align {
	case alignRight:
		out = append(out, styledRun{text: strings.Repeat(" ", pad), style: baseSt})
		out = append(out, runs...)
	case alignCenter:
		left := pad / 2
		right := pad - left
		if left > 0 {
			out = append(out, styledRun{text: strings.Repeat(" ", left), style: baseSt})
		}
		out = append(out, runs...)
		if right > 0 {
			out = append(out, styledRun{text: strings.Repeat(" ", right), style: baseSt})
		}
	default:
		out = append(out, runs...)
		out = append(out, styledRun{text: strings.Repeat(" ", pad), style: baseSt})
	}
	return mergeStyledRuns(out)
}

func (a *App) renderMarkdownTable(tbl parsedTable, w int) []renderedLine {
	cols := len(tbl.headers)
	if cols == 0 {
		return nil
	}
	overhead := 3*cols + 1
	avail := w - overhead

	// Extremely narrow pane fallback: compact vertical key-value cards.
	if avail < 4*cols {
		var rows []renderedLine
		sep := strings.Repeat("─", max(4, min(w-1, 24)))
		if a.ascii {
			sep = strings.Repeat("-", max(4, min(w-1, 24)))
		}
		if len(tbl.rows) == 0 {
			rows = append(rows, a.renderPrefixedInlineLine(nil, nil, strings.Join(tbl.headers, " · "), a.styles.Accent.Bold(true), w)...)
			return rows
		}
		contIndent := []styledRun{{text: "  ", style: a.styles.Base}}
		for rIdx, row := range tbl.rows {
			if rIdx > 0 {
				rows = append(rows, renderedLine{text: sep, style: a.styles.Border})
			}
			for c := 0; c < cols; c++ {
				key := tbl.headers[c] + ": "
				if displayWidth(key) > w-4 {
					rows = append(rows, newRunsLine(a.styles.Accent.Bold(true), false,
						styledRun{text: fitLabel(key, w), style: a.styles.Accent.Bold(true)},
					))
					rows = append(rows, a.renderPrefixedInlineLine(contIndent, contIndent, row[c], a.styles.Base, w)...)
					continue
				}
				pref := []styledRun{{text: key, style: a.styles.Accent.Bold(true)}}
				rows = append(rows, a.renderPrefixedInlineLine(pref, contIndent, row[c], a.styles.Base, w)...)
			}
		}
		return rows
	}

	// Pre-parse inline Markdown for headers and body cells.
	hdrRuns := make([][]styledRun, cols)
	natural := make([]int, cols)
	for c, h := range tbl.headers {
		hdrRuns[c] = a.parseInlineMarkdownRuns(h, a.styles.TableHeader)
		natural[c] = max(3, runsDisplayWidth(hdrRuns[c]))
	}
	bodyRuns := make([][][]styledRun, len(tbl.rows))
	for r, row := range tbl.rows {
		bodyRuns[r] = make([][]styledRun, cols)
		for c, cell := range row {
			bodyRuns[r][c] = a.parseInlineMarkdownRuns(cell, a.styles.Base)
			if dw := runsDisplayWidth(bodyRuns[r][c]); dw > natural[c] {
				natural[c] = dw
			}
		}
	}

	colW := allocateTableColumnWidths(natural, avail)

	tl, tm, tr := "┌", "┬", "┐"
	ml, mm, mr := "├", "┼", "┤"
	bl, bm, br := "└", "┴", "┘"
	hChar, vChar := "─", "│"
	if a.ascii {
		tl, tm, tr = "+", "+", "+"
		ml, mm, mr = "+", "+", "+"
		bl, bm, br = "+", "+", "+"
		hChar, vChar = "-", "|"
	}
	borderLine := func(left, mid, right string) renderedLine {
		var sb strings.Builder
		sb.WriteString(left)
		for i, cw := range colW {
			if i > 0 {
				sb.WriteString(mid)
			}
			sb.WriteString(strings.Repeat(hChar, cw+2))
		}
		sb.WriteString(right)
		return renderedLine{text: sb.String(), style: a.styles.Border}
	}
	renderRow := func(cells [][]styledRun, rowSt tcell.Style) ([]renderedLine, int) {
		wrapped := make([][][]styledRun, cols)
		maxH := 1
		for c := 0; c < cols; c++ {
			wrapped[c] = wrapStyledRuns(cells[c], colW[c], colW[c])
			if len(wrapped[c]) > maxH {
				maxH = len(wrapped[c])
			}
		}
		out := make([]renderedLine, 0, maxH)
		vSt := a.styles.Border
		if rowSt.GetBackground() == a.palette.TableHeaderBG {
			vSt = a.styles.TableHeader.Foreground(a.palette.Border)
		}
		for lineIdx := 0; lineIdx < maxH; lineIdx++ {
			var runs []styledRun
			runs = append(runs, styledRun{text: vChar, style: vSt})
			for c := 0; c < cols; c++ {
				var cellLine []styledRun
				if lineIdx < len(wrapped[c]) {
					cellLine = wrapped[c][lineIdx]
				}
				runs = append(runs, styledRun{text: " ", style: rowSt})
				runs = append(runs, alignCellRuns(cellLine, colW[c], tbl.aligns[c], rowSt)...)
				runs = append(runs, styledRun{text: " ", style: rowSt})
				runs = append(runs, styledRun{text: vChar, style: vSt})
			}
			out = append(out, newRunsLine(rowSt, false, runs...))
		}
		return out, maxH
	}

	var rows []renderedLine
	rows = append(rows, borderLine(tl, tm, tr))
	hdrLines, _ := renderRow(hdrRuns, a.styles.TableHeader)
	rows = append(rows, hdrLines...)
	rows = append(rows, borderLine(ml, mm, mr))
	prevMulti := false
	for rIdx, cells := range bodyRuns {
		rowLines, h := renderRow(cells, a.styles.Base)
		if rIdx > 0 && (prevMulti || h > 1) {
			rows = append(rows, borderLine(ml, mm, mr))
		}
		rows = append(rows, rowLines...)
		prevMulti = h > 1
	}
	rows = append(rows, borderLine(bl, bm, br))
	return rows
}

// parseInlineMarkdownRuns parses inline Markdown syntax into composable styled
// runs, supporting code spans (1+ backticks), bold, italic, bold+italic,
// strikethrough, links, autolinks, images, and backslash escapes.
func (a *App) parseInlineMarkdownRuns(line string, base tcell.Style) []styledRun {
	if line == "" {
		return nil
	}
	if !strings.ContainsAny(line, "`*_~[!<\\") {
		return []styledRun{{text: line, style: base}}
	}

	var runs []styledRun
	var plain strings.Builder
	flushPlain := func() {
		if plain.Len() > 0 {
			runs = append(runs, styledRun{text: plain.String(), style: base})
			plain.Reset()
		}
	}

	n := len(line)
	for i := 0; i < n; {
		c := line[i]

		// Backslash escape for ASCII punctuation.
		if c == '\\' && i+1 < n && isEscapableMarkdownByte(line[i+1]) {
			plain.WriteByte(line[i+1])
			i += 2
			continue
		}

		// Inline code span: `...` or ``...``
		if c == '`' {
			ticks := 0
			for i+ticks < n && line[i+ticks] == '`' {
				ticks++
			}
			delim := line[i : i+ticks]
			if end := findClosingTicks(line, i+ticks, ticks); end >= 0 {
				content := line[i+ticks : end]
				if len(content) >= 2 && content[0] == ' ' && content[len(content)-1] == ' ' && strings.TrimSpace(content) != "" {
					content = content[1 : len(content)-1]
				}
				flushPlain()
				codeSt := a.styles.InlineCode
				if base.HasBold() {
					codeSt = codeSt.Bold(true)
				}
				runs = append(runs, styledRun{text: content, style: codeSt})
				i = end + len(delim)
				continue
			}
		}

		// Image: ![alt](url)
		if c == '!' && i+1 < n && line[i+1] == '[' {
			if alt, endIdx, ok := parseMarkdownLink(line, i+1); ok {
				flushPlain()
				lbl := "[img]"
				if strings.TrimSpace(alt) != "" {
					lbl = "[img: " + strings.TrimSpace(alt) + "]"
				}
				runs = append(runs, styledRun{text: lbl, style: base.Foreground(a.palette.Muted).Italic(true)})
				i = endIdx
				continue
			}
		}

		// Link: [label](url)
		if c == '[' {
			if label, endIdx, ok := parseMarkdownLink(line, i); ok {
				flushPlain()
				linkSt := base.Foreground(a.palette.Info).Underline(true)
				runs = append(runs, a.parseInlineMarkdownRuns(label, linkSt)...)
				i = endIdx
				continue
			}
		}

		// Autolink: <https://...> or <http://...>
		if c == '<' && (strings.HasPrefix(line[i:], "<https://") || strings.HasPrefix(line[i:], "<http://")) {
			if closeIdx := strings.IndexByte(line[i+1:], '>'); closeIdx > 0 {
				url := line[i+1 : i+1+closeIdx]
				if !strings.ContainsAny(url, " \t\n") {
					flushPlain()
					linkSt := base.Foreground(a.palette.Info).Underline(true)
					runs = append(runs, styledRun{text: url, style: linkSt})
					i += closeIdx + 2
					continue
				}
			}
		}

		// Strikethrough: ~~...~~
		if c == '~' && i+1 < n && line[i+1] == '~' {
			if end := findClosingMarker(line, i+2, "~~", false); end > i+2 {
				flushPlain()
				strikeSt := base.Foreground(a.palette.Muted).StrikeThrough(true)
				runs = append(runs, a.parseInlineMarkdownRuns(line[i+2:end], strikeSt)...)
				i = end + 2
				continue
			}
		}

		// Bold+Italic (*** / ___), Bold (** / __), Italic (* / _)
		if c == '*' || c == '_' {
			if c == '_' && i > 0 && isWordByteBefore(line, i) {
				plain.WriteByte(c)
				i++
				continue
			}
			// Try 3, 2, 1 delimiter lengths.
			matched := false
			for _, dLen := range []int{3, 2, 1} {
				if i+dLen > n {
					continue
				}
				allSame := true
				for k := 0; k < dLen; k++ {
					if line[i+k] != c {
						allSame = false
						break
					}
				}
				if !allSame {
					continue
				}
				// Ensure we don't partially consume a longer run of the same char.
				if i+dLen < n && line[i+dLen] == c {
					continue
				}
				delim := line[i : i+dLen]
				if end := findClosingMarker(line, i+dLen, delim, c == '_'); end > i+dLen {
					flushPlain()
					childSt := base
					switch dLen {
					case 3:
						childSt = childSt.Bold(true).Italic(true)
					case 2:
						childSt = childSt.Bold(true)
					case 1:
						childSt = childSt.Italic(true)
					}
					runs = append(runs, a.parseInlineMarkdownRuns(line[i+dLen:end], childSt)...)
					i = end + dLen
					matched = true
					break
				}
			}
			if matched {
				continue
			}
		}

		_, size := utf8.DecodeRuneInString(line[i:])
		if size <= 0 {
			size = 1
		}
		plain.WriteString(line[i : i+size])
		i += size
	}
	flushPlain()
	return mergeStyledRuns(runs)
}

func isEscapableMarkdownByte(b byte) bool {
	switch b {
	case '\\', '`', '*', '_', '{', '}', '[', ']', '(', ')', '#', '+', '-', '.', '!', '|', '~', '>':
		return true
	}
	return false
}

func isWordByteBefore(s string, idx int) bool {
	if idx <= 0 {
		return false
	}
	r, _ := utf8.DecodeLastRuneInString(s[:idx])
	return unicode.IsLetter(r) || unicode.IsDigit(r)
}

func isWordByteAfter(s string, idx int) bool {
	if idx >= len(s) {
		return false
	}
	r, _ := utf8.DecodeRuneInString(s[idx:])
	return unicode.IsLetter(r) || unicode.IsDigit(r)
}

func findClosingTicks(s string, start, ticks int) int {
	for i := start; i < len(s); {
		if s[i] == '`' {
			j := i
			for j < len(s) && s[j] == '`' {
				j++
			}
			if j-i == ticks {
				return i
			}
			i = j
			continue
		}
		i++
	}
	return -1
}

func findClosingMarker(s string, start int, marker string, wordBoundary bool) int {
	if start >= len(s) || s[start] == ' ' || s[start] == '\t' {
		return -1
	}
	mLen := len(marker)
	mChar := marker[0]
	for i := start; i+mLen <= len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			i++
			continue
		}
		if s[i] == '`' {
			ticks := 0
			for i+ticks < len(s) && s[i+ticks] == '`' {
				ticks++
			}
			if end := findClosingTicks(s, i+ticks, ticks); end >= 0 {
				i = end + ticks - 1
				continue
			}
		}
		if s[i:i+mLen] == marker {
			if i > start && (s[i-1] == ' ' || s[i-1] == '\t') {
				continue
			}
			// Do not match inside a longer run of the same marker char.
			if i+mLen < len(s) && s[i+mLen] == mChar {
				continue
			}
			if wordBoundary && isWordByteAfter(s, i+mLen) {
				continue
			}
			return i
		}
	}
	return -1
}

func parseMarkdownLink(s string, openBracket int) (label string, endIdx int, ok bool) {
	if openBracket >= len(s) || s[openBracket] != '[' {
		return "", 0, false
	}
	depth := 1
	closeBracket := -1
	for i := openBracket + 1; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			i++
			continue
		}
		if s[i] == '`' {
			ticks := 0
			for i+ticks < len(s) && s[i+ticks] == '`' {
				ticks++
			}
			if end := findClosingTicks(s, i+ticks, ticks); end >= 0 {
				i = end + ticks - 1
				continue
			}
		}
		if s[i] == '[' {
			depth++
		} else if s[i] == ']' {
			depth--
			if depth == 0 {
				closeBracket = i
				break
			}
		}
	}
	if closeBracket <= openBracket+1 || closeBracket+1 >= len(s) || s[closeBracket+1] != '(' {
		return "", 0, false
	}
	// Find matching ')' allowing balanced parentheses in URLs.
	pDepth := 1
	closeParen := -1
	for i := closeBracket + 2; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			i++
			continue
		}
		if s[i] == '(' {
			pDepth++
		} else if s[i] == ')' {
			pDepth--
			if pDepth == 0 {
				closeParen = i
				break
			}
		}
	}
	if closeParen <= closeBracket+2 {
		return "", 0, false
	}
	return s[openBracket+1 : closeBracket], closeParen + 1, true
}

// extractLastCodeBlock returns the language and body of the last fenced code
// block in md, used by the Shift+Y copy-code shortcut in Scroll mode.
func extractLastCodeBlock(md string) (lang, code string, ok bool) {
	lines := strings.Split(strings.ReplaceAll(md, "\r\n", "\n"), "\n")
	for i := 0; i < len(lines); i++ {
		fc, fl, l, open := parseFenceOpen(lines[i])
		if !open {
			continue
		}
		var body []string
		i++
		for i < len(lines) && !isFenceClose(lines[i], fc, fl) {
			body = append(body, lines[i])
			i++
		}
		lang = strings.TrimSpace(l)
		code = strings.Join(body, "\n")
		ok = true
	}
	return lang, code, ok
}
