package ui

import (
	"fmt"
	"strings"

	"dodo/internal/acp"
	"dodo/internal/text"
	"github.com/gdamore/tcell/v3"
)

type boxGlyphs struct {
	tl, tr, bl, br string
	h, v           string
}

func (a *App) muxBoxGlyphs() boxGlyphs {
	if a.effectiveActivityIcons() == "ascii" {
		return boxGlyphs{"+", "+", "+", "+", "-", "|"}
	}
	return boxGlyphs{"╭", "╮", "╰", "╯", "─", "│"}
}

func (a *App) drawPill(x, y int, label string, st tcell.Style) int {
	w := text.Width(label, 4)
	if w <= 0 {
		return 0
	}
	a.fill(rect{x, y, w, 1}, st)
	a.put(x, y, w, label, st)
	return w
}

func (a *App) muxPaneFrameHeader(ws *muxWorkspace, p *muxPane, ascii bool) (icon string, iconColor tcell.Color, title string, status string, statusColor tcell.Color) {
	iconColor = a.colors.muted
	statusColor = a.colors.muted
	if p == nil {
		return "", iconColor, "", "", statusColor
	}
	switch p.Kind {
	case muxPaneAgent:
		icon = "◆"
		if ascii {
			icon = "*"
		}
		iconColor = a.accent.GetForeground()
		if p.Lane != nil {
			title = a.laneTabLabel(p.Lane)
			if p.Lane.ACP != nil {
				st := p.Lane.ACP
				if st.modes != nil && st.modes.CurrentModeID != "" {
					title += " · " + st.modes.CurrentModeID
				}
				switch {
				case acpLanePendingPermCount(st) > 0:
					status = fmt.Sprintf("⚠ perm(%d)", acpLanePendingPermCount(st))
					if ascii {
						status = fmt.Sprintf("! perm(%d)", acpLanePendingPermCount(st))
					}
					statusColor = a.colors.warning
				case st.turnActive || st.state.Busy():
					status = acpSpinnerGlyph(st.animFrame, ascii) + " thinking"
					statusColor = a.accent.GetForeground()
				case st.state == acp.StateError:
					status = "✕ error"
					if ascii {
						status = "x error"
					}
					statusColor = a.colors.danger
				case st.state == acp.StateReady:
					status = "● ready"
					if ascii {
						status = "+ ready"
					}
					statusColor = a.colors.success
				case p.Lane.Unread:
					status = "● new"
					if ascii {
						status = "* new"
					}
					statusColor = a.colors.info
				}
			}
		} else {
			title = "dodo"
		}
	case muxPaneTerminal:
		icon = "›"
		if ascii {
			icon = "$"
		}
		iconColor = a.colors.success
		if p.TermPane != nil && p.TermPane.ActiveTerm != nil {
			t := p.TermPane.ActiveTerm
			title = t.displayName(a.cfg.Shell)
			if len(p.TermPane.Terms) > 1 {
				title += fmt.Sprintf(" (%d)", len(p.TermPane.Terms))
			}
			if t.exited {
				status = fmt.Sprintf("exit(%d)", t.exitCode)
				statusColor = a.colors.warning
			} else if t.selectMode {
				status = "select"
				statusColor = a.colors.info
			} else if t.shortcutsDisabled {
				status = "keys off"
				statusColor = a.colors.warning
			}
		} else {
			title = "terminal"
		}
	case muxPaneCode:
		icon = "◇"
		if ascii {
			icon = "#"
		}
		iconColor = a.colors.info
		if p.EditorPane != nil && a.settingsTabActiveInPane(p.EditorPane) {
			title = "Settings"
		} else if a.comparing() && p.EditorPane != nil && p.EditorPane.ID == a.activeEditorID {
			title = "Diff · " + a.pathBase(a.comparison.Pair.Path)
			status = fmt.Sprintf("+%d -%d", a.comparison.Added, a.comparison.Removed)
			statusColor = a.colors.info
		} else if p.EditorPane != nil && p.EditorPane.ActiveDoc != nil {
			title = p.EditorPane.ActiveDoc.Name()
			if p.EditorPane.ActiveDoc.Dirty() {
				title += " •"
			}
			if len(p.EditorPane.Tabs) > 1 {
				title += fmt.Sprintf(" [%d]", len(p.EditorPane.Tabs))
			}
		} else {
			title = "code"
		}
	case muxPaneReview:
		icon = "Δ"
		if ascii {
			icon = "D"
		}
		iconColor = a.colors.warning
		st := a.muxWorkspaceReviewState(ws)
		sum := a.reviewSummaryForUI(st)
		title = "Review"
		if sum.PendingFiles > 0 {
			title = fmt.Sprintf("Review (%d)", sum.PendingFiles)
			status = fmt.Sprintf("+%d -%d", sum.Added, sum.Removed)
			statusColor = a.colors.success
		} else {
			status = "clean"
			statusColor = a.colors.muted
		}
		if st != nil && st.Editing {
			status = "editing"
			statusColor = a.colors.warning
		}
	case muxPaneOverview:
		icon = "◎"
		if ascii {
			icon = "@"
		}
		iconColor = a.colors.folder
		title = "Overview"
		if n := a.acpRunningLaneCount(); n > 0 {
			status = fmt.Sprintf("%d active", n)
			statusColor = a.accent.GetForeground()
		} else {
			status = fmt.Sprintf("%d lanes", a.acpLaneCount())
			statusColor = a.colors.muted
		}
	}
	return icon, iconColor, title, status, statusColor
}

