package tui

import (
	"fmt"
	"strings"

	"dodo/internal/core"
	"github.com/gdamore/tcell/v3"
)

// normalizeKey converts a tcell.EventKey into a canonical lowercase key name
// like "ctrl+k", "alt+t", "alt+enter", "shift+tab", "escape", "a".
func normalizeKey(e *tcell.EventKey) string {
	k := e.Key()
	m := e.Modifiers()
	name := ""
	switch {
	case k >= tcell.KeyCtrlA && k <= tcell.KeyCtrlZ:
		name = string(rune('a' + k - tcell.KeyCtrlA))
		if m&tcell.ModAlt == 0 || m&tcell.ModCtrl != 0 {
			m |= tcell.ModCtrl
		}
	case k == tcell.KeyRune:
		s := e.Str()
		if len(s) == 1 && s[0] >= 'A' && s[0] <= 'Z' && m&(tcell.ModCtrl|tcell.ModAlt) != 0 {
			m |= tcell.ModShift
		}
		name = strings.ToLower(s)
	case k >= 32 && k < 127:
		if k >= 'A' && k <= 'Z' && m&(tcell.ModCtrl|tcell.ModAlt) != 0 {
			m |= tcell.ModShift
		}
		name = strings.ToLower(string(rune(k)))
	case k == tcell.KeyNUL:
		name = "space"
		m |= tcell.ModCtrl
	case k == tcell.KeyBacktab:
		name = "tab"
		m |= tcell.ModShift
	case k == tcell.KeyPgUp:
		name = "pageup"
	case k == tcell.KeyPgDn:
		name = "pagedown"
	case k == tcell.KeyEsc:
		name = "escape"
	case k == tcell.KeyEnter:
		name = "enter"
	case k == tcell.KeyTab:
		name = "tab"
	case k == tcell.KeyBackspace:
		name = "backspace"
	case k == tcell.KeyDelete:
		name = "delete"
	case k == tcell.KeyUp:
		name = "up"
	case k == tcell.KeyDown:
		name = "down"
	case k == tcell.KeyLeft:
		name = "left"
	case k == tcell.KeyRight:
		name = "right"
	case k == tcell.KeyHome:
		name = "home"
	case k == tcell.KeyEnd:
		name = "end"
	default:
		name = strings.ToLower(tcell.KeyNames[k])
	}
	if name == " " {
		name = "space"
	}
	var prefix strings.Builder
	if m&tcell.ModCtrl != 0 {
		prefix.WriteString("ctrl+")
	}
	if m&tcell.ModAlt != 0 {
		prefix.WriteString("alt+")
	}
	if m&tcell.ModShift != 0 {
		prefix.WriteString("shift+")
	}
	return prefix.String() + name
}

// HandleEvent processes a single tcell event on the UI event loop.
func (a *App) HandleEvent(ev tcell.Event) {
	switch e := ev.(type) {
	case *tcell.EventResize:
		if a.screen != nil {
			a.screen.Sync()
		}
	case *tcell.EventKey:
		a.handleKey(e)
	case *tcell.EventPaste:
		// Bracketed paste boundaries are handled seamlessly via key/rune events.
	case *tcell.EventMouse:
		a.handleMouse(e)
	}
}

// handleKey implements the strict 3-Tier Input Router:
//
//	Tier 1: Modal overlay (blocks everything underneath)
//	Tier 2: Global workbench shortcuts (Alt+... and Ctrl+Space prefix — 100% consistent across all panes)
//	Tier 3: Focused pane local input (strictly by FocusTarget)
func (a *App) handleKey(e *tcell.EventKey) {
	name := normalizeKey(e)

	// --- Tier 1: Modal Overlay ---
	if a.modal != nil {
		a.prefix = ""
		a.handleModalKey(e, name)
		return
	}

	// --- Tier 2a: Armed Ctrl+Space prefix chord (tmux-style fallback for macOS Option) ---
	if a.prefix == "ctrl+space" {
		a.prefix = ""
		if name == "escape" {
			return
		}
		if a.handlePrefixChord(name) {
			return
		}
		a.Toast("Unknown prefix key: " + name)
		return
	}
	if name == "ctrl+space" {
		a.prefix = "ctrl+space"
		return
	}

	// --- Tier 2b: Global Workbench Shortcuts (always work regardless of FocusTarget) ---
	if a.handleGlobalKey(name) {
		return
	}

	// --- Tier 3: Focused Pane Local Input ---
	switch a.focus {
	case FocusSidebar:
		a.handleSidebarKey(e, name)
	case FocusAgentInput, FocusAgentLog:
		a.handleAgentKey(e, name)
	case FocusTerminal:
		a.handleTerminalKey(e, name)
	case FocusDiff:
		a.handleDiffKey(e, name)
	case FocusFiles:
		a.handleFilesKey(e, name)
	case FocusConfig:
		a.handleConfigKey(e, name)
	}
}

