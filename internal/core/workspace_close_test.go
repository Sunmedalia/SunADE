package core

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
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

func TestCloseWorkspaceReportsKeptDirtyWorktree(t *testing.T) {
	root := gitRepo(t)
	mgr := NewWorkspaceManager(ManagerOptions{Root: root, SkipTermPTY: true})
	t.Cleanup(mgr.Close)

	ws := newDirtyWorktreeWorkspace(t, mgr, "dirty")
	err := mgr.CloseWorkspace(ws.ID, true, false)
	if !errors.Is(err, ErrWorktreeKept) {
		t.Fatalf("expected ErrWorktreeKept for a dirty worktree, got %v", err)
	}
	if len(mgr.Workspaces()) != 1 {
		t.Fatal("the workspace must still be closed when the worktree is kept")
	}
	if _, statErr := os.Stat(ws.Root); statErr != nil {
		t.Fatalf("non-force removal must keep the dirty worktree: %v", statErr)
	}
}

func TestCloseWorkspaceForceRemovesDirtyWorktreeAndKeepsBranch(t *testing.T) {
	root := gitRepo(t)
	mgr := NewWorkspaceManager(ManagerOptions{Root: root, SkipTermPTY: true})
	t.Cleanup(mgr.Close)

	ws := newDirtyWorktreeWorkspace(t, mgr, "scrap")
	if err := mgr.CloseWorkspace(ws.ID, true, true); err != nil {
		t.Fatalf("force removal failed: %v", err)
	}
	if _, statErr := os.Stat(ws.Root); !os.IsNotExist(statErr) {
		t.Fatalf("expected worktree directory to be gone, stat err = %v", statErr)
	}
	if !branchExists(t, root, ws.Branch) {
		t.Fatalf("branch %q must be kept after removing the worktree", ws.Branch)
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
