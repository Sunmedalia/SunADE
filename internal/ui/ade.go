package ui

import (
	"dodo/internal/acp"
	"dodo/internal/config"
	"dodo/internal/text"
	"github.com/gdamore/tcell/v3"
)

type adeStageTab string

const (
	adeStageReview   adeStageTab = "review"
	adeStageCode     adeStageTab = "code"
	adeStageTerminal adeStageTab = "terminal"
)

const (
	adeDefaultAgentRatio = 0.52
	adeMinAgentRatio     = 0.25
	adeMaxAgentRatio     = 0.78
)

type adeState struct {
	active      bool
	stageTab    adeStageTab
	stageOpen   bool
	stagePinned bool
	agentRatio  float64 // default 0.52, clamped [0.25, 0.78]

	// ADE preferences remembered across session restores.
	adeSidebar       bool
	adeSidebarView   string
	hasADEPrefs      bool
	autoSwitchReview string // default "badge"

	// Sessions & Lanes sidebar state (rects cleared in clearADELayoutRects / resetADEFrameHitboxes).
	sessions adeSessionsSidebarState

	// Work area bounds remembered for layout calculations.
	workBounds rect
}

func clampADEAgentRatio(r float64) float64 {
	if r < adeMinAgentRatio {
		return adeMinAgentRatio
	}
	if r > adeMaxAgentRatio {
		return adeMaxAgentRatio
	}
	return r
}

func adeStageLabel(tab adeStageTab) string {
	switch tab {
	case adeStageCode:
		return "Code"
	case adeStageTerminal:
		return "Terminal"
	default:
		return "Review"
	}
}

func (a *App) ensureADE() *adeState {
	if a.ade == nil {
		a.ade = &adeState{
			stageTab:         adeStageReview,
			stageOpen:        false,
			agentRatio:       adeDefaultAgentRatio,
			autoSwitchReview: "badge",
		}
	}
	if a.ade.agentRatio < adeMinAgentRatio || a.ade.agentRatio > adeMaxAgentRatio {
		a.ade.agentRatio = adeDefaultAgentRatio
	}
	if a.ade.autoSwitchReview == "" {
		a.ade.autoSwitchReview = "badge"
	}
	if a.ade.stageTab == "" {
		a.ade.stageTab = adeStageReview
	}
	return a.ade
}

func (a *App) inADEMode() bool {
	return true
}

func (a *App) enterADEMode() {
	ade := a.ensureADE()
	if ade.active {
		a.ensureADEMux()
		a.ensureMux()
		if a.readOnly {
			ade.stageOpen = true
			if ade.stageTab == adeStageReview {
				ade.stageTab = adeStageCode
			}
			a.focusOrOpenMuxPaneKind(muxPaneCode, true)
		}
		a.invalidate()
		return
	}

	if a.zen {
		a.zen = false
	}

	// Apply drawer sidebar preferences: default hidden in the minimalist TUI
	// so the workspace canvas starts clean and uncluttered (toggle anytime with Alt+B).
	if ade.hasADEPrefs {
		a.sidebar = ade.adeSidebar
		if ade.adeSidebarView != "" {
			a.sidebarView = normalizeADESidebarView(ade.adeSidebarView)
		} else {
			a.sidebarView = "Sessions"
		}
	} else {
		a.sidebarView = "Sessions"
		ade.adeSidebarView = "Sessions"
		a.sidebar = false
		ade.adeSidebar = false
	}
	if a.sidebar && a.sidebarView == "Sessions" {
		a.refreshADESessionsAsync(false)
	}

	a.drag = ""
	a.dragDivider = nil
	a.tabDrag = nil
	a.scrollDrag = nil
	a.closeACPDropdown()

	a.ensureADEMux()
	mm := a.ensureMux()
	if a.acp != nil {
		a.acp.open = true
		a.acp.maximized = false
	}
	for _, l := range a.allACPLanes() {
		if l.ACP != nil {
			l.ACP.open = true
			l.ACP.maximized = false
		}
	}

	ade.active = true

	if a.readOnly {
		ade.stageTab = adeStageCode
		ade.stageOpen = true
		a.focusOrOpenMuxPaneKind(muxPaneCode, true)
	} else if ade.autoSwitchReview != config.ADEAutoSwitchReviewOff && a.reviewSummary().PendingFiles > 0 {
		ade.stageTab = adeStageReview
		ade.stageOpen = true
		a.focusOrOpenMuxPaneKind(muxPaneReview, false)
		a.focus = "acpInput"
	} else {
		if ap := mm.activeWorkspace().activePane(); ap != nil {
			a.focusMuxPane(ap)
		} else {
			a.focus = "acpInput"
		}
	}

	a.updateWindowTitle()
	a.syncDaemonState(false)
	a.invalidate()
}