func (a *App) handleGlobalKey(name string) bool {
	switch name {
	case "ctrl+q":
		if a.daemon != nil {
			// In daemon mode, Ctrl+Q detaches cleanly; use Command Palette -> Quit Daemon to kill.
			a.detachReq = true
		} else {
			a.RequestQuit()
		}
		return true
	case "alt+q":
		if a.daemon != nil {
			a.detachReq = true
		} else {
			a.RequestQuit()
		}
		return true
	case "ctrl+k", "f1":
		a.openCommandPalette()
		return true
	case "ctrl+p":
		a.openQuickOpenModal()
		return true
	case "ctrl+b":
		a.toggleSidebar()
		return true
	case "alt+a":
		a.mgr.FocusKind(core.PaneAgent)
		a.focus = FocusAgentInput
		return true
	case "alt+t":
		a.togglePane(core.PaneTerminal)
		return true
	case "alt+d":
		a.togglePane(core.PaneDiff)
		return true
	case "alt+f":
		a.togglePane(core.PaneFiles)
		return true
	case "alt+n":
		a.openNewWorkspaceModal()
		return true
	case "alt+shift+n":
		a.newWorkspaceTab()
		return true
	case "alt+,":
		a.cycleWorkspaceTab(-1)
		return true
	case "alt+.":
		a.cycleWorkspaceTab(1)
		return true
	case "alt+shift+w":
		a.closeActiveTab()
		return true
	case "alt+w":
		a.closeActivePane()
		return true
	case "alt+z":
		a.toggleZoom()
		return true
	case "alt+p":
		a.jumpToPermission()
		return true
	case "alt+i":
		a.openInboxModal()
		return true
	case "alt+v":
		a.openSplitPickerModal(core.SplitHorizontal)
		return true
	case "alt+s":
		a.openSplitPickerModal(core.SplitVertical)
		return true
	case "alt+h", "alt+left":
		if !a.mgr.Navigate(core.DirLeft) && a.sidebarRect.W > 0 {
			a.focus = FocusSidebar
		} else {
			a.SyncFocusWithActivePane()
		}
		return true
	case "alt+l", "alt+right":
		if a.focus == FocusSidebar {
			a.SyncFocusWithActivePane()
		} else if a.mgr.Navigate(core.DirRight) {
			a.SyncFocusWithActivePane()
		}
		return true
	case "alt+k", "alt+up":
		if a.mgr.Navigate(core.DirUp) {
			a.SyncFocusWithActivePane()
		}
		return true
	case "alt+j", "alt+down":
		if a.mgr.Navigate(core.DirDown) {
			a.SyncFocusWithActivePane()
		}
		return true
	case "alt+shift+h", "alt+shift+left":
		a.mgr.ResizeActive(core.DirLeft, 0.05)
		return true
	case "alt+shift+l", "alt+shift+right":
		a.mgr.ResizeActive(core.DirRight, 0.05)
		return true
	case "alt+shift+k", "alt+shift+up":
		a.mgr.ResizeActive(core.DirUp, 0.05)
		return true
	case "alt+shift+j", "alt+shift+down":
		a.mgr.ResizeActive(core.DirDown, 0.05)
		return true
	case "alt+1", "alt+2", "alt+3", "alt+4", "alt+5", "alt+6", "alt+7", "alt+8", "alt+9":
		slot := int(name[len(name)-1] - '0')
		if a.mgr.SwitchWorkspaceByIndex(slot) {
			a.sidebarIdx = slot - 1
			a.SyncFocusWithActivePane()
		}
		return true
	}
	return false
}

