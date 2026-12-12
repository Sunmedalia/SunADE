package tui

import (
	"fmt"
	"image/color"

	"dodo/internal/core"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/gdamore/tcell/v3"
)

func (a *App) drawTerminalPane(ws *core.Workspace, p *core.Pane, r core.Rect, focused bool) {
	if p == nil {
		return
	}
	tab := p.ActiveTerminal()
	title := "› Terminal"
	if a.ascii {
		title = "$ Terminal"
	}
	if tab != nil {
		title = "› " + tab.Title
		if a.ascii {
			title = "$ " + tab.Title
		}
		if len(p.Terms) > 1 {
			title += fmt.Sprintf(" (%d/%d)", p.ActiveTab+1, len(p.Terms))
		}
	}
	badge := "live"
	badgeSt := a.styles.Success
	if tab != nil && tab.Exited {
		badge = fmt.Sprintf("exit(%d) · Esc close · r restart", tab.ExitCode)
		badgeSt = a.styles.Warning
	} else if tab != nil && tab.Scroll > 0 {
		badge = fmt.Sprintf("scroll +%d", tab.Scroll)
		badgeSt = a.styles.Info
	} else if ext := p.ExternalAgentStatus(); ext != nil {
		switch ext.State {
		case "permission":
			mark := "⚠"
			if a.ascii {
				mark = "!"
			}
			badge = fmt.Sprintf("%s %s perm", mark, ext.Agent)
			badgeSt = a.styles.WarningPill
		case "running":
			badge = fmt.Sprintf("%s %s", spinnerGlyph(a.animFrame, a.ascii), ext.Agent)
			if ext.Tool != "" {
				badge += " · " + ext.Tool
			}
			badgeSt = a.styles.Accent.Bold(true)
		case "error":
			mark := "✕"
			if a.ascii {
				mark = "x"
			}
			badge = fmt.Sprintf("%s %s err", mark, ext.Agent)
			badgeSt = a.styles.Danger.Bold(true)
		case "completed":
			mark := "✓"
			if a.ascii {
				mark = "ok"
			}
			badge = fmt.Sprintf("%s %s done", mark, ext.Agent)
			badgeSt = a.styles.Success
		case "idle":
			badge = ext.Agent + " idle"
			badgeSt = a.styles.Muted
		}
	}

	closable := ws != nil && len(ws.Layout.LeafIDs()) > 1
	inner := a.drawWorkbenchPaneFrame(r, title, badge, badgeSt, focused, closable, p.ID)
	if inner.W < 2 || inner.H < 2 {
		return
	}

	y := inner.Y
	h := inner.H

	// Show compact tab bar when multiple terminal tabs exist (or click [+] to add one)
	if len(p.Terms) > 1 && h >= 4 {
		tabBarR := core.Rect{X: inner.X, Y: y, W: inner.W, H: 1}
		a.fill(tabBarR, a.styles.Surface)
		tx := inner.X + 1
		for i, t := range p.Terms {
			lbl := fmt.Sprintf(" %d:%s ", i+1, t.Title)
			w := displayWidth(lbl)
			if tx+w >= inner.X+inner.W-4 {
				break
			}
			st := a.styles.Surface.Foreground(a.palette.Muted)
			if i == p.ActiveTab {
				st = a.styles.Raised.Foreground(a.palette.Accent).Bold(true)
			}
			a.drawPill(tx, y, lbl, st)
			idx := i
			a.registerClick(core.Rect{X: tx, Y: y, W: w, H: 1}, func() {
				p.ActiveTab = idx
			})
			tx += w + 1
		}
		a.drawPill(inner.X+inner.W-4, y, " + ", a.styles.Surface.Foreground(a.palette.Accent))
		a.registerClick(core.Rect{X: inner.X + inner.W - 4, Y: y, W: 3, H: 1}, func() {
			a.mgr.AddTerminalTab()
		})
		y++
		h--
	}

	if tab == nil || tab.Session == nil {
		msg := "Terminal not running"
		if tab != nil && tab.ExitErr != nil {
			msg = "Terminal error: " + tab.ExitErr.Error()
		}
		a.put(inner.X+1, y+1, max(0, inner.W-2), fitLabel(msg, max(0, inner.W-2)), a.styles.Muted)
		return
	}

	// Sync PTY dimensions to viewport
	tab.VTMu.Lock()
	defer tab.VTMu.Unlock()
	if tab.Session.VT.Width() != inner.W || tab.Session.VT.Height() != h {
		_ = tab.Session.Resize(inner.W, h)
	}

	sbLen := tab.Session.VT.ScrollbackLen()
	if tab.Scroll > sbLen {
		tab.Scroll = sbLen
	}

	for row := 0; row < h; row++ {
		for col := 0; col < inner.W; col++ {
			var cell *uv.Cell
			if tab.Scroll > 0 {
				sbRow := sbLen - tab.Scroll + row
				if sbRow < sbLen {
					cell = tab.Session.VT.ScrollbackCellAt(col, sbRow)
				} else {
					cell = tab.Session.VT.CellAt(col, sbRow-sbLen)
				}
			} else {
				cell = tab.Session.VT.CellAt(col, row)
			}
			if cell == nil {
				continue
			}
			if cell.Width == 0 {
				continue
			}
			ch := cell.Content
			if ch == "" {
				ch = " "
			}
			st := a.uvCellStyle(cell.Style)
			a.screen.Put(inner.X+col, y+row, ch, st)
		}
	}

	if focused && tab.Scroll == 0 && a.modal == nil {
		pos := tab.Session.VT.CursorPosition()
		if pos.X >= 0 && pos.X < inner.W && pos.Y >= 0 && pos.Y < h {
			a.screen.ShowCursor(inner.X+pos.X, y+pos.Y)
		}
	}
}

