package ui

import (
	"fmt"
	"strings"
	"time"

	"dodo/internal/config"
	"dodo/internal/text"
	"dodo/internal/workspace"
	"github.com/gdamore/tcell/v3"
)

// drawTopWorkspaceBar renders Dodo's single-row minimalist top bar:
// Left: brand mark + clickable Workspace Tabs (with live status & worktree branch) + [+]
// Right: live concurrent telemetry pills (running agents, pending perms, review diff, SSH, Drawer, F1)
func (a *App) drawTopWorkspaceBar(w int) {
	mm := a.ensureMux()
	r := rect{0, 0, w, 1}
	mm.TopBarRect = r
	mm.NewTabBtnR = rect{}
	mm.PermBadgeR = rect{}
	mm.ReviewBadgeR = rect{}
	mm.PaletteBtnR = rect{}
	mm.DrawerBtnR = rect{}
	mm.RemoteBadgeR = rect{}
	mm.PortsBadgeR = rect{}

	a.fill(r, a.chrome)
	if w < 16 {
		return
	}
	ascii := a.effectiveActivityIcons() == "ascii"

	// --- Right-aligned status pills (laid out right-to-left) ---
	rx := w - 1

	// 0. Compact Help (?) and Settings (⚙) pills
	helpLbl := " ? "
	hw := text.Width(helpLbl, 4)
	if rx-hw > 20 {
		rx -= hw
		st := a.chrome.Foreground(a.colors.muted)
		if a.hoverCommand == "app.help" {
			st = a.base.Background(a.colors.hover).Foreground(a.base.GetForeground())
		}
		a.drawPill(rx, 0, helpLbl, st)
		a.registerButton(button{rect: rect{rx, 0, hw, 1}, Command: "app.help", Hint: "Help: keyboard shortcuts"})
		rx--
	}
	setLbl := " ⚙ "
	if ascii {
		setLbl = " * "
	}
	sw := text.Width(setLbl, 4)
	if rx-sw > 20 {
		rx -= sw
		st := a.chrome.Foreground(a.colors.muted)
		if a.settingsTabActive() || a.hoverCommand == "app.settings" {
			st = a.base.Background(a.colors.hover).Foreground(a.accent.GetForeground())
		}
		a.drawPill(rx, 0, setLbl, st)
		a.registerButton(button{rect: rect{rx, 0, sw, 1}, Command: "app.settings", Hint: "Settings: theme, icons, keybindings"})
		rx--
	}

	// 1. Command Palette pill
	palLbl := " ⌘ F1 "
	if ascii || w < 80 {
		palLbl = " F1 "
	}
	palW := text.Width(palLbl, 4)
	if rx-palW > 20 {
		rx -= palW
		st := a.chrome.Foreground(a.colors.muted)
		if a.hoverCommand == "app.commands" {
			st = a.base.Background(a.colors.hover).Foreground(a.base.GetForeground())
		}
		a.drawPill(rx, 0, palLbl, st)
		mm.PaletteBtnR = rect{rx, 0, palW, 1}
		a.registerButton(button{rect: mm.PaletteBtnR, Command: "app.commands", Hint: "Command Palette (F1)"})
		rx--
	}

	// 2. Drawer toggle pill
	drawerLbl := " ☰ "
	if ascii {
		drawerLbl = " = "
	}
	dw := text.Width(drawerLbl, 4)
	if rx-dw > 20 {
		rx -= dw
		st := a.chrome.Foreground(a.colors.muted)
		if a.sidebar {
			st = a.base.Background(a.colors.selection).Foreground(a.accent.GetForeground()).Bold(true)
		}
		a.drawPill(rx, 0, drawerLbl, st)
		mm.DrawerBtnR = rect{rx, 0, dw, 1}
		a.registerButton(button{rect: mm.DrawerBtnR, Command: "view.sidebar", Hint: "Toggle Drawer Sidebar (Alt+B / Ctrl+B)"})
		rx--
	}

	// 3. Pending Review badge (only when pending files > 0 and autoSwitchReview != off)
	if sum := a.reviewSummary(); sum.PendingFiles > 0 && (a.ade == nil || a.ade.autoSwitchReview != config.ADEAutoSwitchReviewOff) {
		revLbl := fmt.Sprintf(" Δ %d ", sum.PendingFiles)
		if ascii {
			revLbl = fmt.Sprintf(" Diff:%d ", sum.PendingFiles)
		}
		rw := text.Width(revLbl, 4)
		if rx-rw > 24 {
			rx -= rw
			st := a.chrome.Background(a.colors.raised).Foreground(a.colors.info).Bold(true)
			a.drawPill(rx, 0, revLbl, st)
			mm.ReviewBadgeR = rect{rx, 0, rw, 1}
			a.registerButton(button{rect: mm.ReviewBadgeR, Command: "review.open", Hint: "Open Agent Diff Review (Alt+Shift+R)"})
			rx--
		}
	}

	// 4. Global Pending Permission alert (highest visual priority)
	if perms := a.acpPendingPermissionCount(); perms > 0 {
		pLbl := fmt.Sprintf(" ⚠ %d perm ", perms)
		if ascii {
			pLbl = fmt.Sprintf(" ! %d perm ", perms)
		}
		pw := text.Width(pLbl, 4)
		if rx-pw > 24 {
			rx -= pw
			st := a.base.Background(a.colors.warning).Foreground(a.colors.onAccent).Bold(true)
			a.drawPill(rx, 0, pLbl, st)
			mm.PermBadgeR = rect{rx, 0, pw, 1}
			a.registerButton(button{rect: mm.PermBadgeR, Command: "acp.permission", Hint: "Open pending permission approvals (Ctrl+K P)"})
			rx--
		}
	}

	// 5. Running Agents live counter
	if running := a.acpRunningLaneCount(); running > 0 {
		frame := 0
		if al := a.activeADELane(); al != nil && al.ACP != nil {
			frame = al.ACP.animFrame
		}
		runLbl := fmt.Sprintf(" %s %d active ", acpSpinnerGlyph(frame, ascii), running)
		rw := text.Width(runLbl, 4)
		if rx-rw > 28 {
			rx -= rw
			st := a.chrome.Foreground(a.accent.GetForeground()).Bold(true)
			a.drawPill(rx, 0, runLbl, st)
			rx--
		}
	}

	// 6. Remote-SSH badge (only when remote or connecting)
	if wsBackend := a.workspace(); wsBackend != nil {
		t := wsBackend.Target()
		if t.IsRemote || (a.remote != nil && a.remote.connecting) {
			sshLbl := " SSH "
			sshSt := a.base.Background(a.accent.GetForeground()).Foreground(a.colors.onAccent).Bold(true)
			if t.IsRemote {
				sshLbl = fitLabel(" SSH:"+t.Authority()+" ", 20)
				switch wsBackend.ConnState() {
				case workspace.StateReconnecting:
					sshSt = a.base.Background(a.colors.warning).Foreground(a.colors.onAccent).Bold(true)
				case workspace.StateDisconnected:
					sshSt = a.base.Background(a.colors.danger).Foreground(a.colors.onAccent).Bold(true)
				}
			} else {
				sshLbl = fitLabel(" SSH:"+a.remote.connectHost+"… ", 18)
				sshSt = a.base.Background(a.colors.warning).Foreground(a.colors.onAccent).Bold(true)
			}
			sw := text.Width(sshLbl, 4)
			if rx-sw > 28 {
				rx -= sw
				a.drawPill(rx, 0, sshLbl, sshSt)
				mm.RemoteBadgeR = rect{rx, 0, sw, 1}
				a.registerButton(button{rect: mm.RemoteBadgeR, Command: "remote.menu", Hint: "Remote-SSH actions"})
				rx--
			}
		}
	}

	// 6b. Forwarded Remote-SSH Ports badge (clickable -> remote.ports)
	if ports := a.activeForwardedPortCount(); ports > 0 {
		pLbl := fmt.Sprintf(" ⇄ %d ", ports)
		if ascii {
			pLbl = fmt.Sprintf(" P:%d ", ports)
		}
		pw := text.Width(pLbl, 4)
		if rx-pw > 24 {
			rx -= pw
			pSt := a.chrome.Background(a.colors.raised).Foreground(a.colors.success).Bold(true)
			a.drawPill(rx, 0, pLbl, pSt)
			mm.PortsBadgeR = rect{rx, 0, pw, 1}
			a.registerButton(button{rect: mm.PortsBadgeR, Command: "remote.ports", Hint: "Manage forwarded Remote-SSH ports"})
			rx--
		}
	}

	// --- Left-aligned Brand + Workspace Capsule Tabs + [+] ---
	x := 1
	brand := "◆ dodo"
	if ascii {
		brand = "* dodo"
	}
	if w < 64 {
		brand = "◆"
		if ascii {
			brand = "*"
		}
	}
	bw := text.Width(brand, 4)
	a.put(x, 0, bw, brand, a.accent.Background(a.chrome.GetBackground()).Bold(true))
	x += bw + 1

	sep := "·"
	if ascii {
		sep = "|"
	}
	a.put(x, 0, 1, sep, a.chrome.Foreground(a.colors.disabled))
	x += 2

	newBtnReserve := 4
	tabsLimit := max(x, rx-newBtnReserve)
	showTabClose := len(mm.Workspaces) > 1

	maxTabW := 26
	if len(mm.Workspaces) > 1 && tabsLimit > x {
		avail := tabsLimit - x
		if len(mm.Workspaces)*18 > avail {
			maxTabW = max(8, avail/len(mm.Workspaces)-1)
		}
	}

	for i, ws := range mm.Workspaces {
		if ws == nil {
			continue
		}
		ws.TabRect = rect{}
		ws.CloseRect = rect{}
		isActive := ws.ID == mm.ActiveWSID
		title := ws.displayTitle(a.root)
		prefix := fmt.Sprintf("%d ", i+1)
		if ws.Isolation == adeLaneWorktree {
			if ascii {
				prefix += "wt:"
			} else {
				prefix += "⎇ "
			}
		}
		stGlyph, stKind := a.workspaceAggregateStatus(ws, ascii)
		suffix := ""
		if stGlyph != "" {
			suffix = " " + stGlyph
		}
		paneBadge := ""
		if n := len(ws.leaves()); n > 1 && maxTabW >= 14 {
			paneBadge = fmt.Sprintf("·%d", n)
		}

		extra := 2 // leading bar/pad + trailing pad
		if showTabClose && maxTabW >= 10 {
			extra += 2
		}
		rawLabel := prefix + title + paneBadge
		availLabel := max(2, maxTabW-extra-text.Width(suffix, 4))
		fitted := fitLabel(rawLabel, availLabel)
		tw := min(maxTabW, text.Width(fitted, 4)+text.Width(suffix, 4)+extra)
		if x+tw > tabsLimit {
			rem := tabsLimit - x
			if rem < 7 {
				break
			}
			tw = rem
		}

		tabStyle := a.chrome.Foreground(a.colors.muted)
		if isActive {
			tabStyle = a.base.Background(a.colors.raised).Foreground(a.base.GetForeground()).Bold(true)
		}
		a.fill(rect{x, 0, tw, 1}, tabStyle)
		if isActive {
			railGlyph := "┃"
			if ascii {
				railGlyph = ">"
			}
			a.put(x, 0, 1, railGlyph, a.accent.Background(a.colors.raised).Bold(true))
		}
		cx := x + 1
		lw := max(0, tw-2)
		if showTabClose && tw >= 10 {
			lw = max(0, lw-2)
		}
		if stGlyph != "" {
			sw := text.Width(stGlyph, 4) + 1
			textW := max(0, lw-sw)
			a.put(cx, 0, textW, fitLabel(rawLabel, textW), tabStyle)
			cx += min(textW, text.Width(fitLabel(rawLabel, textW), 4)) + 1
			gColor := a.colors.muted
			switch stKind {
			case "warning":
				gColor = a.colors.warning
			case "accent":
				gColor = a.accent.GetForeground()
			case "danger":
				gColor = a.colors.danger
			case "info":
				gColor = a.colors.info
			}
			if cx < x+tw-1 {
				a.put(cx, 0, min(sw, x+tw-1-cx), stGlyph, tabStyle.Foreground(gColor).Bold(true))
			}
		} else {
			a.put(cx, 0, lw, fitLabel(rawLabel, lw), tabStyle)
		}
		if showTabClose && tw >= 10 {
			xg := "×"
			if ascii {
				xg = "x"
			}
			a.put(x+tw-2, 0, 1, xg, tabStyle.Foreground(a.colors.muted))
			ws.CloseRect = rect{x + tw - 2, 0, 2, 1}
		}
		ws.TabRect = rect{x, 0, tw, 1}
		x += tw + 1
	}

	// Trailing [+] button to add a new Workspace Tab
	if x+3 <= rx {
		plusLbl := " + "
		st := a.chrome.Foreground(a.colors.muted)
		if a.hoverCommand == "mux.newWorkspace" {
			st = a.base.Background(a.colors.hover).Foreground(a.accent.GetForeground()).Bold(true)
		}
		a.drawPill(x, 0, plusLbl, st)
		mm.NewTabBtnR = rect{x, 0, 3, 1}
		a.registerButton(button{rect: mm.NewTabBtnR, Command: "mux.newWorkspace", Hint: "New Workspace Tab (Alt+T · Alt+Shift+W for Worktree)"})
	}
}

