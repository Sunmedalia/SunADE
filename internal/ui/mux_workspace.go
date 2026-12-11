package ui

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"sunade/internal/acp"
)

type muxWorkspace struct {
	ID           int
	Title        string
	Isolation    adeLaneIsolation
	WorkRoot     string
	Branch       string
	BaseRef      string
	Root         *muxNode
	ActivePaneID int
	ZoomedPaneID int
	Preset       muxLayoutPreset
	Review       *agentReviewState

	// Per-frame top-bar hit rects.
	TabRect   rect
	CloseRect rect
}

func (ws *muxWorkspace) effectiveRoot(fallback string) string {
	if ws != nil && strings.TrimSpace(ws.WorkRoot) != "" {
		return ws.WorkRoot
	}
	return fallback
}

func (ws *muxWorkspace) leaves() []*muxPane {
	if ws == nil || ws.Root == nil {
		return nil
	}
	return ws.Root.leaves()
}

func (ws *muxWorkspace) activePane() *muxPane {
	if ws == nil || ws.Root == nil {
		return nil
	}
	if p := ws.Root.findPane(ws.ActivePaneID); p != nil {
		return p
	}
	leaves := ws.Root.leaves()
	if len(leaves) > 0 {
		ws.ActivePaneID = leaves[0].ID
		return leaves[0]
	}
	return nil
}

func (ws *muxWorkspace) findPane(id int) *muxPane {
	if ws == nil || ws.Root == nil {
		return nil
	}
	return ws.Root.findPane(id)
}

func (ws *muxWorkspace) findPaneByKind(kind muxPaneKind) *muxPane {
	for _, p := range ws.leaves() {
		if p != nil && p.Kind == kind {
			return p
		}
	}
	return nil
}

func (ws *muxWorkspace) agentLanes() []*adeLane {
	var out []*adeLane
	for _, p := range ws.leaves() {
		if p != nil && p.Kind == muxPaneAgent && p.Lane != nil {
			out = append(out, p.Lane)
		}
	}
	return out
}

func (ws *muxWorkspace) displayTitle(defaultRoot string) string {
	if ws == nil {
		return "main"
	}
	if t := strings.TrimSpace(ws.Title); t != "" {
		return t
	}
	if ws.Isolation == adeLaneWorktree && strings.TrimSpace(ws.Branch) != "" {
		return strings.TrimPrefix(ws.Branch, "ade/")
	}
	base := filepath.Base(strings.TrimSpace(ws.effectiveRoot(defaultRoot)))
	if base != "" && base != "." && base != "/" {
		return base
	}
	return fmt.Sprintf("ws-%d", ws.ID)
}

type muxManager struct {
	Workspaces []*muxWorkspace
	ActiveWSID int
	NextWSID   int
	NextPaneID int

	// Per-frame layout & hitboxes.
	CanvasRect     rect
	TopBarRect     rect
	BottomBarRect  rect
	Dividers       []muxDivider
	DragDivider    *muxNode
	DragAxis       splitAxis
	DragBounds     rect
	DivClickTime   time.Time
	DivClickNode   *muxNode
	NewTabBtnR     rect
	PermBadgeR     rect
	ReviewBadgeR   rect
	PaletteBtnR    rect
	DrawerBtnR     rect
	RemoteBadgeR   rect
	PortsBadgeR    rect
	DrawerTabHits  []muxDrawerTabHit
}

type muxDrawerTabHit struct {
	rect
	View  string
	Label string
	Hint  string
}

func (m *muxManager) clearFrameRects() {
	if m == nil {
		return
	}
	m.CanvasRect = rect{}
	m.TopBarRect = rect{}
	m.BottomBarRect = rect{}
	m.Dividers = m.Dividers[:0]
	m.NewTabBtnR = rect{}
	m.PermBadgeR = rect{}
	m.ReviewBadgeR = rect{}
	m.PaletteBtnR = rect{}
	m.DrawerBtnR = rect{}
	m.RemoteBadgeR = rect{}
	m.PortsBadgeR = rect{}
	m.DrawerTabHits = m.DrawerTabHits[:0]
	for _, ws := range m.Workspaces {
		if ws == nil {
			continue
		}
		ws.TabRect = rect{}
		ws.CloseRect = rect{}
		for _, p := range ws.leaves() {
			p.clearFrameRects()
		}
	}
}

func (m *muxManager) findWorkspace(id int) *muxWorkspace {
	if m == nil || id <= 0 {
		return nil
	}
	for _, ws := range m.Workspaces {
		if ws != nil && ws.ID == id {
			return ws
		}
	}
	return nil
}

