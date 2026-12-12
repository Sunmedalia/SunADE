package tui

import (
	"fmt"
	"strings"
	"time"

	"dodo/internal/config"
	"dodo/internal/core"
	"dodo/internal/syntax"
	"github.com/gdamore/tcell/v3"
)

type cachedBlock struct {
	item core.TranscriptItem
	rows []renderedLine
}

type transcriptBlock struct {
	id    string
	start int
	rows  []renderedLine
}

func (v *agentPaneView) toggle(ag *core.AgentController, id string) {
	v.toggleWithJump(ag, id, true)
}

func (v *agentPaneView) toggleWithJump(ag *core.AgentController, id string, jump bool) {
	if strings.HasPrefix(id, "group:") {
		if v.expanded == nil {
			v.expanded = map[string]bool{}
		}
		v.expanded[id] = !v.expanded[id]
	} else {
		ag.ToggleItem(id)
	}
	if id != "" {
		v.selected = id
		if jump {
			v.jump = true
		}
	}
}

func (v *agentPaneView) hasBlock(id string) bool {
	for _, b := range v.blocks {
		if b == id {
			return true
		}
	}
	return false
}

func (v *agentPaneView) selectBlock(key string) {
	if len(v.blocks) == 0 {
		return
	}
	i := -1
	for k, id := range v.blocks {
		if id == v.selected {
			i = k
			break
		}
	}
	if i < 0 {
		// Start from the most recent block regardless of [ or ] when nothing is selected yet.
		i = len(v.blocks) - 1
	} else if key == "[" {
		i = max(0, i-1)
	} else {
		i = min(i+1, len(v.blocks)-1)
	}
	v.selected = v.blocks[i]
	v.jump = true
}

const thinkingStreamPreviewLines = 6

func exploration(it core.TranscriptItem) bool {
	if it.Kind != core.ItemToolCall || it.ToolStatus != "done" {
		return false
	}
	switch it.ToolName {
	case "Read", "Glob", "Grep", "ListDir", "Outline":
		return true
	}
	return false
}

func thinkingSummary(text string) string {
	for _, raw := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		s := strings.TrimSpace(raw)
		s = strings.TrimLeft(s, "#>-*• ")
		s = strings.TrimSpace(s)
		if s != "" {
			return s
		}
	}
	return ""
}