func (a *App) resetADEForWorkspaceSwitch(readOnly bool) {
	ade := a.ensureADE()
	ade.sessions.resetForWorkspaceSwitch()
	a.clearADELayoutRects()
	a.mux = nil
	a.ensureADEMux()
	a.ensureMux()
	if a.acp != nil {
		a.acp.open = true
		a.acp.maximized = false
	}
	ade.active = true
	if readOnly {
		ade.stageOpen = true
		ade.stageTab = adeStageCode
		a.focusOrOpenMuxPaneKind(muxPaneCode, true)
	} else {
		ade.stageOpen = false
		ade.stageTab = adeStageReview
		a.focus = "acpInput"
	}
}

func (a *App) clearADELayoutRects() {
	if a.ade != nil {
		a.ade.workBounds = rect{}
		a.ade.sessions.clearFrameRects()
	}
	if a.adeMux != nil {
		a.adeMux.laneBarRect = rect{}
		a.adeMux.laneDividers = a.adeMux.laneDividers[:0]
		a.adeMux.newLaneRect = rect{}
		a.adeMux.newWtBtnR = rect{}
		a.adeMux.broadcastBtnR = rect{}
		a.adeMux.layoutBtnR = rect{}
		a.adeMux.zoomBtnR = rect{}
		for _, l := range a.adeMux.lanes {
			if l == nil {
				continue
			}
			l.TabRect = rect{}
			l.PaneRect = rect{}
			if l.ACP != nil {
				clearACPLayoutRects(l.ACP)
			}
		}
	}
}

func clearACPLayoutRects(st *acpState) {
	if st == nil {
		return
	}
	st.panelRect = rect{}
	st.dividerRect = rect{}
	st.headerRect = rect{}
	st.bodyRect = rect{}
	st.activityRect = rect{}
	st.composerRect = rect{}
	st.inputRect = rect{}
	st.mentionRect = rect{}
	st.blockHits = st.blockHits[:0]
	st.chipHits = st.chipHits[:0]
	st.quickHits = st.quickHits[:0]
	if st.dropdown != nil {
		st.dropdown.Rect = rect{}
		st.dropdown.List = rect{}
	}
}

func (a *App) resetADEFrameHitboxes() {
	if a.ade != nil {
		a.ade.sessions.clearFrameRects()
	}
	if a.adeMux != nil {
		a.adeMux.newLaneRect = rect{}
		a.adeMux.newWtBtnR = rect{}
		a.adeMux.broadcastBtnR = rect{}
		a.adeMux.layoutBtnR = rect{}
		a.adeMux.zoomBtnR = rect{}
		for _, l := range a.adeMux.lanes {
			if l == nil {
				continue
			}
			l.TabRect = rect{}
			if l.ACP != nil && l.ACP.dropdown != nil {
				l.ACP.dropdown.Rect = rect{}
				l.ACP.dropdown.List = rect{}
			}
		}
	}
}

// --- Stage Management ---

func (a *App) adeCommandStage(tab adeStageTab) {
	if !a.inADEMode() {
		if a.readOnly {
			a.promptTrustFolder(a.root, true)
			return
		}
		a.enterADEMode()
		if !a.inADEMode() {
			return
		}
	}
	a.adeSetStage(tab, true)
}

