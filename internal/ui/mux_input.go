package ui

import (
	"fmt"
	"strings"
	"time"

	"github.com/gdamore/tcell/v3"
)

func (a *App) muxSplitActiveWithDefaultKind(axis splitAxis) {
	ap := a.activeMuxPane()
	kind := muxPaneAgent
	if ap != nil {
		switch ap.Kind {
		case muxPaneTerminal:
			kind = muxPaneTerminal
		case muxPaneCode:
			kind = muxPaneCode
		case muxPaneReview, muxPaneOverview:
			kind = muxPaneAgent
		default:
			kind = muxPaneAgent
		}
	}
	if kind == muxPaneAgent && a.readOnly {
		kind = muxPaneCode
	}
	if p, err := a.splitActiveMuxPane(axis, kind); err == nil && p != nil {
		dirLbl := "right"
		if axis == splitVertical {
			dirLbl = "down"
		}
		a.notify(fmt.Sprintf("Split %s (%s)", dirLbl, muxPaneKindLabel(kind)))
	}
}

func (a *App) muxSplitPicker(axis splitAxis) {
	dirLbl := "Right"
	if axis == splitVertical {
		dirLbl = "Down"
	}
	items := []item{
		{Label: "Agent Pane", Detail: "New concurrent Agent lane", Action: func() {
			_, _ = a.splitActiveMuxPane(axis, muxPaneAgent)
		}},
		{Label: "Terminal Pane", Detail: "New PTY shell in current workspace", Action: func() {
			_, _ = a.splitActiveMuxPane(axis, muxPaneTerminal)
		}},
		{Label: "Review Pane", Detail: "Multi-file Agent Diff review", Action: func() {
			_, _ = a.splitActiveMuxPane(axis, muxPaneReview)
		}},
		{Label: "Code Pane", Detail: "Editor with Tree-sitter & LSP", Action: func() {
			_, _ = a.splitActiveMuxPane(axis, muxPaneCode)
		}},
		{Label: "Mission Control", Detail: "Live multi-workspace & lane overview", Action: func() {
			_, _ = a.splitActiveMuxPane(axis, muxPaneOverview)
		}},
	}
	a.choose("Split "+dirLbl+" — Choose Pane Type", items)
}

func (a *App) muxNewSharedWorkspace() {
	if a.readOnly {
		a.notify("Read-Only workspace · trust folder before creating agent workspaces")
		a.promptTrustFolder(a.root, true)
		return
	}
	ws, _, err := a.createMuxWorkspace("", "", adeLaneShared, "", "", "")
	if err != nil {
		a.notify(err.Error())
		return
	}
	a.notify("Created workspace " + ws.displayTitle(a.root))
}

func (a *App) muxCloseActivePane() {
	ap := a.activeMuxPane()
	if ap == nil {
		return
	}
	a.closeMuxPane(ap.ID, false)
}

func (a *App) muxCloseActiveWorkspace() {
	ws := a.activeMuxWorkspace()
	if ws == nil {
		return
	}
	a.closeMuxWorkspace(ws.ID, false)
}

func (a *App) muxRenameWorkspacePrompt() {
	ws := a.activeMuxWorkspace()
	if ws == nil {
		return
	}
	dlg := &modal{
		Title:        "Rename Workspace Tab",
		Input:        ws.displayTitle(a.root),
		Cursor:       len(ws.displayTitle(a.root)),
		InputEnabled: true,
		AutoHeight:   true,
		Hint:         "Enter saves workspace name · Esc cancels",
	}
	dlg.Accept = func(bool) {
		name := strings.TrimSpace(dlg.Input)
		if name == "" {
			dlg.Hint = "Name cannot be empty"
			return
		}
		ws.Title = name
		a.closeModal(true)
		a.notify("Renamed workspace to " + name)
		a.invalidate()
	}
	a.setModal(dlg)
}

func (a *App) muxResizeDir(dir muxNavDir) {
	ws := a.activeMuxWorkspace()
	if ws == nil || ws.Root == nil {
		return
	}
	if resizeMuxPane(ws.Root, ws.ActivePaneID, dir, 0.05) {
		a.invalidate()
	}
}

