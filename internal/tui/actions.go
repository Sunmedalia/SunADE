package tui

import (
	"context"
	"errors"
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
		a.closeWorkspaceNow(wsID, title)
		return
	}
	detail := "All tabs, shells and agents of this workspace will be stopped"
	if !a.mgr.WorkspaceActivity(wsID) {
		detail = "All tabs of this workspace will be closed"
	}
	var extra []ModalItem
	if target.IsWorktree {
		// Placeholder until the background status check fills in the real option.
		extra = append(extra, ModalItem{Label: "Checking worktree…", Detail: root})
	}
	a.openConfirmModal(fmt.Sprintf("Close Workspace %q?", title), detail, "Close workspace",
		func() { a.closeWorkspaceNow(wsID, title) }, extra...)
	if !target.IsWorktree {
		return
	}
	modal := a.modal
	go func() {
		snap, err := gitservice.SnapshotWorktreeChanges(context.Background(), root)
		a.Post(func() {
			// Only update the confirm dialog this check belongs to; if the user
			// has dismissed it or opened something else, drop the result.
			if a.modal != modal {
				return
			}
			modal.Items[1] = a.worktreeRemovalItem(wsID, title, root, snap, err)
			modal.refilter()
		})
	}()
}

// worktreeRemovalItem builds the "close and delete the worktree" option for a
// status check result. A dirty worktree gets a forced removal bound to exactly
// the changes listed in the dialog.
func (a *App) worktreeRemovalItem(wsID int, title, root string, snap gitservice.WorktreeSnapshot, checkErr error) ModalItem {
	if checkErr != nil {
		// Status unknown: offer only the safe removal, which git refuses when dirty.
		return ModalItem{
			Label:  "Close & remove worktree",
			Detail: "Also delete " + root + " (branch is kept) · status check failed: " + checkErr.Error(),
			Action: func() { a.closeWorkspaceAndRemoveWorktree(wsID, title, root, nil) },
		}
	}
	if snap.Len() == 0 {
		return ModalItem{
			Label:  "Close & remove worktree",
			Detail: "Also delete " + root + " (branch is kept)",
			Action: func() { a.closeWorkspaceAndRemoveWorktree(wsID, title, root, nil) },
		}
	}
	return ModalItem{
		Label:  "Close & force-remove worktree",
		Detail: discardDetail(root, snap),
		Action: func() { a.closeWorkspaceAndRemoveWorktree(wsID, title, root, &snap) },
	}
}

func discardDetail(root string, snap gitservice.WorktreeSnapshot) string {
	return fmt.Sprintf("Discards %d uncommitted change(s) in %s: %s (branch is kept)", snap.Len(), root, snap.Summary(3))
}

// closeWorkspaceNow closes a workspace without asking.
func (a *App) closeWorkspaceNow(wsID int, title string) bool {
	if err := a.mgr.CloseWorkspace(wsID); err != nil {
		a.Toast(err.Error())
		return false
	}
	a.SyncFocusWithActivePane()
	a.Toast("Closed workspace " + title)
	return true
}

// closeWorkspaceAndRemoveWorktree detaches the workspace on the UI loop (so no
// renderer sees it half-removed), then deletes the worktree in the background.
// confirmed is the set of changes the user agreed to discard (nil = safe removal).
func (a *App) closeWorkspaceAndRemoveWorktree(wsID int, title, root string, confirmed *gitservice.WorktreeSnapshot) {
	if !a.closeWorkspaceNow(wsID, title) {
		return
	}
	a.Toast("Closed workspace " + title + ", removing worktree…")
	a.removeWorktreeAsync(root, confirmed)
}

// removeWorktreeAsync runs git off the UI loop. Shells and agents are already
// stopped, so the forced path re-checks the changes one last time and, if they
// differ from what was confirmed, asks again with the current list.
func (a *App) removeWorktreeAsync(root string, confirmed *gitservice.WorktreeSnapshot) {
	go func() {
		err := a.mgr.RemoveWorktree(context.Background(), root, confirmed)
		a.Post(func() {
			if err == nil {
				a.Toast("Removed worktree " + root)
				return
			}
			var changed *core.WorktreeChangedError
			if !errors.As(err, &changed) {
				a.Toast(err.Error())
				return
			}
			if a.modal != nil {
				// Never replace a dialog the user is working in; the worktree stays.
				a.Toast(err.Error() + " · worktree kept at " + root)
				return
			}
			current := changed.Current
			if current.Len() == 0 {
				a.openConfirmModal("Worktree changed — remove it?", "No uncommitted changes left in "+root,
					"Remove worktree", func() { a.removeWorktreeAsync(root, nil) })
				return
			}
			a.openConfirmModal("Worktree changed — force-remove it?", discardDetail(root, current),
				"Force-remove worktree", func() { a.removeWorktreeAsync(root, &current) })
		})
	}()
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