func (a *App) drawAgentTranscript(r core.Rect, snap core.AgentSnapshot, v *agentPaneView, ag *core.AgentController) {
	if len(snap.Items) == 0 {
		v.cache = nil
		v.expanded = nil
		v.lastTotal = 0
		v.selected = ""
		v.blocks = nil
		v.scrollLines = 0
		a.drawAgentWelcome(r, snap)
		return
	}
	w := max(3, r.W-3)
	showTS := a.cfg.NativeAgent.UI.EffectiveShowTimestamps()
	thinkMode := snap.ThinkingDisplay
	if thinkMode == "" {
		thinkMode = a.cfg.NativeAgent.UI.EffectiveThinkingDisplay()
	}
	if v.cache == nil || v.cacheWidth != w || v.cachePalette != a.palette || v.cacheASCII != a.ascii || v.cacheTimestamps != showTS || v.cacheThinking != thinkMode {
		v.cache = map[string]cachedBlock{}
		v.cacheWidth = w
		v.cachePalette = a.palette
		v.cacheASCII = a.ascii
		v.cacheTimestamps = showTS
		v.cacheThinking = thinkMode
	}
	if v.expanded == nil {
		v.expanded = map[string]bool{}
	}
	v.blocks = v.blocks[:0]
	blocks := make([]transcriptBlock, 0, len(snap.Items))
	total := 0
	add := func(id string, rows []renderedLine) {
		if len(rows) == 0 {
			return
		}
		if id != "" {
			v.blocks = append(v.blocks, id)
		}
		blocks = append(blocks, transcriptBlock{id, total, rows})
		total += len(rows)
	}
	item := func(it core.TranscriptItem) {
		if it.Kind == core.ItemThinking && thinkMode == config.ThinkingDisplayHidden {
			return
		}
		id := ""
		if it.Kind == core.ItemToolCall || it.Kind == core.ItemThinking {
			id = it.ID
		}
		live := it.ToolStatus == "running" || (it.Kind == core.ItemThinking && !it.Finished)
		b, ok := v.cache[it.ID]
		if !ok || b.item != it || live {
			b = cachedBlock{it, a.transcriptRows(it, w, thinkMode)}
			v.cache[it.ID] = b
		}
		add(id, b.rows)
	}
	for i := 0; i < len(snap.Items); {
		it := snap.Items[i]
		if exploration(it) {
			// Group consecutive exploration tools, bridging over finished collapsed
			// thinking blocks so multi-step codebase exploration stays compact.
			j, reads, explores, ms := i, 0, 0, int64(0)
			lastExplore := i
			for j < len(snap.Items) {
				cur := snap.Items[j]
				if exploration(cur) {
					explores++
					if cur.ToolName == "Read" || cur.ToolName == "Outline" {
						reads++
					}
					ms += cur.DurationMs
					lastExplore = j
					j++
					continue
				}
				if cur.Kind == core.ItemThinking && cur.Finished && (cur.Collapsed || thinkMode == config.ThinkingDisplayHidden) {
					j++
					continue
				}
				break
			}
			j = lastExplore + 1
			if explores >= 2 {
				id := "group:" + it.ID
				label := a.arrow(!v.expanded[id]) + " Explored"
				if reads > 0 {
					label += fmt.Sprintf("  ·  Read × %d", reads)
				}
				if searches := explores - reads; searches > 0 {
					label += fmt.Sprintf("  ·  Search × %d", searches)
				}
				if ms > 0 {
					label += fmt.Sprintf("  ·  %dms total", ms)
				}
				add(id, []renderedLine{{text: label, style: a.styles.Success}})
				if v.expanded[id] {
					for _, child := range snap.Items[i:j] {
						item(child)
					}
				}
				i = j
				continue
			}
		}
		item(it)
		i++
	}
	if v.scrollLines > 0 && v.lastTotal > 0 {
		v.scrollLines += total - v.lastTotal
	}
	v.lastTotal = total
	if v.jump {
		for _, b := range blocks {
			if b.id == v.selected {
				v.scrollLines = total - r.H - b.start + 1
				break
			}
		}
		v.jump = false
	}
	v.scrollLines = max(0, min(v.scrollLines, total-r.H))
	start := max(0, total-r.H-v.scrollLines)
	for _, b := range blocks {
		if b.start >= start+r.H {
			break
		}
		if b.start+len(b.rows) <= start {
			continue
		}
		for i := max(0, start-b.start); i < len(b.rows) && b.start+i < start+r.H; i++ {
			line := b.rows[i]
			y := r.Y + b.start + i - start
			if i == 0 && b.id != "" {
				if a.focus == FocusAgentLog && v.selected == b.id {
					line.style = a.styles.Selection
				}
				blockID := b.id
				a.registerClick(core.Rect{X: r.X + 1, Y: y, W: w, H: 1}, func() {
					// Clicking a block header toggles in place without jumping the viewport.
					v.toggleWithJump(ag, blockID, false)
				})
			}
			bg := line.style.GetBackground()
			if bg == a.palette.Raised || bg == a.palette.Selection || bg == a.palette.Surface {
				a.fill(core.Rect{X: r.X, Y: y, W: r.W - 1, H: 1}, line.style)
			}
			if len(line.spans) > 0 {
				a.drawStyledHighlightedLine(r.X+1, y, w, line.text, line.spans, line.style)
			} else {
				a.put(r.X+1, y, w, line.text, line.style)
			}
		}
	}
	a.drawScrollbar(r.X+r.W-1, r.Y, r.H, total, start, r.H)
}

func (a *App) arrow(collapsed bool) string {
	if a.ascii {
		if collapsed {
			return ">"
		}
		return "v"
	}
	if collapsed {
		return "▸"
	}
	return "▾"
}