func (m *muxManager) activeWorkspace() *muxWorkspace {
	if m == nil || len(m.Workspaces) == 0 {
		return nil
	}
	if ws := m.findWorkspace(m.ActiveWSID); ws != nil {
		return ws
	}
	m.ActiveWSID = m.Workspaces[0].ID
	return m.Workspaces[0]
}

func (m *muxManager) findPaneLocation(paneID int) (*muxWorkspace, *muxPane) {
	if m == nil || paneID <= 0 {
		return nil, nil
	}
	for _, ws := range m.Workspaces {
		if p := ws.findPane(paneID); p != nil {
			return ws, p
		}
	}
	return nil, nil
}

func (m *muxManager) findLaneLocation(laneID int) (*muxWorkspace, *muxPane) {
	if m == nil || laneID <= 0 {
		return nil, nil
	}
	for _, ws := range m.Workspaces {
		for _, p := range ws.leaves() {
			if p != nil && p.Kind == muxPaneAgent && p.Lane != nil && p.Lane.ID == laneID {
				return ws, p
			}
		}
	}
	return nil, nil
}

func (m *muxManager) nextPaneID() int {
	m.NextPaneID++
	return m.NextPaneID
}

// ensureMux initializes a.mux and guarantees at least one Workspace containing
// an initial Agent pane backed by Lane #1 (or Code pane in read-only mode).
func (a *App) ensureMux() *muxManager {
	adeMux := a.ensureADEMux()
	if a.mux == nil {
		a.mux = &muxManager{
			NextWSID:   1,
			NextPaneID: 0,
		}
	}
	mm := a.mux
	if len(mm.Workspaces) == 0 {
		lane1 := a.activeADELane()
		if lane1 == nil && len(adeMux.lanes) > 0 {
			lane1 = adeMux.lanes[0]
		}
		agentPane := &muxPane{
			ID:   mm.nextPaneID(),
			Kind: muxPaneAgent,
			Lane: lane1,
		}
		root := &muxNode{Pane: agentPane}
		activeID := agentPane.ID

		// In read-only workspaces, or when Code stage was explicitly requested prior to mux init,
		// open a Code pane side-by-side so inspection/editing is immediate.
		if a.readOnly || (a.ade != nil && a.ade.stageOpen && a.ade.stageTab == adeStageCode) {
			codePane := a.newMuxPane(muxPaneCode, nil)
			root.splitLeaf(agentPane.ID, splitHorizontal, codePane, 0.50)
			if a.readOnly || a.focus == "editor" {
				activeID = codePane.ID
			}
		}

		wsID := mm.NextWSID
		mm.NextWSID++
		title := "main"
		if b := strings.TrimSpace(a.git.Branch); b != "" {
			title = b
		}
		ws := &muxWorkspace{
			ID:           wsID,
			Title:        title,
			Isolation:    adeLaneShared,
			WorkRoot:     "",
			Root:         root,
			ActivePaneID: activeID,
		}
		mm.Workspaces = []*muxWorkspace{ws}
		mm.ActiveWSID = wsID
		a.syncLegacyADEFromMux()
	}
	// Ensure active workspace has a valid root & active pane.
	ws := mm.activeWorkspace()
	if ws != nil && ws.Root == nil {
		lane := a.activeADELane()
		if lane == nil && len(adeMux.lanes) > 0 {
			lane = adeMux.lanes[0]
		}
		p := &muxPane{ID: mm.nextPaneID(), Kind: muxPaneAgent, Lane: lane}
		ws.Root = &muxNode{Pane: p}
		ws.ActivePaneID = p.ID
	}
	return mm
}

func (a *App) newMuxPane(kind muxPaneKind, lane *adeLane) *muxPane {
	mm := a.mux
	if mm == nil {
		mm = a.ensureMux()
	}
	p := &muxPane{
		ID:   mm.nextPaneID(),
		Kind: kind,
	}
	switch kind {
	case muxPaneAgent:
		p.Lane = lane
	case muxPaneCode:
		ed := a.activeEditorPane()
		if ed == nil {
			ed = a.ensurePaneTree()
		}
		p.EditorPane = ed
	case muxPaneTerminal:
		var tp *pane
		if existing := a.ensureADETerminalPane(); existing != nil && !a.isTermPaneBoundInMux(existing) {
			tp = existing
		} else {
			tp = a.newPane(paneTerminal)
		}
		tp.Hidden = false
		p.TermPane = tp
	case muxPaneReview:
		// Uses active workspace's Review state (or shared a.agentReview).
	case muxPaneOverview:
		// Renders live multi-workspace dashboard.
	}
	return p
}

func (a *App) isTermPaneBoundInMux(target *pane) bool {
	if a.mux == nil || target == nil {
		return false
	}
	for _, ws := range a.mux.Workspaces {
		for _, mp := range ws.leaves() {
			if mp != nil && mp.Kind == muxPaneTerminal && mp.TermPane == target {
				return true
			}
		}
	}
	return false
}

