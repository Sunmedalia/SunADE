package tui

import (
	"context"
	"fmt"
	"strings"

	"dodo/internal/core"
	"dodo/internal/syntax"
	"github.com/gdamore/tcell/v3"
)

type filesPaneView struct {
	focusTree   bool
	treeIdx     int
	treeScroll  int
	filterMode  bool
	filter      string
	codeLine    int // 0-based cursor line in code viewer
	codeScroll  int
	selAnchor   int // >= 0 when visual line selection is active
	searchMode  bool
	searchQuery string
}

func (v *filesPaneView) clearSelection() {
	v.selAnchor = -1
}

func (v *filesPaneView) selectedRange() (int, int, bool) {
	if v.selAnchor < 0 {
		return 0, 0, false
	}
	lo, hi := v.selAnchor, v.codeLine
	if lo > hi {
		lo, hi = hi, lo
	}
	return lo, hi, true
}

func (a *App) drawFilesPane(ws *core.Workspace, p *core.Pane, r core.Rect, focused bool) {
	if ws == nil || ws.Files == nil {
		return
	}
	v := a.filesView(ws.ID)
	if v.selAnchor == 0 && v.codeLine == 0 && !v.focusTree {
		// Initialize selAnchor lazily to -1 on first render if never set.
	}
	snap := ws.Files.Snapshot()

	title := "◇ Files (Read-Only)"
	if a.ascii {
		title = "# Files (RO)"
	}
	if snap.RelPath != "" {
		title = "◇ " + snap.RelPath
		if a.ascii {
			title = "# " + snap.RelPath
		}
	}
	badge := "read-only"
	badgeSt := a.styles.Muted
	if lo, hi, ok := v.selectedRange(); ok {
		badge = fmt.Sprintf("L%d-L%d · Enter→@Agent", lo+1, hi+1)
		badgeSt = a.styles.Accent.Bold(true)
	}

	closable := len(ws.Layout.LeafIDs()) > 1
	paneID := 0
	if p != nil {
		paneID = p.ID
	}
	inner := a.drawPaneFrameWithClose(r, title, badge, badgeSt, focused, closable, paneID)
	if inner.W < 8 || inner.H < 3 {
		return
	}

	treeW := 0
	if inner.W >= 44 {
		treeW = min(26, inner.W/3)
	} else if v.focusTree {
		treeW = inner.W
	}

	codeR := inner
	if treeW > 0 {
		treeR := core.Rect{X: inner.X, Y: inner.Y, W: treeW, H: inner.H}
		a.drawFilesTree(treeR, ws, v, focused && v.focusTree)
		if treeW < inner.W {
			g := a.glyphs()
			for y := inner.Y; y < inner.Y+inner.H; y++ {
				a.put(inner.X+treeW, y, 1, g.v, a.styles.Border)
			}
			codeR = core.Rect{X: inner.X + treeW + 1, Y: inner.Y, W: inner.W - treeW - 1, H: inner.H}
		} else {
			return
		}
	}

	a.drawFilesCode(codeR, snap, v, focused && !v.focusTree)
}

