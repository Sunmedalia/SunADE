package core

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	gitservice "dodo/internal/git"
)

// gitRepo creates a repository with one commit on main.
func gitRepo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	root := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "user.name=dodo", "-c", "user.email=dodo@example.invalid", "-c", "commit.gpgsign=false"}, args...)...)
		cmd.Dir = root
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(root, "base.txt"), []byte("base\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "-A")
	run("commit", "-q", "-m", "initial")
	return root
}

func branchExists(t *testing.T, root, branch string) bool {
	t.Helper()
	cmd := exec.Command("git", "rev-parse", "--verify", "--quiet", "refs/heads/"+branch)
	cmd.Dir = root
	return cmd.Run() == nil
}

func newDirtyWorktreeWorkspace(t *testing.T, mgr *WorkspaceManager, name string) *Workspace {
	t.Helper()
	ws, _, err := mgr.CreateWorktreeWorkspace(context.Background(), name, "", PaneTerminal)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws.Root, "wip.txt"), []byte("uncommitted\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return ws
}

func snapshot(t *testing.T, root string) gitservice.WorktreeSnapshot {
	t.Helper()
	snap, err := gitservice.SnapshotWorktreeChanges(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	return snap
}

func TestSafeWorktreeRemovalKeepsDirtyWorktree(t *testing.T) {
	root := gitRepo(t)
	mgr := NewWorkspaceManager(ManagerOptions{Root: root, SkipTermPTY: true})
	t.Cleanup(mgr.Close)

	ws := newDirtyWorktreeWorkspace(t, mgr, "dirty")
	if err := mgr.CloseWorkspace(ws.ID); err != nil {
		t.Fatal(err)
	}
	if len(mgr.Workspaces()) != 1 {
		t.Fatal("expected the workspace to be closed")
	}
	if err := mgr.RemoveWorktree(context.Background(), ws.Root, nil); !errors.Is(err, ErrWorktreeKept) {
		t.Fatalf("expected ErrWorktreeKept for a dirty worktree, got %v", err)
	}
	if _, statErr := os.Stat(ws.Root); statErr != nil {
		t.Fatalf("safe removal must keep the dirty worktree: %v", statErr)
	}
}

func TestForcedWorktreeRemovalDiscardsOnlyConfirmedChanges(t *testing.T) {
	root := gitRepo(t)
	mgr := NewWorkspaceManager(ManagerOptions{Root: root, SkipTermPTY: true})
	t.Cleanup(mgr.Close)

	ws := newDirtyWorktreeWorkspace(t, mgr, "scrap")
	confirmed := snapshot(t, ws.Root)
	if confirmed.Len() != 1 {
		t.Fatalf("expected one change, got %+v", confirmed)
	}
	if err := mgr.RemoveWorktree(context.Background(), ws.Root, &confirmed); !errors.Is(err, ErrWorktreeKept) {
		t.Fatalf("an open workspace's worktree must not be removed, got %v", err)
	}
	if err := mgr.CloseWorkspace(ws.ID); err != nil {
		t.Fatal(err)
	}

	// Same number of changes, different file: the user never saw other.txt.
	if err := os.Remove(filepath.Join(ws.Root, "wip.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws.Root, "other.txt"), []byte("new work\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	err := mgr.RemoveWorktree(context.Background(), ws.Root, &confirmed)
	var changed *WorktreeChangedError
	if !errors.Is(err, ErrWorktreeKept) || !errors.As(err, &changed) {
		t.Fatalf("expected WorktreeChangedError, got %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(ws.Root, "other.txt")); statErr != nil {
		t.Fatalf("unconfirmed change must survive: %v", statErr)
	}

	// Re-confirming the current changes removes the worktree and keeps the branch.
	if err := mgr.RemoveWorktree(context.Background(), ws.Root, &changed.Current); err != nil {
		t.Fatalf("force removal failed: %v", err)
	}
	if _, statErr := os.Stat(ws.Root); !os.IsNotExist(statErr) {
		t.Fatalf("expected worktree directory to be gone, stat err = %v", statErr)
	}
	if !branchExists(t, root, ws.Branch) {
		t.Fatalf("branch %q must be kept after removing the worktree", ws.Branch)
	}
}

func TestWorktreeSnapshotSeesContentChanges(t *testing.T) {
	root := gitRepo(t)
	mgr := NewWorkspaceManager(ManagerOptions{Root: root, SkipTermPTY: true})
	t.Cleanup(mgr.Close)

	ws := newDirtyWorktreeWorkspace(t, mgr, "edit")
	before := snapshot(t, ws.Root)
	if err := os.WriteFile(filepath.Join(ws.Root, "wip.txt"), []byte("rewritten\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if before.Equal(snapshot(t, ws.Root)) {
		t.Fatal("rewriting a listed file must change the snapshot")
	}
	if !snapshot(t, ws.Root).Equal(snapshot(t, ws.Root)) {
		t.Fatal("snapshots of an unchanged worktree must be equal")
	}
}

// Closing must not mutate the *Workspace that renderers may still be reading
// (mux kill-workspace closes from an RPC goroutine). Run with -race.
func TestCloseWorkspaceDoesNotMutateDetachedWorkspace(t *testing.T) {
	mgr := NewWorkspaceManager(ManagerOptions{Root: t.TempDir(), SkipTermPTY: true})
	t.Cleanup(mgr.Close)
	ws, _ := mgr.CreateSharedWorkspace("scratch", PaneTerminal)

	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			default:
				_ = ws.ActivePane()
				_ = len(ws.Panes)
			}
		}
	}()
	if err := mgr.CloseWorkspace(ws.ID); err != nil {
		t.Fatal(err)
	}
	close(stop)
	<-done
	if ws.ActivePane() == nil {
		t.Fatal("the detached workspace should keep its panes for stale readers")
	}
}

func TestRenameWorkspaceAndRestoreAutoName(t *testing.T) {
	root := gitRepo(t)
	mgr := NewWorkspaceManager(ManagerOptions{Root: root, SkipTermPTY: true})
	t.Cleanup(mgr.Close)

	ws, _, err := mgr.CreateWorktreeWorkspace(context.Background(), "fix-auth", "", PaneTerminal)
	if err != nil {
		t.Fatal(err)
	}
	title := func() string {
		for _, st := range mgr.WorkspaceStatuses() {
			if st.WorkspaceID == ws.ID {
				return st.Title
			}
		}
		t.Fatal("workspace missing from statuses")
		return ""
	}
	if !mgr.RenameWorkspace(ws.ID, "  auth bug  ") || title() != "auth bug" {
		t.Fatalf("expected trimmed custom title, got %q", title())
	}
	if !mgr.RenameWorkspace(ws.ID, "") || title() != strings.TrimPrefix(ws.Branch, "dodo/") {
		t.Fatalf("empty title should fall back to the branch name, got %q", title())
	}
	if mgr.RenameWorkspace(9999, "nope") {
		t.Fatal("renaming an unknown workspace must report false")
	}
}
