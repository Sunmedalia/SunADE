package tui

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"dodo/internal/core"
	"dodo/internal/syntax"
	"github.com/gdamore/tcell/v3"
)

type filesPaneView struct {
	focusTree   bool
	treeIdx     int
	treeScroll  int
	followTree  bool
	filterMode  bool
	filter      string
	codeLine    int // 0-based cursor line in code viewer
	codeScroll  int
	followCode  bool
	selAnchor   int // >= 0 when visual line selection is active
	searchMode  bool
	searchQuery string

	// Per-frame hit rects so mouse wheel scrolls whichever sub-panel is under the cursor.
	treeRect core.Rect
	codeRect core.Rect

	// Markdown formatted preview state (active by default for .md / .markdown files).
	lastOpenPath string
	mdRawMode    bool
	mdScroll     int
	mdMatchLine  int
	mdCachePath  string
	mdCacheLines []string
	mdCacheWidth int
	mdCachePal   Palette
	mdCacheASCII bool
	mdCacheRows  []renderedLine
}

func sameStringSliceHeader(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	if len(a) == 0 {
		return true
	}
	return &a[0] == &b[0]
}

func (v *filesPaneView) syncOpenedFile(relPath string) {
	if v.lastOpenPath == relPath {
		return
	}
	v.lastOpenPath = relPath
	v.mdRawMode = false
	v.mdScroll = 0
	v.mdMatchLine = -1
}

func isMarkdownFile(relPath string) bool {
	ext := strings.ToLower(filepath.Ext(strings.TrimSpace(relPath)))
	return ext == ".md" || ext == ".markdown" || ext == ".mdx"
}

func newFilesPaneView() *filesPaneView {
	return &filesPaneView{
		focusTree:   true,
		followTree:  true,
		followCode:  true,
		selAnchor:   -1,
		mdMatchLine: -1,
	}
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

func paneFilesCtrl(ws *core.Workspace, p *core.Pane) *core.FilesController {
	if p != nil && p.Files != nil {
		return p.Files
	}
	if ws != nil {
		return ws.Files
	}
	return nil
}

func (a *App) drawFilesPane(ws *core.Workspace, p *core.Pane, r core.Rect, focused bool) {
	fc := paneFilesCtrl(ws, p)
	if ws == nil || p == nil || fc == nil {
		return
	}
	v := a.filesView(p.ID)
	snap := fc.Snapshot()

	title := "◇ Files"
	if a.ascii {
		title = "# Files"
	}
	if snap.RelPath != "" {
		title = "◇ " + snap.RelPath
		if a.ascii {
			title = "# " + snap.RelPath
		}
	}
	badge, badgeSt := "", a.styles.Muted
	if lo, hi, ok := v.selectedRange(); ok {
		badge = fmt.Sprintf("L%d-L%d · Enter→@Agent", lo+1, hi+1)
		badgeSt = a.styles.Accent.Bold(true)
	}

	closable := len(ws.Layout.LeafIDs()) > 1
	inner := a.drawWorkbenchPaneFrame(r, title, badge, badgeSt, focused, closable, p.ID)
	if inner.W < 6 || inner.H < 2 {
		return
	}

	narrow := inner.W < 44
	v.treeRect = core.Rect{}
	v.codeRect = core.Rect{}
	if narrow {
		if v.focusTree || snap.RelPath == "" {
			v.focusTree = true
			a.drawFilesTree(inner, fc, v, focused)
			return
		}
		a.drawFilesCode(inner, ws, p, fc, snap, v, focused, true)
		return
	}

	treeW := min(26, inner.W/3)
	treeR := core.Rect{X: inner.X, Y: inner.Y, W: treeW, H: inner.H}
	a.drawFilesTree(treeR, fc, v, focused && v.focusTree)
	g := a.glyphs()
	for y := inner.Y; y < inner.Y+inner.H; y++ {
		a.put(inner.X+treeW, y, 1, g.v, a.styles.Border)
	}
	codeR := core.Rect{X: inner.X + treeW + 1, Y: inner.Y, W: inner.W - treeW - 1, H: inner.H}
	a.drawFilesCode(codeR, ws, p, fc, snap, v, focused && !v.focusTree, false)
}

func (a *App) drawFilesTree(r core.Rect, fc *core.FilesController, v *filesPaneView, focused bool) {
	v.treeRect = r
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
		a.put(r.X+1, y, max(0, r.W-2), fitLabel("FILES (/ filter)", max(0, r.W-2)), hdrSt)
		y++
	}

	entries := fc.Entries(v.filter)
	if v.treeIdx >= len(entries) {
		v.treeIdx = max(0, len(entries)-1)
	}
	listH := max(0, r.Y+r.H-y)
	if v.followTree {
		if v.treeIdx < v.treeScroll {
			v.treeScroll = v.treeIdx
		}
		if listH > 0 && v.treeIdx >= v.treeScroll+listH {
			v.treeScroll = v.treeIdx - listH + 1
		}
		v.followTree = false
	}
	maxTreeScroll := max(0, len(entries)-listH)
	if v.treeScroll > maxTreeScroll {
		v.treeScroll = maxTreeScroll
	}
	if v.treeScroll < 0 {
		v.treeScroll = 0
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
			if fc.IsExpanded(ent.Path) {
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
				fc.ToggleDir(context.Background(), captured.Path)
			} else {
				_ = fc.OpenFile(context.Background(), captured.Path)
				v.codeLine = 0
				v.codeScroll = 0
				v.mdScroll = 0
				v.mdRawMode = false
				v.mdMatchLine = -1
				v.selAnchor = -1
				v.focusTree = false
			}
		})
	}
}

