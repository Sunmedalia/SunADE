package ui

import (
	"math"
	"strings"
)

type muxPaneKind uint8

const (
	muxPaneAgent muxPaneKind = iota
	muxPaneTerminal
	muxPaneCode
	muxPaneReview
	muxPaneOverview
)

type muxNavDir uint8

const (
	muxDirLeft muxNavDir = iota
	muxDirRight
	muxDirUp
	muxDirDown
)

type muxLayoutPreset uint8

const (
	muxPresetMainLeft muxLayoutPreset = iota
	muxPresetEqualH
	muxPresetEqualV
	muxPresetGrid
)

const (
	muxMinPaneW      = 22
	muxMinPaneH      = 6
	muxMaxPanesPerWS = 8
	muxMinRatio      = 0.18
	muxMaxRatio      = 0.82
)

func muxPaneKindLabel(k muxPaneKind) string {
	switch k {
	case muxPaneAgent:
		return "Agent"
	case muxPaneTerminal:
		return "Terminal"
	case muxPaneCode:
		return "Code"
	case muxPaneReview:
		return "Review"
	case muxPaneOverview:
		return "Overview"
	default:
		return "Pane"
	}
}

func muxPresetLabel(p muxLayoutPreset) string {
	switch p {
	case muxPresetEqualH:
		return "Columns"
	case muxPresetEqualV:
		return "Rows"
	case muxPresetGrid:
		return "Grid"
	default:
		return "Main+Stack"
	}
}

type muxPane struct {
	ID         int
	Kind       muxPaneKind
	Title      string
	Lane       *adeLane // muxPaneAgent
	TermPane   *pane    // muxPaneTerminal (wraps existing paneKind=paneTerminal)
	EditorPane *pane    // muxPaneCode (wraps existing paneKind=paneEditor)

	// Per-frame transient geometry (reset each frame).
	OuterRect rect
	InnerRect rect
	CloseBtnR rect
	ZoomBtnR  rect
	Collapsed bool
}

func (p *muxPane) clearFrameRects() {
	if p == nil {
		return
	}
	p.OuterRect = rect{}
	p.InnerRect = rect{}
	p.CloseBtnR = rect{}
	p.ZoomBtnR = rect{}
	p.Collapsed = true
	if p.Lane != nil {
		p.Lane.PaneRect = rect{}
		if p.Lane.ACP != nil {
			clearACPLayoutRects(p.Lane.ACP)
		}
	}
}

func (p *muxPane) minOuterSize() (int, int) {
	if p == nil {
		return muxMinPaneW, muxMinPaneH
	}
	switch p.Kind {
	case muxPaneAgent:
		return 28, 7
	case muxPaneCode:
		return 28, muxMinPaneH
	case muxPaneTerminal:
		return 24, 6
	case muxPaneReview:
		return 24, 6
	default:
		return 24, muxMinPaneH
	}
}

type muxNode struct {
	Axis   splitAxis
	Ratio  float64
	First  *muxNode
	Second *muxNode
	Pane   *muxPane
}

func (n *muxNode) isLeaf() bool {
	return n != nil && n.Pane != nil
}

type muxDivider struct {
	Node   *muxNode
	Axis   splitAxis
	Rect   rect
	Bounds rect
}

func clampMuxRatio(r float64) float64 {
	if math.IsNaN(r) || math.IsInf(r, 0) || r <= 0 {
		return 0.5
	}
	if r < muxMinRatio {
		return muxMinRatio
	}
	if r > muxMaxRatio {
		return muxMaxRatio
	}
	return r
}

func (n *muxNode) collectLeaves(out *[]*muxPane) {
	if n == nil {
		return
	}
	if n.isLeaf() {
		*out = append(*out, n.Pane)
		return
	}
	n.First.collectLeaves(out)
	n.Second.collectLeaves(out)
}

func (n *muxNode) leaves() []*muxPane {
	if n == nil {
		return nil
	}
	var out []*muxPane
	n.collectLeaves(&out)
	return out
}

func (n *muxNode) findLeaf(id int) *muxNode {
	if n == nil || id <= 0 {
		return nil
	}
	if n.isLeaf() {
		if n.Pane.ID == id {
			return n
		}
		return nil
	}
	if got := n.First.findLeaf(id); got != nil {
		return got
	}
	return n.Second.findLeaf(id)
}

func (n *muxNode) containsPane(id int) bool {
	return n.findLeaf(id) != nil
}

func (n *muxNode) findPane(id int) *muxPane {
	if leaf := n.findLeaf(id); leaf != nil {
		return leaf.Pane
	}
	return nil
}

