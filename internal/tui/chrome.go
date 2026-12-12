package tui

import (
	"fmt"
	"strings"

	"dodo/internal/core"
	"github.com/gdamore/tcell/v3"
)

func (a *App) toggleSidebar() {
	a.sidebarOpen = a.sidebarRect.W == 0
	a.sidebarManual = true
	if !a.sidebarOpen && a.focus == FocusSidebar {
		a.SyncFocusWithActivePane()
	}
}

func (a *App) drawTopBar() {
	r := a.topBarRect
	a.fill(r, a.styles.Chrome)
	ws := a.mgr.ActiveWorkspace()
	stats := a.mgr.GlobalStats()
	x := a.drawTopActions(r, ws, stats.PendingReviews)
	rx := r.X + r.W - 1
	statusMinX := x + 12

	// Anchor status indicators on the right and leave room for the task title.
	if stats.PendingPermissions > 0 {
		pLbl := fmt.Sprintf(" ⚠ %d perm ", stats.PendingPermissions)
		if a.ascii {
			pLbl = fmt.Sprintf(" ! %d perm ", stats.PendingPermissions)
		}
		pw := displayWidth(pLbl)
		if rx-pw >= statusMinX {
			rx -= pw
			a.drawPill(rx, 0, pLbl, a.styles.WarningPill)
			a.registerClick(core.Rect{X: rx, Y: 0, W: pw, H: 1}, func() { a.jumpToPermission() })
			rx--
		}
	}
	if stats.PendingReviews > 0 {
		lbl := fmt.Sprintf(" Δ%d ", stats.PendingReviews)
		if a.ascii {
			lbl = fmt.Sprintf(" D%d ", stats.PendingReviews)
		}
		w := displayWidth(lbl)
		if rx-w >= statusMinX {
			rx -= w
			a.drawPill(rx, 0, lbl, a.styles.Chrome.Foreground(a.palette.Info))
			rx--
		}
	}

	// Running Agents spinner pill
	if stats.RunningAgents > 0 {
		runLbl := fmt.Sprintf(" %s %d active ", spinnerGlyph(a.animFrame, a.ascii), stats.RunningAgents)
		rw := displayWidth(runLbl)
		if rx-rw >= statusMinX {
			rx -= rw
			a.drawPill(rx, 0, runLbl, a.styles.Chrome.Foreground(a.palette.Accent).Bold(true))
			rx--
		}
	}

	// Brand and task title follow the controls and yield space on narrow screens.
	brand := "◆ dodo"
	if a.ascii {
		brand = "* dodo"
	}
	if rx-x < displayWidth(brand) {
		brand = "dodo"
	}
	if rx-x >= displayWidth(brand) {
		bw := a.put(x, 0, rx-x, brand, a.styles.Chrome.Foreground(a.palette.Accent).Bold(true))
		x += bw + 1
	}

	if ws != nil && x+6 < rx {
		sep := "·"
		if a.ascii {
			sep = "|"
		}
		a.put(x, 0, 1, sep, a.styles.Chrome.Foreground(a.palette.Disabled))
		x += 2

		title := ws.DisplayTitle()
		if ws.Branch != "" {
			brMark := "⎇ "
			if a.ascii {
				brMark = "git:"
			}
			title += "  " + brMark + ws.Branch
		}
		a.put(x, 0, max(0, rx-x), fitLabel(title, max(0, rx-x)), a.styles.Chrome.Bold(true))
	}
}

// drawTopActions keeps the sidebar toggle and pane switches at the left edge.
func (a *App) drawTopActions(r core.Rect, ws *core.Workspace, pendingReviews int) int {
	x := r.X + 1
	compact := r.W < 42
	muted := a.styles.Chrome.Foreground(a.palette.Muted)
	button := func(label string, style tcell.Style, action func()) {
		w := a.drawPill(x, r.Y, label, style)
		a.registerClick(core.Rect{X: x, Y: r.Y, W: w, H: 1}, action)
		x += w
	}
	sidebarLabel := " ◧ "
	if a.ascii {
		sidebarLabel = " [|] "
	}
	button(sidebarLabel, muted, a.toggleSidebar)

	for _, pane := range []struct {
		kind  core.PaneKind
		label string
	}{
		{core.PaneFiles, "Files"},
		{core.PaneDiff, "Diff"},
		{core.PaneTerminal, "Term"},
	} {
		label := pane.label
		if compact {
			label = label[:1]
		}
		style := a.styles.Chrome
		if ws != nil && ws.FindPaneByKind(pane.kind) != nil {
			style = a.styles.Raised.Foreground(a.palette.Accent).Bold(true)
		} else if pane.kind == core.PaneDiff && pendingReviews > 0 {
			style = style.Foreground(a.palette.Info)
		}
		button(" "+label+" ", style, func() {
			a.mgr.ToggleKindPresence(pane.kind)
			a.SyncFocusWithActivePane()
		})
	}

	a.put(x+1, r.Y, 1, a.glyphs().v, muted)
	x += 3
	cmdLabel := " Cmd "
	if compact {
		cmdLabel = " ^K "
	}
	button(cmdLabel, muted, a.openCommandPalette)
	return x + 1
}

