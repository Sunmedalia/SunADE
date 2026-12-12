package core

import (
	"context"
	"fmt"
)

// HiddenPane remembers where a hidden pane sat so it can be restored in place.
// The pane itself (PTY, agent session, scroll state) stays alive in Workspace.Panes.
type HiddenPane struct {
	PaneID   int
	Kind     PaneKind
	Siblings []int // leaves of the sibling subtree at hide time
	Axis     SplitAxis
	Ratio    float64
	First    bool // pane was the Left/Top child of its parent split
}

func (t *WorkspaceTab) hiddenIndex(paneID int) int {
	if t == nil {
		return -1
	}
	for i, h := range t.Hidden {
		if h.PaneID == paneID {
			return i
		}
	}
	return -1
}

// hiddenIndexByKind returns the most recently hidden pane of kind, or -1.
func (t *WorkspaceTab) hiddenIndexByKind(kind PaneKind) int {
	for i := len(t.Hidden) - 1; i >= 0; i-- {
		if t.Hidden[i].Kind == kind {
			return i
		}
	}
	return -1
}

// allPaneIDs lists visible leaves followed by hidden panes.
func (t *WorkspaceTab) allPaneIDs() []int {
	ids := t.Layout.LeafIDs()
	for _, h := range t.Hidden {
		ids = append(ids, h.PaneID)
	}
	return ids
}

// PaneVisibility describes a pane kind's presence in the active tab.
type PaneVisibility uint8

const (
	PaneAbsent PaneVisibility = iota
	PaneHidden
	PaneVisible
)

// PaneState reports whether kind is visible, hidden, or absent in the active tab.
func (m *WorkspaceManager) PaneState(kind PaneKind) PaneVisibility {
	m.mu.RLock()
	defer m.mu.RUnlock()
	ws := m.activeWorkspaceLocked()
	if ws == nil {
		return PaneAbsent
	}
	if ws.FindPaneByKind(kind) != nil {
		return PaneVisible
	}
	if ws.WorkspaceTab.hiddenIndexByKind(kind) >= 0 {
		return PaneHidden
	}
	return PaneAbsent
}

// HiddenPanes returns the hidden panes of the active tab, most recent last.
func (m *WorkspaceManager) HiddenPanes() []HiddenPane {
	m.mu.RLock()
	defer m.mu.RUnlock()
	ws := m.activeWorkspaceLocked()
	if ws == nil {
		return nil
	}
	out := make([]HiddenPane, 0, len(ws.Hidden))
	for _, h := range ws.Hidden {
		out = append(out, *h)
	}
	return out
}

// HidePane removes a pane from its tab layout while keeping it running.
func (m *WorkspaceManager) HidePane(paneID int) error {
	m.mu.Lock()
	var err error = fmt.Errorf("pane %%%d not found", paneID)
	for _, ws := range m.workspaces {
		if p := ws.Panes[paneID]; p != nil {
			err = m.hidePaneLocked(p)
			break
		}
	}
	m.mu.Unlock()
	if err == nil {
		m.emitChange()
	}
	return err
}

// HideActivePane hides the focused pane of the active tab.
func (m *WorkspaceManager) HideActivePane() error {
	m.mu.Lock()
	ws := m.activeWorkspaceLocked()
	if ws == nil {
		m.mu.Unlock()
		return fmt.Errorf("no active workspace")
	}
	p := ws.Panes[ws.ActivePaneID]
	if p == nil {
		m.mu.Unlock()
		return fmt.Errorf("pane %%%d not found", ws.ActivePaneID)
	}
	err := m.hidePaneLocked(p)
	m.mu.Unlock()
	if err == nil {
		m.emitChange()
	}
	return err
}

// RestorePane brings a hidden pane back into its layout and focuses it.
func (m *WorkspaceManager) RestorePane(paneID int) bool {
	m.mu.Lock()
	ok := false
	for _, ws := range m.workspaces {
		if p := ws.Panes[paneID]; p != nil {
			m.focusPaneLocked(ws, p)
			ok = true
			break
		}
	}
	m.mu.Unlock()
	if ok {
		m.emitChange()
	}
	return ok
}

func (m *WorkspaceManager) hidePaneLocked(p *Pane) error {
	tab := p.tab
	if tab.hiddenIndex(p.ID) >= 0 {
		return nil
	}
	if len(tab.Layout.LeafIDs()) <= 1 {
		return fmt.Errorf("cannot hide the only visible pane")
	}
	h := &HiddenPane{PaneID: p.ID, Kind: p.Kind, Ratio: 0.5}
	if parent := tab.Layout.ParentOf(p.ID); parent != nil {
		h.Axis, h.Ratio = parent.Axis, parent.Ratio
		sibling := parent.Right
		h.First = true
		if parent.Right.IsLeaf() && parent.Right.PaneID == p.ID {
			sibling, h.First = parent.Left, false
		}
		h.Siblings = sibling.LeafIDs()
	}
	newRoot, ok := RemoveLeaf(tab.Layout, p.ID)
	if !ok || newRoot == nil {
		return fmt.Errorf("pane %%%d not found", p.ID)
	}
	tab.Layout = newRoot
	tab.Hidden = append(tab.Hidden, h)
	if tab.ZoomedPaneID == p.ID || len(tab.Layout.LeafIDs()) <= 1 {
		tab.ZoomedPaneID = 0
	}
	if tab.ActivePaneID == p.ID {
		tab.ActivePaneID = tab.Layout.LeafIDs()[0]
		if len(h.Siblings) > 0 && tab.Layout.FindLeaf(h.Siblings[0]) != nil {
			tab.ActivePaneID = h.Siblings[0]
		}
	}
	p.Rect = Rect{}
	return nil
}