func (a *App) transcriptRows(it core.TranscriptItem, w int, thinkMode string) []renderedLine {
	var rows []renderedLine
	add := func(text string, st tcell.Style) { rows = append(rows, renderedLine{text: text, style: st}) }
	wrap := func(text, prefix string, st tcell.Style) {
		for _, line := range wrapText(text, max(1, w-displayWidth(prefix))) {
			add(prefix+line, st)
		}
	}
	dur := ""
	ms := it.DurationMs
	if it.ToolStatus == "running" || (it.Kind == core.ItemThinking && !it.Finished && !it.CreatedAt.IsZero()) {
		ms = time.Since(it.CreatedAt).Milliseconds()
	}
	if ms > 0 {
		d := time.Duration(ms) * time.Millisecond
		if d >= time.Second {
			d = d.Round(100 * time.Millisecond)
		}
		dur = "  ·  " + d.String()
	}
	switch it.Kind {
	case core.ItemUser:
		add("", a.styles.Base)
		prefix := "› "
		if a.ascii {
			prefix = "> "
		}
		if a.cfg.NativeAgent.UI.EffectiveShowTimestamps() && w >= 48 {
			prefix += it.CreatedAt.Format("15:04") + "  "
		}
		for _, line := range wrapText(it.Text, max(1, w-displayWidth(prefix))) {
			add(prefix+line, a.styles.Raised.Bold(true))
			prefix = strings.Repeat(" ", displayWidth(prefix))
		}
	case core.ItemAssistant:
		add("", a.styles.Base)
		rows = append(rows, a.renderSimpleMarkdown(it.Text, w)...)
	case core.ItemThinking:
		bar := "│ "
		if a.ascii {
			bar = "| "
		}
		headerSt := a.styles.Muted.Italic(true)
		var header string
		if !it.Finished {
			spin := spinnerGlyph(a.animFrame, a.ascii)
			header = a.arrow(it.Collapsed) + " " + spin + " Thinking" + dur
			headerSt = a.styles.Accent.Italic(true)
		} else {
			header = a.arrow(it.Collapsed) + " Thinking" + dur
			if it.Collapsed {
				if sum := thinkingSummary(it.Text); sum != "" {
					sep := "  ·  "
					rem := w - displayWidth(header) - displayWidth(sep)
					if rem >= 8 {
						header += sep + fitLabel(sum, rem)
					}
				}
			}
		}
		add(fitLabel(header, w), headerSt)
		if !it.Collapsed && strings.TrimSpace(it.Text) != "" {
			bodyLines := wrapText(strings.TrimSpace(it.Text), max(1, w-displayWidth(bar)))
			// During live streaming in stream_collapse mode (unless manually expanded),
			// keep a compact 6-line tail window so long chains don't flood the viewport.
			if !it.Finished && !it.Manual && thinkMode == config.ThinkingDisplayStreamCollapse && len(bodyLines) > thinkingStreamPreviewLines {
				hiddenCount := len(bodyLines) - thinkingStreamPreviewLines
				ellipsis := "…"
				if a.ascii {
					ellipsis = "..."
				}
				add(fmt.Sprintf("%s%s +%d earlier lines", bar, ellipsis, hiddenCount), a.styles.Muted)
				bodyLines = bodyLines[hiddenCount:]
			}
			bodySt := a.styles.Muted.Italic(true)
			for _, bl := range bodyLines {
				add(bar+bl, bodySt)
			}
		}
	case core.ItemToolCall:
		icon, st := "✓", a.styles.Success
		if a.ascii {
			icon = "ok"
		}
		switch it.ToolStatus {
		case "running":
			icon, st = spinnerGlyph(a.animFrame, a.ascii), a.styles.Accent
		case "failed":
			icon, st = "!", a.styles.Danger
		case "stopped":
			icon, st = "-", a.styles.Muted
		}
		title := it.Title
		if title == "" {
			title = it.ToolName
		}
		if displayWidth(dur) > w/2 {
			dur = ""
		}
		prefix := a.arrow(it.Collapsed) + " " + icon + " "
		add(prefix+fitLabel(title, w-displayWidth(prefix+dur))+dur, st)
		if !it.Collapsed {
			if it.Args != "" && (it.ToolStatus != "running" || it.Manual) {
				wrap(it.Args, "    ", a.styles.Muted)
			}
			if it.Detail != "" {
				wrap(strings.TrimSpace(it.Detail), "    ", a.styles.Muted)
			}
		}
	case core.ItemSystem:
		wrap(it.Text, "· ", a.styles.Info)
	case core.ItemError:
		wrap(it.Text, "! ", a.styles.Danger.Bold(true))
	}
	return rows
}

