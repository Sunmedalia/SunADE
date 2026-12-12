package tui

import (
	"strings"
	"unicode"

	"dodo/internal/core"
	"dodo/internal/syntax"
	"github.com/gdamore/tcell/v3"
	"github.com/rivo/uniseg"
)

type styledRun struct {
	text  string
	style tcell.Style
}

type renderedLine struct {
	text  string
	style tcell.Style
	spans []syntax.Span
	runs  []styledRun
	fill  bool
}

func newRunsLine(base tcell.Style, fill bool, runs ...styledRun) renderedLine {
	merged := mergeStyledRuns(runs)
	var sb strings.Builder
	for _, r := range merged {
		sb.WriteString(r.text)
	}
	return renderedLine{
		text:  sb.String(),
		style: base,
		runs:  merged,
		fill:  fill,
	}
}

func mergeStyledRuns(runs []styledRun) []styledRun {
	if len(runs) == 0 {
		return nil
	}
	out := make([]styledRun, 0, len(runs))
	for _, r := range runs {
		if r.text == "" {
			continue
		}
		if n := len(out); n > 0 && out[n-1].style == r.style {
			out[n-1].text += r.text
			continue
		}
		out = append(out, r)
	}
	return out
}

func runsDisplayWidth(runs []styledRun) int {
	w := 0
	for _, r := range runs {
		w += displayWidth(r.text)
	}
	return w
}

func (a *App) drawRenderedLine(x, y, maxW int, line renderedLine) {
	if maxW <= 0 {
		return
	}
	if len(line.runs) > 0 {
		pos := 0
		for _, run := range line.runs {
			if pos >= maxW {
				break
			}
			if run.text == "" {
				continue
			}
			pos += a.put(x+pos, y, maxW-pos, run.text, run.style)
		}
		return
	}
	if len(line.spans) > 0 {
		a.drawStyledHighlightedLine(x, y, maxW, line.text, line.spans, line.style)
		return
	}
	a.put(x, y, maxW, line.text, line.style)
}

type boxGlyphs struct {
	tl, tr, bl, br, h, v, focusV string
}

func (a *App) glyphs() boxGlyphs {
	if a.ascii {
		return boxGlyphs{"+", "+", "+", "+", "-", "|", "|"}
	}
	return boxGlyphs{"╭", "╮", "╰", "╯", "─", "│", "┃"}
}

func (a *App) fill(r core.Rect, st tcell.Style) {
	if a.screen == nil || r.W <= 0 || r.H <= 0 {
		return
	}
	a.screen.FillArea(r.X, r.Y, r.W, r.H, ' ', st)
}

func (a *App) put(x, y, maxW int, s string, st tcell.Style) int {
	if a.screen == nil || maxW <= 0 || s == "" {
		return 0
	}
	g := uniseg.NewGraphemes(s)
	pos := 0
	for g.Next() {
		str := g.Str()
		if str == "\t" {
			str = " "
		}
		for _, r := range str {
			if r < 32 || r == 127 {
				str = " "
				break
			}
		}
		w := max(1, g.Width())
		if pos+w > maxW {
			break
		}
		a.screen.Put(x+pos, y, str, st)
		pos += w
	}
	return pos
}

func (a *App) drawPill(x, y int, label string, st tcell.Style) int {
	w := displayWidth(label)
	if w <= 0 {
		return 0
	}
	a.fill(core.Rect{X: x, Y: y, W: w, H: 1}, st)
	a.put(x, y, w, label, st)
	return w
}

