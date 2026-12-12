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

func (a *App) drawTopBar(singleTab bool) {
	r := a.topBarRect
	a.fill(r, a.styles.Chrome)
	ws := a.mgr.ActiveWorkspace()
	stats := a.mgr.GlobalStats()
	x := a.drawTopActions(r, ws, stats.PendingReviews, singleTab)
	rx := r.X + r.W - 1
	statusMinX := x + 12

	// Status pills are anchored on the right and yield to the workspace title first.
	pill := func(label string, st tcell.Style, onClick func()) {
		w := displayWidth(label)
		if rx-w < statusMinX {
			return
		}
		rx -= w
		a.drawPill(rx, r.Y, label, st)
		if onClick != nil {
			a.registerClick(core.Rect{X: rx, Y: r.Y, W: w, H: 1}, onClick)
		}
		rx--
	}
	if stats.PendingPermissions > 0 {
		mark := "⚠"
		if a.ascii {
			mark = "!"
		}
		pill(fmt.Sprintf(" %s %d perm ", mark, stats.PendingPermissions), a.styles.WarningPill, a.jumpToPermission)
	}
	if stats.PendingReviews > 0 {
		mark := "Δ"
		if a.ascii {
			mark = "D"
		}
		pill(fmt.Sprintf(" %s%d ", mark, stats.PendingReviews), a.styles.Chrome.Foreground(a.palette.Info), func() {
			a.mgr.FocusKind(core.PaneDiff)
			a.SyncFocusWithActivePane()
		})
	}
	if stats.RunningAgents > 0 {
		pill(fmt.Sprintf(" %s %d active ", spinnerGlyph(a.animFrame, a.ascii), stats.RunningAgents),
			a.styles.Chrome.Foreground(a.palette.Accent).Bold(true), nil)
	}
	if ws != nil && ws.ZoomedPaneID != 0 {
		pill(" ZOOM ", a.styles.AccentPill, a.toggleZoom)
	}

	brand := "◆ dodo"
	if a.ascii {
		brand = "* dodo"
	}
	if rx-x < displayWidth(brand) {
		brand = "dodo"
	}
	if rx-x >= displayWidth(brand) {
		bw := a.put(x, r.Y, rx-x, brand, a.styles.Chrome.Foreground(a.palette.Accent).Bold(true))
		x += bw + 1
	}

	if ws != nil && x+6 < rx {
		sep := "·"
		if a.ascii {
			sep = "|"
		}
		a.put(x, r.Y, 1, sep, a.styles.Chrome.Foreground(a.palette.Disabled))
		x += 2

		title := ws.DisplayTitle()
		avail := max(0, rx-x)
		tw := a.put(x, r.Y, avail, fitLabel(title, avail), a.styles.Chrome.Bold(true))
		if branch := a.mgr.WorkspaceBranch(ws); branch != "" && avail-tw > 4 {
			brMark := "⎇ "
			if a.ascii {
				brMark = "git:"
			}
			bx := x + tw + 2
			caret := " ▾"
			if a.ascii {
				caret = " v"
			}
			label := fitLabel(brMark+branch+caret, rx-bx)
			bw := a.put(bx, r.Y, rx-bx, label, a.styles.Chrome.Foreground(a.palette.Info).Bold(true))
			branchRect := core.Rect{X: bx, Y: r.Y, W: bw, H: 1}
			a.registerClick(branchRect, func() { a.openBranchDropdown(branchRect) })
		}
	}
}

// drawTopActions keeps the sidebar toggle and pane switches at the left edge.
// Pane buttons show three states: visible (accent), hidden but alive (•), absent (plain).
func (a *App) drawTopActions(r core.Rect, ws *core.Workspace, pendingReviews int, singleTab bool) int {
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

	hiddenMark := "•"
	if a.ascii {
		hiddenMark = "*"
	}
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
		switch a.mgr.PaneState(pane.kind) {
		case core.PaneVisible:
			style = a.styles.Raised.Foreground(a.palette.Accent).Bold(true)
		case core.PaneHidden:
			label += hiddenMark
			style = muted
		default:
			if pane.kind == core.PaneDiff && pendingReviews > 0 {
				style = style.Foreground(a.palette.Info)
			}
		}
		button(" "+label+" ", style, func() { a.togglePaneVisibility(pane.kind) })
	}

	a.put(x+1, r.Y, 1, a.glyphs().v, muted)
	x += 3
	cmdLabel := " Cmd "
	if compact {
		cmdLabel = " ^K "
	}
	button(cmdLabel, muted, a.openCommandPalette)
	if singleTab && ws != nil {
		tabLabel := " + Tab "
		if compact {
			tabLabel = " + "
		}
		button(tabLabel, muted, a.newWorkspaceTab)
	}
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

const tabLabelMax = 16