func markdownCodeLangExt(lang string) string {
	l := strings.ToLower(strings.TrimSpace(lang))
	if i := strings.IndexAny(l, " \t{"); i >= 0 {
		l = l[:i]
	}
	switch l {
	case "golang", "go":
		return "go"
	case "python", "py":
		return "py"
	case "typescript", "ts", "tsx":
		return "ts"
	case "javascript", "js", "jsx", "mjs", "cjs":
		return "js"
	case "rust", "rs":
		return "rs"
	case "bash", "sh", "zsh", "shell":
		return "sh"
	case "yaml", "yml":
		return "yaml"
	case "markdown", "md":
		return "md"
	case "cpp", "c++", "cxx", "cc", "hpp":
		return "cpp"
	case "c", "h":
		return "c"
	case "json", "jsonc":
		return "json"
	case "sql":
		return "sql"
	case "toml":
		return "toml"
	case "html", "xml", "svg":
		return "html"
	case "css", "scss":
		return "css"
	default:
		return l
	}
}

func (a *App) renderCodeBlock(lang string, codeLines []string, w int) []renderedLine {
	var rows []renderedLine
	ext := markdownCodeLangExt(lang)
	full := strings.Join(codeLines, "\n")
	var allSpans []syntax.Span
	if ext != "" && full != "" {
		allSpans, _ = syntax.HighlightSource("source."+ext, []byte(full))
	}
	st := a.styles.Surface.Foreground(a.palette.Info)
	offset := 0
	spanIdx := 0
	for _, raw := range codeLines {
		lineStart := offset
		lineEnd := offset + len(raw)
		offset = lineEnd + 1 // +1 for '\n'
		// Collect spans overlapping this source line, shifted by +2 for "  " prefix.
		var lineSpans []syntax.Span
		for spanIdx < len(allSpans) && allSpans[spanIdx].End <= lineStart {
			spanIdx++
		}
		for k := spanIdx; k < len(allSpans) && allSpans[k].Start < lineEnd; k++ {
			sp := allSpans[k]
			s := max(sp.Start, lineStart) - lineStart + 2
			e := min(sp.End, lineEnd) - lineStart + 2
			if e > s {
				lineSpans = append(lineSpans, syntax.Span{Start: s, End: e, Token: sp.Token})
			}
		}
		wrapped := wrapText(raw, max(1, w-2))
		if len(wrapped) == 1 {
			rows = append(rows, renderedLine{text: "  " + wrapped[0], style: st, spans: lineSpans})
		} else {
			for _, wl := range wrapped {
				rows = append(rows, renderedLine{text: "  " + wl, style: st})
			}
		}
	}
	return rows
}

func parseInlineMarkdown(line string) (string, []syntax.Span) {
	if !strings.ContainsAny(line, "`*[") {
		return line, nil
	}
	var sb strings.Builder
	var spans []syntax.Span
	for i := 0; i < len(line); {
		switch {
		case line[i] == '`':
			if end := strings.IndexByte(line[i+1:], '`'); end >= 0 {
				start := sb.Len()
				sb.WriteString(line[i+1 : i+1+end])
				if sb.Len() > start {
					spans = append(spans, syntax.Span{Start: start, End: sb.Len(), Token: syntax.TokenString})
				}
				i += end + 2
				continue
			}
		case i+1 < len(line) && line[i] == '*' && line[i+1] == '*':
			if end := strings.Index(line[i+2:], "**"); end > 0 {
				start := sb.Len()
				sb.WriteString(line[i+2 : i+2+end])
				spans = append(spans, syntax.Span{Start: start, End: sb.Len(), Token: syntax.TokenKeyword})
				i += end + 4
				continue
			}
		case line[i] == '[':
			if mid := strings.Index(line[i+1:], "]("); mid > 0 {
				urlStart := i + 1 + mid + 2
				if closeParen := strings.IndexByte(line[urlStart:], ')'); closeParen > 0 {
					start := sb.Len()
					sb.WriteString(line[i+1 : i+1+mid])
					spans = append(spans, syntax.Span{Start: start, End: sb.Len(), Token: syntax.TokenType})
					i = urlStart + closeParen + 1
					continue
				}
			}
		}
		sb.WriteByte(line[i])
		i++
	}
	return sb.String(), spans
}

