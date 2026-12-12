package core

import (
	"fmt"
	"strings"
)

type WorkspaceTabStatus struct {
	ID           int
	Index        int    // 1-based position in the workspace
	Title        string // user title, or auto "<primary pane>"
	Active       bool
	Hidden       int // number of hidden (kept-alive) panes
	RunningCount int
	PermCount    int
	HasError     bool
}

// Label is the short display label, e.g. "1 Claude".
func (s WorkspaceTabStatus) Label() string {
	return fmt.Sprintf("%d %s", s.Index, s.Title)
}

func (m *WorkspaceManager) WorkspaceTabs() (workspaceID int, tabs []WorkspaceTabStatus) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	ws := m.activeWorkspaceLocked()
	if ws == nil {
		return 0, nil
	}
	tabs = make([]WorkspaceTabStatus, 0, len(ws.tabs))
	for i, tab := range ws.tabs {
		tabs = append(tabs, WorkspaceTabStatus{
			ID:     tab.ID,
			Index:  i + 1,
			Title:  tabTitleLocked(ws, tab),
			Active: tab == ws.WorkspaceTab,
			Hidden: len(tab.Hidden),
		})
	}
	return ws.ID, tabs
}

// tabTitleLocked returns the user title or a name derived from the tab's first pane.
func tabTitleLocked(ws *Workspace, tab *WorkspaceTab) string {
	if t := strings.TrimSpace(tab.Title); t != "" {
		return t
	}
	ids := tab.Layout.LeafIDs()
	if len(ids) == 0 {
		return "Tab"
	}
	p := ws.Panes[ids[0]]
	if p == nil {
		return "Tab"
	}
	switch p.Kind {
	case PaneAgent:
		if p.Agent != nil {
			if name := strings.TrimSpace(p.Agent.Snapshot().AgentName); name != "" {
				return name
			}
		}
		return "Agent"
	case PaneTerminal:
		return "Term"
	case PaneDiff:
		return "Diff"
	case PaneFiles:
		return "Files"
	case PaneConfig:
		return "Config"
	}
	return "Tab"
}

// RenameWorkspaceTab sets the active tab's title; an empty title restores the auto name.
func (m *WorkspaceManager) RenameWorkspaceTab(title string) {
	m.mu.Lock()
	ws := m.activeWorkspaceLocked()
	if ws != nil {
		ws.WorkspaceTab.Title = strings.TrimSpace(title)
	}
	m.mu.Unlock()
	if ws != nil {
		m.emitChange()
	}
}

// CycleWorkspaceTab moves to the next (delta>0) or previous tab, wrapping around.
func (m *WorkspaceManager) CycleWorkspaceTab(delta int) bool {
	m.mu.Lock()
	ws := m.activeWorkspaceLocked()
	if ws == nil || len(ws.tabs) < 2 {
		m.mu.Unlock()
		return false
	}
	cur := 0
	for i, tab := range ws.tabs {
		if tab == ws.WorkspaceTab {
			cur = i
			break
		}
	}
	n := len(ws.tabs)
	ws.WorkspaceTab = ws.tabs[((cur+delta)%n+n)%n]
	m.mu.Unlock()
	m.emitChange()
	return true
}

// ActiveWorkspaceTabID returns the active workspace and tab IDs.
func (m *WorkspaceManager) ActiveWorkspaceTabID() (workspaceID, tabID int) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	ws := m.activeWorkspaceLocked()
	if ws == nil {
		return 0, 0
	}
	return ws.ID, ws.WorkspaceTab.ID
}

// TabActivity reports whether closing tabID would stop a running agent or live shell.
func (m *WorkspaceManager) TabActivity(workspaceID, tabID int) (busy bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, ws := range m.workspaces {
		if ws.ID != workspaceID {
			continue
		}
		for _, tab := range ws.tabs {
			if tab.ID == tabID {
				for _, id := range tab.allPaneIDs() {
					if paneBusy(ws.Panes[id]) {
						return true
					}
				}
			}
		}
	}
	return false
}

// WorkspaceActivity reports whether closing the workspace would stop a running agent or live shell.
func (m *WorkspaceManager) WorkspaceActivity(workspaceID int) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, ws := range m.workspaces {
		if ws.ID == workspaceID {
			for _, p := range ws.Panes {
				if paneBusy(p) {
					return true
				}
			}
		}
	}
	return false
}