// handleMuxPrefixChord executes tmux-style 1-key chords after Ctrl+Space (or Ctrl+K).
func (a *App) handleMuxPrefixChord(prefix, name string) bool {
	if prefix != "ctrl+space" {
		return false
	}
	switch name {
	case "h", "left":
		a.navigateMuxDir(muxDirLeft)
		return true
	case "j", "down":
		a.navigateMuxDir(muxDirDown)
		return true
	case "k", "up":
		a.navigateMuxDir(muxDirUp)
		return true
	case "l", "right":
		a.navigateMuxDir(muxDirRight)
		return true
	case "v", "\\", "%", "d":
		a.muxSplitActiveWithDefaultKind(splitHorizontal)
		return true
	case "s", "-", "\"":
		a.muxSplitActiveWithDefaultKind(splitVertical)
		return true
	case "z", "m":
		a.toggleMuxZoom()
		return true
	case "x", "w":
		a.muxCloseActivePane()
		return true
	case "c", "t":
		a.muxNewSharedWorkspace()
		return true
	case "n":
		a.stepMuxWorkspace(1)
		return true
	case "p":
		a.stepMuxWorkspace(-1)
		return true
	case "b":
		a.toggleSidebar()
		return true
	case "o":
		a.stepMuxPane(1)
		return true
	case "r":
		a.focusOrOpenMuxPaneKind(muxPaneReview, true)
		return true
	case "e":
		a.focusOrOpenMuxPaneKind(muxPaneCode, true)
		return true
	case "1", "2", "3", "4", "5", "6", "7", "8", "9":
		a.switchMuxSlot(int(name[0] - '0'))
		return true
	}
	return false
}

// isMuxGlobalCommand reports whether command id should fire regardless of which
// pane currently holds keyboard focus (including inside Terminal and Agent input).
func isMuxGlobalCommand(id string) bool {
	switch id {
	case "mux.navLeft", "mux.navRight", "mux.navUp", "mux.navDown",
		"mux.resizeLeft", "mux.resizeRight", "mux.resizeUp", "mux.resizeDown",
		"mux.splitRight", "mux.splitDown", "mux.closePane", "mux.toggleZoom",
		"mux.swapPane", "mux.cyclePreset", "mux.newWorkspace", "mux.newWorktreeWorkspace",
		"mux.nextWorkspace", "mux.prevWorkspace",
		"mux.openAgent", "mux.openTerminal", "mux.openReview", "mux.openCode", "mux.openOverview",
		"mux.toggleDrawer", "mux.broadcast",
		"ade.cycleLayout", "ade.toggleLaneZoom",
		"ade.switchLane1", "ade.switchLane2", "ade.switchLane3",
		"ade.switchLane4", "ade.switchLane5", "ade.switchLane6",
		"mux.slot7", "mux.slot8", "mux.slot9":
		return true
	}
	return false
}

func (a *App) muxHover(x, y int) bool {
	mm := a.mux
	if mm == nil {
		return false
	}
	for _, tab := range mm.DrawerTabHits {
		if tab.contains(x, y) {
			a.hoverHint = tab.Hint
			return true
		}
	}
	if mm.TopBarRect.contains(x, y) {
		for _, ws := range mm.Workspaces {
			if ws == nil || !ws.TabRect.contains(x, y) {
				continue
			}
			if ws.CloseRect.W > 0 && ws.CloseRect.contains(x, y) {
				a.hoverHint = "Close workspace " + ws.displayTitle(a.root)
				return true
			}
			a.hoverHint = "Switch to workspace " + ws.displayTitle(a.root)
			return true
		}
	}
	if ws := mm.activeWorkspace(); ws != nil {
		for _, p := range ws.leaves() {
			if p == nil || p.Collapsed {
				continue
			}
			if p.CloseBtnR.W > 0 && p.CloseBtnR.contains(x, y) {
				a.hoverHint = "Close pane (Alt+W)"
				return true
			}
			if p.ZoomBtnR.W > 0 && p.ZoomBtnR.contains(x, y) {
				a.hoverHint = "Toggle pane zoom (Alt+Z)"
				return true
			}
		}
	}
	for _, div := range mm.Dividers {
		if div.Rect.contains(x, y) {
			a.hoverHint = "Drag border to resize · Double-click to reset 50/50"
			return true
		}
	}
	return false
}

