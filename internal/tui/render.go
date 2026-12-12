package tui

import (
	"strings"

	"dodo/internal/core"
	"github.com/gdamore/tcell/v3"
	"github.com/rivo/uniseg"
)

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
			if displayWidth(title)+badgeW+1 <= avail {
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
			a.put(x, r.Y, controlW, " "+split.glyph+" ", a.styles.Accent.Bold(true))
			a.registerClick(core.Rect{X: x, Y: r.Y, W: controlW, H: 1}, func() {
				if a.mgr.FocusPane(paneID) {
					a.SyncFocusWithActivePane()
					a.openSplitPickerModal(split.axis)
				}
			})
			x += controlW
		}
	}
	if showClose {
		a.put(x, r.Y, controlW, " "+closeGlyph+" ", a.styles.Muted.Bold(true))
		a.registerClick(core.Rect{X: x, Y: r.Y, W: controlW, H: 1}, func() {
			if err := a.mgr.ClosePane(paneID); err != nil {
				a.Toast(err.Error())
			} else {
				a.SyncFocusWithActivePane()
			}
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

func spinnerGlyph(frame int, ascii bool) string {
	if ascii {
		frames := []string{"-", "\\", "|", "/"}
		return frames[frame%len(frames)]
	}
	frames := []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}
	return frames[frame%len(frames)]
}