// drawMuxPaneFrame renders a crisp rounded-corner pane border with an embedded
// 1-row title, status indicator, and minimal right-aligned zoom/close glyphs.
func (a *App) drawMuxPaneFrame(ws *muxWorkspace, p *muxPane, focused bool) {
	if p == nil || p.OuterRect.W < 12 || p.OuterRect.H < 5 {
		return
	}
	r := p.OuterRect
	g := a.muxBoxGlyphs()
	ascii := a.effectiveActivityIcons() == "ascii"

	borderColor := a.colors.border
	softBorderColor := a.colors.border
	if focused {
		borderColor = a.colors.borderFocus
		if !borderColor.Valid() {
			borderColor = a.accent.GetForeground()
		}
		// Directional warm editorial light: crisp terracotta on top & left rail,
		// gently softened warm edge on right & bottom so the pane feels sculpted.
		softBorderColor = mix(a.colors.border, borderColor, 48)
		if !softBorderColor.Valid() {
			softBorderColor = borderColor
		}
	}
	bStyle := a.base.Foreground(borderColor)
	softStyle := a.base.Foreground(softBorderColor)

	// Corners
	a.put(r.X, r.Y, 1, g.tl, bStyle)
	a.put(r.X+r.W-1, r.Y, 1, g.tr, softStyle)
	a.put(r.X, r.Y+r.H-1, 1, g.bl, bStyle)
	a.put(r.X+r.W-1, r.Y+r.H-1, 1, g.br, softStyle)

	// Top & bottom horizontal borders
	if r.W > 2 {
		line := strings.Repeat(g.h, r.W-2)
		a.put(r.X+1, r.Y, r.W-2, line, bStyle)
		a.put(r.X+1, r.Y+r.H-1, r.W-2, line, softStyle)
	}
	// Left & right vertical borders: signature terracotta focus rail (┃) on active pane.
	leftGlyph := g.v
	leftStyle := bStyle
	if focused && !ascii {
		leftGlyph = "┃"
		leftStyle = bStyle.Bold(true)
	}
	for y := r.Y + 1; y < r.Y+r.H-1; y++ {
		a.put(r.X, y, 1, leftGlyph, leftStyle)
		a.put(r.X+r.W-1, y, 1, g.v, softStyle)
	}

	// Subtle bottom-right pane ID tag (%N) on multi-pane workspaces for instant dodo mux targeting.
	if ws != nil && len(ws.leaves()) > 1 && p.ID > 0 && r.W >= 18 {
		idTag := fmt.Sprintf(" %%%d ", p.ID)
		idW := text.Width(idTag, 4)
		idX := r.X + r.W - 2 - idW
		if idX > r.X+2 {
			idSt := a.base.Foreground(a.colors.disabled)
			if focused {
				idSt = a.base.Foreground(a.colors.muted)
			}
			a.put(idX, r.Y+r.H-1, idW, idTag, idSt)
		}
	}

	// Right-aligned inline border controls: [⤢] [×]
	rightX := r.X + r.W - 2
	p.CloseBtnR = rect{}
	p.ZoomBtnR = rect{}
	canClose := len(ws.leaves()) > 1 || (a.mux != nil && len(a.mux.Workspaces) > 1)
	if canClose && rightX-3 > r.X+10 {
		xGlyph := "×"
		if ascii {
			xGlyph = "x"
		}
		closeStr := " " + xGlyph + " "
		cw := text.Width(closeStr, 4)
		cx := rightX - cw
		a.put(cx, r.Y, cw, closeStr, a.base.Foreground(a.colors.muted))
		p.CloseBtnR = rect{cx, r.Y, cw, 1}
		rightX = cx - 1
	}
	isZoomed := ws != nil && ws.ZoomedPaneID == p.ID
	if (len(ws.leaves()) > 1 || isZoomed) && rightX-4 > r.X+12 {
		zGlyph := "⤢"
		if isZoomed {
			zGlyph = "⤡"
		}
		if ascii {
			zGlyph = "Z"
		}
		zStr := " " + zGlyph + " "
		zw := text.Width(zStr, 4)
		zx := rightX - zw
		zStyle := a.base.Foreground(a.colors.muted)
		if isZoomed {
			zStyle = a.accent.Bold(true)
		}
		a.put(zx, r.Y, zw, zStr, zStyle)
		p.ZoomBtnR = rect{zx, r.Y, zw, 1}
		rightX = zx - 1
	}
	if isZoomed && rightX-8 > r.X+12 {
		zBadge := " ZOOM "
		bw := text.Width(zBadge, 4)
		bx := rightX - bw
		a.put(bx, r.Y, bw, zBadge, a.base.Background(a.accent.GetForeground()).Foreground(a.colors.onAccent).Bold(true))
		rightX = bx - 1
	}
	// On focused Agent panes with comfortable width, surface subtle 1-click
	// Agent & New controls right in the top border without costing a vertical row.
	if focused && p.Kind == muxPaneAgent && r.W >= 54 {
		type frameAct struct {
			lbl, cmd, hint string
		}
		acts := []frameAct{
			{" New ", "acp.newSession", "Start a fresh agent session"},
			{" Agent ", "acp.chooseAgent", "Switch coding agent (Native / ACP)"},
		}
		for _, act := range acts {
			aw := text.Width(act.lbl, 4)
			if rightX-aw <= r.X+28 {
				break
			}
			ax := rightX - aw
			st := a.base.Foreground(a.colors.muted)
			if a.hoverCommand == act.cmd {
				st = a.base.Background(a.colors.hover).Foreground(a.accent.GetForeground()).Bold(true)
			}
			a.put(ax, r.Y, aw, act.lbl, st)
			a.registerButton(button{rect: rect{ax, r.Y, aw, 1}, Command: act.cmd, Hint: act.hint})
			rightX = ax - 1
		}
	}

	// Left-aligned embedded title + status pill
	icon, iconColor, title, status, statusColor := a.muxPaneFrameHeader(ws, p, ascii)
	tx := r.X + 2
	maxTitleRegion := max(0, rightX-tx)
	if maxTitleRegion <= 2 {
		return
	}
	statusW := 0
	if status != "" {
		statusW = text.Width(status, 4) + 3 // " · " + status
		if statusW > maxTitleRegion/2 {
			status = ""
			statusW = 0
		}
	}
	prefix := " "
	if icon != "" {
		prefix = " " + icon + " "
	}
	prefixW := text.Width(prefix, 4)
	titleAvail := max(0, maxTitleRegion-prefixW-statusW-1)
	if titleAvail <= 0 {
		return
	}
	fittedTitle := fitLabel(title, titleAvail)
	pillBG := a.base.GetBackground()
	if focused {
		pillBG = a.colors.raised
	}
	pillBase := a.base.Background(pillBG)
	titleStyle := pillBase.Foreground(a.colors.muted)
	if focused {
		titleStyle = pillBase.Foreground(a.base.GetForeground()).Bold(true)
	}
	// Leading space + icon
	if icon != "" {
		a.put(tx, r.Y, 1, " ", pillBase)
		a.put(tx+1, r.Y, text.Width(icon, 4), icon, pillBase.Foreground(iconColor).Bold(focused))
		a.put(tx+1+text.Width(icon, 4), r.Y, 1, " ", pillBase)
		tx += prefixW
	} else {
		a.put(tx, r.Y, 1, " ", pillBase)
		tx++
	}
	tw := text.Width(fittedTitle, 4)
	a.put(tx, r.Y, tw, fittedTitle, titleStyle)
	tx += tw
	if status != "" {
		sep := " · "
		a.put(tx, r.Y, 3, sep, pillBase.Foreground(a.colors.border))
		tx += 3
		sw := text.Width(status, 4)
		a.put(tx, r.Y, sw, status, pillBase.Foreground(statusColor).Bold(focused))
		tx += sw
	}
	if tx < rightX {
		a.put(tx, r.Y, 1, " ", pillBase)
	}
}