// muxMouse handles top workspace bar, drawer view tabs, pane border controls,
// pane divider dragging, and click-to-focus pane activation.
func (a *App) muxMouse(x, y, wheel int, press, fresh bool, mods tcell.ModMask) bool {
	mm := a.ensureMux()

	// 1. Drawer top view switcher clicks
	for _, tab := range mm.DrawerTabHits {
		if tab.contains(x, y) {
			if fresh {
				a.showSidebar(tab.View)
			}
			return true
		}
	}

	// 2. Top Workspace Tab Bar clicks
	if mm.TopBarRect.H > 0 && mm.TopBarRect.contains(x, y) {
		if fresh {
			for _, ws := range mm.Workspaces {
				if ws == nil || ws.TabRect.W <= 0 || !ws.TabRect.contains(x, y) {
					continue
				}
				if ws.CloseRect.W > 0 && ws.CloseRect.contains(x, y) {
					a.closeMuxWorkspace(ws.ID, false)
					return true
				}
				a.switchMuxWorkspace(ws.ID)
				return true
			}
		}
		return false // allow registered buttons (+, perm, review, drawer, F1) to handle clicks
	}

	ws := mm.activeWorkspace()
	if ws == nil {
		return false
	}

	// 3. Pane border controls ([⤢] zoom, [×] close) — checked before dividers so buttons always win.
	if fresh {
		for _, p := range ws.leaves() {
			if p == nil || p.Collapsed {
				continue
			}
			if p.CloseBtnR.W > 0 && p.CloseBtnR.contains(x, y) {
				a.closeMuxPane(p.ID, false)
				return true
			}
			if p.ZoomBtnR.W > 0 && p.ZoomBtnR.contains(x, y) {
				ws.ActivePaneID = p.ID
				a.toggleMuxZoom()
				return true
			}
		}
	}

	// 4. Pane border divider drag & double-click reset to 50/50.
	if wheel == 0 {
		for _, div := range mm.Dividers {
			if !div.Rect.contains(x, y) {
				continue
			}
			if fresh {
				if time.Since(mm.DivClickTime) < 400*time.Millisecond && mm.DivClickNode == div.Node {
					div.Node.Ratio = 0.5
					mm.DivClickTime = zeroTime
					mm.DivClickNode = nil
					a.notify("Reset pane split ratio to 50/50")
					a.invalidate()
					return true
				}
				mm.DivClickTime = time.Now()
				mm.DivClickNode = div.Node
				mm.DragDivider = div.Node
				mm.DragAxis = div.Axis
				mm.DragBounds = div.Bounds
				a.drag = "muxDivider"
			}
			return true
		}
	}

	// 5. Clicking or scrolling inside any visible pane activates/routes cleanly.
	for _, p := range ws.leaves() {
		if p == nil || p.Collapsed || !p.OuterRect.contains(x, y) {
			continue
		}
		if fresh && ws.ActivePaneID != p.ID {
			a.focusMuxPane(p)
		}
		// Clicking on a pane's outer border simply focuses the pane without triggering inner clicks.
		if !p.InnerRect.contains(x, y) {
			if fresh {
				a.focusMuxPane(p)
			}
			return true
		}
		switch p.Kind {
		case muxPaneOverview:
			if wheel != 0 && a.ade != nil {
				maxTop := max(0, a.ade.overviewTotal-max(1, a.ade.overviewRect.H-1))
				a.ade.overviewTop = max(0, min(maxTop, a.ade.overviewTop+wheel))
				return true
			}
			if fresh && a.ade != nil {
				a.focus = "adeOverview"
				for _, hit := range a.ade.overviewHits {
					if !hit.contains(x, y) {
						continue
					}
					for navIdx, nh := range a.ade.overviewNavHits {
						if nh.LineIdx == hit.LineIdx {
							a.ade.overviewSelected = navIdx
							break
						}
					}
					a.activateADEOverviewHit(hit)
					return true
				}
			}
			return true
		case muxPaneAgent:
			if p.Lane != nil && p.Lane.ACP != nil {
				handled := false
				a.withACPSession(p.Lane.ACP, func() {
					handled = a.acpMouse(x, y, wheel, press, fresh, mods)
				})
				return handled || fresh
			}
		case muxPaneTerminal:
			if p.TermPane != nil && p.TermPane.ActiveTerm != nil {
				a.activePaneID = p.TermPane.ID
				a.syncActiveTerminalFromPane(p.TermPane)
			}
			return false // let existing terminal mouse handler run on a.panelRect
		case muxPaneCode:
			if p.EditorPane != nil {
				a.activeEditorID = p.EditorPane.ID
				a.activePaneID = p.EditorPane.ID
			}
			return false // let existing editor mouse handler run
		case muxPaneReview:
			return false // let existing agent review mouse handler run
		}
	}

	_ = press
	return false
}

func (a *App) dragMuxDivider(x, y int) {
	mm := a.mux
	if mm == nil || mm.DragDivider == nil {
		return
	}
	b := mm.DragBounds
	if mm.DragAxis == splitHorizontal && b.W > 2 {
		ratio := float64(x-b.X) / float64(b.W)
		mm.DragDivider.Ratio = clampMuxRatio(ratio)
		a.invalidate()
		return
	}
	if mm.DragAxis == splitVertical && b.H > 2 {
		ratio := float64(y-b.Y) / float64(b.H)
		mm.DragDivider.Ratio = clampMuxRatio(ratio)
		a.invalidate()
	}
}
