package tui

import (
	"fmt"
	"strings"
	"time"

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
	if strings.HasPrefix(id, "group:") {
		v.expanded[id] = !v.expanded[id]
	} else {
		ag.ToggleItem(id)
	}
	if id != "" {
		v.selected = id
		v.jump = true
	}
}

func (v *agentPaneView) selectBlock(key string) {
	if len(v.blocks) == 0 {
		return
	}
	i := len(v.blocks)
	for k, id := range v.blocks {
		if id == v.selected {
			i = k
			break
		}
	}
	if key == "[" {
		i = max(0, i-1)
	} else if i == len(v.blocks) {
		i = 0
	} else {
		i = min(i+1, len(v.blocks)-1)
	}
	v.selected = v.blocks[i]
	v.jump = true
}

func exploration(it core.TranscriptItem) bool {
	return it.Kind == core.ItemToolCall && it.ToolStatus == "done" && (it.ToolName == "Read" || it.ToolName == "Glob" || it.ToolName == "Grep")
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
	if v.cache == nil || v.cacheWidth != w || v.cachePalette != a.palette || v.cacheASCII != a.ascii || v.cacheTimestamps != showTS {
		v.cache = map[string]cachedBlock{}
		v.cacheWidth = w
		v.cachePalette = a.palette
		v.cacheASCII = a.ascii
		v.cacheTimestamps = showTS
	}
	if v.expanded == nil {
		v.expanded = map[string]bool{}
	}
	v.blocks = v.blocks[:0]
	blocks := make([]transcriptBlock, 0, len(snap.Items))
	total := 0
	add := func(id string, rows []renderedLine) {
		if id != "" {
			v.blocks = append(v.blocks, id)
		}
		blocks = append(blocks, transcriptBlock{id, total, rows})
		total += len(rows)
	}
	item := func(it core.TranscriptItem) {
		id := ""
		if it.Kind == core.ItemToolCall || it.Kind == core.ItemThinking {
			id = it.ID
		}
		b, ok := v.cache[it.ID]
		if !ok || b.item != it || it.ToolStatus == "running" {
			b = cachedBlock{it, a.transcriptRows(it, w)}
			v.cache[it.ID] = b
		}
		add(id, b.rows)
	}
	for i := 0; i < len(snap.Items); {
		it := snap.Items[i]
		if exploration(it) {
			j, reads, ms := i, 0, int64(0)
			for j < len(snap.Items) && exploration(snap.Items[j]) {
				if snap.Items[j].ToolName == "Read" {
					reads++
				}
				ms += snap.Items[j].DurationMs
				j++
			}
			if j-i >= 2 {
				id := "group:" + it.ID
				label := a.arrow(!v.expanded[id]) + " Explored"
				if reads > 0 {
					label += fmt.Sprintf("  ·  Read × %d", reads)
				}
				if searches := j - i - reads; searches > 0 {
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
				a.registerClick(core.Rect{X: r.X + 1, Y: y, W: w, H: 1}, func() { v.toggle(ag, b.id) })
			}
			bg := line.style.GetBackground()
			if bg == a.palette.Raised || bg == a.palette.Selection || bg == a.palette.Surface {
				a.fill(core.Rect{X: r.X, Y: y, W: r.W - 1, H: 1}, line.style)
			}
			if len(line.spans) > 0 {
				a.drawHighlightedLine(r.X+1, y, w, line.text, line.spans, bg)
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

func (a *App) transcriptRows(it core.TranscriptItem, w int) []renderedLine {
	var rows []renderedLine
	add := func(text string, st tcell.Style) { rows = append(rows, renderedLine{text: text, style: st}) }
	wrap := func(text, prefix string, st tcell.Style) {
		for _, line := range wrapText(text, max(1, w-displayWidth(prefix))) {
			add(prefix+line, st)
		}
	}
	dur := ""
	ms := it.DurationMs
	if it.ToolStatus == "running" {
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
		add(a.arrow(it.Collapsed)+" Thinking"+dur, a.styles.Muted.Italic(true))
		if !it.Collapsed {
			wrap(it.Text, "  ", a.styles.Muted.Italic(true))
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

func (a *App) renderSimpleMarkdown(md string, w int) []renderedLine {
	var rows []renderedLine
	code, lang := false, ""
	lines := strings.Split(strings.ReplaceAll(md, "\r\n", "\n"), "\n")
	for n := 0; n < len(lines); n++ {
		raw := lines[n]
		t := strings.TrimSpace(raw)
		if strings.HasPrefix(t, "```") {
			code = !code
			lang = strings.TrimSpace(strings.TrimPrefix(t, "```"))
			if code && lang != "" {
				rows = append(rows, renderedLine{text: "  " + lang, style: a.styles.Muted})
			}
			continue
		}
		if code {
			for _, line := range wrapText(raw, max(1, w-2)) {
				line = "  " + line
				spans, _ := syntax.HighlightSource("source."+lang, []byte(line))
				rows = append(rows, renderedLine{text: line, style: a.styles.Surface.Foreground(a.palette.Info), spans: spans})
			}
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
				for i := n; i < j; i++ {
					if i == n+1 {
						continue
					}
					var cells []string
					for _, cell := range strings.Split(strings.Trim(strings.TrimSpace(lines[i]), "|"), "|") {
						text := fitLabel(strings.TrimSpace(cell), cw)
						cells = append(cells, text+strings.Repeat(" ", max(0, cw-displayWidth(text))))
					}
					sep := " │ "
					if a.ascii {
						sep = " | "
					}
					rows = append(rows, renderedLine{text: strings.Join(cells, sep), style: a.styles.Base.Bold(i == n)})
				}
				n = j - 1
				continue
			}
		}
		st := a.styles.Base
		switch {
		case strings.HasPrefix(t, "# ") || strings.HasPrefix(t, "## ") || strings.HasPrefix(t, "### "):
			raw = strings.TrimLeft(t, "# ")
			st = a.styles.Accent.Bold(true)
		case strings.HasPrefix(t, "> "):
			st = a.styles.Muted.Italic(true)
		case strings.HasPrefix(t, "- ") || strings.HasPrefix(t, "* "):
			if !a.ascii {
				raw = strings.TrimSuffix(raw, t) + "• " + t[2:]
			}
		}
		for _, line := range wrapText(raw, w) {
			row := renderedLine{text: line, style: st}
			if count := strings.Count(line, "`"); count >= 2 && count%2 == 0 {
				var sb strings.Builder
				for i, part := range strings.Split(line, "`") {
					start := sb.Len()
					sb.WriteString(part)
					if i%2 == 1 {
						row.spans = append(row.spans, syntax.Span{Start: start, End: sb.Len(), Token: syntax.TokenString})
					}
				}
				row.text = sb.String()
			}
			rows = append(rows, row)
		}
	}
	return rows
}