func (a *App) isEditorPaneBoundInMux(target *pane) bool {
	if a.mux == nil || target == nil {
		return false
	}
	for _, ws := range a.mux.Workspaces {
		for _, mp := range ws.leaves() {
			if mp != nil && mp.Kind == muxPaneCode && mp.EditorPane == target {
				return true
			}
		}
	}
	return false
}

// syncLegacyADEFromMux keeps a.adeMux.lanes, a.adeMux.activeLaneID, a.acp, and
// a.ade stage mirrors aligned with a.mux so daemon snapshots, permission queues,
// review tracking, and existing ACP callbacks stay 100% consistent.
func (a *App) syncLegacyADEFromMux() {
	if a.mux == nil {
		return
	}
	m := a.ensureADEMux()
	var allLanes []*adeLane
	seen := make(map[int]bool)
	for _, ws := range a.mux.Workspaces {
		for _, p := range ws.leaves() {
			if p != nil && p.Kind == muxPaneAgent && p.Lane != nil && !seen[p.Lane.ID] {
				seen[p.Lane.ID] = true
				allLanes = append(allLanes, p.Lane)
			}
		}
	}
	if len(allLanes) > 0 {
		m.lanes = allLanes
	}

	ws := a.mux.activeWorkspace()
	if ws == nil {
		return
	}
	ap := ws.activePane()

	// Pick active agent lane: active pane if it's an Agent, else preserve current
	// activeLaneID if it belongs to this workspace, else first Agent in active WS.
	var activeLane *adeLane
	if ap != nil && ap.Kind == muxPaneAgent && ap.Lane != nil {
		activeLane = ap.Lane
	} else {
		for _, p := range ws.leaves() {
			if p != nil && p.Kind == muxPaneAgent && p.Lane != nil && p.Lane.ID == m.activeLaneID {
				activeLane = p.Lane
				break
			}
		}
		if activeLane == nil {
			for _, p := range ws.leaves() {
				if p != nil && p.Kind == muxPaneAgent && p.Lane != nil {
					activeLane = p.Lane
					break
				}
			}
		}
	}
	if activeLane == nil && len(m.lanes) > 0 {
		activeLane = m.lanes[0]
	}
	if activeLane != nil {
		m.activeLaneID = activeLane.ID
		if activeLane.ACP != nil {
			a.acp = activeLane.ACP
		}
	}

	// Synchronize visibleLaneIDs from active workspace's visible agent panes.
	var visIDs []int
	for _, p := range ws.leaves() {
		if p != nil && p.Kind == muxPaneAgent && p.Lane != nil && !p.Collapsed {
			visIDs = append(visIDs, p.Lane.ID)
		}
	}
	if len(visIDs) == 0 && activeLane != nil {
		visIDs = []int{activeLane.ID}
	}
	m.visibleLaneIDs = visIDs
	if ws.ZoomedPaneID != 0 {
		if zp := ws.findPane(ws.ZoomedPaneID); zp != nil && zp.Kind == muxPaneAgent && zp.Lane != nil {
			m.zoomedLaneID = zp.Lane.ID
		} else {
			m.zoomedLaneID = 0
		}
	} else {
		m.zoomedLaneID = 0
	}

	// Keep ade.stageOpen mirrored without clobbering explicit ade.stageTab during draw().
	ade := a.ensureADE()
	ade.active = true
	hasNonAgent := false
	for _, p := range ws.leaves() {
		if p != nil && p.Kind != muxPaneAgent {
			hasNonAgent = true
			break
		}
	}
	if !hasNonAgent && ap != nil && ap.Kind == muxPaneAgent {
		ade.stageOpen = false
	} else if hasNonAgent {
		ade.stageOpen = true
	}
}

func (a *App) activeMuxWorkspace() *muxWorkspace {
	return a.ensureMux().activeWorkspace()
}

func (a *App) activeMuxPane() *muxPane {
	ws := a.activeMuxWorkspace()
	if ws == nil {
		return nil
	}
	return ws.activePane()
}