// drawBottomStatusBar renders the unified single-row bottom bar (mode badge,
// active branch, transient message/hover, and concise contextual key hints).
func (a *App) drawBottomStatusBar(w, y int) {
	mm := a.ensureMux()
	r := rect{0, y, w, 1}
	mm.BottomBarRect = r
	a.fill(r, a.chrome)
	if w < 16 {
		return
	}
	ascii := a.effectiveActivityIcons() == "ascii"
	ws := mm.activeWorkspace()

	// 1. Mode / Focus pill
	modeLabel, modeStyle := a.bottomModeBadge(ws)
	x := 0
	mw := a.drawPill(x, y, modeLabel, modeStyle)
	if a.copyMode {
		a.registerButton(button{rect: rect{x, y, mw, 1}, Command: "view.copyMode", Hint: "Copy Mode active · click or " + a.copyModeToggleHint() + " / Esc to exit"})
	}
	x += mw + 1

	// 1b. Copy Sheet clickable pill when Copy Mode is active
	if a.copyMode {
		shLbl := " SHEET "
		sw := a.drawPill(x, y, shLbl, a.chrome.Foreground(a.accent.GetForeground()).Bold(true))
		a.registerButton(button{rect: rect{x, y, sw, 1}, Command: "view.copySheet", Hint: "Open Native Copy Sheet (" + a.copySheetToggleHint() + " or n)"})
		x += sw + 1
	}

	// 1c. Read-Only / Preview clickable trust badge (even on narrow terminals)
	if a.readOnly {
		roLbl := "READ-ONLY"
		roW := text.Width(roLbl, 4)
		if x+roW < w-1 {
			a.put(x, y, roW, roLbl, a.chrome.Foreground(a.colors.warning).Bold(true))
			a.registerButton(button{rect: rect{x, y, roW, 1}, Command: "workspace.trust", Hint: "Read-Only workspace · click to trust and enable editing"})
			x += roW + 2
		}
	} else if !a.comparing() && a.isActivePreview() {
		roLbl := "READ-ONLY"
		roW := text.Width(roLbl, 4)
		if x+roW < w-1 {
			a.put(x, y, roW, roLbl, a.chrome.Foreground(a.colors.warning).Bold(true))
			a.registerButton(button{rect: rect{x, y, roW, 1}, Command: "file.editPreview", Hint: "Read-only preview · click to edit"})
			x += roW + 2
		}
	}

	// 1d. Mouse Capture Off indicator
	if !a.cfg.MouseCapture {
		mcLbl := "MOUSE OFF"
		mcW := text.Width(mcLbl, 4)
		if x+mcW < w-1 {
			a.put(x, y, mcW, mcLbl, a.chrome.Foreground(a.colors.warning).Bold(true))
			x += mcW + 2
		}
	}

	// 1e. LSP Diagnostic badges (Errors / Warnings — clickable to open Problems)
	if errs, warns := a.diagnosticCounts(); errs > 0 || warns > 0 {
		diagStart := x
		errGlyph, warnGlyph := "✕ ", "⚠ "
		if ascii {
			errGlyph, warnGlyph = "E:", "W:"
		}
		if errs > 0 {
			el := fmt.Sprintf("%s%d", errGlyph, errs)
			ew := text.Width(el, 4)
			if x+ew < w-2 {
				a.put(x, y, ew, el, a.chrome.Foreground(a.colors.danger).Bold(true))
				x += ew + 1
			}
		}
		if warns > 0 {
			wl := fmt.Sprintf("%s%d", warnGlyph, warns)
			ww := text.Width(wl, 4)
			if x+ww < w-2 {
				a.put(x, y, ww, wl, a.chrome.Foreground(a.colors.warning).Bold(true))
				x += ww + 1
			}
		}
		if x > diagStart {
			a.registerButton(button{rect: rect{diagStart, y, x - diagStart, 1}, Command: "view.problems", Hint: "Show Problems / Diagnostics"})
		}
		x++
	}

	// 1f. Collapsed panes indicator on narrow terminals
	if a.collapsedPaneCount > 0 {
		visN := len(a.visiblePanes())
		pLbl := fmt.Sprintf("%d/%d PANES", visN, visN+a.collapsedPaneCount)
		pw := text.Width(pLbl, 4)
		if x+pw < w-2 {
			a.put(x, y, pw, pLbl, a.chrome.Foreground(a.colors.warning).Bold(true))
			x += pw + 2
		}
	}

	// 1g. Active LSP progress indicator
	if prog := a.lspProgressLabel(); prog != "" && x+8 < w-2 {
		pText := fitLabel(prog, min(32, max(8, w-x-10)))
		pw := text.Width(pText, 4)
		a.put(x, y, pw, pText, a.chrome.Foreground(a.colors.info))
		x += pw + 2
	}

	// 2. Prefix key indicator (Ctrl+Space / Ctrl+K)
	if a.prefix != "" {
		pLbl := " " + a.prefix + " … "
		pw := a.drawPill(x, y, pLbl, a.base.Background(a.colors.warning).Foreground(a.colors.onAccent).Bold(true))
		x += pw + 1
	}

	// 3. Branch + active pane ID (%N) of active workspace
	branch := a.git.Branch
	if ws != nil && ws.Isolation == adeLaneWorktree && strings.TrimSpace(ws.Branch) != "" {
		branch = ws.Branch
	}
	if branch != "" && w >= 48 {
		bPrefix := "⎇ "
		if ascii {
			bPrefix = "git:"
		}
		bText := fitLabel(bPrefix+branch, min(24, w/4))
		bw := text.Width(bText, 4)
		a.put(x, y, bw, bText, a.chrome.Foreground(a.colors.muted))
		x += bw + 1
	}
	if ws != nil && ws.ActivePaneID > 0 && w >= 56 {
		pTag := fmt.Sprintf("· %%%d", ws.ActivePaneID)
		pw := text.Width(pTag, 4)
		if x+pw < w-4 {
			a.put(x, y, pw, pTag, a.chrome.Foreground(a.colors.disabled))
			x += pw + 2
		}
	} else {
		x++
	}

	// 4. Right side: concise contextual hints (or code position + diagnostics)
	rightText := a.bottomContextualHint(w)
	rightStyle := a.chrome.Foreground(a.colors.muted)
	if a.message != "" && time.Now().Before(a.messageUntil) {
		rightText = a.message
		rightStyle = a.chrome.Foreground(a.accent.GetForeground()).Bold(true)
	} else if a.hoverHint != "" {
		rightText = a.hoverHint
		rightStyle = a.chrome.Foreground(a.base.GetForeground())
	}

	avail := max(0, w-x-1)
	if avail > 4 && rightText != "" {
		fitted := fitLabel(rightText, avail)
		rw := text.Width(fitted, 4)
		rx := max(x, w-rw-1)
		a.put(rx, y, rw, fitted, rightStyle)
	}
}