func (a *App) drawPaneFrame(r core.Rect, title, badge string, badgeSt tcell.Style, focused bool, controlsW int) core.Rect {
	if r.W < 4 || r.H < 3 {
		return r
	}
	g := a.glyphs()
	bSt := a.styles.Border
	softSt := a.styles.Border
	leftGlyph := g.v
	leftSt := bSt
	if focused {
		bSt = a.styles.BorderFocus
		softSt = a.styles.Base.Foreground(mixColor(a.palette.Border, a.palette.BorderFocus, 50))
		leftGlyph = g.focusV
		leftSt = bSt.Bold(true)
	}

	// Corners
	a.put(r.X, r.Y, 1, g.tl, bSt)
	a.put(r.X+r.W-1, r.Y, 1, g.tr, softSt)
	a.put(r.X, r.Y+r.H-1, 1, g.bl, bSt)
	a.put(r.X+r.W-1, r.Y+r.H-1, 1, g.br, softSt)

	// Top & bottom edges
	if r.W > 2 {
		bar := strings.Repeat(g.h, r.W-2)
		a.put(r.X+1, r.Y, r.W-2, bar, bSt)
		a.put(r.X+1, r.Y+r.H-1, r.W-2, bar, softSt)
	}
	// Vertical edges
	for y := r.Y + 1; y < r.Y+r.H-1; y++ {
		a.put(r.X, y, 1, leftGlyph, leftSt)
		a.put(r.X+r.W-1, y, 1, g.v, softSt)
	}

	// Embedded header title & status badge
	titleX := r.X + 2
	headerEnd := r.X + r.W - 1 - controlsW
	if avail := headerEnd - titleX - 2; avail > 0 && title != "" {
		if badge != "" {
			badgeW := displayWidth(badge) + 2
			if badgeW+5 <= avail {
				a.put(headerEnd-badgeW, r.Y, badgeW, " "+badge+" ", badgeSt)
				avail -= badgeW + 1
			}
		}
		tSt := a.styles.Muted
		if focused {
			tSt = a.styles.Base.Bold(true)
		}
		a.put(titleX, r.Y, avail+2, " "+fitLabel(title, avail)+" ", tSt)
	}

	return core.Rect{X: r.X + 1, Y: r.Y + 1, W: r.W - 2, H: r.H - 2}
}

// drawWorkbenchPaneFrame adds the split and close controls to a pane header.
func (a *App) drawWorkbenchPaneFrame(r core.Rect, title, badge string, badgeSt tcell.Style, focused, closable bool, paneID int) core.Rect {
	const controlW = 3
	showClose := closable && r.W >= 14 && r.H >= 3
	controlsW := 0
	if showClose {
		controlsW += controlW
	}
	// Split buttons only on the focused pane keep unfocused headers quiet.
	showSplit := focused && r.W-controlsW >= 14 && r.H >= 3
	if showSplit {
		controlsW += 2 * controlW
	}
	inner := a.drawPaneFrame(r, title, badge, badgeSt, focused, controlsW)
	rightGlyph, downGlyph, closeGlyph := "◫", "⊟", "×"
	if a.ascii {
		rightGlyph, downGlyph, closeGlyph = "|", "-", "x"
	}

	x := r.X + r.W - 1 - controlsW
	if showSplit {
		for _, split := range []struct {
			glyph string
			axis  core.SplitAxis
		}{
			{rightGlyph, core.SplitHorizontal},
			{downGlyph, core.SplitVertical},
		} {
			btnRect := core.Rect{X: x, Y: r.Y, W: controlW, H: 1}
			axis := split.axis
			a.put(x, r.Y, controlW, " "+split.glyph+" ", a.styles.Accent.Bold(true))
			a.registerClick(btnRect, func() {
				if a.mgr.FocusPane(paneID) {
					a.SyncFocusWithActivePane()
					a.openSplitDropdown(axis, btnRect)
				}
			})
			x += controlW
		}
	}
	if showClose {
		a.put(x, r.Y, controlW, " "+closeGlyph+" ", a.styles.Muted.Bold(true))
		a.registerClick(core.Rect{X: x, Y: r.Y, W: controlW, H: 1}, func() {
			a.closePane(paneID)
		})
	}
	return inner
}

func (a *App) drawScrollbar(x, y, h, total, offset, visible int) {
	if h <= 0 || total <= visible {
		return
	}
	thumbH := max(1, (h*visible)/total)
	maxOff := max(1, total-visible)
	thumbY := (offset * (h - thumbH)) / maxOff
	for row := 0; row < h; row++ {
		ch := "│"
		st := a.styles.Border
		if row >= thumbY && row < thumbY+thumbH {
			ch = "┃"
			st = a.styles.Accent
		}
		if a.ascii {
			ch = "|"
			if row >= thumbY && row < thumbY+thumbH {
				ch = "#"
			}
		}
		a.put(x, y+row, 1, ch, st)
	}
}

func displayWidth(s string) int {
	return uniseg.StringWidth(s)
}

func fitLabel(s string, maxW int) string {
	if maxW <= 0 {
		return ""
	}
	if displayWidth(s) <= maxW {
		return s
	}
	if maxW <= 1 {
		return "…"
	}
	var b strings.Builder
	w := 0
	g := uniseg.NewGraphemes(s)
	for g.Next() {
		gw := max(1, g.Width())
		if w+gw+1 > maxW {
			break
		}
		b.WriteString(g.Str())
		w += gw
	}
	b.WriteString("…")
	return b.String()
}