// focusMuxPane focuses target pane (switching workspace if needed) and synchronizes
// a.focus, a.acp, terminal PTY binding, editor active pane, and review state.
func (a *App) focusMuxPane(p *muxPane) {
	if p == nil {
		return
	}
	mm := a.ensureMux()
	ws, found := mm.findPaneLocation(p.ID)
	if ws == nil || found == nil {
		return
	}
	if a.focus == "agentReviewEdit" && p.Kind != muxPaneReview {
		a.exitReviewInlineEdit()
	}
	a.closeACPDropdown()

	mm.ActiveWSID = ws.ID
	ws.ActivePaneID = p.ID
	if ws.ZoomedPaneID != 0 && ws.ZoomedPaneID != p.ID {
		ws.ZoomedPaneID = p.ID
	}

	switch p.Kind {
	case muxPaneAgent:
		if p.Lane != nil {
			p.Lane.Unread = false
			if p.Lane.ACP != nil {
				p.Lane.ACP.open = true
				a.acp = p.Lane.ACP
			}
		}
		if a.focus != "acp" {
			a.focus = "acpInput"
		}
		if a.agentReview != nil && !a.hasVisibleReviewPane(ws) {
			a.agentReview.Active = false
		}
		// Keep active terminal synchronized to this workspace's terminal pane when not pinned.
		if a.ade == nil || !a.ade.stagePinned {
			if tp := ws.findPaneByKind(muxPaneTerminal); tp != nil && tp.TermPane != nil {
				a.startMuxTerminalPane(ws, tp)
			}
		}
	case muxPaneTerminal:
		if p.TermPane == nil {
			p.TermPane = a.newPane(paneTerminal)
		}
		a.startMuxTerminalPane(ws, p)
		a.activePaneID = p.TermPane.ID
		a.panel = "Terminal"
		a.focus = "terminal"
		a.ensureADE().stageTab = adeStageTerminal
		a.syncTerminalFocus()
	case muxPaneCode:
		if ed := a.activeEditorPane(); ed != nil {
			p.EditorPane = ed
		} else if p.EditorPane == nil {
			p.EditorPane = a.ensurePaneTree()
		}
		a.activeEditorID = p.EditorPane.ID
		a.activePaneID = p.EditorPane.ID
		a.focus = a.activeEditorPaneFocus()
		a.ensureADE().stageTab = adeStageCode
		if a.settingsTabActiveInPane(p.EditorPane) {
			a.focus = "settings"
		}
	case muxPaneReview:
		a.ensureADE().stageTab = adeStageReview
		st := a.muxWorkspaceReviewState(ws)
		if st != nil && a.reviewSummaryForUI(st).TotalFiles > 0 {
			st.Active = true
			a.syncReviewDocsWithOpenBuffers()
			a.rebuildReviewRows()
			a.clampReviewSelection()
			a.focus = "agentReview"
		} else {
			if st != nil {
				st.Active = false
			}
			a.focus = "agentReview"
		}
	case muxPaneOverview:
		a.ensureADE().stageTab = adeStageOverview
		a.focus = "adeOverview"
	}

	a.syncLegacyADEFromMux()
	a.updateWindowTitle()
	a.invalidate()
}

func (a *App) hasVisibleReviewPane(ws *muxWorkspace) bool {
	if ws == nil {
		return false
	}
	for _, p := range ws.leaves() {
		if p != nil && p.Kind == muxPaneReview && !p.Collapsed {
			return true
		}
	}
	return false
}

func (a *App) muxWorkspaceReviewState(ws *muxWorkspace) *agentReviewState {
	if ws != nil && ws.Isolation == adeLaneWorktree {
		if ws.Review != nil {
			return ws.Review
		}
		for _, l := range ws.agentLanes() {
			if l.Review != nil {
				ws.Review = l.Review
				return ws.Review
			}
		}
		ws.Review = a.newAgentReviewState()
		if ws.Review != nil && ws.Review.Session != nil && ws.WorkRoot != "" {
			ws.Review.Session.ID = ws.WorkRoot
		}
		return ws.Review
	}
	return a.ensureAgentReview()
}

func (a *App) startMuxTerminalPane(ws *muxWorkspace, mp *muxPane) {
	if mp == nil || mp.TermPane == nil {
		return
	}
	tp := mp.TermPane
	tp.pruneClosedTerms()
	cwd := a.root
	if ws != nil {
		cwd = ws.effectiveRoot(a.root)
	}
	if tp.ActiveTerm == nil || tp.ActiveTerm.closed || tp.ActiveTerm.session == nil {
		origFocus := a.focus
		a.newTerminalInPane(tp, cwd)
		if ws != nil && ws.Isolation == adeLaneWorktree && ws.Branch != "" && tp.ActiveTerm != nil && tp.ActiveTerm.customName == "" {
			tp.ActiveTerm.customName = ws.Branch
		}
		a.focus = origFocus
	}
	if tp.ActiveTerm != nil {
		a.syncActiveTerminalFromPane(tp)
		if ws != nil {
			for _, l := range ws.agentLanes() {
				if l != nil && l.BoundTermID == 0 {
					l.BoundTermID = tp.ActiveTerm.id
				}
			}
		}
	}
}

