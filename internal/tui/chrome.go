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
	if a.sidebarOpen && a.sidebarWidth > 0 && a.sidebarWidth < sidebarMinWidth {
		a.sidebarWidth = sidebarDefaultWidth
	}
	if !a.sidebarOpen && a.focus == FocusSidebar {
		a.SyncFocusWithActivePane()
	}
}

// drawTopBar renders the single-row top tab bar: sidebar toggle on the left,
// workspace tabs and compact "+" button as the primary content, and global
// status pills anchored on the right.
func (a *App) drawTopBar() {
	r := a.topBarRect
	a.fill(r, a.styles.Chrome)
	ws := a.mgr.ActiveWorkspace()
	stats := a.mgr.GlobalStats()

	x := r.X + 1
	muted := a.styles.Chrome.Foreground(a.palette.Muted)
	sidebarLabel := " ◧ "
	if a.ascii {
		sidebarLabel = " [|] "
	}
	sw := a.drawPill(x, r.Y, sidebarLabel, muted)
	a.registerClick(core.Rect{X: x, Y: r.Y, W: sw, H: 1}, a.toggleSidebar)
	x += sw + 1

	rx := r.X + r.W - 1
	statusMinX := x + min(24, max(12, (r.W-x)/2))

	// Status pills are anchored on the right and yield to the tab strip first.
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
	if stats.UnreadInbox > 0 {
		mark := "✉"
		if a.ascii {
			mark = "M"
		}
		pill(fmt.Sprintf(" %s %d ", mark, stats.UnreadInbox), a.styles.Chrome.Foreground(a.palette.Accent).Bold(true), a.openInboxModal)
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

	if tabsW := rx - x + 1; tabsW > 0 {
		a.drawWorkspaceTabs(core.Rect{X: x, Y: r.Y, W: tabsW, H: 1})
	}
}

// openTopActionsDropdown opens the unified top-bar actions dropdown containing
// pane toggles (Files, Diff, Term, Config), Command Palette (Cmd), and + Tab.
func (a *App) openTopActionsDropdown(anchor core.Rect, ws *core.Workspace, pendingReviews int) {
	hiddenMark := "•"
	diffMark := "Δ"
	if a.ascii {
		hiddenMark = "*"
		diffMark = "D"
	}
	paneItem := func(kind core.PaneKind, label, shortcut string) ModalItem {
		lbl := label
		badge := shortcut
		switch a.mgr.PaneState(kind) {
		case core.PaneVisible:
			lbl = "* " + lbl
			badge = "open"
		case core.PaneHidden:
			lbl += hiddenMark
			badge = "hidden"
		default:
			if kind == core.PaneDiff && pendingReviews > 0 {
				badge = fmt.Sprintf("%s%d", diffMark, pendingReviews)
			}
		}
		return ModalItem{
			Label:  lbl,
			Badge:  badge,
			Action: func() { a.togglePaneVisibility(kind) },
		}
	}
	items := []ModalItem{
		paneItem(core.PaneFiles, "Files", "Alt+F"),
		paneItem(core.PaneDiff, "Diff", "Alt+D"),
		paneItem(core.PaneTerminal, "Term", "Alt+T"),
		paneItem(core.PaneConfig, "Config", "/config"),
		{
			Label:  "Cmd",
			Badge:  "Ctrl+K",
			Action: a.openCommandPalette,
		},
	}
	if ws != nil {
		items = append(items, ModalItem{
			Label:  "+ Tab",
			Badge:  "Alt+Shift+N",
			Action: a.newWorkspaceTab,
		})
	}
	anchorCopy := anchor
	a.openModal(&Modal{
		Title:       "Menu",
		Hint:        "Enter / click runs action · Esc closes",
		Items:       items,
		Dropdown:    true,
		Anchor:      &anchorCopy,
		mouseSelect: true,
	})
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

// drawWorkspaceTabs renders the workspace tab strip and compact "+" button inside r.
func (a *App) drawWorkspaceTabs(r core.Rect) {
	if r.W <= 0 || r.H <= 0 {
		return
	}
	workspaceID, tabs := a.mgr.WorkspaceTabs()
	if len(tabs) == 0 {
		return
	}
	newLabel := " + "
	moreLabel := " Tabs "
	newW := displayWidth(newLabel)
	moreW := displayWidth(moreLabel)
	x := r.X
	end := r.X + r.W - newW
	if end <= x {
		if r.W >= newW {
			w := a.drawPill(x, r.Y, newLabel, a.styles.AccentPill)
			a.registerClick(core.Rect{X: x, Y: r.Y, W: w, H: 1}, a.newWorkspaceTab)
		}
		return
	}

	closable := len(tabs) > 1
	labelMax := make([]int, len(tabs))
	widths := make([]int, len(tabs))
	active := 0
	for i, tab := range tabs {
		labelMax[i] = tabLabelMax
		widths[i] = displayWidth(fitLabel(tab.Label(), tabLabelMax)) + 2 + 1 // pill + gap
		if tab.Active {
			active = i
			if closable {
				widths[i] += 2 // close button
			}
		}
	}
	fits := func(lo, hi int) bool {
		sum := 0
		for i := lo; i <= hi; i++ {
			sum += widths[i]
		}
		limit := end - x
		if lo > 0 || hi < len(tabs)-1 {
			limit -= moreW + 1
		}
		return sum <= limit
	}
	// Grow a window around the active tab, preferring tabs to its right.
	lo, hi := active, active
	if !fits(lo, hi) {
		// Squeeze the active tab's label so it and its close button stay reachable.
		overflowW := 0
		if lo > 0 || hi < len(tabs)-1 {
			overflowW = moreW + 1
		}
		closeW := 0
		if closable {
			closeW = 2
		}
		room := end - x - overflowW - 2 - closeW - 1
		labelMax[active] = max(2, room)
		widths[active] = displayWidth(fitLabel(tabs[active].Label(), labelMax[active])) + 2 + closeW + 1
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
		x += a.drawWorkspaceTab(x, r.Y, workspaceID, tabs[i], labelMax[i], closable) + 1
	}
	if (lo > 0 || hi < len(tabs)-1) && x+moreW <= r.X+r.W {
		w := a.drawPill(x, r.Y, moreLabel, a.styles.Raised)
		a.registerClick(core.Rect{X: x, Y: r.Y, W: w, H: 1}, a.openWorkspaceTabsModal)
		x += w + 1
	}
	if x+newW <= r.X+r.W {
		w := a.drawPill(x, r.Y, newLabel, a.styles.AccentPill)
		a.registerClick(core.Rect{X: x, Y: r.Y, W: w, H: 1}, a.newWorkspaceTab)
	}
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

type sidebarEntry struct {
	isTab     bool
	isLastTab bool
	wsSlot    int // 1-based workspace display index
	wsID      int
	tabID     int
	ws        core.WorkspaceStatus
	tab       core.WorkspaceTabStatus
}

func (a *App) sidebarEntries() []sidebarEntry {
	statuses := a.mgr.WorkspaceStatuses()
	entries := make([]sidebarEntry, 0, len(statuses)*2)
	for i, st := range statuses {
		entries = append(entries, sidebarEntry{
			wsSlot: i + 1,
			wsID:   st.WorkspaceID,
			ws:     st,
		})
		if len(st.Tabs) > 1 {
			for j, tab := range st.Tabs {
				entries = append(entries, sidebarEntry{
					isTab:     true,
					isLastTab: j == len(st.Tabs)-1,
					wsSlot:    i + 1,
					wsID:      st.WorkspaceID,
					tabID:     tab.ID,
					ws:        st,
					tab:       tab,
				})
			}
		}
	}
	return entries
}

// drawSidebar renders the left workspace and tab tree.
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

	entries := a.sidebarEntries()
	if a.sidebarIdx >= len(entries) {
		a.sidebarIdx = max(0, len(entries)-1)
	}

	y := r.Y + 2
	maxY := r.Y + r.H - 2
	availRows := max(1, maxY-y)

	// Estimate row heights so the selected entry stays scrolled into view.
	entryRows := func(e sidebarEntry) int {
		if !e.isTab && e.ws.IsWorktree && e.ws.Branch != "" {
			return 2
		}
		return 1
	}
	startIdx := 0
	if a.sidebarIdx > 0 {
		used := 0
		for i := a.sidebarIdx; i >= 0; i-- {
			h := entryRows(entries[i])
			if used+h > availRows && i < a.sidebarIdx {
				startIdx = i + 1
				break
			}
			used += h
		}
	}

	for idx := startIdx; idx < len(entries); idx++ {
		if y >= maxY {
			break
		}
		e := entries[idx]
		rowR := core.Rect{X: r.X, Y: y, W: r.W, H: 1}
		if !e.isTab {
			st := e.ws
			rowSt := a.styles.Surface.Foreground(a.palette.Muted)
			if st.Active {
				rowSt = a.styles.Raised.Foreground(a.palette.FG).Bold(true)
				a.fill(rowR, rowSt)
				if len(st.Tabs) <= 1 {
					mark := "┃"
					if a.ascii {
						mark = ">"
					}
					a.put(r.X, y, 1, mark, a.styles.Raised.Foreground(a.palette.Accent).Bold(true))
				}
			}
			if focused && idx == a.sidebarIdx {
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

			label := fmt.Sprintf("%d %s", e.wsSlot, st.Title)
			avail := max(2, r.W-bw-4)
			a.put(r.X+2, y, avail, fitLabel(label, avail), rowSt)

			wsID := e.wsID
			entryIdx := idx
			a.registerClick(rowR, func() {
				a.mgr.SwitchWorkspaceByID(wsID)
				a.sidebarIdx = entryIdx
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
					a.sidebarIdx = entryIdx
					a.SyncFocusWithActivePane()
					a.openBranchDropdown(branchRowRect)
				})
				y++
			}
			continue
		}

		// Child tab row under its workspace.
		isCurrentTab := e.ws.Active && e.tab.Active
		rowSt := a.styles.Surface.Foreground(a.palette.Muted)
		treeSt := a.styles.Surface.Foreground(a.palette.Disabled)
		if isCurrentTab {
			rowSt = a.styles.Raised.Foreground(a.palette.FG).Bold(true)
			treeSt = a.styles.Raised.Foreground(a.palette.Accent)
			a.fill(rowR, rowSt)
			mark := "┃"
			if a.ascii {
				mark = ">"
			}
			a.put(r.X, y, 1, mark, a.styles.Raised.Foreground(a.palette.Accent).Bold(true))
		} else if e.tab.Active {
			// Active tab of an inactive workspace: subtle distinction.
			rowSt = a.styles.Surface.Foreground(a.palette.FG)
		}
		if focused && idx == a.sidebarIdx {
			rowSt = a.styles.Selection.Bold(true)
			treeSt = a.styles.Selection.Foreground(a.palette.Accent)
			a.fill(rowR, rowSt)
		}

		branchGlyph := "├─ "
		if e.isLastTab {
			branchGlyph = "└─ "
		}
		if a.ascii {
			branchGlyph = "|- "
			if e.isLastTab {
				branchGlyph = `\- `
			}
		}
		prefixX := r.X + 2
		pw := a.put(prefixX, y, max(0, r.W-3), branchGlyph, treeSt)

		// Right-side status badge or clickable close glyph.
		rightW := 0
		tabBadge, tabBadgeSt := a.tabBadge(e.tab, rowSt)
		if tabBadge != "" && r.W > displayWidth(tabBadge)+pw+5 {
			bw := displayWidth(tabBadge)
			a.put(r.X+r.W-bw-1, y, bw, tabBadge, tabBadgeSt)
			rightW = bw + 1
		}
		wsID, tabID := e.wsID, e.tabID
		entryIdx := idx
		closeW := 0
		if r.W >= 14 {
			closeGlyph := "×"
			if a.ascii {
				closeGlyph = "x"
			}
			closeX := r.X + r.W - 2 - rightW
			if closeX > prefixX+pw+3 {
				closeSt := rowSt.Foreground(a.palette.Disabled)
				if isCurrentTab || (focused && idx == a.sidebarIdx) {
					closeSt = rowSt.Foreground(a.palette.Muted)
				}
				a.put(closeX, y, 1, closeGlyph, closeSt)
				closeW = 2
				a.registerClick(core.Rect{X: closeX, Y: y, W: 2, H: 1}, func() {
					a.closeWorkspaceTab(wsID, tabID)
				})
			}
		}

		labelX := prefixX + pw
		avail := max(1, r.X+r.W-1-rightW-closeW-labelX)
		a.put(labelX, y, avail, fitLabel(e.tab.Label(), avail), rowSt)

		clickW := max(1, r.W-closeW-rightW)
		a.registerClick(core.Rect{X: r.X, Y: y, W: clickW, H: 1}, func() {
			a.sidebarIdx = entryIdx
			a.switchWorkspaceTab(wsID, tabID)
		})
		y++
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

func (a *App) tabBadge(tab core.WorkspaceTabStatus, rowSt tcell.Style) (string, tcell.Style) {
	pick := func(uni, ascii string) string {
		if a.ascii {
			return ascii
		}
		return uni
	}
	switch {
	case tab.PermCount > 0:
		return fmt.Sprintf("%s%d", pick("⚠", "!"), tab.PermCount), rowSt.Foreground(a.palette.Warning).Bold(true)
	case tab.RunningCount > 0:
		return spinnerGlyph(a.animFrame, a.ascii), rowSt.Foreground(a.palette.Accent).Bold(true)
	case tab.HasError:
		return pick("✕", "x"), rowSt.Foreground(a.palette.Danger)
	default:
		return "", rowSt
	}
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
		return "[ / ] Select · Space Toggle · y/Y Copy · j/k Scroll · G Latest · Esc Input"
	case FocusTerminal:
		return "PTY Live · Shift+PgUp Scroll · Alt+T Hide · ^Space Prefix"
	case FocusDiff:
		return "n/N Hunk · a/r Hunk · A/R File · v Split · o Open · Tab Files↔Diff"
	case FocusFiles:
		if ws := a.mgr.ActiveWorkspace(); ws != nil {
			if p := ws.ActivePane(); p != nil {
				if fc := paneFilesCtrl(ws, p); fc != nil && isMarkdownFile(fc.Snapshot().RelPath) {
					return "m Preview/Raw · j/k Scroll · / Search · y Copy · @ Agent · Esc Back"
				}
			}
		}
		return "l/Enter Open · h/Esc Back · / Filter · v Select · @ Agent"
	case FocusConfig:
		return "j/k Move · Enter Select/Edit · / Filter · Esc Back"
	case FocusSidebar:
		return "j/k Select · Enter Switch · t Tab · n New · r Rename · x Close · Esc Back"
	}
	return ""
}

// drawBottomBar renders Menu, focus, local hints (or toast / prefix prompt),
// and the right-anchored workspace identity (brand, title, branch) & palette controls.
func (a *App) drawBottomBar() {
	r := a.bottomBarRect
	a.fill(r, a.styles.Chrome)
	if r.W < 16 {
		return
	}

	ws := a.mgr.ActiveWorkspace()
	stats := a.mgr.GlobalStats()
	muted := a.styles.Chrome.Foreground(a.palette.Muted)

	// Left block: unified Menu button and active focus pill.
	menuLabel := " Menu ▾ "
	if a.ascii {
		menuLabel = " Menu v "
	}
	if r.W < 42 {
		menuLabel = " ☰ "
		if a.ascii {
			menuLabel = " = "
		}
	}
	x := r.X
	mw := a.drawPill(x, r.Y, menuLabel, muted)
	menuRect := core.Rect{X: x, Y: r.Y, W: mw, H: 1}
	a.registerClick(menuRect, func() {
		a.openTopActionsDropdown(menuRect, ws, stats.PendingReviews)
	})
	x += mw

	fw := a.drawPill(x, r.Y, " "+a.focus.Label()+" ", a.styles.AccentPill)
	x += fw + 1

	// Right block: commands, tab position, branch switcher, workspace title, and brand.
	rx := r.X + r.W
	minMiddle := 16
	if a.prefix == "ctrl+space" || a.toast != "" {
		minMiddle = 24
	}
	rightPill := func(label string, st tcell.Style, onClick func()) {
		w := displayWidth(label)
		if w <= 0 || rx-w < x+minMiddle {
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
	if ws != nil {
		if branch := a.mgr.WorkspaceBranch(ws); branch != "" {
			brMark := "⎇ "
			caret := " ▾"
			if a.ascii {
				brMark = "git:"
				caret = " v"
			}
			maxBrW := min(28, rx-x-minMiddle-2)
			brFixedW := displayWidth(brMark) + displayWidth(caret)
			if maxBrW >= brFixedW+2 {
				brLabel := " " + brMark + fitLabel(branch, maxBrW-brFixedW) + caret + " "
				bw := displayWidth(brLabel)
				if rx-bw >= x+minMiddle {
					rx -= bw
					a.drawPill(rx, r.Y, brLabel, a.styles.Chrome.Foreground(a.palette.Info).Bold(true))
					branchRect := core.Rect{X: rx, Y: r.Y, W: bw, H: 1}
					a.registerClick(branchRect, func() { a.openBranchDropdown(branchRect) })
				}
			}
		}
		if title := ws.DisplayTitle(); title != "" {
			maxTitleW := min(24, rx-x-minMiddle-2)
			if maxTitleW >= 4 {
				tLabel := " " + fitLabel(title, maxTitleW) + " "
				tw := displayWidth(tLabel)
				if rx-tw >= x+minMiddle {
					rx -= tw
					a.drawPill(rx, r.Y, tLabel, a.styles.Chrome.Bold(true))
				}
			}
		}
	}
	brand := "◆ dodo"
	sep := "·"
	if a.ascii {
		brand = "* dodo"
		sep = "|"
	}
	brandWithSep := " " + brand + " " + sep
	if ws == nil {
		brandWithSep = " " + brand + " "
	}
	if bw := displayWidth(brandWithSep); rx-bw >= x+minMiddle {
		rx -= bw
		bpw := a.put(rx, r.Y, bw, " "+brand+" ", a.styles.Chrome.Foreground(a.palette.Accent).Bold(true))
		if ws != nil {
			a.put(rx+bpw, r.Y, 1, sep, a.styles.Chrome.Foreground(a.palette.Disabled))
		}
	} else if sbw := displayWidth(" dodo "); rx-sbw >= x+minMiddle {
		rx -= sbw
		a.put(rx, r.Y, sbw, " dodo ", a.styles.Chrome.Foreground(a.palette.Accent).Bold(true))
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