func (a *App) handlePrefixChord(name string) bool {
	switch name {
	case "a":
		return a.handleGlobalKey("alt+a")
	case "t":
		return a.handleGlobalKey("alt+t")
	case "d":
		return a.handleGlobalKey("alt+d")
	case "f":
		return a.handleGlobalKey("alt+f")
	case "c", "n":
		return a.handleGlobalKey("alt+n")
	case "x", "w":
		return a.handleGlobalKey("alt+w")
	case "z":
		return a.handleGlobalKey("alt+z")
	case "+":
		return a.handleGlobalKey("alt+shift+n")
	case ",":
		return a.handleGlobalKey("alt+,")
	case ".":
		return a.handleGlobalKey("alt+.")
	case "&":
		return a.handleGlobalKey("alt+shift+w")
	case "p":
		return a.handleGlobalKey("alt+p")
	case "i":
		return a.handleGlobalKey("alt+i")
	case ":", "space":
		return a.handleGlobalKey("ctrl+k")
	case "o":
		return a.handleGlobalKey("ctrl+p")
	case "b":
		return a.handleGlobalKey("ctrl+b")
	case "v", "\\", "%":
		return a.handleGlobalKey("alt+v")
	case "s", "-", "\"":
		return a.handleGlobalKey("alt+s")
	case "h", "left":
		return a.handleGlobalKey("alt+h")
	case "j", "down":
		return a.handleGlobalKey("alt+j")
	case "k", "up":
		return a.handleGlobalKey("alt+k")
	case "l", "right":
		return a.handleGlobalKey("alt+l")
	case "q":
		return a.handleGlobalKey("ctrl+q")
	case "1", "2", "3", "4", "5", "6", "7", "8", "9":
		return a.handleGlobalKey("alt+" + name)
	}
	return false
}

func (a *App) jumpToPermission() {
	ws, p, perm := a.mgr.JumpToPendingPermission()
	if perm == nil {
		a.Toast("No pending permissions")
		return
	}
	a.SyncFocusWithActivePane()
	if p != nil && p.Kind == core.PaneTerminal {
		a.Toast(fmt.Sprintf("Permission needed in %s (%s): %s", ws.DisplayTitle(), perm.AgentName, perm.Title))
		return
	}
	a.Toast(fmt.Sprintf("Permission needed in %s: %s (press a/A/r)", ws.DisplayTitle(), perm.Title))
}

func (a *App) handleSidebarKey(_ *tcell.EventKey, name string) {
	entries := a.sidebarEntries()
	if a.sidebarIdx >= len(entries) {
		a.sidebarIdx = max(0, len(entries)-1)
	}
	switch name {
	case "escape", "l", "right":
		a.SyncFocusWithActivePane()
	case "j", "down":
		if a.sidebarIdx+1 < len(entries) {
			a.sidebarIdx++
		}
	case "k", "up":
		if a.sidebarIdx > 0 {
			a.sidebarIdx--
		}
	case "enter":
		if a.sidebarIdx >= 0 && a.sidebarIdx < len(entries) {
			e := entries[a.sidebarIdx]
			if e.isTab {
				a.switchWorkspaceTab(e.wsID, e.tabID)
			} else {
				a.mgr.SwitchWorkspaceByID(e.wsID)
				a.SyncFocusWithActivePane()
			}
		}
	case "t":
		if a.sidebarIdx >= 0 && a.sidebarIdx < len(entries) {
			a.mgr.SwitchWorkspaceByID(entries[a.sidebarIdx].wsID)
		}
		a.newWorkspaceTab()
	case "n":
		a.openNewWorkspaceModal()
	case "x", "delete":
		if a.sidebarIdx >= 0 && a.sidebarIdx < len(entries) {
			e := entries[a.sidebarIdx]
			if e.isTab {
				a.closeWorkspaceTab(e.wsID, e.tabID)
			} else {
				a.closeWorkspace(e.wsID)
			}
		}
	case "r":
		if a.sidebarIdx >= 0 && a.sidebarIdx < len(entries) {
			e := entries[a.sidebarIdx]
			if e.isTab {
				a.mgr.SwitchWorkspaceTab(e.wsID, e.tabID)
				a.openRenameTabModal()
			} else {
				a.openRenameWorkspaceModal(e.wsID)
			}
		}
	}
}