// createMuxWorkspace creates a new Workspace Tab (Shared or Worktree) with an
// initial Agent pane and switches to it.
func (a *App) createMuxWorkspace(title, agentID string, isolation adeLaneIsolation, workRoot, branch, baseRef string) (*muxWorkspace, *adeLane, error) {
	if a.readOnly {
		return nil, nil, fmt.Errorf("workspace is read-only")
	}
	mm := a.ensureMux()
	adeMux := a.ensureADEMux()
	if len(adeMux.lanes) >= adeMux.maxLanes {
		return nil, nil, fmt.Errorf("maximum of %d agent lanes reached", adeMux.maxLanes)
	}
	lane, err := a.allocateADELaneStruct(title, agentID, isolation, workRoot, branch, baseRef)
	if err != nil {
		return nil, nil, err
	}
	adeMux.lanes = append(adeMux.lanes, lane)

	wsID := mm.NextWSID
	mm.NextWSID++
	pane := &muxPane{
		ID:   mm.nextPaneID(),
		Kind: muxPaneAgent,
		Lane: lane,
	}
	wsTitle := strings.TrimSpace(title)
	if wsTitle == "" {
		if isolation == adeLaneWorktree && strings.TrimSpace(branch) != "" {
			wsTitle = strings.TrimPrefix(strings.TrimSpace(branch), "ade/")
		} else {
			wsTitle = fmt.Sprintf("ws-%d", wsID)
		}
	}
	ws := &muxWorkspace{
		ID:           wsID,
		Title:        wsTitle,
		Isolation:    isolation,
		WorkRoot:     strings.TrimSpace(workRoot),
		Branch:       strings.TrimSpace(branch),
		BaseRef:      strings.TrimSpace(baseRef),
		Root:         &muxNode{Pane: pane},
		ActivePaneID: pane.ID,
		Review:       lane.Review,
	}
	mm.Workspaces = append(mm.Workspaces, ws)
	mm.ActiveWSID = wsID
	a.focusMuxPane(pane)
	a.syncDaemonState(false)
	return ws, lane, nil
}

func (a *App) allocateADELaneStruct(title, agentID string, isolation adeLaneIsolation, workRoot, branch, baseRef string) (*adeLane, error) {
	m := a.ensureADEMux()
	id := m.nextLaneID
	if id <= 0 {
		id = len(m.lanes) + 1
	}
	m.nextLaneID = id + 1

	st := a.newACPStateForAgent(agentID)
	st.open = true

	var rev *agentReviewState
	if isolation == adeLaneWorktree {
		rev = a.newAgentReviewState()
		if rev != nil && rev.Session != nil && strings.TrimSpace(workRoot) != "" {
			rev.Session.ID = strings.TrimSpace(workRoot)
		}
	}
	return &adeLane{
		ID:           id,
		Title:        strings.TrimSpace(title),
		Isolation:    isolation,
		WorkRoot:     strings.TrimSpace(workRoot),
		Branch:       strings.TrimSpace(branch),
		BaseRef:      strings.TrimSpace(baseRef),
		ACP:          st,
		Review:       rev,
		LastActivity: time.Now(),
	}, nil
}

func (a *App) switchMuxWorkspace(wsID int) bool {
	mm := a.ensureMux()
	ws := mm.findWorkspace(wsID)
	if ws == nil {
		return false
	}
	mm.ActiveWSID = ws.ID
	if ap := ws.activePane(); ap != nil {
		a.focusMuxPane(ap)
	} else {
		a.syncLegacyADEFromMux()
		a.invalidate()
	}
	return true
}

func (a *App) stepMuxWorkspace(delta int) {
	mm := a.ensureMux()
	if len(mm.Workspaces) <= 1 {
		return
	}
	cur := 0
	for i, ws := range mm.Workspaces {
		if ws.ID == mm.ActiveWSID {
			cur = i
			break
		}
	}
	next := (cur + delta%len(mm.Workspaces) + len(mm.Workspaces)) % len(mm.Workspaces)
	a.switchMuxWorkspace(mm.Workspaces[next].ID)
}

func (a *App) switchMuxSlot(slot int) {
	mm := a.ensureMux()
	idx := slot - 1
	if idx < 0 {
		return
	}
	// If multiple workspaces exist, Alt+1..9 switches workspace tabs.
	// If only 1 workspace exists with multiple panes, Alt+1..9 focuses pane #N directly!
	if len(mm.Workspaces) > 1 {
		if idx < len(mm.Workspaces) {
			a.switchMuxWorkspace(mm.Workspaces[idx].ID)
		}
		return
	}
	ws := mm.activeWorkspace()
	if ws == nil {
		return
	}
	leaves := ws.leaves()
	if idx < len(leaves) {
		a.focusMuxPane(leaves[idx])
	}
}

