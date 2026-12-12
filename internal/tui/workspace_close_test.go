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

func TestCloseDirtyWorktreeOffersForceRemove(t *testing.T) {
	app, _, _, _ := newTestApp(t, 140, 40)
	root := app.mgr.Root()
	initGit(t, root)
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
	runPosted(t, app) // worktree status check finished -> confirm modal
	if app.modal == nil || !app.modal.Confirm || len(app.modal.Items) != 3 {
		t.Fatalf("expected confirm modal with a removal option, got %+v", app.modal)
	}
	force := app.modal.Items[1]
	if force.Label != "Close & force-remove worktree" || !strings.Contains(force.Detail, "1 uncommitted change") {
		t.Fatalf("dirty worktree should offer force removal, got %q / %q", force.Label, force.Detail)
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyDown, "", tcell.ModNone))
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	runPosted(t, app) // background close + removal finished
	if len(app.mgr.Workspaces()) != 1 {
		t.Fatal("expected the worktree workspace to be closed")
	}
	if _, statErr := os.Stat(ws.Root); !os.IsNotExist(statErr) {
		t.Fatalf("expected worktree directory removed, stat err = %v", statErr)
	}
	if !strings.Contains(app.toast, "removed its worktree") {
		t.Fatalf("unexpected toast %q", app.toast)
	}
}