func (a *App) drawFilesCode(r core.Rect, ws *core.Workspace, p *core.Pane, _ *core.FilesController, snap core.FilePreviewSnapshot, v *filesPaneView, focused bool, narrow bool) {
	v.codeRect = r
	v.syncOpenedFile(snap.RelPath)
	if r.W < 6 || r.H < 2 {
		return
	}

	y := r.Y
	h := r.H

	// Always draw a crisp 1-row action/navigation bar when a file is open so users
	// can ALWAYS click [← Files] (especially on narrow panes!) or [@Agent].
	if snap.RelPath != "" && h >= 2 {
		barR := core.Rect{X: r.X, Y: y, W: r.W, H: 1}
		a.fill(barR, a.styles.Raised)
		bx := r.X + 1
		backLbl := "← Files"
		if a.ascii {
			backLbl = "<- Files"
		}
		bw := a.drawPill(bx, y, " "+backLbl+" ", a.styles.Surface.Foreground(a.palette.Accent).Bold(true))
		a.registerClick(core.Rect{X: bx, Y: y, W: bw, H: 1}, func() {
			v.focusTree = true
			v.selAnchor = -1
		})
		bx += bw + 1

		// Markdown Preview / Raw mode toggle pill for .md / .markdown files
		if isMarkdownFile(snap.RelPath) {
			modeLbl := " Preview ⇄ "
			modeSt := a.styles.Surface.Foreground(a.palette.Success).Bold(true)
			if a.ascii {
				modeLbl = " MD:Preview "
			}
			if v.mdRawMode {
				modeLbl = " Raw ⇄ "
				modeSt = a.styles.Surface.Foreground(a.palette.Muted).Bold(true)
				if a.ascii {
					modeLbl = " MD:Raw "
				}
			}
			if bx+displayWidth(modeLbl) < r.X+r.W-10 {
				mw := a.drawPill(bx, y, modeLbl, modeSt)
				a.registerClick(core.Rect{X: bx, Y: y, W: mw, H: 1}, func() {
					v.mdRawMode = !v.mdRawMode
					v.selAnchor = -1
					v.mdMatchLine = -1
					if v.mdRawMode {
						a.Toast("Markdown: Raw source")
					} else {
						a.Toast("Markdown: Formatted preview")
					}
				})
				bx += mw + 1
			}
		}

		// Right-aligned [@Agent] pill
		refLbl := " @Agent "
		rw := displayWidth(refLbl)
		rightLimit := r.X + r.W - 1
		if rightLimit-rw > bx+4 {
			rx := rightLimit - rw
			a.drawPill(rx, y, refLbl, a.styles.Surface.Foreground(a.palette.Info))
			rel := snap.RelPath
			a.registerClick(core.Rect{X: rx, Y: y, W: rw, H: 1}, func() {
				ref := mentionPath(rel)
				if lo, hi, ok := v.selectedRange(); ok {
					ref = fmt.Sprintf("%s:L%d-L%d", ref, lo+1, hi+1)
					v.selAnchor = -1
				}
				a.sendRefToAgent(ws, ref)
			})
			rightLimit = rx - 1
		}
		if avail := rightLimit - bx; avail > 2 {
			pathLbl := snap.RelPath
			if narrow {
				pathLbl = filepath.Base(snap.RelPath)
			}
			a.put(bx, y, avail, fitLabel(pathLbl, avail), a.styles.Raised.Foreground(a.palette.Muted))
		}
		y++
		h--
	}

	if snap.LoadErr != "" {
		a.put(r.X+2, y+1, max(0, r.W-4), fitLabel("Error: "+snap.LoadErr, max(0, r.W-4)), a.styles.Danger)
		return
	}
	if snap.Binary {
		a.put(r.X+2, y+1, max(0, r.W-4), "Binary file preview not supported.", a.styles.Muted)
		return
	}
	if len(snap.Lines) == 0 {
		a.put(r.X+2, y+1, max(0, r.W-4), "Select a file on the left, or press Ctrl+P to Quick Open.", a.styles.Muted)
		a.put(r.X+2, y+2, max(0, r.W-4), "Tip: Press v to select lines, then Enter or @ to reference in Agent.", a.styles.Info)
		return
	}

	if v.searchMode || v.searchQuery != "" {
		q := "Find: " + v.searchQuery
		if v.searchMode {
			q += "_"
		}
		a.fill(core.Rect{X: r.X, Y: y, W: r.W, H: 1}, a.styles.Surface)
		a.put(r.X+1, y, max(0, r.W-2), fitLabel(q, max(0, r.W-2)), a.styles.Surface.Foreground(a.palette.Accent))
		y++
		h--
	}
	if h <= 0 {
		return
	}

	if isMarkdownFile(snap.RelPath) && !v.mdRawMode {
		a.drawFilesMarkdownPreview(core.Rect{X: r.X, Y: y, W: r.W, H: h}, snap, v, p.ID)
		return
	}

	total := len(snap.Lines)
	if v.codeLine >= total {
		v.codeLine = total - 1
	}
	if v.codeLine < 0 {
		v.codeLine = 0
	}
	if v.followCode {
		if v.codeLine < v.codeScroll {
			v.codeScroll = v.codeLine
		}
		if v.codeLine >= v.codeScroll+h {
			v.codeScroll = v.codeLine - h + 1
		}
		v.followCode = false
	}
	maxCodeScroll := max(0, total-h)
	if v.codeScroll > maxCodeScroll {
		v.codeScroll = maxCodeScroll
	}
	if v.codeScroll < 0 {
		v.codeScroll = 0
	}

	gutterW := 5
	if r.W < 24 {
		gutterW = 4
	}
	codeW := max(1, r.W-gutterW-1)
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
		numFmt := fmt.Sprintf("%*d ", gutterW-1, lineIdx+1)
		a.put(r.X, lineY, gutterW, numFmt, numSt)

		var spans []syntax.Span
		if lineIdx < len(snap.LineSpans) {
			spans = snap.LineSpans[lineIdx]
		}
		a.drawHighlightedLine(r.X+gutterW, lineY, codeW, snap.Lines[lineIdx], spans, bg)
		clickedLine := lineIdx
		paneID := p.ID
		a.registerClick(core.Rect{X: r.X, Y: lineY, W: max(0, r.W-1), H: 1}, func() {
			a.mgr.FocusPane(paneID)
			a.focus = FocusFiles
			v.focusTree = false
			v.codeLine = clickedLine
		})
	}
	a.drawScrollbar(r.X+r.W-1, y, h, total, v.codeScroll, h)
}