// splitActiveMuxPane splits the active pane along axis creating a new pane of kind.
func (a *App) splitActiveMuxPane(axis splitAxis, kind muxPaneKind) (*muxPane, error) {
	mm := a.ensureMux()
	ws := mm.activeWorkspace()
	if ws == nil {
		return nil, fmt.Errorf("no active workspace")
	}
	leaves := ws.leaves()
	if len(leaves) >= muxMaxPanesPerWS {
		err := fmt.Errorf("maximum of %d panes per workspace reached", muxMaxPanesPerWS)
		a.notify(err.Error())
		return nil, err
	}
	ap := ws.activePane()
	if ap == nil {
		return nil, fmt.Errorf("no active pane")
	}

	var newPane *muxPane
	if kind == muxPaneAgent {
		if a.readOnly {
			a.promptTrustFolder(a.root, true)
			return nil, fmt.Errorf("workspace is read-only")
		}
		adeMux := a.ensureADEMux()
		if len(adeMux.lanes) >= adeMux.maxLanes {
			err := fmt.Errorf("maximum of %d agent lanes reached", adeMux.maxLanes)
			a.notify(err.Error())
			return nil, err
		}
		lane, err := a.allocateADELaneStruct("", "", ws.Isolation, ws.WorkRoot, ws.Branch, ws.BaseRef)
		if err != nil {
			a.notify(err.Error())
			return nil, err
		}
		if ws.Isolation == adeLaneWorktree && ws.Review != nil {
			lane.Review = ws.Review
		}
		adeMux.lanes = append(adeMux.lanes, lane)
		newPane = a.newMuxPane(muxPaneAgent, lane)
	} else {
		newPane = a.newMuxPane(kind, nil)
	}

	ws.ZoomedPaneID = 0
	ratio := 0.5
	if ap.Kind == muxPaneAgent && kind != muxPaneAgent && axis == splitHorizontal {
		ratio = 0.52
	}
	ws.Root.splitLeaf(ap.ID, axis, newPane, ratio)
	a.focusMuxPane(newPane)
	a.syncDaemonState(false)
	return newPane, nil
}

// focusOrOpenMuxPaneKind focuses an existing pane of kind in the active workspace,
// or splits one open cleanly alongside the active pane.
func (a *App) focusOrOpenMuxPaneKind(kind muxPaneKind, focus bool) *muxPane {
	ws := a.activeMuxWorkspace()
	if ws == nil {
		return nil
	}
	if existing := ws.findPaneByKind(kind); existing != nil {
		if ws.ZoomedPaneID != 0 && ws.ZoomedPaneID != existing.ID {
			ws.ZoomedPaneID = 0
		}
		if kind == muxPaneTerminal {
			a.startMuxTerminalPane(ws, existing)
		}
		if focus {
			a.focusMuxPane(existing)
		} else {
			a.syncLegacyADEFromMux()
			a.invalidate()
		}
		return existing
	}

	// Pick smart split direction: horizontal by default; vertical if workspace is narrow
	// or already has >=2 columns and opening Terminal.
	axis := splitHorizontal
	w, _ := a.screen.Size()
	if kind == muxPaneTerminal && (w < 110 || len(ws.leaves()) >= 2) {
		axis = splitVertical
	}
	prevActive := ws.activePane()
	np, err := a.splitActiveMuxPane(axis, kind)
	if err != nil {
		return nil
	}
	if kind == muxPaneTerminal {
		a.startMuxTerminalPane(ws, np)
	}
	if !focus && prevActive != nil {
		a.focusMuxPane(prevActive)
	}
	return np
}

func (a *App) toggleMuxZoom() {
	ws := a.activeMuxWorkspace()
	if ws == nil {
		return
	}
	ap := ws.activePane()
	if ap == nil {
		return
	}
	if len(ws.leaves()) <= 1 && ws.ZoomedPaneID == 0 {
		a.notify("Zoom applies when multiple panes are open")
		return
	}
	if ws.ZoomedPaneID != 0 {
		ws.ZoomedPaneID = 0
		a.notify("Restored split layout")
	} else {
		ws.ZoomedPaneID = ap.ID
		a.notify("Zoomed " + muxPaneEffectiveTitle(a, ap))
	}
	a.syncLegacyADEFromMux()
	a.invalidate()
}

