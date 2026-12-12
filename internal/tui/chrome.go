package tui

import (
	"fmt"
	"strings"

	"dodo/internal/core"
)

// drawTopBar renders the single-row uncluttered workbench header:
// Left:  ◆ dodo · active workspace & git branch
// Right: live telemetry pills (active agents, pending perms, review files) + [⌘ ^K]
func (a *App) drawTopBar() {
	r := a.topBarRect
	a.fill(r, a.styles.Chrome)
	if r.W < 20 {
		return
	}

	// Right-aligned status pills
	rx := r.W - 1
	stats := a.mgr.GlobalStats()

	// Command Palette button
	cmdLbl := " ^K Cmd "
	if !a.ascii && r.W >= 80 {
		cmdLbl = " ⌘ ^K "
	}
	cw := displayWidth(cmdLbl)
	if rx-cw > 24 {
		rx -= cw
		a.drawPill(rx, 0, cmdLbl, a.styles.Chrome.Foreground(a.palette.Muted))
		a.registerClick(core.Rect{X: rx, Y: 0, W: cw, H: 1}, func() { a.openCommandPalette() })
		rx--
	}

	// Companion quick-switcher pills: [T] [D] [F]
	ws := a.mgr.ActiveWorkspace()
	for _, spec := range []struct {
		kind  core.PaneKind
		label string
	}{
		{core.PaneFiles, " F:Files "},
		{core.PaneDiff, " D:Diff "},
		{core.PaneTerminal, " T:Term "},
	} {
		lbl := spec.label
		if spec.kind == core.PaneDiff && stats.PendingReviews > 0 {
			lbl = fmt.Sprintf(" Δ%d ", stats.PendingReviews)
		}
		w := displayWidth(lbl)
		if rx-w <= 30 {
			continue
		}
		rx -= w
		st := a.styles.Chrome.Foreground(a.palette.Muted)
		if ws != nil && ws.FindPaneByKind(spec.kind) != nil {
			st = a.styles.Raised.Foreground(a.palette.Accent).Bold(true)
		} else if spec.kind == core.PaneDiff && stats.PendingReviews > 0 {
			st = a.styles.Raised.Foreground(a.palette.Info).Bold(true)
		}
		a.drawPill(rx, 0, lbl, st)
		k := spec.kind
		a.registerClick(core.Rect{X: rx, Y: 0, W: w, H: 1}, func() {
			a.mgr.ToggleKindPresence(k)
			a.SyncFocusWithActivePane()
		})
		rx--
	}

	// Pending Permissions alert pill (highest visual priority)
	if stats.PendingPermissions > 0 {
		pLbl := fmt.Sprintf(" ⚠ %d perm ", stats.PendingPermissions)
		if a.ascii {
			pLbl = fmt.Sprintf(" ! %d perm ", stats.PendingPermissions)
		}
		pw := displayWidth(pLbl)
		if rx-pw > 24 {
			rx -= pw
			a.drawPill(rx, 0, pLbl, a.styles.WarningPill)
			a.registerClick(core.Rect{X: rx, Y: 0, W: pw, H: 1}, func() { a.jumpToPermission() })
			rx--
		}
	}

	// Running Agents spinner pill
	if stats.RunningAgents > 0 {
		runLbl := fmt.Sprintf(" %s %d active ", spinnerGlyph(a.animFrame, a.ascii), stats.RunningAgents)
		rw := displayWidth(runLbl)
		if rx-rw > 24 {
			rx -= rw
			a.drawPill(rx, 0, runLbl, a.styles.Chrome.Foreground(a.palette.Accent).Bold(true))
			rx--
		}
	}

	// Left-aligned Brand + Active Workspace + Branch
	x := 1
	brand := "◆ dodo"
	if a.ascii {
		brand = "* dodo"
	}
	bw := a.put(x, 0, rx-x, brand, a.styles.Chrome.Foreground(a.palette.Accent).Bold(true))
	x += bw + 1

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
	case FocusAgentLog:
		hints = "j/k Scroll · Space Collapse · Esc Input · Alt+T Term · Alt+D Diff · Alt+F Files · ^K Palette"
	case FocusTerminal:
		hints = "PTY Live · Shift+PgUp Scroll · Alt+A Agent · Alt+D Diff · Alt+F Files · Alt+Z Zoom · ^Space Prefix"
	case FocusDiff:
		hints = "Tab Files/Diff · n/N Hunk · a/r Accept/Reject Hunk · A/R File · v Side-by-Side · o Open File · Alt+A Agent"
	case FocusFiles:
		hints = "Tab Tree/Code · / Filter · v Select Lines · @ Send to Agent · ^P Quick Open · Alt+A Agent"
	case FocusSidebar:
		hints = "j/k Select · Enter Switch · n New Task · x Close · Esc Back · ^B Hide Rail"
	}
	a.put(x, r.Y, max(0, r.W-x-1), fitLabel(hints, max(0, r.W-x-1)), a.styles.Chrome.Foreground(a.palette.Muted))
}