func (a *App) handleMouse(e *tcell.EventMouse) {
	x, y := e.Position()
	btns := e.Buttons()
	prevBtns := a.lastMouseBtns
	a.lastMouseBtns = btns
	pressed := btns&tcell.Button1 != 0 && prevBtns&tcell.Button1 == 0

	// Active sidebar divider drag (resize within [min, max], or drag past hide threshold to collapse)
	if a.dragSidebar {
		if btns&tcell.Button1 == 0 {
			a.dragSidebar = false
			return
		}
		screenW := a.topBarRect.W
		if screenW <= 0 && a.screen != nil {
			screenW, _ = a.screen.Size()
		}
		if x <= sidebarHideThreshold {
			a.sidebarOpen = false
			a.sidebarManual = true
			if a.focus == FocusSidebar {
				a.SyncFocusWithActivePane()
			}
			return
		}
		maxW := sidebarMaxForScreen(screenW)
		minW := min(sidebarMinWidth, maxW)
		a.sidebarOpen = true
		a.sidebarManual = true
		a.sidebarWidth = max(minW, min(maxW, x))
		return
	}

	// Active divider drag
	if a.dragDivider != nil {
		if btns&tcell.Button1 == 0 {
			a.dragDivider = nil
			return
		}
		if a.dragAxis == core.SplitHorizontal && a.dragBounds.W > 2 {
			ratio := float64(x-a.dragBounds.X) / float64(a.dragBounds.W-1)
			if ratio < 0.15 {
				ratio = 0.15
			}
			if ratio > 0.85 {
				ratio = 0.85
			}
			a.dragDivider.Ratio = ratio
		} else if a.dragAxis == core.SplitVertical && a.dragBounds.H > 2 {
			ratio := float64(y-a.dragBounds.Y) / float64(a.dragBounds.H-1)
			if ratio < 0.15 {
				ratio = 0.15
			}
			if ratio > 0.85 {
				ratio = 0.85
			}
			a.dragDivider.Ratio = ratio
		}
		return
	}

	if m := a.modal; m != nil {
		if btns&tcell.WheelUp != 0 {
			if m.Selected > 0 {
				m.Selected--
			}
			return
		}
		if btns&tcell.WheelDown != 0 {
			if m.Selected+1 < len(m.Visible) {
				m.Selected++
			}
			return
		}
		if pressed {
			if !m.rect.Contains(x, y) {
				a.dismissAllModals()
			} else if m.mouseSelect && m.itemRect.Contains(x, y) {
				a.activateModalItem(m.firstItem + y - m.itemRect.Y)
			}
		}
		return
	}

	// Mouse wheel scrolling
	if btns&tcell.WheelUp != 0 || btns&tcell.WheelDown != 0 {
		delta := -3
		if btns&tcell.WheelDown != 0 {
			delta = 3
		}
		a.handleMouseScroll(x, y, delta)
		return
	}

	if !pressed {
		return
	}

	// 1. Check sidebar divider drag start
	if a.sidebarDivider.Contains(x, y) {
		a.dragSidebar = true
		return
	}

	// 2. Check split divider drag start
	for _, d := range a.dividers {
		if d.Rect.Contains(x, y) {
			a.dragDivider = d.Node
			a.dragAxis = d.Axis
			a.dragBounds = d.Bounds
			return
		}
	}

	// 2. Check registered button/tab/row clicks (in reverse so topmost wins)
	for i := len(a.clicks) - 1; i >= 0; i-- {
		if a.clicks[i].rect.Contains(x, y) {
			a.clicks[i].fn()
			return
		}
	}

	// 3. Click inside a pane focuses it
	ws := a.mgr.ActiveWorkspace()
	if ws != nil {
		for _, id := range ws.Layout.LeafIDs() {
			if p := ws.Panes[id]; p != nil && p.Rect.Contains(x, y) {
				a.mgr.FocusPane(p.ID)
				a.SyncFocusWithActivePane()
				return
			}
		}
	}
}

func (a *App) handleMouseScroll(x, y, delta int) {
	ws := a.mgr.ActiveWorkspace()
	if ws == nil {
		return
	}
	for _, id := range ws.Layout.LeafIDs() {
		p := ws.Panes[id]
		if p == nil || !p.Rect.Contains(x, y) {
			continue
		}
		switch p.Kind {
		case core.PaneAgent:
			v := a.agentView(p.ID)
			v.scrollBy(-delta) // wheel up -> increase scroll offset from bottom
		case core.PaneTerminal:
			if t := p.ActiveTerminal(); t != nil {
				t.Scroll = max(0, t.Scroll-delta)
			}
		case core.PaneDiff:
			dv := a.diffView(p.ID)
			if dv.showPR {
				dv.prScroll = max(0, dv.prScroll+delta)
			} else {
				dv.scroll = max(0, dv.scroll+delta)
			}
		case core.PaneFiles:
			fv := a.filesView(p.ID)
			scrollTree := fv.focusTree
			if fv.treeRect.Contains(x, y) {
				scrollTree = true
			} else if fv.codeRect.Contains(x, y) {
				scrollTree = false
			}
			if scrollTree {
				fv.followTree = false
				fv.treeScroll = max(0, fv.treeScroll+delta)
			} else if fc := paneFilesCtrl(ws, p); fc != nil && isMarkdownFile(fc.Snapshot().RelPath) && !fv.mdRawMode {
				fv.mdScroll = max(0, fv.mdScroll+delta)
			} else {
				fv.followCode = false
				fv.codeScroll = max(0, fv.codeScroll+delta)
			}
		case core.PaneConfig:
			cv := a.configView(p.ID)
			cur := cv.current()
			cur.selected = max(0, cur.selected+delta)
		}
		return
	}
}