// wrapText wraps text into visual lines of at most width cells, preserving explicit newlines.
func wrapText(text string, width int) []string {
	if width <= 1 {
		return []string{text}
	}
	rawLines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	var out []string
	for _, raw := range rawLines {
		if raw == "" {
			out = append(out, "")
			continue
		}
		var cur strings.Builder
		curW := 0
		g := uniseg.NewGraphemes(raw)
		for g.Next() {
			str := g.Str()
			if str == "\t" {
				str = "  "
			}
			gw := max(1, uniseg.StringWidth(str))
			if curW+gw > width && curW > 0 {
				out = append(out, cur.String())
				cur.Reset()
				curW = 0
			}
			cur.WriteString(str)
			curW += gw
		}
		out = append(out, cur.String())
	}
	return out
}

func expandTabs(s string, tabWidth int) string {
	if !strings.ContainsRune(s, '\t') {
		return s
	}
	if tabWidth <= 0 {
		tabWidth = 2
	}
	return strings.ReplaceAll(s, "\t", strings.Repeat(" ", tabWidth))
}

func isSpaceGrapheme(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if !unicode.IsSpace(r) {
			return false
		}
	}
	return true
}

func isBreakAfterGrapheme(s string) bool {
	if len(s) != 1 {
		return false
	}
	switch s[0] {
	case '-', '/', '\\', ',', ';', ':', '.', '?', '!':
		return true
	}
	return false
}

// wrapWordText wraps text into visual lines of at most width cells, preferring
// word boundaries for Latin text while allowing natural CJK wide-char breaks.
func wrapWordText(text string, width int) []string {
	if width <= 1 {
		return wrapText(text, width)
	}
	rawLines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	out := make([]string, 0, len(rawLines))
	for _, raw := range rawLines {
		if raw == "" {
			out = append(out, "")
			continue
		}
		wrapped := wrapStyledRuns([]styledRun{{text: expandTabs(raw, 2)}}, width, width)
		for _, lineRuns := range wrapped {
			var sb strings.Builder
			for _, r := range lineRuns {
				sb.WriteString(r.text)
			}
			out = append(out, sb.String())
		}
	}
	if len(out) == 0 {
		return []string{""}
	}
	return out
}

type styledCluster struct {
	text  string
	width int
	style tcell.Style
	space bool
}

type styledToken struct {
	clusters []styledCluster
	width    int
	space    bool
	newline  bool
}

func tokenizeStyledRuns(runs []styledRun) []styledToken {
	var tokens []styledToken
	var cur []styledCluster
	curW := 0
	flushWord := func() {
		if len(cur) > 0 {
			tokens = append(tokens, styledToken{clusters: cur, width: curW})
			cur = nil
			curW = 0
		}
	}
	for _, run := range runs {
		if run.text == "" {
			continue
		}
		norm := expandTabs(strings.ReplaceAll(run.text, "\r\n", "\n"), 2)
		g := uniseg.NewGraphemes(norm)
		for g.Next() {
			s := g.Str()
			if s == "\n" {
				flushWord()
				tokens = append(tokens, styledToken{newline: true})
				continue
			}
			gw := max(1, g.Width())
			if isSpaceGrapheme(s) {
				flushWord()
				tokens = append(tokens, styledToken{
					clusters: []styledCluster{{text: s, width: gw, style: run.style, space: true}},
					width:    gw,
					space:    true,
				})
				continue
			}
			cl := styledCluster{text: s, width: gw, style: run.style}
			// Wide CJK graphemes can break naturally without requiring spaces.
			if gw >= 2 {
				flushWord()
				tokens = append(tokens, styledToken{clusters: []styledCluster{cl}, width: gw})
				continue
			}
			cur = append(cur, cl)
			curW += gw
			if isBreakAfterGrapheme(s) {
				flushWord()
			}
		}
	}
	flushWord()
	return tokens
}