func (a *App) drawHighlightedLine(x, y, maxW int, line string, spans []syntax.Span, bg tcell.Color) {
	a.drawStyledHighlightedLine(x, y, maxW, line, spans, tcell.StyleDefault.Background(bg).Foreground(a.palette.FG))
}

func (a *App) drawStyledHighlightedLine(x, y, maxW int, line string, spans []syntax.Span, baseSt tcell.Style) {
	if len(spans) == 0 {
		a.put(x, y, maxW, strings.ReplaceAll(line, "\t", "  "), baseSt)
		return
	}
	bg := baseSt.GetBackground()
	pos := 0
	byteIdx := 0
	writeSeg := func(seg string, st tcell.Style) {
		if pos >= maxW || seg == "" {
			return
		}
		seg = strings.ReplaceAll(seg, "\t", "  ")
		pos += a.put(x+pos, y, maxW-pos, seg, st)
	}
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
			spSt := a.palette.syntaxStyle(sp.Token, bg)
			if baseSt.HasBold() {
				spSt = spSt.Bold(true)
			}
			if baseSt.HasItalic() {
				spSt = spSt.Italic(true)
			}
			writeSeg(line[s:e], spSt)
			byteIdx = e
		}
	}
	if byteIdx < len(line) {
		writeSeg(line[byteIdx:], baseSt)
	}
}

