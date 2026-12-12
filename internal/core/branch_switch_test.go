package core

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func gitRun(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false"}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func writeFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// newBranchRepo makes main (a.txt "main", b.txt "shared") and feature (a.txt "feature").
func newBranchRepo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	dir := t.TempDir()
	gitRun(t, dir, "init", "-q", "-b", "main")
	writeFile(t, filepath.Join(dir, "a.txt"), "main\n")
	writeFile(t, filepath.Join(dir, "b.txt"), "shared\n")
	gitRun(t, dir, "add", ".")
	gitRun(t, dir, "commit", "-qm", "main")
	gitRun(t, dir, "switch", "-qc", "feature")
	writeFile(t, filepath.Join(dir, "a.txt"), "feature\n")
	gitRun(t, dir, "commit", "-qam", "feature")
	return dir
}

func newRepoManager(t *testing.T, dir string) *WorkspaceManager {
	t.Helper()
	mgr := NewWorkspaceManager(ManagerOptions{Root: dir, SkipTermPTY: true})
	t.Cleanup(func() { mgr.Close() })
	return mgr
}

// Reproduces the review finding: a baseline recorded on feature must not
// survive a switch to a clean main, or Reject would write feature's text there.
func TestBranchSwitchCleanCheckoutDropsOldBaselines(t *testing.T) {
	dir := newBranchRepo(t)
	mgr := newRepoManager(t, dir)
	ws := mgr.ActiveWorkspace()
	ctx := context.Background()
	a := filepath.Join(dir, "a.txt")

	writeFile(t, a, "feature edited\n")
	if err := ws.Review.RefreshFromGit(ctx); err != nil {
		t.Fatal(err)
	}
	if ws.Review.Summary().PendingFiles != 1 {
		t.Fatal("expected the edit to be tracked")
	}
	gitRun(t, dir, "commit", "-qam", "edit") // committed from a terminal

	if err := mgr.BeginBranchSwitch(dir)(ctx, "main"); err != nil {
		t.Fatal(err)
	}
	if got := mgr.WorkspaceBranch(ws); got != "main" {
		t.Fatalf("branch = %q", got)
	}
	if n := ws.Review.Summary().PendingFiles; n != 0 {
		t.Fatalf("clean main should have no review items, got %d", n)
	}
	if err := ws.Review.RejectFile(0); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, a); got != "main\n" {
		t.Fatalf("main's a.txt was overwritten: %q", got)
	}
}

func TestBranchSwitchCarriesUncommittedChangesAgainstNewHead(t *testing.T) {
	dir := newBranchRepo(t)
	mgr := newRepoManager(t, dir)
	ws := mgr.ActiveWorkspace()
	ctx := context.Background()
	b := filepath.Join(dir, "b.txt")

	writeFile(t, b, "shared edited\n")
	if err := ws.Review.RefreshFromGit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := mgr.BeginBranchSwitch(dir)(ctx, "main"); err != nil {
		t.Fatal(err)
	}
	files := ws.Review.Files()
	if len(files) != 1 || files[0].RelPath != "b.txt" || files[0].BaseText != "shared\n" {
		t.Fatalf("expected b.txt against main's HEAD, got %+v", files)
	}
	if err := ws.Review.RejectFile(0); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, b); got != "shared\n" {
		t.Fatalf("reject should restore main's HEAD content, got %q", got)
	}
}

func TestBranchSwitchFreezesReviewUntilRebuilt(t *testing.T) {
	dir := newBranchRepo(t)
	mgr := newRepoManager(t, dir)
	ws := mgr.ActiveWorkspace()
	ctx := context.Background()
	writeFile(t, filepath.Join(dir, "b.txt"), "x\n")
	_ = ws.Review.RefreshFromGit(ctx)

	finish := mgr.BeginBranchSwitch(dir)
	if !ws.Review.Reloading() {
		t.Fatal("review should be frozen during the switch")
	}
	if ws.Review.AcceptFile(0) {
		t.Fatal("accept must be refused while reloading")
	}
	if err := ws.Review.RejectFile(0); !errors.Is(err, ErrReviewReloading) {
		t.Fatalf("reject err = %v", err)
	}
	if err := ws.Review.RefreshFromGit(ctx); !errors.Is(err, ErrReviewReloading) {
		t.Fatalf("refresh err = %v", err)
	}
	if err := finish(ctx, "main"); err != nil {
		t.Fatal(err)
	}
	if ws.Review.Reloading() {
		t.Fatal("review should be usable after the switch")
	}

	// A failed switch unfreezes without touching the session.
	before := ws.Review.Summary()
	if err := mgr.BeginBranchSwitch(dir)(ctx, "does-not-exist"); err == nil {
		t.Fatal("expected switch error")
	}
	if ws.Review.Reloading() || ws.Review.Summary() != before {
		t.Fatal("failed switch should leave the review as it was")
	}
}

func TestBranchSwitchUpdatesEveryTaskOnTheCheckout(t *testing.T) {
	dir := newBranchRepo(t)
	mgr := newRepoManager(t, dir)
	first := mgr.ActiveWorkspace()
	second, _ := mgr.CreateSharedWorkspace("other", PaneAgent)
	ctx := context.Background()
	a := filepath.Join(dir, "a.txt")
	writeFile(t, a, "feature edited\n")
	_ = second.Review.RefreshFromGit(ctx)
	gitRun(t, dir, "commit", "-qam", "edit")

	if err := mgr.BeginBranchSwitch(dir)(ctx, "main"); err != nil {
		t.Fatal(err)
	}
	for _, ws := range []*Workspace{first, second} {
		if got := mgr.WorkspaceBranch(ws); got != "main" {
			t.Fatalf("task %d branch = %q", ws.ID, got)
		}
		if n := ws.Review.Summary().PendingFiles; n != 0 {
			t.Fatalf("task %d kept %d stale review items", ws.ID, n)
		}
	}
}