func (a *App) renderSimpleMarkdown(md string, w int) []renderedLine {
	var rows []renderedLine
	lines := strings.Split(strings.ReplaceAll(md, "\r\n", "\n"), "\n")
	for n := 0; n < len(lines); n++ {
		raw := lines[n]
		t := strings.TrimSpace(raw)
		if strings.HasPrefix(t, "```") {
			lang := strings.TrimSpace(strings.TrimPrefix(t, "```"))
			var block []string
			n++
			for n < len(lines) && !strings.HasPrefix(strings.TrimSpace(lines[n]), "```") {
				block = append(block, lines[n])
				n++
			}
			if lang != "" {
				rows = append(rows, renderedLine{text: "  " + lang, style: a.styles.Muted})
			}
			rows = append(rows, a.renderCodeBlock(lang, block, w)...)
			continue
		}
		if (t == "---" || t == "***" || t == "___") && w >= 4 {
			hr := "─"
			if a.ascii {
				hr = "-"
			}
			rows = append(rows, renderedLine{text: strings.Repeat(hr, min(w, 40)), style: a.styles.Border})
			continue
		}
		if strings.HasPrefix(t, "|") && strings.Count(t, "|") >= 2 && n+1 < len(lines) && strings.HasPrefix(strings.TrimSpace(lines[n+1]), "|") && strings.Trim(lines[n+1], " |:-") == "" {
			j := n + 2
			for j < len(lines) && strings.HasPrefix(strings.TrimSpace(lines[j]), "|") {
				j++
			}
			cols := strings.Split(strings.Trim(t, "|"), "|")
			cw := (w+3)/len(cols) - 3
			if cw >= 3 {
				sep := " │ "
				hr := "─"
				cross := "─┼─"
				if a.ascii {
					sep = " | "
					hr = "-"
					cross = "-+-"
				}
				for i := n; i < j; i++ {
					if i == n+1 {
						var div []string
						for range cols {
							div = append(div, strings.Repeat(hr, cw))
						}
						rows = append(rows, renderedLine{text: strings.Join(div, cross), style: a.styles.Border})
						continue
					}
					var cells []string
					for _, cell := range strings.Split(strings.Trim(strings.TrimSpace(lines[i]), "|"), "|") {
						text := fitLabel(strings.TrimSpace(cell), cw)
						cells = append(cells, text+strings.Repeat(" ", max(0, cw-displayWidth(text))))
					}
					rows = append(rows, renderedLine{text: strings.Join(cells, sep), style: a.styles.Base.Bold(i == n)})
				}
				n = j - 1
				continue
			}
		}
		st := a.styles.Base
		firstPrefix := ""
		contPrefix := ""
		body := raw
		switch {
		case strings.HasPrefix(t, "# ") || strings.HasPrefix(t, "## ") || strings.HasPrefix(t, "### ") || strings.HasPrefix(t, "#### "):
			body = strings.TrimLeft(t, "# ")
			st = a.styles.Accent.Bold(true)
		case strings.HasPrefix(t, "> "):
			body = strings.TrimPrefix(t, "> ")
			st = a.styles.Muted.Italic(true)
			if a.ascii {
				firstPrefix, contPrefix = "| ", "| "
			} else {
				firstPrefix, contPrefix = "│ ", "│ "
			}
		case strings.HasPrefix(t, "- [x] ") || strings.HasPrefix(t, "- [X] "):
			indent := strings.TrimSuffix(raw, t)
			body = t[6:]
			if a.ascii {
				firstPrefix = indent + "[x] "
			} else {
				firstPrefix = indent + "☑ "
			}
			contPrefix = strings.Repeat(" ", displayWidth(firstPrefix))
		case strings.HasPrefix(t, "- [ ] "):
			indent := strings.TrimSuffix(raw, t)
			body = t[6:]
			if a.ascii {
				firstPrefix = indent + "[ ] "
			} else {
				firstPrefix = indent + "☐ "
			}
			contPrefix = strings.Repeat(" ", displayWidth(firstPrefix))
		case strings.HasPrefix(t, "- ") || strings.HasPrefix(t, "* "):
			indent := strings.TrimSuffix(raw, t)
			body = t[2:]
			if a.ascii {
				firstPrefix = indent + "- "
			} else {
				firstPrefix = indent + "• "
			}
			contPrefix = strings.Repeat(" ", displayWidth(firstPrefix))
		}
		availW := max(1, w-displayWidth(firstPrefix))
		for idx, line := range wrapText(body, availW) {
			pref := contPrefix
			if idx == 0 {
				pref = firstPrefix
			}
			parsed, spans := parseInlineMarkdown(line)
			if pref != "" && len(spans) > 0 {
				shift := len(pref)
				for k := range spans {
					spans[k].Start += shift
					spans[k].End += shift
				}
			}
			rows = append(rows, renderedLine{text: pref + parsed, style: st, spans: spans})
		}
	}
	return rows
}