// wrapStyledRuns wraps pre-parsed styled runs onto visual lines of at most
// firstW cells (line 0) and contW cells (continuation lines), preserving styles
// across line boundaries and avoiding mid-word breaks whenever possible.
func wrapStyledRuns(runs []styledRun, firstW, contW int) [][]styledRun {
	if firstW < 1 {
		firstW = 1
	}
	if contW < 1 {
		contW = 1
	}
	tokens := tokenizeStyledRuns(runs)
	if len(tokens) == 0 {
		return [][]styledRun{{}}
	}

	var lines [][]styledRun
	var curRuns []styledRun
	curW := 0
	lineLimit := firstW
	wrappedLine := false

	appendCluster := func(cl styledCluster) {
		if n := len(curRuns); n > 0 && curRuns[n-1].style == cl.style {
			curRuns[n-1].text += cl.text
		} else {
			curRuns = append(curRuns, styledRun{text: cl.text, style: cl.style})
		}
		curW += cl.width
	}
	flushLine := func(isWrap bool) {
		lines = append(lines, curRuns)
		curRuns = nil
		curW = 0
		lineLimit = contW
		wrappedLine = isWrap
	}

	for _, tok := range tokens {
		if tok.newline {
			flushLine(false)
			continue
		}
		if tok.space {
			// Skip leading spaces immediately after an automatic line wrap.
			if curW == 0 && wrappedLine {
				continue
			}
			if curW+tok.width > lineLimit {
				if curW > 0 {
					flushLine(true)
				}
				continue
			}
			for _, cl := range tok.clusters {
				appendCluster(cl)
			}
			continue
		}
		if curW > 0 && curW+tok.width > lineLimit {
			flushLine(true)
		}
		if tok.width <= lineLimit {
			for _, cl := range tok.clusters {
				appendCluster(cl)
			}
			continue
		}
		// Single word exceeds line width: split across grapheme clusters.
		for _, cl := range tok.clusters {
			if curW > 0 && curW+cl.width > lineLimit {
				flushLine(true)
			}
			appendCluster(cl)
		}
	}
	lines = append(lines, curRuns)
	return lines
}

// wrapStyledRunsPreserveSpace wraps styled runs onto visual lines of at most
// firstW / contW cells without dropping or collapsing any whitespace, making
// it lossless for source code blocks and aligned literal text.
func wrapStyledRunsPreserveSpace(runs []styledRun, firstW, contW int) [][]styledRun {
	if firstW < 1 {
		firstW = 1
	}
	if contW < 1 {
		contW = 1
	}
	var lines [][]styledRun
	var cur []styledRun
	curW := 0
	limit := firstW

	appendText := func(s string, gw int, st tcell.Style) {
		if n := len(cur); n > 0 && cur[n-1].style == st {
			cur[n-1].text += s
		} else {
			cur = append(cur, styledRun{text: s, style: st})
		}
		curW += gw
	}
	flushLine := func() {
		lines = append(lines, cur)
		cur = nil
		curW = 0
		limit = contW
	}

	for _, run := range runs {
		if run.text == "" {
			continue
		}
		norm := expandTabs(strings.ReplaceAll(run.text, "\r\n", "\n"), 2)
		g := uniseg.NewGraphemes(norm)
		for g.Next() {
			s := g.Str()
			if s == "\n" {
				flushLine()
				continue
			}
			gw := max(1, g.Width())
			if curW > 0 && curW+gw > limit {
				flushLine()
			}
			appendText(s, gw, run.style)
		}
	}
	lines = append(lines, cur)
	return lines
}

// truncateStyledRuns fits runs into maxW cells, appending an ellipsis if clipped.
func truncateStyledRuns(runs []styledRun, maxW int, ellipsis string, ellipsisSt tcell.Style) []styledRun {
	if maxW <= 0 {
		return nil
	}
	if runsDisplayWidth(runs) <= maxW {
		return mergeStyledRuns(runs)
	}
	ew := displayWidth(ellipsis)
	if maxW <= ew {
		return []styledRun{{text: fitLabel(ellipsis, maxW), style: ellipsisSt}}
	}
	limit := maxW - ew
	var out []styledRun
	pos := 0
	for _, r := range runs {
		g := uniseg.NewGraphemes(r.text)
		var sb strings.Builder
		for g.Next() {
			gw := max(1, g.Width())
			if pos+gw > limit {
				if sb.Len() > 0 {
					out = append(out, styledRun{text: sb.String(), style: r.style})
				}
				out = append(out, styledRun{text: ellipsis, style: ellipsisSt})
				return mergeStyledRuns(out)
			}
			sb.WriteString(g.Str())
			pos += gw
		}
		if sb.Len() > 0 {
			out = append(out, styledRun{text: sb.String(), style: r.style})
		}
	}
	return mergeStyledRuns(out)
}