func (a *App) bottomModeBadge(ws *muxWorkspace) (string, tcell.Style) {
	if a.copyMode {
		return " COPY MODE ", a.base.Background(a.colors.info).Foreground(a.colors.onAccent).Bold(true)
	}
	if ws != nil && ws.ZoomedPaneID != 0 {
		return " ZOOM ", a.base.Background(a.colors.warning).Foreground(a.colors.onAccent).Bold(true)
	}
	if a.zen {
		return " ZEN ", a.base.Background(a.colors.folder).Foreground(a.colors.onAccent).Bold(true)
	}
	switch a.focus {
	case "acpInput":
		return " AGENT ", a.base.Background(a.accent.GetForeground()).Foreground(a.colors.onAccent).Bold(true)
	case "acp":
		return " STREAM ", a.base.Background(a.colors.raised).Foreground(a.accent.GetForeground()).Bold(true)
	case "terminal":
		switch {
		case a.activeTerminalSelectMode() && a.activeTerminalShortcutsDisabled():
			return " TERMINAL (SELECT · KEYS OFF) ", a.base.Background(a.colors.warning).Foreground(a.colors.onAccent).Bold(true)
		case a.activeTerminalSelectMode():
			return " TERMINAL (SELECT) ", a.base.Background(a.colors.info).Foreground(a.colors.onAccent).Bold(true)
		case a.activeTerminalShortcutsDisabled():
			return " TERMINAL (KEYS OFF) ", a.base.Background(a.colors.warning).Foreground(a.colors.onAccent).Bold(true)
		default:
			return " TERM ", a.base.Background(a.colors.success).Foreground(a.colors.onAccent).Bold(true)
		}
	case "editor":
		if !a.comparing() && a.isActivePreview() {
			return " PREVIEW ", a.base.Background(a.colors.info).Foreground(a.colors.onAccent).Bold(true)
		}
		return " CODE ", a.base.Background(a.colors.info).Foreground(a.colors.onAccent).Bold(true)
	case "diff":
		return " DIFF ", a.base.Background(a.colors.info).Foreground(a.colors.onAccent).Bold(true)
	case "agentReview":
		return " REVIEW ", a.base.Background(a.colors.warning).Foreground(a.colors.onAccent).Bold(true)
	case "agentReviewEdit":
		return " REV·EDIT ", a.base.Background(a.colors.warning).Foreground(a.colors.onAccent).Bold(true)
	case "adeOverview":
		return " CONTROL ", a.base.Background(a.colors.folder).Foreground(a.colors.onAccent).Bold(true)
	case "settings", "settingsSearch":
		return " SETTINGS ", a.base.Background(a.colors.raised).Foreground(a.accent.GetForeground()).Bold(true)
	default:
		if sidebarFocus(a.focus) {
			return " DRAWER ", a.base.Background(a.colors.raised).Foreground(a.accent.GetForeground()).Bold(true)
		}
		return " DODO ", a.base.Background(a.accent.GetForeground()).Foreground(a.colors.onAccent).Bold(true)
	}
}

