package tui

import (
	"context"
	"fmt"

	"dodo/internal/core"
	gitservice "dodo/internal/git"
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
	root := target.Root
	if len(workspaces) <= 1 {
		a.closeWorkspaceNow(wsID, title, false, false)
		return
	}
	detail := "All tabs, shells and agents of this workspace will be stopped"
	if !a.mgr.WorkspaceActivity(wsID) {
		detail = "All tabs of this workspace will be closed"
	}
	confirm := func(extra ...ModalItem) {
		a.openConfirmModal(fmt.Sprintf("Close Workspace %q?", title), detail, "Close workspace",
			func() { a.closeWorkspaceNow(wsID, title, false, false) }, extra...)
	}
	if !target.IsWorktree {
		confirm()
		return
	}
	// Check for uncommitted changes off the UI loop, then offer the matching removal option.
	go func() {
		dirty, changed, dirtyErr := gitservice.WorktreeDirty(context.Background(), root)
		a.Post(func() {
			if !a.hasWorkspace(wsID) {
				return
			}
			item := ModalItem{
				Label:  "Close & remove worktree",
				Detail: "Also delete " + root + " (branch is kept)",
				Action: func() { a.closeWorkspaceNow(wsID, title, true, false) },
			}
			if dirty {
				item = ModalItem{
					Label:  "Close & force-remove worktree",
					Detail: fmt.Sprintf("Discards %d uncommitted change(s) in %s (branch is kept)", changed, root),
					Action: func() { a.closeWorkspaceNow(wsID, title, true, true) },
				}
			} else if dirtyErr != nil {
				// Status unknown: still offer a safe (non-force) removal; failures are reported.
				item.Detail += " · status check failed: " + dirtyErr.Error()
			}
			confirm(item)
		})
	}()
}

// closeWorkspaceNow closes a workspace without asking. Removing a worktree runs
// git, so that path happens off the UI loop and reports back via a toast.
func (a *App) closeWorkspaceNow(wsID int, title string, removeWorktree, force bool) {
	if !removeWorktree {
		if err := a.mgr.CloseWorkspace(wsID, false, false); err != nil {
			a.Toast(err.Error())
			return
		}
		a.SyncFocusWithActivePane()
		a.Toast("Closed workspace " + title)
		return
	}
	a.Toast("Closing workspace " + title + " and removing worktree…")
	go func() {
		err := a.mgr.CloseWorkspace(wsID, true, force)
		a.Post(func() {
			a.SyncFocusWithActivePane()
			if err != nil {
				// Either the close itself failed, or (core.ErrWorktreeKept) the
				// workspace closed but the worktree directory survived.
				a.Toast(err.Error())
				return
			}
			a.Toast("Closed workspace " + title + " and removed its worktree")
		})
	}()
}

func (a *App) hasWorkspace(wsID int) bool {
	for _, ws := range a.mgr.Workspaces() {
		if ws.ID == wsID {
			return true
		}
	}
	return false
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