func (n *muxNode) findParent(target *muxNode) (*muxNode, bool) {
	if n == nil || target == nil || n.isLeaf() {
		return nil, false
	}
	if n.First == target {
		return n, true
	}
	if n.Second == target {
		return n, false
	}
	if p, isFirst := n.First.findParent(target); p != nil {
		return p, isFirst
	}
	return n.Second.findParent(target)
}

func (n *muxNode) splitLeaf(targetID int, axis splitAxis, newPane *muxPane, ratio float64) bool {
	if n == nil || newPane == nil {
		return false
	}
	leaf := n.findLeaf(targetID)
	if leaf == nil {
		return false
	}
	existing := leaf.Pane
	leaf.Pane = nil
	leaf.Axis = axis
	leaf.Ratio = clampMuxRatio(ratio)
	leaf.First = &muxNode{Pane: existing}
	leaf.Second = &muxNode{Pane: newPane}
	return true
}

func removeMuxLeaf(root *muxNode, targetID int) (newRoot *muxNode, removed *muxPane, nextFocusID int) {
	if root == nil {
		return nil, nil, 0
	}
	if root.isLeaf() {
		if root.Pane.ID == targetID {
			return nil, root.Pane, 0
		}
		return root, nil, root.Pane.ID
	}
	target := root.findLeaf(targetID)
	if target == nil {
		return root, nil, 0
	}
	parent, isFirst := root.findParent(target)
	if parent == nil {
		return root, nil, 0
	}
	sibling := parent.Second
	if !isFirst {
		sibling = parent.First
	}
	removed = target.Pane
	if sibLeaves := sibling.leaves(); len(sibLeaves) > 0 {
		nextFocusID = sibLeaves[0].ID
	}
	if parent == root {
		return sibling, removed, nextFocusID
	}
	gp, parentIsFirst := root.findParent(parent)
	if gp != nil {
		if parentIsFirst {
			gp.First = sibling
		} else {
			gp.Second = sibling
		}
	}
	return root, removed, nextFocusID
}

func swapMuxLeaves(root *muxNode, idA, idB int) bool {
	if root == nil || idA == idB {
		return false
	}
	a := root.findLeaf(idA)
	b := root.findLeaf(idB)
	if a == nil || b == nil {
		return false
	}
	a.Pane, b.Pane = b.Pane, a.Pane
	return true
}

func (n *muxNode) minSize() (int, int) {
	if n == nil {
		return 0, 0
	}
	if n.isLeaf() {
		return n.Pane.minOuterSize()
	}
	w1, h1 := n.First.minSize()
	w2, h2 := n.Second.minSize()
	if n.Axis == splitHorizontal {
		return w1 + w2, max(h1, h2)
	}
	return max(w1, w2), h1 + h2
}

// layoutMuxTree assigns OuterRect/InnerRect to every visible leaf pane in root
// within area, recording interactive border dividers. If zoomedID matches a leaf,
// only that leaf fills area. When area is too small for a branch, it collapses
// non-destructively to the branch containing activeID.
func layoutMuxTree(root *muxNode, area rect, activeID, zoomedID int, dividers *[]muxDivider) {
	if root == nil {
		return
	}
	for _, p := range root.leaves() {
		p.clearFrameRects()
	}
	if area.W <= 0 || area.H <= 0 {
		return
	}
	if zoomedID > 0 {
		if zp := root.findPane(zoomedID); zp != nil {
			assignMuxLeafRect(zp, area)
			return
		}
	}
	layoutMuxNode(root, area, activeID, dividers)
}

func assignMuxLeafRect(p *muxPane, outer rect) {
	if p == nil || outer.W <= 0 || outer.H <= 0 {
		return
	}
	p.OuterRect = outer
	p.Collapsed = false
	if outer.W >= 12 && outer.H >= 5 {
		p.InnerRect = rect{outer.X + 1, outer.Y + 1, outer.W - 2, outer.H - 2}
	} else {
		p.InnerRect = outer
	}
}

