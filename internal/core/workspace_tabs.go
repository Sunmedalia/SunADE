package core

import "fmt"

type WorkspaceTabStatus struct {
	ID     int
	Active bool
}

func (m *WorkspaceManager) WorkspaceTabs() (workspaceID int, tabs []WorkspaceTabStatus) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	ws := m.activeWorkspaceLocked()
	if ws == nil {
		return 0, nil
	}
	tabs = make([]WorkspaceTabStatus, 0, len(ws.tabs))
	for _, tab := range ws.tabs {
		tabs = append(tabs, WorkspaceTabStatus{ID: tab.ID, Active: tab == ws.WorkspaceTab})
	}
	return ws.ID, tabs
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
	ws, idx := m.findActiveWorkspaceTabLocked(workspaceID, tabID)
	if idx < 0 {
		m.mu.Unlock()
		return false
	}
	ws.WorkspaceTab = ws.tabs[idx]
	m.mu.Unlock()
	m.emitChange()
	return true
}

func (m *WorkspaceManager) CloseWorkspaceTab(workspaceID, tabID int) error {
	m.mu.Lock()
	ws, idx := m.findActiveWorkspaceTabLocked(workspaceID, tabID)
	if idx < 0 {
		m.mu.Unlock()
		return fmt.Errorf("tab %d not found in the current task", tabID)
	}
	if len(ws.tabs) == 1 {
		m.mu.Unlock()
		return fmt.Errorf("cannot close the last tab in a task")
	}
	tab := ws.tabs[idx]
	ids := tab.Layout.LeafIDs()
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

func (m *WorkspaceManager) findActiveWorkspaceTabLocked(workspaceID, tabID int) (*Workspace, int) {
	ws := m.activeWorkspaceLocked()
	if ws != nil && ws.ID == workspaceID {
		for idx, tab := range ws.tabs {
			if tab.ID == tabID {
				return ws, idx
			}
		}
	}
	return nil, -1
}
