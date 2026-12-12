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

func (a *App) drawPaneFrame(r core.Rect, title, badge string, badgeSt tcell.Style, focused bool) core.Rect {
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
	avail := r.W - 4
	if avail > 2 && title != "" {
		badgeW := 0
		if badge != "" {
			badgeW = displayWidth(badge) + 2
		}
		titleAvail := max(2, avail-badgeW)
		tLabel := " " + fitLabel(title, titleAvail) + " "
		tSt := a.styles.Muted
		if focused {
			tSt = a.styles.Base.Bold(true)
		}
		a.put(r.X+2, r.Y, min(r.W-3, displayWidth(tLabel)), tLabel, tSt)
		if badge != "" && badgeW < avail {
			bx := r.X + r.W - 2 - displayWidth(badge) - 1
			if bx > r.X+2+displayWidth(tLabel) {
				a.put(bx, r.Y, displayWidth(badge)+2, " "+badge+" ", badgeSt)
			}
		}
	}

	return core.Rect{X: r.X + 1, Y: r.Y + 1, W: r.W - 2, H: r.H - 2}
}

// drawPaneFrameWithClose renders a pane frame and, when closable, puts a crisp
// clickable [×] close button at the top-right border edge.
func (a *App) drawPaneFrameWithClose(r core.Rect, title, badge string, badgeSt tcell.Style, focused bool, closable bool, paneID int) core.Rect {
	if !closable || r.W < 14 {
		return a.drawPaneFrame(r, title, badge, badgeSt, focused)
	}
	// Reserve 4 cells on the right for " × " before the right corner.
	inner := a.drawPaneFrame(r, title, "", badgeSt, focused)
	xGlyph := "×"
	if a.ascii {
		xGlyph = "x"
	}
	closeLbl := " " + xGlyph + " "
	cw := displayWidth(closeLbl)
	cx := r.X + r.W - 1 - cw
	if cx > r.X+4 {
		a.put(cx, r.Y, cw, closeLbl, a.styles.Muted.Bold(true))
		pid := paneID
		a.registerClick(core.Rect{X: cx, Y: r.Y, W: cw, H: 1}, func() {
			if err := a.mgr.ClosePane(pid); err != nil {
				a.Toast(err.Error())
			} else {
				a.SyncFocusWithActivePane()
			}
		})
		// Draw status badge cleanly to the left of [×]
		if badge != "" {
			bw := displayWidth(badge) + 2
			bx := cx - bw
			titleEnd := r.X + 4 + displayWidth(title)
			if bx > titleEnd {
				a.put(bx, r.Y, bw, " "+badge+" ", badgeSt)
			}
		}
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