// drawWorkspaceTabs renders the tab strip; it is only shown when a workspace has 2+ tabs.
func (a *App) drawWorkspaceTabs(r core.Rect) {
	a.fill(r, a.styles.Chrome)
	workspaceID, tabs := a.mgr.WorkspaceTabs()
	if len(tabs) == 0 {
		return
	}
	newLabel := " + Tab "
	moreLabel := " Tabs "
	end := r.X + r.W - 1 - displayWidth(newLabel) - 1
	x := r.X + 1

	labelMax := make([]int, len(tabs))
	widths := make([]int, len(tabs))
	active := 0
	for i, tab := range tabs {
		labelMax[i] = tabLabelMax
		widths[i] = displayWidth(fitLabel(tab.Label(), tabLabelMax)) + 2 + 1 // pill + gap
		if tab.Active {
			active = i
			widths[i] += 2 // close button
		}
	}
	fits := func(lo, hi int) bool {
		sum := 0
		for i := lo; i <= hi; i++ {
			sum += widths[i]
		}
		limit := end - x
		if lo > 0 || hi < len(tabs)-1 {
			limit -= displayWidth(moreLabel) + 1
		}
		return sum <= limit
	}
	// Grow a window around the active tab, preferring tabs to its right.
	lo, hi := active, active
	if !fits(lo, hi) {
		// Squeeze the active tab's label so it and its close button stay reachable.
		room := end - x - displayWidth(moreLabel) - 1 - 2 - 2 - 1
		labelMax[active] = max(3, room)
		widths[active] = displayWidth(fitLabel(tabs[active].Label(), labelMax[active])) + 2 + 1 + 2
	}
	for grew := true; grew; {
		grew = false
		if hi+1 < len(tabs) && fits(lo, hi+1) {
			hi++
			grew = true
		}
		if lo > 0 && hi >= lo && fits(lo-1, hi) {
			lo--
			grew = true
		}
	}

	for i := lo; i <= hi; i++ {
		x += a.drawWorkspaceTab(x, r.Y, workspaceID, tabs[i], labelMax[i], len(tabs) > 1) + 1
	}
	if lo > 0 || hi < len(tabs)-1 {
		w := a.drawPill(x, r.Y, moreLabel, a.styles.Raised)
		a.registerClick(core.Rect{X: x, Y: r.Y, W: w, H: 1}, a.openWorkspaceTabsModal)
		x += w + 1
	}
	w := a.drawPill(x, r.Y, newLabel, a.styles.AccentPill)
	a.registerClick(core.Rect{X: x, Y: r.Y, W: w, H: 1}, a.newWorkspaceTab)
}

func (a *App) drawWorkspaceTab(x, y, workspaceID int, tab core.WorkspaceTabStatus, labelMax int, closable bool) int {
	st := a.styles.Chrome.Foreground(a.palette.Muted)
	if tab.Active {
		st = a.styles.Selection.Bold(true)
	}
	label := " " + fitLabel(tab.Label(), labelMax) + " "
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
			a.closeWorkspaceTab(workspaceID, tab.ID)
		})
		w += width
	}
	return w
}

// drawSidebar renders the left workspace list.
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
			mark := "┃"
			if a.ascii {
				mark = ">"
			}
			a.put(r.X, y, 1, mark, a.styles.Raised.Foreground(a.palette.Accent).Bold(true))
		}
		if focused && i == a.sidebarIdx {
			rowSt = a.styles.Selection
			a.fill(rowR, rowSt)
		}

		badge, badgeSt := a.workspaceBadge(st, rowSt)
		if st.TabCount > 1 {
			tabMark := "▤"
			if a.ascii {
				tabMark = "t"
			}
			badge = fmt.Sprintf("%d%s %s", st.TabCount, tabMark, badge)
		}
		bw := displayWidth(badge)
		if bw > 0 && r.W > bw+6 {
			a.put(r.X+r.W-bw-1, y, bw, badge, badgeSt)
		} else {
			bw = 0
		}

		label := fmt.Sprintf("%d %s", i+1, st.Title)
		avail := max(2, r.W-bw-4)
		a.put(r.X+2, y, avail, fitLabel(label, avail), rowSt)

		wsID := st.WorkspaceID
		slot := i + 1
		a.registerClick(rowR, func() {
			a.mgr.SwitchWorkspaceByID(wsID)
			a.sidebarIdx = slot - 1
			a.SyncFocusWithActivePane()
		})
		y++

		if st.IsWorktree && st.Branch != "" && y < maxY {
			sub := "⎇ " + strings.TrimPrefix(st.Branch, "dodo/")
			if a.ascii {
				sub = "wt:" + strings.TrimPrefix(st.Branch, "dodo/")
			}
			a.put(r.X+4, y, max(0, r.W-5), fitLabel(sub, max(0, r.W-5)), a.styles.Surface.Foreground(a.palette.Disabled))
			branchRowRect := core.Rect{X: r.X, Y: y, W: r.W, H: 1}
			a.registerClick(branchRowRect, func() {
				a.mgr.SwitchWorkspaceByID(wsID)
				a.sidebarIdx = slot - 1
				a.SyncFocusWithActivePane()
				a.openBranchDropdown(branchRowRect)
			})
			y++
		}
	}

	btnY := r.Y + r.H - 1
	btnR := core.Rect{X: r.X + 1, Y: btnY, W: max(0, r.W-2), H: 1}
	a.fill(btnR, a.styles.Raised)
	lbl := "+ New Workspace  Alt+N"
	if btnR.W-2 < displayWidth(lbl) {
		lbl = "+ New Workspace"
	}
	a.put(btnR.X+1, btnY, max(0, btnR.W-2), fitLabel(lbl, max(0, btnR.W-2)), a.styles.Raised.Foreground(a.palette.Accent))
	a.registerClick(btnR, a.openNewWorkspaceModal)
}