func adeStageToMuxKind(tab adeStageTab) muxPaneKind {
	switch tab {
	case adeStageCode:
		return muxPaneCode
	case adeStageTerminal:
		return muxPaneTerminal
	default:
		return muxPaneReview
	}
}

func (a *App) adeEnsureStage(tab adeStageTab) {
	if !a.inADEMode() {
		return
	}
	ade := a.ensureADE()
	if a.focus == "agentReviewEdit" && tab != adeStageReview {
		a.exitReviewInlineEdit()
	}
	ade.stageOpen = true
	ade.stageTab = tab
	if !ade.stagePinned {
		if l := a.activeADELane(); l != nil {
			l.LastStage = tab
		}
	}
	if tab != adeStageReview && a.agentReview != nil {
		a.agentReview.Active = false
	}
	a.focusOrOpenMuxPaneKind(adeStageToMuxKind(tab), true)
	a.invalidate()
}

// handleADENewPendingReview applies ade.autoSwitchReview when newly pending
// review files arrive while in ADE Mode:
//   - "auto": opens/switches to the Review pane unless pinned or editing.
//   - "badge": highlights the Review badge without interrupting the active pane.
//   - "off": suppresses both auto-switch and Review badge highlights.
func (a *App) handleADENewPendingReview(lane *adeLane) {
	if !a.inADEMode() || a.ade == nil {
		return
	}
	mode := a.ade.autoSwitchReview
	if mode == "" {
		mode = a.cfg.ADE.EffectiveAutoSwitchReview()
	}
	if mode != config.ADEAutoSwitchReviewAuto {
		return
	}
	if a.ade.stagePinned || a.focus == "agentReviewEdit" {
		return
	}
	if a.ade.stageTab != adeStageReview || !a.ade.stageOpen || !a.reviewingAgent() {
		a.adeSetStage(adeStageReview, false)
	}
	_ = lane
}

func (a *App) adeSetStage(tab adeStageTab, focusStage bool) {
	ade := a.ensureADE()
	if a.focus == "agentReviewEdit" && tab != adeStageReview {
		a.exitReviewInlineEdit()
	}
	ade.stageOpen = true
	ade.stageTab = tab
	if !ade.stagePinned {
		if l := a.activeADELane(); l != nil {
			l.LastStage = tab
		}
	}
	switch tab {
	case adeStageReview:
		a.reviewPruneAllClean()
		if a.reviewSummary().TotalFiles > 0 {
			if a.comparison != nil {
				a.comparison.Active = false
			}
			st := a.ensureAgentReview()
			st.Active = true
			a.syncReviewDocsWithOpenBuffers()
			a.rebuildReviewRows()
			a.clampReviewSelection()
		} else if a.agentReview != nil {
			a.agentReview.Active = false
		}
	case adeStageCode, adeStageTerminal:
		if a.agentReview != nil && !a.hasVisibleReviewPane(a.activeMuxWorkspace()) {
			a.agentReview.Active = false
		}
	}
	mp := a.focusOrOpenMuxPaneKind(adeStageToMuxKind(tab), focusStage)
	ade.stageTab = tab
	ade.stageOpen = true
	if mp != nil && tab == adeStageReview && focusStage && !a.reviewingAgent() {
		a.focus = "agentReview"
	}
	a.invalidate()
}

func (a *App) ensureADETerminalPane() *pane {
	a.ensurePaneTree()
	for _, pp := range a.panelPanes() {
		if pp.Kind == paneTerminal {
			pp.Hidden = false
			return pp
		}
	}
	for _, pp := range a.panelPanes() {
		pp.Kind = paneTerminal
		pp.PanelKind = "Terminal"
		pp.Hidden = false
		return pp
	}
	p := a.attachNewPanelPane(paneTerminal)
	if p != nil {
		p.Hidden = false
	}
	return p
}

func (a *App) toggleADEStage() {
	if !a.inADEMode() {
		return
	}
	ade := a.ensureADE()
	ade.stageOpen = !ade.stageOpen
	if !ade.stageOpen {
		a.exitReviewInlineEdit()
		if a.focus != "acp" && a.focus != "acpInput" && !sidebarFocus(a.focus) {
			a.focus = "acpInput"
		}
		a.notify("Context pane hidden")
	} else {
		a.notify("Context pane shown")
	}
	a.invalidate()
}