func (a *App) drawFilesTree(r core.Rect, ws *core.Workspace, v *filesPaneView, focused bool) {
	a.fill(r, a.styles.Surface)
	y := r.Y
	if v.filterMode || v.filter != "" {
		flt := "/" + v.filter
		if v.filterMode {
			flt += "_"
		}
		a.fill(core.Rect{X: r.X, Y: y, W: r.W, H: 1}, a.styles.Raised)
		a.put(r.X+1, y, max(0, r.W-2), fitLabel(flt, max(0, r.W-2)), a.styles.Raised.Foreground(a.palette.Accent))
		y++
	} else {
		hdrSt := a.styles.Surface.Foreground(a.palette.Muted).Bold(true)
		if focused {
			hdrSt = a.styles.Surface.Foreground(a.palette.Accent).Bold(true)
		}
		a.put(r.X+1, y, max(0, r.W-2), "TREE (/ filter)", hdrSt)
		y++
	}

	entries := ws.Files.Entries(v.filter)
	if v.treeIdx >= len(entries) {
		v.treeIdx = max(0, len(entries)-1)
	}
	listH := max(0, r.Y+r.H-y)
	if v.treeIdx < v.treeScroll {
		v.treeScroll = v.treeIdx
	}
	if listH > 0 && v.treeIdx >= v.treeScroll+listH {
		v.treeScroll = v.treeIdx - listH + 1
	}

	for row := 0; row < min(listH, len(entries)-v.treeScroll); row++ {
		idx := v.treeScroll + row
		ent := entries[idx]
		rowR := core.Rect{X: r.X, Y: y + row, W: r.W, H: 1}
		st := a.styles.Surface.Foreground(a.palette.FG)
		if ent.Dir {
			st = a.styles.Surface.Foreground(a.palette.Info)
		}
		if idx == v.treeIdx {
			st = a.styles.Selection.Bold(true)
			a.fill(rowR, st)
		}
		indent := strings.Repeat("  ", ent.Depth)
		icon := "· "
		if ent.Dir {
			if ws.Files.IsExpanded(ent.Path) {
				icon = "▾ "
			} else {
				icon = "▸ "
			}
		}
		label := indent + icon + ent.Name
		a.put(r.X+1, y+row, max(0, r.W-2), fitLabel(label, max(0, r.W-2)), st)

		captured := ent
		capturedIdx := idx
		a.registerClick(rowR, func() {
			v.treeIdx = capturedIdx
			if captured.Dir {
				ws.Files.ToggleDir(context.Background(), captured.Path)
			} else {
				_ = ws.Files.OpenFile(context.Background(), captured.Path)
				v.codeLine = 0
				v.codeScroll = 0
				v.selAnchor = -1
				v.focusTree = false
			}
		})
	}
}

func (a *App) drawFilesCode(r core.Rect, snap core.FilePreviewSnapshot, v *filesPaneView, focused bool) {
	if r.W < 6 || r.H < 2 {
		return
	}
	if snap.LoadErr != "" {
		a.put(r.X+2, r.Y+1, max(0, r.W-4), fitLabel("Error: "+snap.LoadErr, max(0, r.W-4)), a.styles.Danger)
		return
	}
	if snap.Binary {
		a.put(r.X+2, r.Y+1, max(0, r.W-4), "Binary file preview not supported.", a.styles.Muted)
		return
	}
	if len(snap.Lines) == 0 {
		a.put(r.X+2, r.Y+1, max(0, r.W-4), "Select a file on the left, or press Ctrl+P to Quick Open.", a.styles.Muted)
		a.put(r.X+2, r.Y+2, max(0, r.W-4), "Tip: Press v to select lines, then Enter or @ to reference them in Agent!", a.styles.Info)
		return
	}

	y := r.Y
	h := r.H
	if v.searchMode || v.searchQuery != "" {
		q := "Find: " + v.searchQuery
		if v.searchMode {
			q += "_"
		}
		a.fill(core.Rect{X: r.X, Y: y, W: r.W, H: 1}, a.styles.Raised)
		a.put(r.X+1, y, max(0, r.W-2), fitLabel(q, max(0, r.W-2)), a.styles.Raised.Foreground(a.palette.Accent))
		y++
		h--
	}

	total := len(snap.Lines)
	if v.codeLine >= total {
		v.codeLine = total - 1
	}
	if v.codeLine < 0 {
		v.codeLine = 0
	}
	if v.codeLine < v.codeScroll {
		v.codeScroll = v.codeLine
	}
	if h > 0 && v.codeLine >= v.codeScroll+h {
		v.codeScroll = v.codeLine - h + 1
	}

	gutterW := 5
	codeW := max(1, r.W-gutterW-2)
	selLo, selHi, hasSel := v.selectedRange()

	for row := 0; row < min(h, total-v.codeScroll); row++ {
		lineIdx := v.codeScroll + row
		lineY := y + row
		bg := a.palette.BG
		if hasSel && lineIdx >= selLo && lineIdx <= selHi {
			bg = a.palette.Selection
		} else if focused && lineIdx == v.codeLine {
			bg = a.palette.Raised
		}
		if bg != a.palette.BG {
			a.fill(core.Rect{X: r.X, Y: lineY, W: r.W - 1, H: 1}, tcell.StyleDefault.Background(bg))
		}
		numSt := tcell.StyleDefault.Background(bg).Foreground(a.palette.Disabled)
		if focused && lineIdx == v.codeLine {
			numSt = tcell.StyleDefault.Background(bg).Foreground(a.palette.Accent).Bold(true)
		}
		a.put(r.X, lineY, gutterW, fmt.Sprintf("%4d ", lineIdx+1), numSt)

		var spans []syntax.Span
		if lineIdx < len(snap.LineSpans) {
			spans = snap.LineSpans[lineIdx]
		}
		a.drawHighlightedLine(r.X+gutterW, lineY, codeW, snap.Lines[lineIdx], spans, bg)
	}
	a.drawScrollbar(r.X+r.W-1, y, h, total, v.codeScroll, h)
}

