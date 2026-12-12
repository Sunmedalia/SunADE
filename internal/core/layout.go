package core

import (
	"fmt"
	"math"
)

// Rect is a screen-space rectangle in terminal cells.
type Rect struct {
	X, Y, W, H int
}

// Contains reports whether (x, y) lies inside r.
func (r Rect) Contains(x, y int) bool {
	return x >= r.X && x < r.X+r.W && y >= r.Y && y < r.Y+r.H
}

// PaneKind identifies the role of a pane in a workspace.
type PaneKind string

const (
	PaneAgent    PaneKind = "agent"
	PaneTerminal PaneKind = "terminal"
	PaneDiff     PaneKind = "diff"
	PaneFiles    PaneKind = "files"
	PaneConfig   PaneKind = "config"
)

// NormalizePaneKind maps aliases (including legacy "code" / "review") to canonical PaneKind values.
func NormalizePaneKind(raw string) (PaneKind, bool) {
	switch raw {
	case "agent", "ai", "chat":
		return PaneAgent, true
	case "terminal", "term", "shell", "sh":
		return PaneTerminal, true
	case "diff", "review":
		return PaneDiff, true
	case "files", "file", "code", "viewer":
		return PaneFiles, true
	case "config", "settings":
		return PaneConfig, true
	default:
		return "", false
	}
}

// SplitAxis indicates how a split node divides space.
type SplitAxis uint8

const (
	SplitHorizontal SplitAxis = iota // side-by-side (left | right)
	SplitVertical                    // stacked (top / bottom)
)

// NavDir is a cardinal navigation or resize direction.
type NavDir uint8

const (
	DirLeft NavDir = iota
	DirRight
	DirUp
	DirDown
)

// LayoutPreset names a structured multi-pane arrangement.
type LayoutPreset string

const (
	PresetSingle   LayoutPreset = "single"
	PresetMainLeft LayoutPreset = "main-left"
	PresetEvenH    LayoutPreset = "even-h"
	PresetEvenV    LayoutPreset = "even-v"
	PresetGrid     LayoutPreset = "grid"
)

// LayoutNode is a binary space partitioning (BSP) tree node.
// Leaf nodes carry PaneID > 0; branch nodes carry Left/Right children and a Ratio in [0.15, 0.85].
type LayoutNode struct {
	PaneID int
	Axis   SplitAxis
	Ratio  float64
	Left   *LayoutNode
	Right  *LayoutNode

	// Computed during Layout().
	Bounds Rect
}

// Divider describes a 1-cell draggable separator between two split children.
type Divider struct {
	Node   *LayoutNode
	Axis   SplitAxis
	Bounds Rect
	Rect   Rect
}

func (n *LayoutNode) IsLeaf() bool {
	return n != nil && n.Left == nil && n.Right == nil
}

func (n *LayoutNode) LeafIDs() []int {
	if n == nil {
		return nil
	}
	if n.IsLeaf() {
		return []int{n.PaneID}
	}
	out := n.Left.LeafIDs()
	return append(out, n.Right.LeafIDs()...)
}

func (n *LayoutNode) FindLeaf(paneID int) *LayoutNode {
	if n == nil {
		return nil
	}
	if n.IsLeaf() {
		if n.PaneID == paneID {
			return n
		}
		return nil
	}
	if found := n.Left.FindLeaf(paneID); found != nil {
		return found
	}
	return n.Right.FindLeaf(paneID)
}

func clampRatio(r float64) float64 {
	if r < 0.15 {
		return 0.15
	}
	if r > 0.85 {
		return 0.85
	}
	return r
}

// SplitLeaf replaces the leaf matching targetPaneID with a split node containing
// the original leaf on the Left and newPaneID on the Right.
func (n *LayoutNode) SplitLeaf(targetPaneID int, axis SplitAxis, newPaneID int, ratio float64) bool {
	return n.SplitLeafAt(targetPaneID, axis, newPaneID, ratio, false)
}

// SplitLeafAt is SplitLeaf with control over placement: newFirst puts the new
// pane on the Left/Top side instead of Right/Bottom.
func (n *LayoutNode) SplitLeafAt(targetPaneID int, axis SplitAxis, newPaneID int, ratio float64, newFirst bool) bool {
	leaf := n.FindLeaf(targetPaneID)
	if leaf == nil {
		return false
	}
	return leaf.wrap(axis, newPaneID, ratio, newFirst)
}

// WrapSubtree finds the smallest subtree whose leaves are exactly leafIDs and
// replaces it in place with a split of {subtree, newPaneID}. It returns false
// when no subtree with that exact leaf set exists anymore.
func (n *LayoutNode) WrapSubtree(leafIDs []int, axis SplitAxis, newPaneID int, ratio float64, newFirst bool) bool {
	if len(leafIDs) == 0 {
		return false
	}
	want := make(map[int]bool, len(leafIDs))
	for _, id := range leafIDs {
		want[id] = true
	}
	target := n.findSubtree(want, len(leafIDs))
	if target == nil {
		return false
	}
	return target.wrap(axis, newPaneID, ratio, newFirst)
}