func (a *App) closeMuxPane(paneID int, force bool) {
	mm := a.ensureMux()
	ws, target := mm.findPaneLocation(paneID)
	if ws == nil || target == nil {
		return
	}
	leaves := ws.leaves()

	// Guard running Agent turn before closing.
	if target.Kind == muxPaneAgent && target.Lane != nil && target.Lane.ACP != nil && target.Lane.ACP.turnActive && !force {
		a.choose("Close running "+a.laneDisplayName(target.Lane)+"?", []item{
			{Label: "Close & Stop Agent", Detail: "Cancel running turn and close pane", Action: func() {
				a.closeMuxPane(paneID, true)
			}},
			{Label: "Cancel"},
		})
		return
	}

	// Last remaining Agent lane globally: reset its transcript instead of deleting it.
	if target.Kind == muxPaneAgent && target.Lane != nil && a.acpLaneCount() <= 1 {
		a.withACPSession(target.Lane.ACP, func() {
			a.saveACPSessionSnapshot()
			a.stopACPSession(true)
		})
		a.removeAllADEPermissionsForLane(target.Lane.ID)
		a.resetLaneTranscript(target.Lane)
		a.notify("Reset " + a.laneDisplayName(target.Lane))
		a.syncDaemonState(false)
		a.invalidate()
		return
	}

	// Last pane in the last workspace: reset Agent session instead of leaving empty screen.
	if len(leaves) <= 1 && len(mm.Workspaces) <= 1 {
		if target.Kind == muxPaneAgent && target.Lane != nil {
			a.withACPSession(target.Lane.ACP, func() {
				a.saveACPSessionSnapshot()
				a.stopACPSession(true)
			})
			a.removeAllADEPermissionsForLane(target.Lane.ID)
			a.resetLaneTranscript(target.Lane)
			a.notify("Reset " + a.laneDisplayName(target.Lane))
			a.syncDaemonState(false)
			a.invalidate()
			return
		}
		// Replace non-agent sole pane with an Agent pane.
		lane := a.activeADELane()
		if lane == nil {
			var err error
			lane, err = a.allocateADELaneStruct("", "", ws.Isolation, ws.WorkRoot, ws.Branch, ws.BaseRef)
			if err != nil {
				return
			}
			a.ensureADEMux().lanes = append(a.ensureADEMux().lanes, lane)
		}
		np := a.newMuxPane(muxPaneAgent, lane)
		ws.Root = &muxNode{Pane: np}
		ws.ActivePaneID = np.ID
		ws.ZoomedPaneID = 0
		a.focusMuxPane(np)
		return
	}

	// Teardown pane resources.
	a.teardownMuxPaneResources(target)

	// Last pane in a non-last workspace -> close the entire workspace tab.
	if len(leaves) <= 1 {
		a.removeMuxWorkspaceEntry(ws.ID)
		return
	}

	newRoot, _, nextID := removeMuxLeaf(ws.Root, target.ID)
	ws.Root = newRoot
	if ws.ZoomedPaneID == target.ID {
		ws.ZoomedPaneID = 0
	}
	if ws.ActivePaneID == target.ID {
		if nextPane := ws.findPane(nextID); nextPane != nil {
			a.focusMuxPane(nextPane)
		} else if ap := ws.activePane(); ap != nil {
			a.focusMuxPane(ap)
		}
	} else {
		a.syncLegacyADEFromMux()
		a.invalidate()
	}
	a.syncDaemonState(false)
}

func (a *App) teardownMuxPaneResources(p *muxPane) {
	if p == nil {
		return
	}
	switch p.Kind {
	case muxPaneAgent:
		if p.Lane != nil && p.Lane.ACP != nil {
			a.withACPSession(p.Lane.ACP, func() {
				a.saveACPSessionSnapshot()
				a.stopACPSession(true)
			})
			a.removeAllADEPermissionsForLane(p.Lane.ID)
		}
		if p.Lane != nil && a.adeMux != nil {
			kept := a.adeMux.lanes[:0]
			for _, l := range a.adeMux.lanes {
				if l != nil && l.ID != p.Lane.ID {
					kept = append(kept, l)
				}
			}
			a.adeMux.lanes = kept
		}
	case muxPaneTerminal:
		if p.TermPane != nil {
			for _, tab := range append([]*terminalTab(nil), p.TermPane.Terms...) {
				if tab != nil && !tab.closed {
					a.closeTerminalSession(tab)
				}
			}
		}
	}
}

func (a *App) closeMuxWorkspace(wsID int, force bool) {
	mm := a.ensureMux()
	ws := mm.findWorkspace(wsID)
	if ws == nil {
		return
	}
	if len(mm.Workspaces) <= 1 {
		a.notify("Cannot close the last workspace")
		return
	}
	if !force {
		running := 0
		for _, l := range ws.agentLanes() {
			if l.ACP != nil && l.ACP.turnActive {
				running++
			}
		}
		if running > 0 {
			a.choose(fmt.Sprintf("Close workspace %q with %d running agent(s)?", ws.displayTitle(a.root), running), []item{
				{Label: "Close Workspace", Detail: "Stop running agents and close tab", Action: func() {
					a.closeMuxWorkspace(wsID, true)
				}},
				{Label: "Cancel"},
			})
			return
		}
	}
	for _, p := range ws.leaves() {
		a.teardownMuxPaneResources(p)
	}
	a.removeMuxWorkspaceEntry(wsID)
}