// layoutMuxWorkArea lays out all panes in the active muxWorkspace inside area
// and computes sub-rects for Agent, Terminal, Code, Review, and Overview panes.
func (a *App) layoutMuxWorkArea(area rect, screenH int) {
	w, h := a.screen.Size()
	if w < 24 || h < 7 || area.W <= 0 || area.H <= 0 {
		a.clearADELayoutRects()
		if a.mux != nil {
			a.mux.clearFrameRects()
		}
		a.workArea = rect{}
		a.editorArea = rect{}
		a.dividers = nil
		a.panelRect = rect{}
		a.panelHeaderRect = rect{}
		a.panelScrollRect = rect{}
		a.panelDivider = rect{}
		markSubtreeCollapsed(a.paneRoot)
		return
	}

	mm := a.ensureMux()
	ws := mm.activeWorkspace()
	if ws == nil {
		return
	}
	mm.CanvasRect = area
	mm.Dividers = mm.Dividers[:0]
	a.workArea = area
	a.editorArea = rect{}
	a.dividers = nil
	a.panelRect = rect{}
	a.panelHeaderRect = rect{}
	a.panelScrollRect = rect{}
	a.panelDivider = rect{}
	markSubtreeCollapsed(a.paneRoot)

	if a.ade != nil {
		a.ade.workBounds = area
	}
	if a.adeMux != nil {
		a.adeMux.laneBarRect = rect{}
		a.adeMux.laneDividers = a.adeMux.laneDividers[:0]
		for _, l := range a.adeMux.lanes {
			if l != nil {
				l.PaneRect = rect{}
				if l.ACP != nil {
					clearACPLayoutRects(l.ACP)
				}
			}
		}
	}

	if a.zen && !a.comparing() {
		for _, p := range ws.leaves() {
			p.clearFrameRects()
		}
		if ap := ws.activePane(); ap != nil {
			ap.OuterRect = area
			ap.InnerRect = area
			ap.Collapsed = false
		}
	} else {
		layoutMuxTree(ws.Root, area, ws.ActivePaneID, ws.ZoomedPaneID, &mm.Dividers)
	}

	leaves := ws.leaves()
	multiPane := 0
	for _, p := range leaves {
		if p != nil && !p.Collapsed && p.OuterRect.W > 0 {
			multiPane++
		}
	}

	for _, p := range leaves {
		if p == nil || p.Collapsed || p.InnerRect.W <= 0 || p.InnerRect.H <= 0 {
			continue
		}
		isFocusedPane := p.ID == ws.ActivePaneID || (p.Kind == muxPaneAgent && p.Lane != nil && p.Lane.ACP == a.acp && (a.focus == "acpInput" || a.focus == "acp"))
		inner := p.InnerRect

		switch p.Kind {
		case muxPaneAgent:
			if p.Lane != nil && p.Lane.ACP != nil {
				p.Lane.PaneRect = inner
				p.Lane.ACP.open = true
				p.Lane.ACP.maximized = false
				p.Lane.ACP.panelRect = inner
				p.Lane.ACP.dividerRect = rect{}
				compactUnfocused := !isFocusedPane && multiPane > 1
				a.withACPSession(p.Lane.ACP, func() {
					a.layoutACPSubRectsModern(p.Lane.ACP, compactUnfocused)
				})
			}

		case muxPaneTerminal:
			if p.TermPane == nil {
				p.TermPane = a.newPane(paneTerminal)
			}
			tp := p.TermPane
			tp.Hidden = false
			a.assignLeafRects(tp, inner, false, false)
			if isFocusedPane || a.panelRect.W == 0 {
				a.panelRect = tp.BodyRect
				a.panelHeaderRect = tp.HeaderRect
				a.panelScrollRect = tp.ScrollRect
				a.panel = "Terminal"
				if tp.ActiveTerm != nil {
					a.syncActiveTerminalFromPane(tp)
				}
			}

		case muxPaneCode:
			if p.EditorPane == nil {
				p.EditorPane = a.ensurePaneTree()
			}
			// Delegate primary Code pane layout to layoutWorkArea so nested editor splits,
			// a.rects[0..1], breadcrumbs, tab bars, and Zen mode stay 100% consistent.
			if a.editorArea.W == 0 {
				origPanelVis := a.panelVisible
				origLastVis := a.lastMirroredPanelVis
				origActivePaneID := a.activePaneID
				a.panelVisible = false
				a.lastMirroredPanelVis = false
				a.layoutWorkArea(inner, screenH)
				a.panelVisible = origPanelVis
				a.lastMirroredPanelVis = origLastVis
				a.activePaneID = origActivePaneID
				if a.activeEditorPane() != nil {
					p.EditorPane = a.activeEditorPane()
				}
			} else {
				ep := p.EditorPane
				a.assignLeafRects(ep, inner, a.zen && !a.comparing(), false)
			}

		case muxPaneReview:
			a.editorArea = inner
			st := a.muxWorkspaceReviewState(ws)
			if st != nil {
				if a.reviewSummaryForUI(st).TotalFiles > 0 {
					st.Active = true
					if len(st.Rows) == 0 {
						a.rebuildReviewRows()
						a.clampReviewSelection()
					}
				} else {
					st.Active = false
				}
			}

		case muxPaneOverview:
			a.editorArea = inner
		}
	}
	_ = screenH
	a.syncLegacyADEFromMux()
}