func (a *App) newWorkspaceTab() {
	a.mgr.NewWorkspaceTab()
	a.SyncFocusWithActivePane()
}

func (a *App) switchWorkspaceTab(workspaceID, tabID int) {
	if a.mgr.SwitchWorkspaceTab(workspaceID, tabID) {
		a.SyncFocusWithActivePane()
	}
}

func (a *App) drawWorkspaceTabs(r core.Rect) {
	a.fill(r, a.styles.Chrome)
	workspaceID, tabs := a.mgr.WorkspaceTabs()
	if len(tabs) == 0 {
		return
	}
	const tabWidth = 11
	newLabel := " + Tab "
	end := r.X + r.W - 1 - displayWidth(newLabel)

	x := r.X + 1
	if len(tabs) > (end-x)/tabWidth {
		moreLabel := " Tabs "
		moreX := r.X + r.W - 1 - displayWidth(moreLabel)
		w := a.drawPill(moreX, r.Y, moreLabel, a.styles.Raised)
		a.registerClick(core.Rect{X: moreX, Y: r.Y, W: w, H: 1}, a.openWorkspaceTabsModal)
		end = moreX - displayWidth(newLabel) - 1
	}
	visible := min(len(tabs), (end-x)/tabWidth)
	start := 0
	for i, tab := range tabs {
		if tab.Active {
			start = max(0, i-visible+1)
			break
		}
	}
	for _, tab := range tabs[start : start+visible] {
		x += a.drawWorkspaceTab(x, r.Y, workspaceID, tab, len(tabs) > 1) + 1
	}
	w := a.drawPill(x, r.Y, newLabel, a.styles.AccentPill)
	a.registerClick(core.Rect{X: x, Y: r.Y, W: w, H: 1}, a.newWorkspaceTab)
}

func (a *App) drawWorkspaceTab(x, y, workspaceID int, tab core.WorkspaceTabStatus, closable bool) int {
	st := a.styles.Chrome.Foreground(a.palette.Muted)
	if tab.Active {
		st = a.styles.Selection.Bold(true)
	}
	label := " " + fitLabel(fmt.Sprintf("Tab %d", tab.ID), 6) + " "
	w := a.drawPill(x, y, label, st)
	a.registerClick(core.Rect{X: x, Y: y, W: w, H: 1}, func() {
		a.switchWorkspaceTab(workspaceID, tab.ID)
	})
	if tab.Active && closable {
		glyph := "×"
		if a.ascii {
			glyph = "x"
		}
		closeX := x + w
		width := a.drawPill(closeX, y, glyph+" ", st)
		a.registerClick(core.Rect{X: closeX, Y: y, W: width, H: 1}, func() {
			if err := a.mgr.CloseWorkspaceTab(workspaceID, tab.ID); err != nil {
				a.Toast(err.Error())
			} else {
				a.SyncFocusWithActivePane()
			}
		})
		w += width
	}
	return w
}