func (n *LayoutNode) findSubtree(want map[int]bool, size int) *LayoutNode {
	if n == nil {
		return nil
	}
	ids := n.LeafIDs()
	if len(ids) < size {
		return nil
	}
	if len(ids) == size {
		for _, id := range ids {
			if !want[id] {
				return nil
			}
		}
		return n
	}
	if found := n.Left.findSubtree(want, size); found != nil {
		return found
	}
	return n.Right.findSubtree(want, size)
}

// wrap turns n into a split node whose children are (a copy of) the old n and a new leaf.
func (n *LayoutNode) wrap(axis SplitAxis, newPaneID int, ratio float64, newFirst bool) bool {
	old := &LayoutNode{PaneID: n.PaneID, Axis: n.Axis, Ratio: n.Ratio, Left: n.Left, Right: n.Right}
	fresh := &LayoutNode{PaneID: newPaneID}
	n.PaneID = 0
	n.Axis = axis
	n.Ratio = clampRatio(ratio)
	n.Left, n.Right = old, fresh
	if newFirst {
		n.Left, n.Right = fresh, old
	}
	return true
}

// ParentOf returns the split node that holds the leaf paneID as a direct child.
func (n *LayoutNode) ParentOf(paneID int) *LayoutNode {
	if n == nil || n.IsLeaf() {
		return nil
	}
	for _, child := range []*LayoutNode{n.Left, n.Right} {
		if child != nil && child.IsLeaf() && child.PaneID == paneID {
			return n
		}
	}
	if p := n.Left.ParentOf(paneID); p != nil {
		return p
	}
	return n.Right.ParentOf(paneID)
}

// RemoveLeaf removes targetPaneID from the tree and returns the new root and whether removal succeeded.
func RemoveLeaf(root *LayoutNode, targetPaneID int) (*LayoutNode, bool) {
	if root == nil {
		return nil, false
	}
	if root.IsLeaf() {
		if root.PaneID == targetPaneID {
			return nil, true
		}
		return root, false
	}
	if root.Left != nil && root.Left.IsLeaf() && root.Left.PaneID == targetPaneID {
		return root.Right, true
	}
	if root.Right != nil && root.Right.IsLeaf() && root.Right.PaneID == targetPaneID {
		return root.Left, true
	}
	if newLeft, ok := RemoveLeaf(root.Left, targetPaneID); ok {
		root.Left = newLeft
		return root, true
	}
	if newRight, ok := RemoveLeaf(root.Right, targetPaneID); ok {
		root.Right = newRight
		return root, true
	}
	return root, false
}

// Layout computes screen rectangles for every leaf and records 1-cell dividers.
func (n *LayoutNode) Layout(bounds Rect, zoomedPaneID int) (map[int]Rect, []Divider) {
	rects := make(map[int]Rect)
	var dividers []Divider
	if n == nil || bounds.W <= 0 || bounds.H <= 0 {
		return rects, dividers
	}
	if zoomedPaneID > 0 {
		if leaf := n.FindLeaf(zoomedPaneID); leaf != nil {
			leaf.Bounds = bounds
			rects[zoomedPaneID] = bounds
			return rects, nil
		}
	}
	n.layoutRec(bounds, rects, &dividers)
	return rects, dividers
}

func (n *LayoutNode) layoutRec(bounds Rect, rects map[int]Rect, dividers *[]Divider) {
	if n == nil {
		return
	}
	n.Bounds = bounds
	if n.IsLeaf() {
		rects[n.PaneID] = bounds
		return
	}
	ratio := clampRatio(n.Ratio)
	if n.Axis == SplitHorizontal {
		if bounds.W < 3 {
			n.Left.layoutRec(bounds, rects, dividers)
			return
		}
		avail := bounds.W - 1
		leftW := int(math.Round(float64(avail) * ratio))
		if leftW < 1 {
			leftW = 1
		}
		if leftW >= avail {
			leftW = avail - 1
		}
		rightW := avail - leftW
		leftR := Rect{X: bounds.X, Y: bounds.Y, W: leftW, H: bounds.H}
		divR := Rect{X: bounds.X + leftW, Y: bounds.Y, W: 1, H: bounds.H}
		rightR := Rect{X: bounds.X + leftW + 1, Y: bounds.Y, W: rightW, H: bounds.H}
		*dividers = append(*dividers, Divider{Node: n, Axis: SplitHorizontal, Bounds: bounds, Rect: divR})
		n.Left.layoutRec(leftR, rects, dividers)
		n.Right.layoutRec(rightR, rects, dividers)
		return
	}
	// SplitVertical
	if bounds.H < 3 {
		n.Left.layoutRec(bounds, rects, dividers)
		return
	}
	avail := bounds.H - 1
	topH := int(math.Round(float64(avail) * ratio))
	if topH < 1 {
		topH = 1
	}
	if topH >= avail {
		topH = avail - 1
	}
	botH := avail - topH
	topR := Rect{X: bounds.X, Y: bounds.Y, W: bounds.W, H: topH}
	divR := Rect{X: bounds.X, Y: bounds.Y + topH, W: bounds.W, H: 1}
	botR := Rect{X: bounds.X, Y: bounds.Y + topH + 1, W: bounds.W, H: botH}
	*dividers = append(*dividers, Divider{Node: n, Axis: SplitVertical, Bounds: bounds, Rect: divR})
	n.Left.layoutRec(topR, rects, dividers)
	n.Right.layoutRec(botR, rects, dividers)
}