func (a *App) handleFilesKey(e *tcell.EventKey, name string) {
	ws := a.mgr.ActiveWorkspace()
	if ws == nil {
		return
	}
	p := ws.ActivePane()
	fc := paneFilesCtrl(ws, p)
	if p == nil || fc == nil {
		return
	}
	v := a.filesView(p.ID)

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
			snap := fc.Snapshot()
			v.syncOpenedFile(snap.RelPath)
			if isMarkdownFile(snap.RelPath) && !v.mdRawMode {
				a.findNextInMarkdownPreview(snap, v)
			} else {
				a.findNextInFile(snap, v, true)
			}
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
		if fc.Snapshot().RelPath != "" {
			v.focusTree = !v.focusTree
		}
		return
	}

	if v.focusTree {
		entries := fc.Entries(v.filter)
		switch name {
		case "escape":
			if v.filter != "" {
				v.filter = ""
				v.treeIdx = 0
				return
			}
			a.mgr.FocusKind(core.PaneAgent)
			a.focus = FocusAgentInput
		case "/":
			v.filterMode = true
		case "j", "down":
			if v.treeIdx+1 < len(entries) {
				v.treeIdx++
				v.followTree = true
			}
		case "k", "up":
			if v.treeIdx > 0 {
				v.treeIdx--
				v.followTree = true
			}
		case "h", "left", "backspace":
			// Collapse expanded dir, or jump back up to parent directory!
			if v.treeIdx >= 0 && v.treeIdx < len(entries) {
				ent := entries[v.treeIdx]
				if ent.Dir && fc.IsExpanded(ent.Path) {
					fc.ToggleDir(context.Background(), ent.Path)
					return
				}
				if ent.Depth > 0 {
					parentDir := filepath.Dir(ent.Path)
					for i := v.treeIdx - 1; i >= 0; i-- {
						if entries[i].Dir && entries[i].Path == parentDir {
							v.treeIdx = i
							v.followTree = true
							return
						}
					}
				}
			}
		case "enter", "l", "right":
			if v.treeIdx >= 0 && v.treeIdx < len(entries) {
				ent := entries[v.treeIdx]
				if ent.Dir {
					fc.ToggleDir(context.Background(), ent.Path)
				} else {
					_ = fc.OpenFile(context.Background(), ent.Path)
					v.codeLine = 0
					v.codeScroll = 0
					v.mdScroll = 0
					v.mdRawMode = false
					v.mdMatchLine = -1
					v.selAnchor = -1
					v.focusTree = false
				}
			}
		}
		return
	}

	// Code viewer / Markdown preview navigation & back-to-tree controls
	snap := fc.Snapshot()
	v.syncOpenedFile(snap.RelPath)
	inMDPreview := isMarkdownFile(snap.RelPath) && !v.mdRawMode
	switch name {
	case "m":
		if isMarkdownFile(snap.RelPath) {
			v.mdRawMode = !v.mdRawMode
			v.selAnchor = -1
			v.mdMatchLine = -1
			if v.mdRawMode {
				a.Toast("Markdown: Raw source")
			} else {
				a.Toast("Markdown: Formatted preview")
			}
		}
	case "y":
		if len(snap.Lines) > 0 {
			a.copyToClipboard(strings.Join(snap.Lines, "\n"), filepath.Base(snap.RelPath))
		}
	case "escape":
		if v.selAnchor >= 0 {
			v.selAnchor = -1
			return
		}
		if v.searchQuery != "" {
			v.searchQuery = ""
			v.mdMatchLine = -1
			return
		}
		// Always step back to the file tree first (critical on narrow panes!).
		v.focusTree = true
	case "backspace", "h", "left":
		v.selAnchor = -1
		v.focusTree = true
	case "/":
		v.searchMode = true
		v.searchQuery = ""
		v.mdMatchLine = -1
	case "j", "down":
		if inMDPreview {
			v.mdScroll++
		} else if v.codeLine+1 < len(snap.Lines) {
			v.codeLine++
			v.followCode = true
		}
	case "k", "up":
		if inMDPreview {
			v.mdScroll = max(0, v.mdScroll-1)
		} else if v.codeLine > 0 {
			v.codeLine--
			v.followCode = true
		}
	case "pagedown", "ctrl+d":
		if inMDPreview {
			v.mdScroll += 15
		} else {
			v.codeLine = min(max(0, len(snap.Lines)-1), v.codeLine+15)
			v.followCode = true
		}
	case "pageup", "ctrl+u":
		if inMDPreview {
			v.mdScroll = max(0, v.mdScroll-15)
		} else {
			v.codeLine = max(0, v.codeLine-15)
			v.followCode = true
		}
	case "g":
		if inMDPreview {
			if e.Str() == "G" {
				v.mdScroll = max(0, len(v.mdCacheRows)-1)
			} else {
				v.mdScroll = 0
			}
		} else {
			if e.Str() == "G" {
				v.codeLine = max(0, len(snap.Lines)-1)
			} else {
				v.codeLine = 0
			}
			v.followCode = true
		}
	case "shift+g":
		if inMDPreview {
			v.mdScroll = max(0, len(v.mdCacheRows)-1)
		} else {
			v.codeLine = max(0, len(snap.Lines)-1)
			v.followCode = true
		}
	case "n":
		if inMDPreview {
			a.findNextInMarkdownPreview(snap, v)
		} else {
			a.findNextInFile(snap, v, true)
		}
	case "v":
		if inMDPreview {
			a.Toast("Press m to switch to Raw source for line selection")
			return
		}
		if v.selAnchor >= 0 {
			v.selAnchor = -1
		} else {
			v.selAnchor = v.codeLine
		}
	case "enter", "@":
		if snap.RelPath != "" {
			ref := mentionPath(snap.RelPath)
			if !inMDPreview {
				if lo, hi, ok := v.selectedRange(); ok {
					ref = fmt.Sprintf("%s:L%d-L%d", ref, lo+1, hi+1)
					v.selAnchor = -1
				} else if len(snap.Lines) > 0 && name == "@" {
					ref = fmt.Sprintf("%s:L%d", ref, v.codeLine+1)
				}
			}
			a.sendRefToAgent(ws, ref)
		}
	}
}

