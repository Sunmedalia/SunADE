package tui

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"dodo/internal/config"
	"dodo/internal/core"
	"github.com/gdamore/tcell/v3"
)

type cachedBlock struct {
	item      core.TranscriptItem
	streaming bool
	rows      []renderedLine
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

const (
	thinkingStreamPreviewLines = 6
	toolDetailMaxPreviewLines  = 24
	toolDetailHeadLines        = 18
	toolDetailTailLines        = 4
)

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

// explorationGroupRange computes the contiguous exploration group starting at
// items[start], bridging only over finished thinking blocks that are collapsed
// or hidden under thinkMode. Shared by both transcript rendering and copy/yank.
func explorationGroupRange(items []core.TranscriptItem, start int, thinkMode string) (end, explores, reads int, totalMs int64) {
	if start < 0 || start >= len(items) || !exploration(items[start]) {
		return start, 0, 0, 0
	}
	j := start
	lastExplore := start
	for j < len(items) {
		cur := items[j]
		if exploration(cur) {
			explores++
			if cur.ToolName == "Read" || cur.ToolName == "Outline" {
				reads++
			}
			totalMs += cur.DurationMs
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
	return lastExplore + 1, explores, reads, totalMs
}

func (a *App) effectiveThinkingDisplay(snap core.AgentSnapshot) string {
	if snap.ThinkingDisplay != "" {
		return snap.ThinkingDisplay
	}
	return a.cfg.NativeAgent.UI.EffectiveThinkingDisplay()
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
	thinkMode := a.effectiveThinkingDisplay(snap)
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

	lastAssistantID := ""
	if snap.TurnActive {
		for i := len(snap.Items) - 1; i >= 0; i-- {
			if snap.Items[i].Kind == core.ItemAssistant {
				lastAssistantID = snap.Items[i].ID
				break
			}
		}
	}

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
		streaming := it.Kind == core.ItemAssistant && lastAssistantID != "" && it.ID == lastAssistantID
		live := it.ToolStatus == "running" || (it.Kind == core.ItemThinking && !it.Finished)
		b, ok := v.cache[it.ID]
		if !ok || b.item != it || b.streaming != streaming || live {
			b = cachedBlock{
				item:      it,
				streaming: streaming,
				rows:      a.transcriptRows(it, w, thinkMode, streaming),
			}
			v.cache[it.ID] = b
		}
		add(id, b.rows)
	}
	for i := 0; i < len(snap.Items); {
		it := snap.Items[i]
		if exploration(it) {
			j, explores, reads, ms := explorationGroupRange(snap.Items, i, thinkMode)
			if explores >= 2 {
				id := "group:" + it.ID
				runs := []styledRun{
					{text: a.arrow(!v.expanded[id]) + " ", style: a.styles.Success},
					{text: "Explored", style: a.styles.Success.Bold(true)},
				}
				if reads > 0 {
					runs = append(runs,
						styledRun{text: "  ·  ", style: a.styles.Muted},
						styledRun{text: fmt.Sprintf("Read × %d", reads), style: a.styles.Base},
					)
				}
				if searches := explores - reads; searches > 0 {
					runs = append(runs,
						styledRun{text: "  ·  ", style: a.styles.Muted},
						styledRun{text: fmt.Sprintf("Search × %d", searches), style: a.styles.Base},
					)
				}
				if ms > 0 {
					runs = append(runs,
						styledRun{text: "  ·  ", style: a.styles.Muted},
						styledRun{text: fmt.Sprintf("%dms total", ms), style: a.styles.Muted},
					)
				}
				add(id, []renderedLine{newRunsLine(a.styles.Success, false, runs...)})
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
			selectedHeader := false
			if i == 0 && b.id != "" {
				if a.focus == FocusAgentLog && v.selected == b.id {
					selectedHeader = true
					line.style = a.styles.Selection
					line.runs = nil
					line.spans = nil
					line.fill = true
				}
				blockID := b.id
				a.registerClick(core.Rect{X: r.X + 1, Y: y, W: w, H: 1}, func() {
					// Clicking a block header toggles in place without jumping the viewport.
					v.toggleWithJump(ag, blockID, false)
				})
			}
			bg := line.style.GetBackground()
			if selectedHeader || line.fill || bg == a.palette.Raised || bg == a.palette.Selection || bg == a.palette.Surface || bg == a.palette.CodeBG || bg == a.palette.DiffAddBG || bg == a.palette.DiffDelBG {
				if bg != a.palette.BG || selectedHeader {
					a.fill(core.Rect{X: r.X, Y: y, W: r.W - 1, H: 1}, line.style)
				}
			}
			a.drawRenderedLine(r.X+1, y, w, line)
		}
	}

	// Floating jump-to-bottom indicator when user has scrolled up into history.
	if v.scrollLines > 0 && r.H >= 4 && r.W >= 18 {
		arrow := "↓"
		if a.ascii {
			arrow = "v"
		}
		pillLbl := fmt.Sprintf(" %s %d below · G ", arrow, v.scrollLines)
		pillSt := a.styles.Raised.Foreground(a.palette.Accent).Bold(true)
		if snap.TurnActive {
			pillLbl = fmt.Sprintf(" %s Streaming · G ", arrow)
			pillSt = a.styles.AccentPill
		}
		pw := displayWidth(pillLbl)
		if pw < r.W-2 {
			px := r.X + r.W - 2 - pw
			py := r.Y + r.H - 1
			a.drawPill(px, py, pillLbl, pillSt)
			a.registerClick(core.Rect{X: px, Y: py, W: pw, H: 1}, func() {
				v.scrollLines = 0
				v.selected = ""
			})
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

var toolDiffStatRe = regexp.MustCompile(`^(.*?)\s+(\+\d+)\s+([−-]\d+)\s*$`)

func (a *App) transcriptRows(it core.TranscriptItem, w int, thinkMode string, streaming bool) []renderedLine {
	var rows []renderedLine
	add := func(text string, st tcell.Style) { rows = append(rows, renderedLine{text: text, style: st}) }
	wrap := func(text, prefix string, st tcell.Style) {
		for _, line := range wrapWordText(text, max(1, w-displayWidth(prefix))) {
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
		rail := "▎ "
		if a.ascii {
			rail = "> "
		}
		tsStr := ""
		if a.cfg.NativeAgent.UI.EffectiveShowTimestamps() && !it.CreatedAt.IsZero() && w >= 48 {
			tsStr = it.CreatedAt.Format("15:04") + "  "
		}
		firstPrefW := displayWidth(rail + tsStr)
		contPad := strings.Repeat(" ", displayWidth(tsStr))
		wrapped := wrapWordText(it.Text, max(1, w-firstPrefW))
		railSt := a.styles.Raised.Foreground(a.palette.Accent).Bold(true)
		tsSt := a.styles.Raised.Foreground(a.palette.Muted)
		bodySt := a.styles.Raised.Bold(true)
		for idx, line := range wrapped {
			if idx == 0 {
				var runs []styledRun
				runs = append(runs, styledRun{text: rail, style: railSt})
				if tsStr != "" {
					runs = append(runs, styledRun{text: tsStr, style: tsSt})
				}
				runs = append(runs, styledRun{text: line, style: bodySt})
				rows = append(rows, newRunsLine(a.styles.Raised, true, runs...))
			} else {
				rows = append(rows, newRunsLine(a.styles.Raised, true,
					styledRun{text: rail, style: railSt},
					styledRun{text: contPad + line, style: bodySt},
				))
			}
		}
	case core.ItemAssistant:
		add("", a.styles.Base)
		rows = append(rows, a.renderMarkdown(it.Text, w, mdRenderOpts{
			Streaming:        streaming,
			ShowCodeLineNums: true,
		})...)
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
			bodyLines := wrapWordText(strings.TrimSpace(it.Text), max(1, w-displayWidth(bar)))
			// During live streaming in stream_collapse mode (unless manually expanded),
			// keep a compact 6-line tail window so long chains don't flood the viewport.
			if !it.Finished && !it.Manual && thinkMode == config.ThinkingDisplayStreamCollapse && len(bodyLines) > thinkingStreamPreviewLines {
				hiddenCount := len(bodyLines) - thinkingStreamPreviewLines
				ellipsis := "…"
				if a.ascii {
					ellipsis = "..."
				}
				rows = append(rows, newRunsLine(a.styles.Muted, false,
					styledRun{text: bar, style: a.styles.QuoteBar},
					styledRun{text: fmt.Sprintf("%s +%d earlier lines", ellipsis, hiddenCount), style: a.styles.Muted},
				))
				bodyLines = bodyLines[hiddenCount:]
			}
			bodySt := a.styles.Muted.Italic(true)
			for _, bl := range bodyLines {
				rows = append(rows, newRunsLine(bodySt, false,
					styledRun{text: bar, style: a.styles.QuoteBar},
					styledRun{text: bl, style: bodySt},
				))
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
		rows = append(rows, a.renderToolHeaderLine(prefix, title, dur, w, st))
		if !it.Collapsed {
			rows = append(rows, a.renderToolBodyRows(it, w)...)
		}
	case core.ItemSystem:
		wrap(it.Text, "· ", a.styles.Info)
	case core.ItemError:
		wrap(it.Text, "! ", a.styles.Danger.Bold(true))
	}
	return rows
}

func (a *App) renderToolHeaderLine(prefix, title, dur string, w int, st tcell.Style) renderedLine {
	baseTitle := title
	addedStat, removedStat := "", ""
	if m := toolDiffStatRe.FindStringSubmatch(title); len(m) == 4 {
		baseTitle = m[1]
		addedStat = m[2]
		removedStat = m[3]
	}
	statText := ""
	if addedStat != "" {
		statText = "  " + addedStat + " " + removedStat
	}
	avail := max(1, w-displayWidth(prefix)-displayWidth(statText)-displayWidth(dur))
	fitted := fitLabel(baseTitle, avail)

	runs := []styledRun{
		{text: prefix, style: st},
		{text: fitted, style: st},
	}
	if addedStat != "" {
		runs = append(runs,
			styledRun{text: "  " + addedStat, style: a.styles.Success.Bold(true)},
			styledRun{text: " " + removedStat, style: a.styles.Danger.Bold(true)},
		)
	}
	if dur != "" {
		runs = append(runs, styledRun{text: dur, style: a.styles.Muted})
	}
	return newRunsLine(st, false, runs...)
}

type toolBodyEntry struct {
	runs []styledRun
	base tcell.Style
	fill bool
}

func (a *App) renderToolBodyRows(it core.TranscriptItem, w int) []renderedLine {
	railMid, railEnd := "  │ ", "  ╰ "
	if a.ascii {
		railMid, railEnd = "  | ", "  `-"
	}
	railW := displayWidth(railMid)
	bodyW := max(4, w-railW)

	var entries []toolBodyEntry

	if it.Args != "" && (it.ToolStatus != "running" || it.Manual) {
		for _, argLine := range a.formatToolArgs(it.Args, bodyW) {
			entries = append(entries, argLine)
		}
	}

	if detail := strings.TrimSpace(it.Detail); detail != "" {
		rawLines := strings.Split(strings.ReplaceAll(detail, "\r\n", "\n"), "\n")
		omitted := 0
		if len(rawLines) > toolDetailMaxPreviewLines {
			omitted = len(rawLines) - toolDetailHeadLines - toolDetailTailLines
			trimmed := make([]string, 0, toolDetailHeadLines+1+toolDetailTailLines)
			trimmed = append(trimmed, rawLines[:toolDetailHeadLines]...)
			ellipsis := "…"
			if a.ascii {
				ellipsis = "..."
			}
			trimmed = append(trimmed, fmt.Sprintf("%s +%d more lines (press y in Scroll mode to copy full output)", ellipsis, omitted))
			trimmed = append(trimmed, rawLines[len(rawLines)-toolDetailTailLines:]...)
			rawLines = trimmed
		}
		isDiffBlock := looksLikeUnifiedDiff(rawLines)
		for idx, raw := range rawLines {
			if omitted > 0 && idx == toolDetailHeadLines {
				entries = append(entries, toolBodyEntry{
					runs: []styledRun{{text: fitLabel(raw, bodyW), style: a.styles.Accent.Italic(true)}},
					base: a.styles.Muted,
				})
				continue
			}
			lineSt := a.styles.Muted
			fill := false
			if isDiffBlock {
				switch {
				case strings.HasPrefix(raw, "+++") || strings.HasPrefix(raw, "---"):
					lineSt = a.styles.Muted.Bold(true)
				case strings.HasPrefix(raw, "@@"):
					lineSt = a.styles.Accent.Bold(true)
				case strings.HasPrefix(raw, "+"):
					lineSt = a.styles.DiffAdd
					fill = true
				case strings.HasPrefix(raw, "-"):
					lineSt = a.styles.DiffDel
					fill = true
				}
			}
			var wrapped []string
			if isDiffBlock {
				wrapped = wrapText(expandTabs(raw, 2), bodyW)
			} else {
				wrapped = wrapWordText(raw, bodyW)
			}
			for _, wl := range wrapped {
				entries = append(entries, toolBodyEntry{
					runs: []styledRun{{text: wl, style: lineSt}},
					base: lineSt,
					fill: fill,
				})
			}
		}
	}

	if len(entries) == 0 {
		return nil
	}
	rows := make([]renderedLine, 0, len(entries))
	for i, ent := range entries {
		rail := railMid
		if i == len(entries)-1 {
			rail = railEnd
		}
		railSt := a.styles.Border
		if ent.fill {
			railSt = ent.base.Foreground(a.palette.Border)
		}
		full := make([]styledRun, 0, 1+len(ent.runs))
		full = append(full, styledRun{text: rail, style: railSt})
		full = append(full, ent.runs...)
		rows = append(rows, newRunsLine(ent.base, ent.fill, full...))
	}
	return rows
}

func looksLikeUnifiedDiff(lines []string) bool {
	hasHunk, hasPlus, hasMinus := false, false, false
	for _, l := range lines {
		if strings.HasPrefix(l, "@@ ") {
			hasHunk = true
		} else if strings.HasPrefix(l, "+") && !strings.HasPrefix(l, "+++") {
			hasPlus = true
		} else if strings.HasPrefix(l, "-") && !strings.HasPrefix(l, "---") {
			hasMinus = true
		}
	}
	return hasHunk || (hasPlus && hasMinus)
}

func (a *App) formatToolArgs(raw string, bodyW int) []toolBodyEntry {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "{}" {
		return nil
	}
	var obj map[string]any
	if strings.HasPrefix(trimmed, "{") && json.Unmarshal([]byte(trimmed), &obj) == nil && len(obj) > 0 {
		keys := make([]string, 0, len(obj))
		for k := range obj {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		var out []toolBodyEntry
		for _, k := range keys {
			val := formatCompactJSONValue(obj[k], 160)
			keyPart := k + ": "
			keyW := displayWidth(keyPart)
			valLines := wrapWordText(val, max(4, bodyW-keyW))
			for idx, vl := range valLines {
				if idx == 0 {
					out = append(out, toolBodyEntry{
						runs: []styledRun{
							{text: keyPart, style: a.styles.Info},
							{text: vl, style: a.styles.Muted},
						},
						base: a.styles.Muted,
					})
				} else {
					out = append(out, toolBodyEntry{
						runs: []styledRun{
							{text: strings.Repeat(" ", keyW) + vl, style: a.styles.Muted},
						},
						base: a.styles.Muted,
					})
				}
			}
		}
		return out
	}
	var out []toolBodyEntry
	for _, wl := range wrapWordText(trimmed, bodyW) {
		out = append(out, toolBodyEntry{
			runs: []styledRun{{text: wl, style: a.styles.Muted}},
			base: a.styles.Muted,
		})
	}
	return out
}

func formatCompactJSONValue(v any, maxChars int) string {
	switch tv := v.(type) {
	case string:
		s := strings.ReplaceAll(strings.ReplaceAll(tv, "\r\n", "\n"), "\n", "↵")
		if len([]rune(s)) > maxChars {
			return string([]rune(s)[:maxChars]) + "…"
		}
		return s
	default:
		b, err := json.Marshal(v)
		if err != nil {
			return fmt.Sprint(v)
		}
		s := string(b)
		if len([]rune(s)) > maxChars {
			return string([]rune(s)[:maxChars]) + "…"
		}
		return s
	}
}