func (a *App) toggleADEStagePin() {
	if !a.inADEMode() {
		return
	}
	ade := a.ensureADE()
	ade.stagePinned = !ade.stagePinned
	if ade.stagePinned {
		a.notify("Context pane pinned to " + adeStageLabel(ade.stageTab))
	} else {
		a.notify("Context pane unpinned")
	}
	a.invalidate()
}

func (a *App) focusADEStage() {
	if !a.inADEMode() || !a.ade.stageOpen {
		return
	}
	switch a.ade.stageTab {
	case adeStageCode:
		a.focus = a.activeEditorPaneFocus()
	case adeStageTerminal:
		p := a.ensureADETerminalPane()
		if p != nil {
			a.startADETerminalInPane(p)
			a.activePaneID = p.ID
			a.panel = "Terminal"
		}
		a.focus = "terminal"
		a.syncTerminalFocus()
	default:
		if a.reviewingAgent() {
			a.focus = "agentReview"
		} else {
			a.focus = "acpInput"
		}
	}
}

func (a *App) adeLaneStatusGlyph(l *adeLane, ascii bool) (string, tcell.Color) {
	if l == nil || l.ACP == nil {
		if ascii {
			return "o", a.colors.muted
		}
		return "○", a.colors.muted
	}
	if acpLanePendingPermCount(l.ACP) > 0 {
		if ascii {
			return "!", a.colors.warning
		}
		return "⚠", a.colors.warning
	}
	if l.ACP.turnActive || l.ACP.state.Busy() {
		return acpSpinnerGlyph(l.ACP.animFrame, ascii), a.accent.GetForeground()
	}
	if l.Unread {
		if ascii {
			return "*", a.colors.info
		}
		return "●", a.colors.info
	}
	switch l.ACP.state {
	case acp.StateReady:
		if ascii {
			return "+", a.colors.success
		}
		return "✓", a.colors.success
	case acp.StateError:
		if ascii {
			return "x", a.colors.danger
		}
		return "✕", a.colors.danger
	default:
		if ascii {
			return "o", a.colors.muted
		}
		return "○", a.colors.muted
	}
}

func (a *App) drawADEReviewEmpty(r rect) {
	a.fill(r, a.base)
	if r.W < 10 || r.H < 4 {
		return
	}
	y := r.Y + max(1, min(3, r.H/4))
	x := r.X + 2
	avail := max(1, r.W-4)
	a.put(x, y, avail, fitLabel("✦ Agent Diff Review", avail), a.accent.Bold(true))
	if y+2 < r.Y+r.H {
		a.put(x, y+2, avail, fitLabel("No pending agent file edits to review right now.", avail), a.muted)
	}
	if y+3 < r.Y+r.H {
		a.put(x, y+3, avail, fitLabel("Edits made by Native or ACP agents appear here automatically.", avail), a.muted)
	}
	btnY := y + 5
	if btnY < r.Y+r.H {
		bx := x
		lbl1 := "Review Workspace Git Changes"
		if r.W < 48 {
			lbl1 = "Git Changes"
		}
		w1 := text.Width(lbl1, 4) + 2
		if bx+w1 <= r.X+r.W-1 {
			bx += a.drawButton(bx, btnY, lbl1, "review.workspace", "Load current Git workspace changes into Review", false) + 2
		}
		lbl2 := "Switch to Code"
		if r.W < 48 {
			lbl2 = "Code"
		}
		w2 := text.Width(lbl2, 4) + 2
		if bx+w2 <= r.X+r.W-1 {
			a.drawButton(bx, btnY, lbl2, "ade.stageCode", "Focus or open Code Editor pane (Ctrl+K 2)", false)
		} else if btnY+2 < r.Y+r.H && x+w2 <= r.X+r.W-1 {
			a.drawButton(x, btnY+2, lbl2, "ade.stageCode", "Focus or open Code Editor pane (Ctrl+K 2)", false)
		}
	}
}