func layoutMuxNode(n *muxNode, area rect, activeID int, dividers *[]muxDivider) {
	if n == nil || area.W <= 0 || area.H <= 0 {
		return
	}
	if n.isLeaf() {
		assignMuxLeafRect(n.Pane, area)
		return
	}

	minW1, minH1 := n.First.minSize()
	minW2, minH2 := n.Second.minSize()
	if n.Axis == splitHorizontal {
		if area.W < minW1+minW2 {
			// Non-destructive narrow collapse: favor the side containing activeID.
			if n.Second.containsPane(activeID) {
				layoutMuxNode(n.Second, area, activeID, dividers)
			} else {
				layoutMuxNode(n.First, area, activeID, dividers)
			}
			return
		}
		firstW := int(math.Round(float64(area.W) * clampMuxRatio(n.Ratio)))
		firstW = max(minW1, min(area.W-minW2, firstW))
		secondW := area.W - firstW
		r1 := rect{area.X, area.Y, firstW, area.H}
		r2 := rect{area.X + firstW, area.Y, secondW, area.H}
		if dividers != nil {
			// 2-cell seam along shared right/left frame border, skipping top border row
			// so close/zoom buttons remain crisp click targets.
			divY := area.Y + 1
			divH := max(1, area.H-2)
			*dividers = append(*dividers, muxDivider{
				Node:   n,
				Axis:   splitHorizontal,
				Rect:   rect{area.X + firstW - 1, divY, 2, divH},
				Bounds: area,
			})
		}
		layoutMuxNode(n.First, r1, activeID, dividers)
		layoutMuxNode(n.Second, r2, activeID, dividers)
		return
	}

	// splitVertical
	if area.H < minH1+minH2 {
		if n.Second.containsPane(activeID) {
			layoutMuxNode(n.Second, area, activeID, dividers)
		} else {
			layoutMuxNode(n.First, area, activeID, dividers)
		}
		return
	}
	firstH := int(math.Round(float64(area.H) * clampMuxRatio(n.Ratio)))
	firstH = max(minH1, min(area.H-minH2, firstH))
	secondH := area.H - firstH
	r1 := rect{area.X, area.Y, area.W, firstH}
	r2 := rect{area.X, area.Y + firstH, area.W, secondH}
	if dividers != nil {
		// Drag on bottom border of First (never swallowing top-bar buttons of Second).
		*dividers = append(*dividers, muxDivider{
			Node:   n,
			Axis:   splitVertical,
			Rect:   rect{area.X + 1, area.Y + firstH - 1, max(1, area.W-2), 1},
			Bounds: area,
		})
	}
	layoutMuxNode(n.First, r1, activeID, dividers)
	layoutMuxNode(n.Second, r2, activeID, dividers)
}