// ensureVisibleLocked restores p into its tab layout if it is hidden.
func (m *WorkspaceManager) ensureVisibleLocked(p *Pane) {
	if p == nil || p.tab == nil {
		return
	}
	tab := p.tab
	idx := tab.hiddenIndex(p.ID)
	if idx < 0 {
		return
	}
	h := tab.Hidden[idx]
	tab.Hidden = append(tab.Hidden[:idx], tab.Hidden[idx+1:]...)
	placed := tab.Layout.WrapSubtree(h.Siblings, h.Axis, h.PaneID, h.Ratio, h.First)
	if !placed {
		for _, sibID := range h.Siblings {
			if tab.Layout.SplitLeafAt(sibID, h.Axis, h.PaneID, h.Ratio, h.First) {
				placed = true
				break
			}
		}
	}
	if !placed {
		target, axis, ratio := m.companionSlotLocked(tab)
		if !tab.Layout.SplitLeafAt(target, axis, h.PaneID, ratio, false) {
			if leaves := tab.Layout.LeafIDs(); len(leaves) > 0 {
				tab.Layout.SplitLeafAt(leaves[0], axis, h.PaneID, ratio, false)
			}
		}
	}
	tab.ZoomedPaneID = 0
}

// companionSlotLocked picks where a new or orphaned companion pane opens:
// a single pane splits side by side (54|46); otherwise the last non-agent pane
// splits downward so the Agent keeps full height on the left.
func (m *WorkspaceManager) companionSlotLocked(tab *WorkspaceTab) (int, SplitAxis, float64) {
	leaves := tab.Layout.LeafIDs()
	if len(leaves) == 1 {
		return leaves[0], SplitHorizontal, 0.54
	}
	target := tab.ActivePaneID
	if ws := m.workspaceOfTabLocked(tab); ws != nil {
		for i := len(leaves) - 1; i >= 0; i-- {
			if p := ws.Panes[leaves[i]]; p != nil && p.Kind != PaneAgent {
				target = p.ID
				break
			}
		}
	}
	return target, SplitVertical, 0.50
}

func (m *WorkspaceManager) workspaceOfTabLocked(tab *WorkspaceTab) *Workspace {
	for _, ws := range m.workspaces {
		for _, t := range ws.tabs {
			if t == tab {
				return ws
			}
		}
	}
	return nil
}

// openKindLocked focuses a visible pane of kind, restores a hidden one, or
// creates a new one in the companion slot. It never hides anything.
func (m *WorkspaceManager) openKindLocked(ws *Workspace, kind PaneKind) *Pane {
	tab := ws.WorkspaceTab
	tab.ZoomedPaneID = 0
	p := ws.FindPaneByKind(kind)
	if p == nil {
		if idx := tab.hiddenIndexByKind(kind); idx >= 0 {
			p = ws.Panes[tab.Hidden[idx].PaneID]
			m.ensureVisibleLocked(p)
		}
	}
	if p == nil {
		target, axis, ratio := m.companionSlotLocked(tab)
		p = m.newPaneLocked(ws, tab, kind)
		tab.Layout.SplitLeafAt(target, axis, p.ID, ratio, false)
	} else if kind == PaneDiff {
		go func() {
			_ = ws.Review.RefreshFromGit(context.Background())
			m.emitChange()
		}()
	}
	tab.ActivePaneID = p.ID
	return p
}

// TogglePane is the keyboard toggle (Alt+T / Alt+D / Alt+F):
// absent -> open & focus; visible but unfocused -> focus; focused -> hide (kept alive);
// hidden -> restore in place & focus.
func (m *WorkspaceManager) TogglePane(kind PaneKind) *Pane {
	m.mu.Lock()
	ws := m.activeWorkspaceLocked()
	if ws == nil {
		m.mu.Unlock()
		return nil
	}
	if p := ws.FindPaneByKind(kind); p != nil && ws.ActivePaneID == p.ID && len(ws.Layout.LeafIDs()) > 1 {
		_ = m.hidePaneLocked(p)
		active := ws.ActivePane()
		m.mu.Unlock()
		m.emitChange()
		return active
	}
	p := m.openKindLocked(ws, kind)
	m.mu.Unlock()
	m.emitChange()
	return p
}

// TogglePaneVisibility is the mouse toggle for top-bar buttons:
// visible -> hide (kept alive); hidden or absent -> show & focus.
func (m *WorkspaceManager) TogglePaneVisibility(kind PaneKind) *Pane {
	m.mu.Lock()
	ws := m.activeWorkspaceLocked()
	if ws == nil {
		m.mu.Unlock()
		return nil
	}
	if p := ws.FindPaneByKind(kind); p != nil && len(ws.Layout.LeafIDs()) > 1 {
		_ = m.hidePaneLocked(p)
		active := ws.ActivePane()
		m.mu.Unlock()
		m.emitChange()
		return active
	}
	p := m.openKindLocked(ws, kind)
	m.mu.Unlock()
	m.emitChange()
	return p
}

// FocusKind ensures a pane of kind is visible and focused without ever hiding it.
func (m *WorkspaceManager) FocusKind(kind PaneKind) *Pane {
	m.mu.Lock()
	ws := m.activeWorkspaceLocked()
	if ws == nil {
		m.mu.Unlock()
		return nil
	}
	p := m.openKindLocked(ws, kind)
	m.mu.Unlock()
	m.emitChange()
	return p
}
