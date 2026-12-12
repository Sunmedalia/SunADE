package tui

import (
	"fmt"

	"dodo/internal/core"
)

// Workbench actions shared by shortcuts, the command palette, and mouse controls,
// so every entry point behaves the same way.

// togglePane is the keyboard semantic: open -> focus -> hide (kept alive) -> restore.
func (a *App) togglePane(kind core.PaneKind) {
	a.mgr.TogglePane(kind)
	a.SyncFocusWithActivePane()
}

// togglePaneVisibility is the top-bar button semantic: show <-> hide (kept alive).
func (a *App) togglePaneVisibility(kind core.PaneKind) {
	a.mgr.TogglePaneVisibility(kind)
	a.SyncFocusWithActivePane()
}

func (a *App) hideActivePane() {
	if err := a.mgr.HideActivePane(); err != nil {
		a.Toast(err.Error())
		return
	}
	a.SyncFocusWithActivePane()
	a.Toast("Pane hidden — still running (Ctrl+K → Restore Hidden Pane)")
}

// closeActivePane destroys the focused pane, asking first if it is doing work.
func (a *App) closeActivePane() {
	ws := a.mgr.ActiveWorkspace()
	if ws == nil {
		return
	}
	a.closePane(ws.ActivePaneID)
}

func (a *App) closePane(paneID int) {
	doClose := func() {
		if err := a.mgr.ClosePane(paneID); err != nil {
			a.Toast(err.Error())
			return
		}
		a.SyncFocusWithActivePane()
	}
	if !a.mgr.CanClosePane(paneID) || !a.mgr.PaneBusy(paneID) {
		doClose()
		return
	}
	a.openConfirmModal("Close Pane?", "A running shell or agent turn in this pane will be stopped", "Close pane", doClose,
		ModalItem{Label: "Hide instead", Detail: "Keep it running out of view", Action: func() {
			if err := a.mgr.HidePane(paneID); err != nil {
				a.Toast(err.Error())
			}
			a.SyncFocusWithActivePane()
		}})
}

func (a *App) closeActiveTab() {
	wsID, tabID := a.mgr.ActiveWorkspaceTabID()
	a.closeWorkspaceTab(wsID, tabID)
}

func (a *App) closeWorkspaceTab(wsID, tabID int) {
	doClose := func() {
		if err := a.mgr.CloseWorkspaceTab(wsID, tabID); err != nil {
			a.Toast(err.Error())
			return
		}
		a.SyncFocusWithActivePane()
	}
	if !a.mgr.CanCloseWorkspaceTab(wsID, tabID) || !a.mgr.TabActivity(wsID, tabID) {
		doClose()
		return
	}
	a.openConfirmModal("Close Tab?", "Running shells / agent turns in this tab will be stopped", "Close tab", doClose)
}

// closeWorkspace closes a workspace after confirmation; worktree workspaces can also drop the worktree.
func (a *App) closeWorkspace(wsID int) {
	workspaces := a.mgr.Workspaces()
	var target *core.Workspace
	for _, ws := range workspaces {
		if ws.ID == wsID {
			target = ws
		}
	}
	if target == nil {
		return
	}
	title := target.DisplayTitle()
	doClose := func(removeWorktree bool) func() {
		return func() {
			if err := a.mgr.CloseWorkspace(wsID, removeWorktree); err != nil {
				a.Toast(err.Error())
				return
			}
			a.SyncFocusWithActivePane()
			a.Toast("Closed workspace " + title)
		}
	}
	if len(workspaces) <= 1 {
		doClose(false)()
		return
	}
	detail := "All tabs, shells and agents of this workspace will be stopped"
	if !a.mgr.WorkspaceActivity(wsID) {
		detail = "All tabs of this workspace will be closed"
	}
	var extra []ModalItem
	if target.IsWorktree {
		extra = append(extra, ModalItem{
			Label:  "Close & remove worktree",
			Detail: "Also delete " + target.Root + " (branch is kept)",
			Action: doClose(true),
		})
	}
	a.openConfirmModal(fmt.Sprintf("Close Workspace %q?", title), detail, "Close workspace", doClose(false), extra...)
}

func (a *App) cycleWorkspaceTab(delta int) {
	if a.mgr.CycleWorkspaceTab(delta) {
		a.SyncFocusWithActivePane()
		return
	}
	a.Toast("Only one tab — Alt+Shift+N opens another")
}

func (a *App) toggleZoom() {
	if a.mgr.ToggleZoom() {
		a.Toast("Pane zoomed (Alt+Z to restore)")
	} else {
		a.Toast("Pane restored")
	}
}