// spatialMuxNeighbor picks the closest visible pane in the requested direction
// using edge adjacency, orthogonal overlap, and center-to-center distance.
func spatialMuxNeighbor(leaves []*muxPane, from *muxPane, dir muxNavDir) *muxPane {
	if from == nil || from.Collapsed || from.OuterRect.W <= 0 {
		return nil
	}
	fr := from.OuterRect
	fcx := fr.X + fr.W/2
	fcy := fr.Y + fr.H/2

	var best *muxPane
	bestScore := math.MaxFloat64

	for _, cand := range leaves {
		if cand == nil || cand == from || cand.Collapsed || cand.OuterRect.W <= 0 || cand.OuterRect.H <= 0 {
			continue
		}
		cr := cand.OuterRect
		ccx := cr.X + cr.W/2
		ccy := cr.Y + cr.H/2

		var primaryGap int
		var overlap int
		var orthoDist int
		switch dir {
		case muxDirLeft:
			if cr.X+cr.W > fr.X+1 {
				continue
			}
			primaryGap = max(0, fr.X-(cr.X+cr.W))
			overlap = min(fr.Y+fr.H, cr.Y+cr.H) - max(fr.Y, cr.Y)
			orthoDist = absInt(fcy - ccy)
		case muxDirRight:
			if cr.X < fr.X+fr.W-1 {
				continue
			}
			primaryGap = max(0, cr.X-(fr.X+fr.W))
			overlap = min(fr.Y+fr.H, cr.Y+cr.H) - max(fr.Y, cr.Y)
			orthoDist = absInt(fcy - ccy)
		case muxDirUp:
			if cr.Y+cr.H > fr.Y+1 {
				continue
			}
			primaryGap = max(0, fr.Y-(cr.Y+cr.H))
			overlap = min(fr.X+fr.W, cr.X+cr.W) - max(fr.X, cr.X)
			orthoDist = absInt(fcx - ccx)
		case muxDirDown:
			if cr.Y < fr.Y+fr.H-1 {
				continue
			}
			primaryGap = max(0, cr.Y-(fr.Y+fr.H))
			overlap = min(fr.X+fr.W, cr.X+cr.W) - max(fr.X, cr.X)
			orthoDist = absInt(fcx - ccx)
		}

		// Strongly prefer directly overlapping adjacent panes, then minimal orthogonal distance.
		overlapPenalty := 0.0
		if overlap <= 0 {
			overlapPenalty = 10000.0
		}
		score := float64(primaryGap)*200.0 + overlapPenalty + float64(orthoDist)*2.0 - float64(max(0, overlap))*0.25
		if score < bestScore {
			bestScore = score
			best = cand
		}
	}
	return best
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// resizeMuxPane walks up from targetID to find the nearest ancestor split along
// the axis of dir and nudges its Ratio by delta.
func resizeMuxPane(root *muxNode, targetID int, dir muxNavDir, step float64) bool {
	if root == nil {
		return false
	}
	leaf := root.findLeaf(targetID)
	if leaf == nil {
		return false
	}
	wantAxis := splitHorizontal
	if dir == muxDirUp || dir == muxDirDown {
		wantAxis = splitVertical
	}
	cur := leaf
	for {
		parent, isFirst := root.findParent(cur)
		if parent == nil {
			return false
		}
		if parent.Axis == wantAxis {
			delta := step
			switch dir {
			case muxDirLeft, muxDirUp:
				if isFirst {
					delta = -step
				} else {
					delta = -step
				}
			case muxDirRight, muxDirDown:
				delta = step
			}
			next := clampMuxRatio(parent.Ratio + delta)
			if math.Abs(next-parent.Ratio) < 0.001 {
				return false
			}
			parent.Ratio = next
			return true
		}
		cur = parent
	}
}

// buildPresetMuxTree arranges leaves into a clean preset topology without
// dropping or recreating any pane state.
func buildPresetMuxTree(leaves []*muxPane, preset muxLayoutPreset) *muxNode {
	if len(leaves) == 0 {
		return nil
	}
	if len(leaves) == 1 {
		return &muxNode{Pane: leaves[0]}
	}
	buildChain := func(items []*muxPane, axis splitAxis) *muxNode {
		if len(items) == 1 {
			return &muxNode{Pane: items[0]}
		}
		ratio := 1.0 / float64(len(items))
		return &muxNode{
			Axis:   axis,
			Ratio:  clampMuxRatio(ratio),
			First:  &muxNode{Pane: items[0]},
			Second: buildPresetMuxTreeChain(items[1:], axis),
		}
	}
	switch preset {
	case muxPresetEqualH:
		return buildChain(leaves, splitHorizontal)
	case muxPresetEqualV:
		return buildChain(leaves, splitVertical)
	case muxPresetGrid:
		mid := (len(leaves) + 1) / 2
		top := buildChain(leaves[:mid], splitHorizontal)
		bot := buildChain(leaves[mid:], splitHorizontal)
		return &muxNode{
			Axis:   splitVertical,
			Ratio:  0.5,
			First:  top,
			Second: bot,
		}
	default: // muxPresetMainLeft: first pane 55% left, remaining stacked right
		return &muxNode{
			Axis:   splitHorizontal,
			Ratio:  0.55,
			First:  &muxNode{Pane: leaves[0]},
			Second: buildChain(leaves[1:], splitVertical),
		}
	}
}

func buildPresetMuxTreeChain(items []*muxPane, axis splitAxis) *muxNode {
	if len(items) == 0 {
		return nil
	}
	if len(items) == 1 {
		return &muxNode{Pane: items[0]}
	}
	ratio := 1.0 / float64(len(items))
	return &muxNode{
		Axis:   axis,
		Ratio:  clampMuxRatio(ratio),
		First:  &muxNode{Pane: items[0]},
		Second: buildPresetMuxTreeChain(items[1:], axis),
	}
}

func muxPaneEffectiveTitle(a *App, p *muxPane) string {
	if p == nil {
		return ""
	}
	if strings.TrimSpace(p.Title) != "" {
		return strings.TrimSpace(p.Title)
	}
	switch p.Kind {
	case muxPaneAgent:
		if p.Lane != nil {
			return a.laneTabLabel(p.Lane)
		}
		return "Agent"
	case muxPaneTerminal:
		if p.TermPane != nil && p.TermPane.ActiveTerm != nil {
			return p.TermPane.ActiveTerm.displayName(a.cfg.Shell)
		}
		return "Terminal"
	case muxPaneCode:
		if p.EditorPane != nil && p.EditorPane.ActiveDoc != nil {
			return p.EditorPane.ActiveDoc.Name()
		}
		return "Code"
	case muxPaneReview:
		return "Review"
	case muxPaneOverview:
		return "Overview"
	default:
		return muxPaneKindLabel(p.Kind)
	}
}