// wrapComposerLines wraps composer input on word boundaries while computing
// the exact visual (curRow, curCol) for the rune cursor in a single pass.
func wrapComposerLines(input []rune, cursor int, width int) (lines []string, curRow, curCol int) {
	if cursor < 0 {
		cursor = 0
	}
	if cursor > len(input) {
		cursor = len(input)
	}
	if width < 1 {
		width = 1
	}

	type runeCluster struct {
		text      string
		width     int
		startRune int
		endRune   int
		space     bool
		newline   bool
	}
	var clusters []runeCluster
	raw := string(input)
	g := uniseg.NewGraphemes(raw)
	runeIdx := 0
	for g.Next() {
		gs := g.Str()
		rc := len([]rune(gs))
		if gs == "\n" || gs == "\r\n" {
			clusters = append(clusters, runeCluster{startRune: runeIdx, endRune: runeIdx + rc, newline: true})
			runeIdx += rc
			continue
		}
		disp := gs
		if disp == "\t" {
			disp = "  "
		}
		gw := max(1, displayWidth(disp))
		clusters = append(clusters, runeCluster{
			text:      disp,
			width:     gw,
			startRune: runeIdx,
			endRune:   runeIdx + rc,
			space:     isSpaceGrapheme(gs),
		})
		runeIdx += rc
	}

	// Group non-space Latin clusters into word tokens so words wrap cleanly
	// without losing any rune offsets (including trailing spaces).
	type compToken struct {
		clusters []runeCluster
		width    int
		space    bool
		newline  bool
	}
	var tokens []compToken
	var word []runeCluster
	wordW := 0
	flushWord := func() {
		if len(word) > 0 {
			tokens = append(tokens, compToken{clusters: word, width: wordW})
			word = nil
			wordW = 0
		}
	}
	for _, cl := range clusters {
		if cl.newline {
			flushWord()
			tokens = append(tokens, compToken{clusters: []runeCluster{cl}, newline: true})
			continue
		}
		if cl.space {
			flushWord()
			tokens = append(tokens, compToken{clusters: []runeCluster{cl}, width: cl.width, space: true})
			continue
		}
		if cl.width >= 2 {
			flushWord()
			tokens = append(tokens, compToken{clusters: []runeCluster{cl}, width: cl.width})
			continue
		}
		word = append(word, cl)
		wordW += cl.width
	}
	flushWord()

	var curLine strings.Builder
	curW := 0
	row := 0
	foundCursor := false
	matchCluster := func(cl runeCluster) {
		if !foundCursor && cursor >= cl.startRune && cursor < cl.endRune {
			curRow = row
			curCol = curW
			foundCursor = true
		}
	}
	commitLine := func() {
		lines = append(lines, curLine.String())
		curLine.Reset()
		curW = 0
		row++
	}

	for _, tok := range tokens {
		if tok.newline {
			cl := tok.clusters[0]
			matchCluster(cl)
			commitLine()
			continue
		}
		if !tok.space && curW > 0 && curW+tok.width > width {
			commitLine()
		}
		for _, cl := range tok.clusters {
			if curW > 0 && curW+cl.width > width {
				commitLine()
			}
			matchCluster(cl)
			curLine.WriteString(cl.text)
			curW += cl.width
		}
	}
	lines = append(lines, curLine.String())
	if !foundCursor {
		curRow = row
		curCol = curW
	}
	return lines, curRow, min(width, curCol)
}

// prevGraphemeBoundary returns the rune index of the grapheme cluster start
// immediately preceding cursor in runes.
func prevGraphemeBoundary(runes []rune, cursor int) int {
	if cursor <= 0 {
		return 0
	}
	if cursor > len(runes) {
		cursor = len(runes)
	}
	g := uniseg.NewGraphemes(string(runes))
	pos := 0
	prev := 0
	for g.Next() {
		next := pos + len([]rune(g.Str()))
		if next >= cursor {
			return pos
		}
		prev = next
		pos = next
	}
	return prev
}

// nextGraphemeBoundary returns the rune index of the grapheme cluster end
// immediately following cursor in runes.
func nextGraphemeBoundary(runes []rune, cursor int) int {
	if cursor < 0 {
		cursor = 0
	}
	if cursor >= len(runes) {
		return len(runes)
	}
	g := uniseg.NewGraphemes(string(runes))
	pos := 0
	for g.Next() {
		next := pos + len([]rune(g.Str()))
		if next > cursor {
			return next
		}
		pos = next
	}
	return len(runes)
}

// snapGraphemeBoundary snaps cursor to the start of the grapheme cluster
// containing it (or len(runes) if at/past the end).
func snapGraphemeBoundary(runes []rune, cursor int) int {
	if cursor <= 0 {
		return 0
	}
	if cursor >= len(runes) {
		return len(runes)
	}
	g := uniseg.NewGraphemes(string(runes))
	pos := 0
	for g.Next() {
		next := pos + len([]rune(g.Str()))
		if cursor < next {
			return pos
		}
		pos = next
	}
	return len(runes)
}

func spinnerGlyph(frame int, ascii bool) string {
	if ascii {
		frames := []string{"-", "\\", "|", "/"}
		return frames[frame%len(frames)]
	}
	frames := []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}
	return frames[frame%len(frames)]
}