// CanClosePane reports whether paneID can currently be closed without violating
// the invariant that a tab keeps at least one visible pane.
func (m *WorkspaceManager) CanClosePane(paneID int) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, ws := range m.workspaces {
		if p := ws.Panes[paneID]; p != nil {
			return p.tab.hiddenIndex(paneID) >= 0 || len(p.tab.Layout.LeafIDs()) > 1
		}
	}
	return false
}

// CanCloseWorkspaceTab reports whether closing tabID in workspaceID is allowed.
func (m *WorkspaceManager) CanCloseWorkspaceTab(workspaceID, tabID int) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	ws, idx := m.findWorkspaceTabLocked(workspaceID, tabID)
	return idx >= 0 && len(ws.tabs) > 1
}

// PaneBusy reports whether closing paneID would stop a running agent turn or live shell.
func (m *WorkspaceManager) PaneBusy(paneID int) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, ws := range m.workspaces {
		if p := ws.Panes[paneID]; p != nil {
			return paneBusy(p)
		}
	}
	return false
}

func paneBusy(p *Pane) bool {
	if p == nil {
		return false
	}
	if p.Agent != nil {
		snap := p.Agent.summary()
		if snap.TurnActive || len(snap.Permissions) > 0 {
			return true
		}
	}
	for _, t := range p.Terms {
		if t.Session != nil && !t.Exited {
			return true
		}
	}
	return false
}

func (m *WorkspaceManager) NewWorkspaceTab() {
	m.mu.Lock()
	ws := m.activeWorkspaceLocked()
	if ws != nil {
		m.newWorkspaceTabLocked(ws, PaneAgent)
	}
	m.mu.Unlock()
	if ws != nil {
		m.emitChange()
	}
}

func (m *WorkspaceManager) SwitchWorkspaceTab(workspaceID, tabID int) bool {
	m.mu.Lock()
	ws, idx := m.findWorkspaceTabLocked(workspaceID, tabID)
	if idx < 0 {
		m.mu.Unlock()
		return false
	}
	m.activeWSID = ws.ID
	ws.WorkspaceTab = ws.tabs[idx]
	m.mu.Unlock()
	m.emitChange()
	return true
}

func (m *WorkspaceManager) CloseWorkspaceTab(workspaceID, tabID int) error {
	m.mu.Lock()
	ws, idx := m.findWorkspaceTabLocked(workspaceID, tabID)
	if idx < 0 {
		m.mu.Unlock()
		return fmt.Errorf("tab %d not found in workspace %d", tabID, workspaceID)
	}
	if len(ws.tabs) == 1 {
		m.mu.Unlock()
		return fmt.Errorf("cannot close the last tab in a workspace")
	}
	tab := ws.tabs[idx]
	ids := tab.allPaneIDs()
	panes := make([]*Pane, 0, len(ids))
	for _, id := range ids {
		panes = append(panes, ws.Panes[id])
		delete(ws.Panes, id)
	}
	ws.tabs = append(ws.tabs[:idx], ws.tabs[idx+1:]...)
	if tab == ws.WorkspaceTab {
		ws.WorkspaceTab = ws.tabs[min(idx, len(ws.tabs)-1)]
	}
	m.mu.Unlock()
	for _, p := range panes {
		go closePaneResources(p)
	}
	m.emitChange()
	return nil
}

func (m *WorkspaceManager) findWorkspaceTabLocked(workspaceID, tabID int) (*Workspace, int) {
	for _, ws := range m.workspaces {
		if ws.ID != workspaceID {
			continue
		}
		for idx, tab := range ws.tabs {
			if tab.ID == tabID {
				return ws, idx
			}
		}
	}
	return nil, -1
}

// RenameWorkspace sets a workspace's title; an empty title restores the auto
// name (branch, then root directory name).
func (m *WorkspaceManager) RenameWorkspace(wsID int, title string) bool {
	m.mu.Lock()
	var found bool
	for _, ws := range m.workspaces {
		if ws.ID == wsID {
			ws.Title = strings.TrimSpace(title)
			found = true
			break
		}
	}
	m.mu.Unlock()
	if found {
		m.emitChange()
	}
	return found
}