// drawMuxWorkArea renders all visible panes in the active muxWorkspace.
func (a *App) drawMuxWorkArea() {
	mm := a.ensureMux()
	ws := mm.activeWorkspace()
	if ws == nil {
		return
	}
	leaves := ws.leaves()
	multiPane := 0
	for _, p := range leaves {
		if p != nil && !p.Collapsed && p.OuterRect.W > 0 {
			multiPane++
		}
	}

	for _, p := range leaves {
		if p == nil || p.Collapsed || p.OuterRect.W <= 0 || p.OuterRect.H <= 0 {
			continue
		}
		isFocused := (p.ID == ws.ActivePaneID || (p.Kind == muxPaneAgent && p.Lane != nil && p.Lane.ACP == a.acp && (a.focus == "acpInput" || a.focus == "acp"))) && !sidebarFocus(a.focus)
		if !(a.zen && !a.comparing()) {
			a.drawMuxPaneFrame(ws, p, isFocused)
		}
		if p.InnerRect.W <= 0 || p.InnerRect.H <= 0 {
			continue
		}

		switch p.Kind {
		case muxPaneAgent:
			if p.Lane != nil && p.Lane.ACP != nil {
				compactUnfocused := !isFocused && multiPane > 1
				a.withACPSession(p.Lane.ACP, func() {
					a.drawACPPanelModern(p.Lane, isFocused, compactUnfocused)
				})
			}

		case muxPaneTerminal:
			if p.TermPane != nil {
				a.drawMuxTerminalPane(ws, p, isFocused)
			}

		case muxPaneCode:
			if p.EditorPane != nil {
				a.drawMuxCodePane(p.EditorPane)
			}

		case muxPaneReview:
			a.drawMuxReviewPane(ws, p)

		case muxPaneOverview:
			a.drawMuxReviewPane(ws, p)
		}
	}
}