func (a *App) removeMuxWorkspaceEntry(wsID int) {
	mm := a.ensureMux()
	idx := -1
	for i, ws := range mm.Workspaces {
		if ws.ID == wsID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return
	}
	title := mm.Workspaces[idx].displayTitle(a.root)
	mm.Workspaces = append(mm.Workspaces[:idx], mm.Workspaces[idx+1:]...)
	if mm.ActiveWSID == wsID && len(mm.Workspaces) > 0 {
		nextIdx := min(idx, len(mm.Workspaces)-1)
		a.switchMuxWorkspace(mm.Workspaces[nextIdx].ID)
	} else {
		a.syncLegacyADEFromMux()
		a.invalidate()
	}
	a.notify("Closed workspace " + title)
	a.syncDaemonState(false)
}

func (a *App) navigateMuxDir(dir muxNavDir) bool {
	ws := a.activeMuxWorkspace()
	if ws == nil {
		return false
	}
	if ws.ZoomedPaneID != 0 {
		// When zoomed, stepping left/right/up/down cycles through workspace panes seamlessly.
		leaves := ws.leaves()
		if len(leaves) <= 1 {
			return false
		}
		cur := 0
		for i, p := range leaves {
			if p.ID == ws.ActivePaneID {
				cur = i
				break
			}
		}
		delta := 1
		if dir == muxDirLeft || dir == muxDirUp {
			delta = -1
		}
		next := leaves[(cur+delta+len(leaves))%len(leaves)]
		a.focusMuxPane(next)
		return true
	}
	ap := ws.activePane()
	if ap == nil {
		return false
	}
	nb := spatialMuxNeighbor(ws.leaves(), ap, dir)
	if nb == nil {
		return false
	}
	a.focusMuxPane(nb)
	return true
}

func (a *App) stepMuxPane(delta int) {
	ws := a.activeMuxWorkspace()
	if ws == nil {
		return
	}
	leaves := ws.leaves()
	if len(leaves) <= 1 {
		return
	}
	cur := 0
	for i, p := range leaves {
		if p.ID == ws.ActivePaneID {
			cur = i
			break
		}
	}
	next := leaves[(cur+delta%len(leaves)+len(leaves))%len(leaves)]
	a.focusMuxPane(next)
}

func (a *App) swapActiveMuxPane() {
	ws := a.activeMuxWorkspace()
	if ws == nil || ws.Root == nil {
		return
	}
	leaves := ws.leaves()
	if len(leaves) <= 1 {
		return
	}
	cur := 0
	for i, p := range leaves {
		if p.ID == ws.ActivePaneID {
			cur = i
			break
		}
	}
	next := leaves[(cur+1)%len(leaves)]
	if swapMuxLeaves(ws.Root, leaves[cur].ID, next.ID) {
		a.invalidate()
	}
}

func (a *App) cycleMuxLayoutPreset() {
	ws := a.activeMuxWorkspace()
	if ws == nil {
		return
	}
	leaves := ws.leaves()
	if len(leaves) < 2 {
		// Auto-split a second Agent pane (or Terminal in read-only) so Alt+Shift+S always feels responsive!
		kind := muxPaneAgent
		if a.readOnly {
			kind = muxPaneTerminal
		}
		if _, err := a.splitActiveMuxPane(splitHorizontal, kind); err != nil {
			return
		}
		leaves = ws.leaves()
	}
	ws.ZoomedPaneID = 0
	ws.Preset = (ws.Preset + 1) % 4
	ws.Root = buildPresetMuxTree(leaves, ws.Preset)
	a.syncLegacyADEFromMux()
	a.notify("Layout: " + muxPresetLabel(ws.Preset))
	a.invalidate()
}

func (a *App) workspaceAggregateStatus(ws *muxWorkspace, ascii bool) (glyph string, colorKind string) {
	if ws == nil {
		return "", ""
	}
	hasRunning := false
	hasUnread := false
	hasError := false
	frame := 0
	for _, l := range ws.agentLanes() {
		if l.ACP == nil {
			continue
		}
		if acpLanePendingPermCount(l.ACP) > 0 {
			if ascii {
				return "!", "warning"
			}
			return "⚠", "warning"
		}
		if l.ACP.turnActive || l.ACP.state.Busy() {
			hasRunning = true
			frame = l.ACP.animFrame
		}
		if l.Unread {
			hasUnread = true
		}
		if l.ACP.state == acp.StateError {
			hasError = true
		}
	}
	if hasRunning {
		return acpSpinnerGlyph(frame, ascii), "accent"
	}
	if hasError {
		if ascii {
			return "x", "danger"
		}
		return "✕", "danger"
	}
	if hasUnread {
		if ascii {
			return "*", "info"
		}
		return "●", "info"
	}
	return "", ""
}