func (a *App) ensureMarkdownPreviewCache(snap core.FilePreviewSnapshot, v *filesPaneView, w int) []renderedLine {
	if w < 3 {
		w = 3
	}
	if v.mdCachePath != snap.RelPath || !sameStringSliceHeader(v.mdCacheLines, snap.Lines) || v.mdCacheWidth != w || v.mdCachePal != a.palette || v.mdCacheASCII != a.ascii {
		v.mdCachePath = snap.RelPath
		v.mdCacheLines = snap.Lines
		v.mdCacheWidth = w
		v.mdCachePal = a.palette
		v.mdCacheASCII = a.ascii
		v.mdCacheRows = a.renderMarkdown(strings.Join(snap.Lines, "\n"), w, mdRenderOpts{
			AllowFrontmatter: true,
			ShowCodeLineNums: true,
		})
	}
	return v.mdCacheRows
}

func (a *App) drawFilesMarkdownPreview(r core.Rect, snap core.FilePreviewSnapshot, v *filesPaneView, paneID int) {
	if r.W < 4 || r.H <= 0 {
		return
	}
	w := max(3, r.W-3)
	rows := a.ensureMarkdownPreviewCache(snap, v, w)
	total := len(rows)
	maxScroll := max(0, total-r.H)
	if v.mdScroll > maxScroll {
		v.mdScroll = maxScroll
	}
	if v.mdScroll < 0 {
		v.mdScroll = 0
	}

	for i := 0; i < min(r.H, total-v.mdScroll); i++ {
		rowIdx := v.mdScroll + i
		line := rows[rowIdx]
		y := r.Y + i
		isMatch := v.searchQuery != "" && rowIdx == v.mdMatchLine
		if isMatch {
			a.fill(core.Rect{X: r.X, Y: y, W: r.W - 1, H: 1}, a.styles.Selection)
			a.put(r.X+1, y, w, line.text, a.styles.Selection.Bold(true))
		} else {
			bg := line.style.GetBackground()
			if line.fill || bg == a.palette.Raised || bg == a.palette.Selection || bg == a.palette.Surface || bg == a.palette.CodeBG || bg == a.palette.DiffAddBG || bg == a.palette.DiffDelBG {
				if bg != a.palette.BG {
					a.fill(core.Rect{X: r.X, Y: y, W: r.W - 1, H: 1}, line.style)
				}
			}
			a.drawRenderedLine(r.X+1, y, w, line)
		}
		a.registerClick(core.Rect{X: r.X, Y: y, W: max(0, r.W-1), H: 1}, func() {
			a.mgr.FocusPane(paneID)
			a.focus = FocusFiles
			v.focusTree = false
		})
	}
	a.drawScrollbar(r.X+r.W-1, r.Y, r.H, total, v.mdScroll, r.H)
}

func (a *App) findNextInMarkdownPreview(snap core.FilePreviewSnapshot, v *filesPaneView) {
	q := strings.ToLower(strings.TrimSpace(v.searchQuery))
	if q == "" {
		return
	}
	w := v.mdCacheWidth
	if v.codeRect.W >= 6 {
		w = max(3, v.codeRect.W-3)
	}
	if w < 3 {
		w = 80
	}
	rows := a.ensureMarkdownPreviewCache(snap, v, w)
	if len(rows) == 0 {
		return
	}
	n := len(rows)
	start := v.mdMatchLine
	if start < 0 || start >= n {
		start = v.mdScroll - 1
	}
	for i := 1; i <= n; i++ {
		idx := (start + i) % n
		if strings.Contains(strings.ToLower(rows[idx].text), q) {
			v.mdMatchLine = idx
			v.mdScroll = max(0, idx-2)
			return
		}
	}
	v.mdMatchLine = -1
	a.Toast("No match for " + v.searchQuery)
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
			v.followCode = true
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
