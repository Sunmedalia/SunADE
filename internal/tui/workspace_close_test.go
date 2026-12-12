package tui

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dodo/internal/core"
	"github.com/gdamore/tcell/v3"
)

// initGit turns dir into a repository with one commit on main.
func initGit(t *testing.T, dir string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"add", "-A"}, {"commit", "-q", "-m", "initial"}} {
		cmd := exec.Command("git", append([]string{"-c", "user.name=dodo", "-c", "user.email=dodo@example.invalid", "-c", "commit.gpgsign=false"}, args...)...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
}

// runPosted runs the next callback posted to the UI loop.
func runPosted(t *testing.T, app *App) {
	t.Helper()
	select {
	case fn := <-app.postCh:
		fn()
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for a posted UI callback")
	}
}

func key(app *App, r string) {
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, r, tcell.ModNone))
}

func TestSidebarRenameWorkspace(t *testing.T) {
	app, _, _, _ := newTestApp(t, 140, 40)
	ws, _ := app.mgr.CreateSharedWorkspace("scratch", core.PaneAgent)
	app.Draw()
	app.focus = FocusSidebar
	app.sidebarIdx = 1
	key(app, "r")
	if app.modal == nil || app.modal.Title != "Rename Workspace" {
		t.Fatal("expected r in the sidebar to open the rename modal")
	}
	for _, r := range "auth" {
		key(app, string(r))
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	if got := ws.DisplayTitle(); got != "auth" {
		t.Fatalf("expected workspace renamed to auth, got %q", got)
	}
}

// openDirtyWorktreeClose creates a worktree workspace with one uncommitted file
// and presses x on it in the sidebar.
func openDirtyWorktreeClose(t *testing.T) (*App, *core.Workspace) {
	t.Helper()
	app, _, _, _ := newTestApp(t, 140, 40)
	initGit(t, app.mgr.Root())
	ws, _, err := app.mgr.CreateWorktreeWorkspace(context.Background(), "wip", "", core.PaneTerminal)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws.Root, "wip.txt"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	app.Draw()
	app.focus = FocusSidebar
	app.sidebarIdx = 1
	key(app, "x")
	return app, ws
}

func TestCloseDirtyWorktreeOffersForceRemove(t *testing.T) {
	app, ws := openDirtyWorktreeClose(t)
	if app.modal == nil || !app.modal.Confirm || app.modal.Items[1].Label != "Checking worktree…" {
		t.Fatalf("expected the confirm dialog to open at once with a placeholder, got %+v", app.modal)
	}
	runPosted(t, app) // status check finished -> placeholder replaced
	force := app.modal.Items[1]
	if force.Label != "Close & force-remove worktree" || !strings.Contains(force.Detail, "1 uncommitted change") || !strings.Contains(force.Detail, "wip.txt") {
		t.Fatalf("dirty worktree should offer force removal, got %q / %q", force.Label, force.Detail)
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyDown, "", tcell.ModNone))
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	if len(app.mgr.Workspaces()) != 1 {
		t.Fatal("the workspace must be detached synchronously on the UI loop")
	}
	runPosted(t, app) // background removal finished
	if _, statErr := os.Stat(ws.Root); !os.IsNotExist(statErr) {
		t.Fatalf("expected worktree directory removed, stat err = %v", statErr)
	}
	if !strings.Contains(app.toast, "Removed worktree") {
		t.Fatalf("unexpected toast %q", app.toast)
	}
}

func TestForceRemoveAsksAgainWhenWorktreeChangedAfterConfirm(t *testing.T) {
	app, ws := openDirtyWorktreeClose(t)
	runPosted(t, app)
	// Swap the listed file for another one: same count, different change.
	if err := os.Remove(filepath.Join(ws.Root, "wip.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws.Root, "other.txt"), []byte("y\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyDown, "", tcell.ModNone))
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	runPosted(t, app) // re-check found a different change set
	if _, statErr := os.Stat(filepath.Join(ws.Root, "other.txt")); statErr != nil {
		t.Fatalf("an unconfirmed change was discarded: %v", statErr)
	}
	if app.modal == nil || !strings.Contains(app.modal.Title, "Worktree changed") || !strings.Contains(app.modal.Items[0].Detail, "other.txt") {
		t.Fatalf("expected a refreshed confirmation listing other.txt, got %+v", app.modal)
	}
	key(app, "y")
	runPosted(t, app)
	if _, statErr := os.Stat(ws.Root); !os.IsNotExist(statErr) {
		t.Fatalf("expected worktree removed after re-confirming, stat err = %v", statErr)
	}
}

func TestLateWorktreeCheckDoesNotReplaceAnotherDialog(t *testing.T) {
	app, _ := openDirtyWorktreeClose(t)
	// The user moves on before the status check returns.
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEsc, "", tcell.ModNone))
	key(app, "r")
	for _, r := range "keep" {
		key(app, string(r))
	}
	runPosted(t, app)
	if app.modal == nil || app.modal.Title != "Rename Workspace" || app.modal.Input != "keep" {
		t.Fatalf("the rename dialog and its input must survive the late check, got %+v", app.modal)
	}
}