// workspaceBadge picks the single most important live status glyph for a workspace row.
func (a *App) workspaceBadge(st core.WorkspaceStatus, rowSt tcell.Style) (string, tcell.Style) {
	pick := func(uni, ascii string) string {
		if a.ascii {
			return ascii
		}
		return uni
	}
	switch {
	case st.PermCount > 0:
		return fmt.Sprintf("%s%d", pick("⚠", "!"), st.PermCount), rowSt.Foreground(a.palette.Warning).Bold(true)
	case st.RunningCount > 0:
		return spinnerGlyph(a.animFrame, a.ascii), rowSt.Foreground(a.palette.Accent).Bold(true)
	case st.HasError:
		return pick("✕", "x"), rowSt.Foreground(a.palette.Danger)
	case st.ReviewFiles > 0:
		return fmt.Sprintf("%s%d", pick("Δ", "D"), st.ReviewFiles), rowSt.Foreground(a.palette.Info)
	default:
		return pick("●", "."), rowSt.Foreground(a.palette.Success)
	}
}

// focusHints lists only the focused pane's local keys; globals live in the palette.
func (a *App) focusHints() string {
	switch a.focus {
	case FocusAgentInput:
		if ws := a.mgr.ActiveWorkspace(); ws != nil {
			if p := ws.ActivePane(); p != nil && p.Agent != nil && p.Agent.RunningNative() {
				return "Enter Steer · Ctrl+G Queue · Ctrl+C Cancel · Esc Browse"
			}
		}
		return "Enter Send · Alt+Enter Newline · Tab Mode · / Cmd · @ File"
	case FocusAgentLog:
		return "[ / ] Select · Space Toggle · j/k Scroll · G Latest · Esc Input"
	case FocusTerminal:
		return "PTY Live · Shift+PgUp Scroll · Alt+T Hide · ^Space Prefix"
	case FocusDiff:
		return "n/N Hunk · a/r Hunk · A/R File · v Split · o Open · Tab Files↔Diff"
	case FocusFiles:
		return "l/Enter Open · h/Esc Back · / Filter · v Select · @ Agent"
	case FocusConfig:
		return "j/k Move · Enter Select/Edit · / Filter · Esc Back"
	case FocusSidebar:
		return "j/k Select · Enter Switch · n New · r Rename · x Close · Esc Back"
	}
	return ""
}

// drawBottomBar renders focus, local hints (or toast / prefix prompt) and a fixed right block.
func (a *App) drawBottomBar() {
	r := a.bottomBarRect
	a.fill(r, a.styles.Chrome)
	if r.W < 16 {
		return
	}

	fw := a.drawPill(0, r.Y, " "+a.focus.Label()+" ", a.styles.AccentPill)
	x := fw + 1

	// Right block: tab position (when relevant) and the palette entry point.
	rx := r.X + r.W
	muted := a.styles.Chrome.Foreground(a.palette.Muted)
	rightPill := func(label string, st tcell.Style, onClick func()) {
		w := displayWidth(label)
		if rx-w < x+24 {
			return
		}
		rx -= w
		a.drawPill(rx, r.Y, label, st)
		if onClick != nil {
			a.registerClick(core.Rect{X: rx, Y: r.Y, W: w, H: 1}, onClick)
		}
	}
	rightPill(" ^K Commands ", muted, a.openCommandPalette)
	if _, tabs := a.mgr.WorkspaceTabs(); len(tabs) > 1 {
		for _, tab := range tabs {
			if tab.Active {
				rightPill(fmt.Sprintf(" Tab %d/%d ", tab.Index, len(tabs)), muted, a.openWorkspaceTabsModal)
			}
		}
	}
	avail := max(0, rx-x-1)

	if a.prefix == "ctrl+space" {
		msg := "Prefix: a Agent · t Term · d Diff · f Files · z Zoom · , . Tab · + New Tab · & Close Tab · c New Workspace · x Close · hjkl Nav · 1-9 Workspace"
		a.put(x, r.Y, avail, fitLabel(msg, avail), a.styles.Chrome.Foreground(a.palette.Warning).Bold(true))
		return
	}
	if a.toast != "" {
		a.put(x, r.Y, avail, fitLabel(a.toast, avail), a.styles.Chrome.Foreground(a.palette.Accent).Bold(true))
		return
	}
	a.put(x, r.Y, avail, fitLabel(a.focusHints(), avail), muted)
}