func (a *App) drawMuxTerminalPane(ws *muxWorkspace, mp *muxPane, focused bool) {
	tp := mp.TermPane
	if tp == nil {
		return
	}
	if tp.ActiveTerm == nil || tp.ActiveTerm.closed || tp.ActiveTerm.session == nil {
		a.startMuxTerminalPane(ws, mp)
	}
	a.drawPanelPane(tp)
	_ = focused
}

func (a *App) drawMuxTerminalTabStrip(tp *pane) {
	r := tp.HeaderRect
	if r.W <= 0 || r.H <= 0 {
		return
	}
	a.fill(r, a.chrome)
	x := r.X + 1
	endX := r.X + r.W - 1
	for i, tab := range tp.Terms {
		if tab == nil || tab.closed {
			continue
		}
		lbl := fmt.Sprintf(" %d:%s ", i+1, tab.displayName(a.cfg.Shell))
		tw := text.Width(lbl, 4)
		if x+tw > endX {
			break
		}
		st := a.chrome.Foreground(a.colors.muted)
		if tab == tp.ActiveTerm {
			st = a.base.Foreground(a.accent.GetForeground()).Bold(true)
		}
		a.put(x, r.Y, tw, lbl, st)
		x += tw + 1
	}
}

func (a *App) drawMuxCodePane(ep *pane) {
	if ep == nil {
		return
	}
	if a.comparing() {
		if a.editorArea.H > 0 {
			a.fill(rect{a.editorArea.X, a.editorArea.Y, a.editorArea.W, 1}, a.chrome)
			a.drawComparisonTabs(a.editorArea.X, a.editorArea.Y, a.editorArea.W)
			a.drawComparison()
		}
		return
	}
	drawnPrimary := false
	for _, p := range a.visiblePanes() {
		if p.Kind != paneEditor {
			continue
		}
		drawnPrimary = true
		if p.TabBarRect.H > 0 {
			a.drawPaneTabs(p)
		}
		if a.settingsTabActiveInPane(p) {
			a.drawSettingsTab(p)
		} else {
			if p.HeaderRect.H > 0 {
				a.drawPaneBreadcrumbsFor(p)
			}
			a.drawEditorPane(p)
		}
	}
	a.drawPaneDividers()
	if !drawnPrimary {
		if ep.TabBarRect.H > 0 {
			a.drawPaneTabs(ep)
		}
		if a.settingsTabActiveInPane(ep) {
			a.drawSettingsTab(ep)
			return
		}
		if ep.HeaderRect.H > 0 {
			a.drawPaneBreadcrumbsFor(ep)
		}
		a.drawEditorPane(ep)
	}
}

func (a *App) drawMuxReviewPane(ws *muxWorkspace, mp *muxPane) {
	st := a.muxWorkspaceReviewState(ws)
	origReview := a.agentReview
	if st != nil && st != origReview {
		a.agentReview = st
		defer func() { a.agentReview = origReview }()
	}
	origArea := a.editorArea
	a.editorArea = mp.InnerRect
	defer func() { a.editorArea = origArea }()

	if a.agentReview != nil && a.agentReview.Active && a.reviewSummaryForUI(a.agentReview).TotalFiles > 0 {
		a.drawAgentReview()
		return
	}
	a.drawADEReviewEmpty(mp.InnerRect)
}