// drawSidebar renders the focused Left Workspace Rail (Workspaces & Worktrees ONLY).
func (a *App) drawSidebar() {
	r := a.sidebarRect
	a.fill(r, a.styles.Surface)
	if r.W < 8 || r.H < 4 {
		return
	}

	focused := a.focus == FocusSidebar && a.modal == nil
	hdrSt := a.styles.Surface.Foreground(a.palette.Muted).Bold(true)
	if focused {
		hdrSt = a.styles.Surface.Foreground(a.palette.Accent).Bold(true)
	}
	a.put(r.X+1, r.Y, r.W-2, "WORKSPACES", hdrSt)

	statuses := a.mgr.WorkspaceStatuses()
	if a.sidebarIdx >= len(statuses) {
		a.sidebarIdx = max(0, len(statuses)-1)
	}

	y := r.Y + 2
	maxY := r.Y + r.H - 2
	for i, st := range statuses {
		if y >= maxY {
			break
		}
		rowR := core.Rect{X: r.X, Y: y, W: r.W, H: 1}
		rowSt := a.styles.Surface.Foreground(a.palette.Muted)
		if st.Active {
			rowSt = a.styles.Raised.Foreground(a.palette.FG).Bold(true)
			a.fill(rowR, rowSt)
			if !a.ascii {
				a.put(r.X, y, 1, "┃", a.styles.Raised.Foreground(a.palette.Accent).Bold(true))
			} else {
				a.put(r.X, y, 1, ">", a.styles.Raised.Foreground(a.palette.Accent).Bold(true))
			}
		} else if focused && i == a.sidebarIdx {
			rowSt = a.styles.Selection
			a.fill(rowR, rowSt)
		}

		// Right-aligned live status glyph
		badge := ""
		badgeSt := rowSt
		switch {
		case st.PermCount > 0:
			badge = fmt.Sprintf("⚠%d", st.PermCount)
			if a.ascii {
				badge = fmt.Sprintf("!%d", st.PermCount)
			}
			badgeSt = rowSt.Foreground(a.palette.Warning).Bold(true)
		case st.RunningCount > 0:
			badge = spinnerGlyph(a.animFrame, a.ascii)
			badgeSt = rowSt.Foreground(a.palette.Accent).Bold(true)
		case st.HasError:
			badge = "✕"
			if a.ascii {
				badge = "x"
			}
			badgeSt = rowSt.Foreground(a.palette.Danger)
		case st.ReviewFiles > 0:
			badge = fmt.Sprintf("Δ%d", st.ReviewFiles)
			if a.ascii {
				badge = fmt.Sprintf("D%d", st.ReviewFiles)
			}
			badgeSt = rowSt.Foreground(a.palette.Info)
		default:
			badge = "●"
			if a.ascii {
				badge = "."
			}
			badgeSt = rowSt.Foreground(a.palette.Success)
		}
		bw := displayWidth(badge)
		if bw > 0 && r.W > bw+4 {
			a.put(r.X+r.W-bw-1, y, bw, badge, badgeSt)
		}

		label := fmt.Sprintf("%d %s", i+1, st.Title)
		avail := max(2, r.W-bw-3)
		a.put(r.X+2, y, avail, fitLabel(label, avail), rowSt)

		wsID := st.WorkspaceID
		slot := i + 1
		a.registerClick(rowR, func() {
			a.mgr.SwitchWorkspaceByID(wsID)
			a.sidebarIdx = slot - 1
			a.SyncFocusWithActivePane()
		})
		y++

		// Optional worktree branch subtitle row
		if st.IsWorktree && st.Branch != "" && y < maxY {
			sub := "⎇ " + strings.TrimPrefix(st.Branch, "dodo/")
			if a.ascii {
				sub = "wt:" + strings.TrimPrefix(st.Branch, "dodo/")
			}
			a.put(r.X+4, y, max(0, r.W-5), fitLabel(sub, max(0, r.W-5)), a.styles.Surface.Foreground(a.palette.Disabled))
			y++
		}
	}

	// Bottom [+ New Task] button
	btnY := r.Y + r.H - 1
	btnR := core.Rect{X: r.X + 1, Y: btnY, W: max(0, r.W-2), H: 1}
	a.fill(btnR, a.styles.Raised)
	lbl := "+ New Task (Alt+N)"
	a.put(btnR.X+1, btnY, max(0, btnR.W-2), fitLabel(lbl, max(0, btnR.W-2)), a.styles.Raised.Foreground(a.palette.Accent))
	a.registerClick(btnR, func() { a.openNewWorkspaceModal() })
}

// drawBottomBar renders the context-sensitive 1-row hint bar (or transient toast / prefix prompt).
func (a *App) drawBottomBar() {
	r := a.bottomBarRect
	a.fill(r, a.styles.Chrome)
	if r.W < 16 {
		return
	}

	// Focus pill on the left
	focusPill := " " + a.focus.Label() + " "
	fw := a.drawPill(0, r.Y, focusPill, a.styles.AccentPill)
	x := fw + 1

	if a.prefix == "ctrl+space" {
		msg := "Prefix Ctrl+Space: a Agent · t Term · d Diff · f Files · z Zoom · c New · x Close · h/j/k/l Nav · 1..9 WS"
		a.put(x, r.Y, max(0, r.W-x-1), fitLabel(msg, max(0, r.W-x-1)), a.styles.Chrome.Foreground(a.palette.Warning).Bold(true))
		return
	}

	if a.toast != "" {
		a.put(x, r.Y, max(0, r.W-x-1), fitLabel(a.toast, max(0, r.W-x-1)), a.styles.Chrome.Foreground(a.palette.Accent).Bold(true))
		return
	}

	var hints string
	switch a.focus {
	case FocusAgentInput:
		hints = "Enter Send · Alt+Enter Newline · Tab Mode · / Cmd · @ File · Alt+T Term · Alt+D Diff · Alt+F Files · ^K Palette"
		if ws := a.mgr.ActiveWorkspace(); ws != nil {
			if p := ws.ActivePane(); p != nil && p.Agent != nil && p.Agent.RunningNative() {
				hints = "Enter Steer · Ctrl+G Queue · Ctrl+C Cancel · Esc Browse · Alt+D Diff"
			}
		}
	case FocusAgentLog:
		hints = "[ / ] Select · Space Toggle · j/k Scroll · G Latest · Esc Input"
	case FocusTerminal:
		hints = "PTY Live · Shift+PgUp Scroll · Alt+A Agent · Alt+D Diff · Alt+F Files · Alt+Z Zoom · ^Space Prefix"
	case FocusDiff:
		hints = "Tab/Esc Files↔Diff · n/N Hunk · a/r Accept/Reject · v Split · o Open File · Alt+W Close"
	case FocusFiles:
		hints = "Esc/Bksp/h Back to Tree · l/Enter Open · Tab Switch · / Filter · v Select · @ Agent · Alt+W Close"
	case FocusSidebar:
		hints = "j/k Select · Enter Switch · n New Task · x Close · Esc Back · ^B Hide Rail"
	}
	a.put(x, r.Y, max(0, r.W-x-1), fitLabel(hints, max(0, r.W-x-1)), a.styles.Chrome.Foreground(a.palette.Muted))
}