func (a *App) bottomContextualHint(w int) string {
	if a.copyMode {
		return "Drag/Select to copy · Enter/Ctrl+C copy · Esc exit"
	}
	if w < 85 {
		return "Alt+hjkl Nav · Alt+d/s Split · Alt+z Zoom · F1 Cmds"
	}
	switch a.focus {
	case "acpInput":
		return "Enter Send · Alt+hjkl Nav · Alt+d/s Split · Alt+Shift+T/R/E Term/Rev/Code · Alt+z Zoom · Alt+t Tab · F1 Cmds"
	case "acp":
		return "↑↓ Scroll · Tab Cards · Enter Fold/Jump · t Thoughts · i Input · Alt+hjkl Nav · Alt+z Zoom"
	case "terminal":
		return "Alt+hjkl Nav · Alt+d/s Split · Alt+z Zoom · Shift+PgUp Scroll · Ctrl+Shift+C/V Copy/Paste"
	case "agentReview":
		return "n/p Hunk · ]/[ File · y Accept · r Reject · i Edit · v Split · Alt+hjkl Nav · Alt+z Zoom"
	case "agentReviewEdit":
		return "In-place edit · Ctrl+S Save · Ctrl+Z Undo · Esc Back to Review"
	case "editor":
		if !a.comparing() && a.isActivePreview() && !a.readOnly {
			return "Read-only preview · click file or tab again to edit · Ctrl+C Copy · Ctrl+F Find"
		}
		pos := ""
		if v := a.view(); v != nil && v.Doc != nil {
			row, col := v.Doc.Buffer.Position(v.Head())
			pos = positionLabel(row, text.Column(v.Doc.Buffer.Line(row), col, a.docTabSize(v.Doc)))
			if summary := selectionStatusSummary(v); summary != "" {
				pos += " · " + summary
			}
			pos += " · "
		}
		return pos + "Ctrl+S Save · Ctrl+P Files · Alt+hjkl Nav · Alt+z Zoom · F1 Cmds"
	case "adeOverview":
		return "↑↓ Select · Enter Jump · Alt+hjkl Nav · Alt+t New Tab · Alt+Shift+W Worktree · F1 Cmds"
	default:
		if sidebarFocus(a.focus) {
			return "↑↓ Select · Enter Open · [ / ] Switch View · Alt+b Close Drawer · Esc Canvas"
		}
		return "Alt+hjkl Nav · Alt+d/s Split · Alt+z Zoom · Alt+t Tab · Alt+b Drawer · F1 Cmds"
	}
}