func (a *App) uvCellStyle(us uv.Style) tcell.Style {
	st := a.styles.Base
	if us.Fg != nil {
		if c := uvColorToTcell(us.Fg); c.Valid() {
			st = st.Foreground(c)
		}
	}
	if us.Bg != nil {
		if c := uvColorToTcell(us.Bg); c.Valid() {
			st = st.Background(c)
		}
	}
	if us.Attrs&uv.AttrBold != 0 {
		st = st.Bold(true)
	}
	if us.Attrs&uv.AttrItalic != 0 {
		st = st.Italic(true)
	}
	if us.Attrs&uv.AttrReverse != 0 {
		st = st.Reverse(true)
	}
	if us.Attrs&uv.AttrFaint != 0 {
		st = st.Dim(true)
	}
	if us.Underline != uv.UnderlineNone {
		st = st.Underline(true)
	}
	return st
}

func uvColorToTcell(c color.Color) tcell.Color {
	if c == nil {
		return tcell.ColorDefault
	}
	r, g, b, al := c.RGBA()
	if al == 0 {
		return tcell.ColorDefault
	}
	return tcell.NewRGBColor(int32(r>>8), int32(g>>8), int32(b>>8))
}

func (a *App) handleTerminalKey(e *tcell.EventKey, name string) {
	ws := a.mgr.ActiveWorkspace()
	if ws == nil {
		return
	}
	p := ws.ActivePane()
	if p == nil || p.Kind != core.PaneTerminal {
		return
	}
	tab := p.ActiveTerminal()
	if tab == nil {
		return
	}

	// When the shell has exited, let the user close the pane or restart with a single key.
	if tab.Exited || tab.Session == nil {
		switch name {
		case "enter", "escape", "q", "ctrl+d":
			if err := a.mgr.CloseActiveTerminalTab(p.ID); err != nil {
				a.Toast(err.Error())
			} else {
				a.SyncFocusWithActivePane()
			}
		case "r":
			a.mgr.RestartActiveTerminalTab(p.ID)
			a.Toast("Restarted terminal")
		}
		return
	}

	// Scrollback navigation in terminal
	switch name {
	case "shift+pageup":
		tab.Scroll += 10
		return
	case "shift+pagedown":
		tab.Scroll = max(0, tab.Scroll-10)
		return
	}

	// Any interactive key snaps back to live bottom and forwards directly to PTY.
	tab.Scroll = 0
	if uk, ok := tcellEventToUVKey(e); ok {
		tab.Session.Key(uk)
	}
}

func tcellEventToUVKey(e *tcell.EventKey) (uv.Key, bool) {
	var mod uv.KeyMod
	if e.Modifiers()&tcell.ModShift != 0 {
		mod |= uv.ModShift
	}
	if e.Modifiers()&tcell.ModAlt != 0 {
		mod |= uv.ModAlt
	}
	if e.Modifiers()&tcell.ModCtrl != 0 {
		mod |= uv.ModCtrl
	}

	k := e.Key()
	switch {
	case k >= tcell.KeyCtrlA && k <= tcell.KeyCtrlZ:
		return uv.Key{Code: rune('a' + (k - tcell.KeyCtrlA)), Mod: mod | uv.ModCtrl}, true
	case k == tcell.KeyEnter:
		return uv.Key{Code: uv.KeyEnter, Mod: mod}, true
	case k == tcell.KeyTab:
		return uv.Key{Code: uv.KeyTab, Mod: mod}, true
	case k == tcell.KeyBacktab:
		return uv.Key{Code: uv.KeyTab, Mod: mod | uv.ModShift}, true
	case k == tcell.KeyBackspace:
		return uv.Key{Code: uv.KeyBackspace, Mod: mod}, true
	case k == tcell.KeyDelete:
		return uv.Key{Code: uv.KeyDelete, Mod: mod}, true
	case k == tcell.KeyEsc:
		return uv.Key{Code: uv.KeyEscape, Mod: mod}, true
	case k == tcell.KeyUp:
		return uv.Key{Code: uv.KeyUp, Mod: mod}, true
	case k == tcell.KeyDown:
		return uv.Key{Code: uv.KeyDown, Mod: mod}, true
	case k == tcell.KeyLeft:
		return uv.Key{Code: uv.KeyLeft, Mod: mod}, true
	case k == tcell.KeyRight:
		return uv.Key{Code: uv.KeyRight, Mod: mod}, true
	case k == tcell.KeyHome:
		return uv.Key{Code: uv.KeyHome, Mod: mod}, true
	case k == tcell.KeyEnd:
		return uv.Key{Code: uv.KeyEnd, Mod: mod}, true
	case k == tcell.KeyPgUp:
		return uv.Key{Code: uv.KeyPgUp, Mod: mod}, true
	case k == tcell.KeyPgDn:
		return uv.Key{Code: uv.KeyPgDown, Mod: mod}, true
	case k == tcell.KeyInsert:
		return uv.Key{Code: uv.KeyInsert, Mod: mod}, true
	case k == tcell.KeyRune:
		s := e.Str()
		if s == "" {
			return uv.Key{}, false
		}
		runes := []rune(s)
		return uv.Key{Code: runes[0], Text: s, Mod: mod}, true
	}
	return uv.Key{}, false
}