// ResizePane adjusts the nearest ancestor split node along dir's axis.
func ResizePane(root *LayoutNode, paneID int, dir NavDir, delta float64) bool {
	if root == nil || delta <= 0 {
		return false
	}
	wantAxis := SplitHorizontal
	if dir == DirUp || dir == DirDown {
		wantAxis = SplitVertical
	}
	var path []*LayoutNode
	var findPath func(*LayoutNode) bool
	findPath = func(cur *LayoutNode) bool {
		if cur == nil {
			return false
		}
		path = append(path, cur)
		if cur.IsLeaf() {
			if cur.PaneID == paneID {
				return true
			}
			path = path[:len(path)-1]
			return false
		}
		if findPath(cur.Left) || findPath(cur.Right) {
			return true
		}
		path = path[:len(path)-1]
		return false
	}
	if !findPath(root) {
		return false
	}
	for i := len(path) - 2; i >= 0; i-- {
		parent := path[i]
		if parent.Axis != wantAxis {
			continue
		}
		switch dir {
		case DirLeft, DirUp:
			parent.Ratio = clampRatio(parent.Ratio - delta)
		case DirRight, DirDown:
			parent.Ratio = clampRatio(parent.Ratio + delta)
		}
		return true
	}
	return false
}

// NavigateRects picks the best neighbor pane ID from activeID in direction dir.
func NavigateRects(rects map[int]Rect, activeID int, dir NavDir) (int, bool) {
	cur, ok := rects[activeID]
	if !ok {
		return 0, false
	}
	curCX := cur.X + cur.W/2
	curCY := cur.Y + cur.H/2
	bestID := 0
	bestScore := math.MaxFloat64
	for id, r := range rects {
		if id == activeID || r.W <= 0 || r.H <= 0 {
			continue
		}
		cx := r.X + r.W/2
		cy := r.Y + r.H/2
		var primary, secondary int
		switch dir {
		case DirLeft:
			if r.X+r.W > cur.X+1 {
				continue
			}
			primary = cur.X - (r.X + r.W)
			secondary = absInt(cy - curCY)
		case DirRight:
			if r.X < cur.X+cur.W-1 {
				continue
			}
			primary = r.X - (cur.X + cur.W)
			secondary = absInt(cy - curCY)
		case DirUp:
			if r.Y+r.H > cur.Y+1 {
				continue
			}
			primary = cur.Y - (r.Y + r.H)
			secondary = absInt(cx - curCX)
		case DirDown:
			if r.Y < cur.Y+cur.H-1 {
				continue
			}
			primary = r.Y - (cur.Y + cur.H)
			secondary = absInt(cx - curCX)
		}
		if primary < 0 {
			primary = 0
		}
		score := float64(primary)*10 + float64(secondary)
		if score < bestScore {
			bestScore = score
			bestID = id
		}
	}
	return bestID, bestID != 0
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// BuildPresetLayout arranges paneIDs according to preset.
func BuildPresetLayout(paneIDs []int, preset LayoutPreset) (*LayoutNode, error) {
	if len(paneIDs) == 0 {
		return nil, fmt.Errorf("cannot build layout with zero panes")
	}
	if len(paneIDs) == 1 {
		return &LayoutNode{PaneID: paneIDs[0]}, nil
	}
	switch preset {
	case PresetMainLeft:
		return &LayoutNode{
			Axis:  SplitHorizontal,
			Ratio: 0.54,
			Left:  &LayoutNode{PaneID: paneIDs[0]},
			Right: buildBalancedChain(paneIDs[1:], SplitVertical),
		}, nil
	case PresetEvenH:
		return buildBalancedChain(paneIDs, SplitHorizontal), nil
	case PresetEvenV:
		return buildBalancedChain(paneIDs, SplitVertical), nil
	case PresetGrid:
		if len(paneIDs) == 2 {
			return buildBalancedChain(paneIDs, SplitHorizontal), nil
		}
		mid := (len(paneIDs) + 1) / 2
		return &LayoutNode{
			Axis:  SplitVertical,
			Ratio: 0.5,
			Left:  buildBalancedChain(paneIDs[:mid], SplitHorizontal),
			Right: buildBalancedChain(paneIDs[mid:], SplitHorizontal),
		}, nil
	default:
		return nil, fmt.Errorf("unknown layout preset %q", preset)
	}
}

func buildBalancedChain(ids []int, axis SplitAxis) *LayoutNode {
	if len(ids) == 1 {
		return &LayoutNode{PaneID: ids[0]}
	}
	ratio := 1.0 / float64(len(ids))
	return &LayoutNode{
		Axis:  axis,
		Ratio: clampRatio(ratio),
		Left:  &LayoutNode{PaneID: ids[0]},
		Right: buildBalancedChain(ids[1:], axis),
	}
}