func (a *App) drawHighlightedLine(x, y, maxW int, line string, spans []syntax.Span, bg tcell.Color) {
	if len(spans) == 0 {
		a.put(x, y, maxW, strings.ReplaceAll(line, "\t", "  "), tcell.StyleDefault.Background(bg).Foreground(a.palette.FG))
		return
	}
	pos := 0
	byteIdx := 0
	writeSeg := func(seg string, st tcell.Style) {
		if pos >= maxW || seg == "" {
			return
		}
		seg = strings.ReplaceAll(seg, "\t", "  ")
		pos += a.put(x+pos, y, maxW-pos, seg, st)
	}
	baseSt := tcell.StyleDefault.Background(bg).Foreground(a.palette.FG)
	for _, sp := range spans {
		if sp.Start > len(line) {
			break
		}
		s := max(byteIdx, sp.Start)
		e := min(len(line), sp.End)
		if s > byteIdx {
			writeSeg(line[byteIdx:s], baseSt)
		}
		if e > s {
			writeSeg(line[s:e], a.palette.syntaxStyle(sp.Token, bg))
			byteIdx = e
		}
	}
	if byteIdx < len(line) {
		writeSeg(line[byteIdx:], baseSt)
	}
}

func (a *App) handleFilesKey(e *tcell.EventKey, name string) {
	ws := a.mgr.ActiveWorkspace()
	if ws == nil || ws.Files == nil {
		return
	}
	v := a.filesView(ws.ID)

	// Ensure selAnchor starts uninitialized (-1) on brand new filesPaneView
	if v.selAnchor == 0 && v.focusTree {
		v.selAnchor = -1
	}

	// Active filter typing inside file tree
	if v.filterMode {
		switch name {
		case "escape":
			v.filterMode = false
			v.filter = ""
		case "enter":
			v.filterMode = false
		case "backspace":
			if len(v.filter) > 0 {
				r := []rune(v.filter)
				v.filter = string(r[:len(r)-1])
				v.treeIdx = 0
			}
		default:
			if s := e.Str(); s != "" && e.Modifiers()&(tcell.ModCtrl|tcell.ModAlt) == 0 {
				v.filter += s
				v.treeIdx = 0
			}
		}
		return
	}

	// Active search typing inside code preview
	if v.searchMode {
		switch name {
		case "escape":
			v.searchMode = false
			v.searchQuery = ""
		case "enter":
			v.searchMode = false
			a.findNextInFile(ws.Files.Snapshot(), v, true)
		case "backspace":
			if len(v.searchQuery) > 0 {
				r := []rune(v.searchQuery)
				v.searchQuery = string(r[:len(r)-1])
			}
		default:
			if s := e.Str(); s != "" && e.Modifiers()&(tcell.ModCtrl|tcell.ModAlt) == 0 {
				v.searchQuery += s
			}
		}
		return
	}

	if name == "tab" {
		v.focusTree = !v.focusTree
		return
	}
	if name == "escape" {
		if v.selAnchor >= 0 {
			v.selAnchor = -1
			return
		}
		a.mgr.FocusKind(core.PaneAgent)
		a.focus = FocusAgentInput
		return
	}

	if v.focusTree {
		entries := ws.Files.Entries(v.filter)
		switch name {
		case "/":
			v.filterMode = true
		case "j", "down":
			if v.treeIdx+1 < len(entries) {
				v.treeIdx++
			}
		case "k", "up":
			if v.treeIdx > 0 {
				v.treeIdx--
			}
		case "enter", "l", "right":
			if v.treeIdx >= 0 && v.treeIdx < len(entries) {
				ent := entries[v.treeIdx]
				if ent.Dir {
					ws.Files.ToggleDir(context.Background(), ent.Path)
				} else {
					_ = ws.Files.OpenFile(context.Background(), ent.Path)
					v.codeLine = 0
					v.codeScroll = 0
					v.selAnchor = -1
					v.focusTree = false
				}
			}
		}
		return
	}

	// Code viewer navigation & send-to-Agent integration
	snap := ws.Files.Snapshot()
	switch name {
	case "/":
		v.searchMode = true
		v.searchQuery = ""
	case "j", "down":
		if v.codeLine+1 < len(snap.Lines) {
			v.codeLine++
		}
	case "k", "up":
		if v.codeLine > 0 {
			v.codeLine--
		}
	case "pagedown", "ctrl+d":
		v.codeLine = min(max(0, len(snap.Lines)-1), v.codeLine+15)
	case "pageup", "ctrl+u":
		v.codeLine = max(0, v.codeLine-15)
	case "g":
		if e.Str() == "G" {
			v.codeLine = max(0, len(snap.Lines)-1)
		} else {
			v.codeLine = 0
		}
	case "n":
		a.findNextInFile(snap, v, true)
	case "v":
		if v.selAnchor >= 0 {
			v.selAnchor = -1
		} else {
			v.selAnchor = v.codeLine
		}
	case "enter", "@":
		if snap.RelPath != "" {
			ref := "@" + snap.RelPath
			if lo, hi, ok := v.selectedRange(); ok {
				ref = fmt.Sprintf("@%s:L%d-L%d", snap.RelPath, lo+1, hi+1)
				v.selAnchor = -1
			} else if len(snap.Lines) > 0 && name == "@" {
				ref = fmt.Sprintf("@%s:L%d", snap.RelPath, v.codeLine+1)
			}
			a.sendRefToAgent(ws, ref)
		}
	}
}

func (a *App) findNextInFile(snap core.FilePreviewSnapshot, v *filesPaneView, forward bool) {
	q := strings.ToLower(strings.TrimSpace(v.searchQuery))
	if q == "" || len(snap.Lines) == 0 {
		return
	}
	n := len(snap.Lines)
	step := 1
	if !forward {
		step = -1
	}
	for i := 1; i <= n; i++ {
		idx := (v.codeLine + i*step + n) % n
		if strings.Contains(strings.ToLower(snap.Lines[idx]), q) {
			v.codeLine = idx
			return
		}
	}
	a.Toast("No match for " + v.searchQuery)
}

// sendRefToAgent inserts @path or @path:L1-L2 directly into the active Agent composer and focuses it.
func (a *App) sendRefToAgent(ws *core.Workspace, ref string) {
	ap := a.mgr.FocusKind(core.PaneAgent)
	if ap == nil {
		return
	}
	av := a.agentView(ap.ID)
	if len(av.input) > 0 && av.input[len(av.input)-1] != ' ' {
		av.insertText(" ")
	}
	av.insertText(ref + " ")
	a.focus = FocusAgentInput
	a.Toast("Inserted " + ref + " into Agent")
}
