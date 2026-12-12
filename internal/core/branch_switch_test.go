package core

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"

	gitservice "dodo/internal/git"
	"dodo/internal/workspace"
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

func switchTo(t *testing.T, mgr *WorkspaceManager, dir, name string) error {
	t.Helper()
	finish, err := mgr.BeginBranchSwitch(dir)
	if err != nil {
		t.Fatal(err)
	}
	return finish(context.Background(), name)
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

	if err := switchTo(t, mgr, dir, "main"); err != nil {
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
	if err := switchTo(t, mgr, dir, "main"); err != nil {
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

	finish, err := mgr.BeginBranchSwitch(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !ws.Review.Reloading() {
		t.Fatal("review should be frozen during the switch")
	}
	if ok, _ := ws.Review.AcceptFile(0); ok {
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
	if err := switchTo(t, mgr, dir, "does-not-exist"); err == nil {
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

	if err := switchTo(t, mgr, dir, "main"); err != nil {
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

// flakyBackend injects git failures into an otherwise real local backend.
type flakyBackend struct {
	workspace.Backend
	failBase   atomic.Value // string: rel path whose baseline read fails
	failStatus atomic.Bool
	failSwitch atomic.Bool // GitSwitchBranch errors without touching the repo
	// failStatusAfterSwitch makes status reads fail once a real switch ran.
	failStatusAfterSwitch atomic.Bool
}

func (b *flakyBackend) GitSwitchBranch(ctx context.Context, root, name string) error {
	if b.failSwitch.Load() {
		return fmt.Errorf("switch timed out")
	}
	err := b.Backend.GitSwitchBranch(ctx, root, name)
	if b.failStatusAfterSwitch.Load() {
		b.failStatus.Store(true)
	}
	return err
}

func (b *flakyBackend) GitReadReviewBase(ctx context.Context, root, rel string, fromHEAD bool) (string, bool, error) {
	if v, _ := b.failBase.Load().(string); v == rel {
		return "", false, context.DeadlineExceeded
	}
	return b.Backend.GitReadReviewBase(ctx, root, rel, fromHEAD)
}

func (b *flakyBackend) GitReadStatus(ctx context.Context, dir string) (gitservice.Status, error) {
	if b.failStatus.Load() {
		return gitservice.Status{}, fmt.Errorf("status timed out")
	}
	return b.Backend.GitReadStatus(ctx, dir)
}

func newFlakyManager(t *testing.T, dir string) (*WorkspaceManager, *flakyBackend) {
	t.Helper()
	fb := &flakyBackend{Backend: workspace.NewLocalBackend()}
	fb.failBase.Store("")
	mgr := NewWorkspaceManager(ManagerOptions{Root: dir, Backend: fb, SkipTermPTY: true})
	t.Cleanup(func() { mgr.Close() })
	return mgr, fb
}

// Review finding: a tracked file whose baseline read fails must not become a
// "new file" item, or Reject deletes it together with its uncommitted edits.
func TestBranchSwitchBaselineReadFailureNeverOffersDelete(t *testing.T) {
	dir := newBranchRepo(t)
	mgr, fb := newFlakyManager(t, dir)
	ws := mgr.ActiveWorkspace()
	b := filepath.Join(dir, "b.txt")
	writeFile(t, b, "shared edited\n")

	fb.failBase.Store("b.txt")
	if err := switchTo(t, mgr, dir, "main"); err != nil {
		t.Fatalf("checkout and rebuild themselves succeeded: %v", err)
	}
	if n := ws.Review.Summary().PendingFiles; n != 0 {
		t.Fatalf("unreadable baseline must not be reviewable, got %d items", n)
	}
	issues := ws.Review.Issues()
	if len(issues) != 1 || issues[0].Path != "b.txt" {
		t.Fatalf("expected a retryable issue for b.txt, got %+v", issues)
	}
	_ = ws.Review.RejectFile(0)
	if got := readFile(t, b); got != "shared edited\n" {
		t.Fatalf("uncommitted edit lost: %q", got)
	}

	// Retrying once git answers again yields the correct HEAD baseline.
	fb.failBase.Store("")
	if err := ws.Review.RefreshFromGit(context.Background()); err != nil {
		t.Fatal(err)
	}
	files := ws.Review.Files()
	if len(files) != 1 || !files[0].BaseExists || files[0].BaseText != "shared\n" || len(ws.Review.Issues()) != 0 {
		t.Fatalf("retry should restore the item, got %+v issues %+v", files, ws.Review.Issues())
	}
}

func TestReviewSkipsBinaryTrackedFiles(t *testing.T) {
	dir := newBranchRepo(t)
	mgr := newRepoManager(t, dir)
	ws := mgr.ActiveWorkspace()
	bin := filepath.Join(dir, "img.bin")
	writeFile(t, bin, "a\x00b")
	gitRun(t, dir, "add", "img.bin")
	gitRun(t, dir, "commit", "-qm", "bin")
	writeFile(t, bin, "a\x00c")
	if err := ws.Review.RefreshFromGit(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := ws.Review.Summary().PendingFiles; n != 0 {
		t.Fatalf("binary file must not be offered for review, got %d", n)
	}
	if is := ws.Review.Issues(); len(is) != 1 || is[0].Path != "img.bin" {
		t.Fatalf("issues = %+v", is)
	}
}

func TestBranchSwitchReportsRebuildFailureSeparately(t *testing.T) {
	dir := newBranchRepo(t)
	mgr, fb := newFlakyManager(t, dir)
	ws := mgr.ActiveWorkspace()
	finish, err := mgr.BeginBranchSwitch(dir)
	if err != nil {
		t.Fatal(err)
	}
	fb.failStatus.Store(true)
	err = finish(context.Background(), "main")
	if !errors.Is(err, ErrReviewRebuild) {
		t.Fatalf("expected ErrReviewRebuild, got %v", err)
	}
	if got := mgr.WorkspaceBranch(ws); got != "main" {
		t.Fatalf("checkout succeeded, branch should be main, got %q", got)
	}
	if ws.Review.Reloading() || ws.Review.Summary().PendingFiles != 0 || len(ws.Review.Issues()) != 1 {
		t.Fatalf("expected an empty, unfrozen review with a retryable issue: %+v", ws.Review.Issues())
	}
}

// Review finding: overlapping switches must not unfreeze each other.
func TestOverlappingBranchSwitchesAreSerialized(t *testing.T) {
	dir := newBranchRepo(t)
	mgr := newRepoManager(t, dir)
	ws := mgr.ActiveWorkspace()
	finish, err := mgr.BeginBranchSwitch(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.BeginBranchSwitch(dir); !errors.Is(err, ErrSwitchInProgress) {
		t.Fatalf("second switch err = %v", err)
	}
	if !ws.Review.Reloading() {
		t.Fatal("first switch must still hold the review")
	}
	if err := finish(context.Background(), "main"); err != nil {
		t.Fatal(err)
	}
	if ws.Review.Reloading() {
		t.Fatal("review should be released")
	}
	if err := switchTo(t, mgr, dir, "feature"); err != nil {
		t.Fatalf("a new switch is allowed once the first finished: %v", err)
	}
}

func TestRebaseHoldsAreCounted(t *testing.T) {
	r := NewReviewController(t.TempDir(), nil, nil)
	r.BeginRebase()
	r.BeginRebase()
	_ = r.EndRebase(context.Background(), false)
	if !r.Reloading() {
		t.Fatal("one release must not clear another holder")
	}
	_ = r.EndRebase(context.Background(), false)
	if r.Reloading() {
		t.Fatal("all holds released")
	}
}

// Review finding: a failing post-checkout hook makes `git switch` exit non-zero
// after the worktree already moved. The old baselines must not survive.
func TestBranchSwitchHookFailureAfterCheckoutRebuildsBaselines(t *testing.T) {
	dir := newBranchRepo(t)
	mgr := newRepoManager(t, dir)
	ws := mgr.ActiveWorkspace()
	ctx := context.Background()
	a := filepath.Join(dir, "a.txt")

	writeFile(t, a, "feature edited\n")
	if err := ws.Review.RefreshFromGit(ctx); err != nil {
		t.Fatal(err)
	}
	gitRun(t, dir, "commit", "-qam", "edit")
	hook := filepath.Join(dir, ".git", "hooks", "post-checkout")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	err := switchTo(t, mgr, dir, "main")
	if !errors.Is(err, ErrSwitchIncomplete) || errors.Is(err, ErrCheckoutUnconfirmed) || errors.Is(err, ErrReviewRebuild) {
		t.Fatalf("expected only ErrSwitchIncomplete, got %v", err)
	}
	if got := mgr.WorkspaceBranch(ws); got != "main" {
		t.Fatalf("task should follow the actual checkout, got %q", got)
	}
	if ws.Review.Reloading() || ws.Review.Summary().PendingFiles != 0 {
		t.Fatalf("expected a rebuilt, clean review; got %+v", ws.Review.Files())
	}
	_ = ws.Review.RejectFile(0)
	if got := readFile(t, a); got != "main\n" {
		t.Fatalf("feature content written into main: %q", got)
	}
}

// When the resulting HEAD cannot be confirmed, the old baselines are cleared.
func TestBranchSwitchUnconfirmedHeadClearsBaselines(t *testing.T) {
	dir := newBranchRepo(t)
	mgr, fb := newFlakyManager(t, dir)
	ws := mgr.ActiveWorkspace()
	writeFile(t, filepath.Join(dir, "a.txt"), "feature edited\n")
	if err := ws.Review.RefreshFromGit(context.Background()); err != nil {
		t.Fatal(err)
	}
	fb.failSwitch.Store(true)
	fb.failStatus.Store(true)
	err := switchTo(t, mgr, dir, "main")
	if !errors.Is(err, ErrSwitchIncomplete) || !errors.Is(err, ErrCheckoutUnconfirmed) || !errors.Is(err, ErrReviewRebuild) {
		t.Fatalf("expected incomplete, unconfirmed switch and rebuild failure, got %v", err)
	}
	if got := mgr.WorkspaceBranch(ws); got != "feature" {
		t.Fatalf("an unconfirmed checkout must not relabel the task, got %q", got)
	}
	if ws.Review.Reloading() || ws.Review.Summary().PendingFiles != 0 || len(ws.Review.Issues()) == 0 {
		t.Fatalf("old baselines must be cleared with a retryable issue: files=%+v issues=%+v", ws.Review.Files(), ws.Review.Issues())
	}
}

// A switch error with a confirmed, unchanged HEAD keeps the review as it was.
func TestBranchSwitchErrorWithUnchangedHeadKeepsReview(t *testing.T) {
	dir := newBranchRepo(t)
	mgr, fb := newFlakyManager(t, dir)
	ws := mgr.ActiveWorkspace()
	writeFile(t, filepath.Join(dir, "a.txt"), "feature edited\n")
	if err := ws.Review.RefreshFromGit(context.Background()); err != nil {
		t.Fatal(err)
	}
	fb.failSwitch.Store(true)
	err := switchTo(t, mgr, dir, "main")
	if err == nil || errors.Is(err, ErrSwitchIncomplete) {
		t.Fatalf("expected a plain switch error, got %v", err)
	}
	if mgr.WorkspaceBranch(ws) != "feature" || ws.Review.Reloading() || ws.Review.Summary().PendingFiles != 1 {
		t.Fatal("unchanged checkout should keep branch and review")
	}
}

// Review finding: a staged new file with unstaged edits must reject back to
// its staged content, not be deleted (which left git showing "AD").
func TestRejectStagedNewFileRestoresStagedContent(t *testing.T) {
	dir := newBranchRepo(t)
	mgr := newRepoManager(t, dir)
	ws := mgr.ActiveWorkspace()
	n := filepath.Join(dir, "new.txt")
	writeFile(t, n, "staged\n")
	gitRun(t, dir, "add", "new.txt")
	writeFile(t, n, "staged\nedited\n")
	if err := switchTo(t, mgr, dir, "main"); err != nil {
		t.Fatal(err)
	}
	files := ws.Review.Files()
	if len(files) != 1 || !files[0].BaseExists || files[0].BaseText != "staged\n" {
		t.Fatalf("expected the staged content as baseline, got %+v", files)
	}
	if err := ws.Review.RejectFile(0); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, n); got != "staged\n" {
		t.Fatalf("reject should restore the staged content, got %q", got)
	}
}

// Review finding: a commit plus `git switch` from a terminal must not leave
// feature baselines that Reject can write into main.
func TestTerminalBranchSwitchRebuildsAndBlocksStaleReject(t *testing.T) {
	dir := newBranchRepo(t)
	mgr := newRepoManager(t, dir)
	ws := mgr.ActiveWorkspace()
	other, _ := mgr.CreateSharedWorkspace("other", PaneAgent)
	ctx := context.Background()
	a := filepath.Join(dir, "a.txt")
	writeFile(t, a, "feature edited\n")
	if err := ws.Review.RefreshFromGit(ctx); err != nil {
		t.Fatal(err)
	}
	gitRun(t, dir, "commit", "-qam", "edit")
	gitRun(t, dir, "switch", "-q", "main")

	// Reject before any refresh: the checkout check catches the move.
	if err := ws.Review.RejectFile(0); !errors.Is(err, ErrCheckoutChanged) {
		t.Fatalf("expected ErrCheckoutChanged, got %v", err)
	}
	if got := readFile(t, a); got != "main\n" {
		t.Fatalf("main's a.txt was overwritten: %q", got)
	}
	if n := ws.Review.Summary().PendingFiles; n != 0 {
		t.Fatalf("the review should have been rebuilt for main, got %d items", n)
	}
	for _, w := range []*Workspace{ws, other} {
		if got := mgr.WorkspaceBranch(w); got != "main" {
			t.Fatalf("task %d label = %q, want main", w.ID, got)
		}
	}

	// A refresh alone also rebuilds after a terminal switch.
	writeFile(t, a, "main edited\n")
	_ = ws.Review.RefreshFromGit(ctx)
	gitRun(t, dir, "stash", "-q")
	gitRun(t, dir, "switch", "-q", "feature")
	if err := ws.Review.RefreshFromGit(ctx); err != nil {
		t.Fatal(err)
	}
	if n := ws.Review.Summary().PendingFiles; n != 0 {
		t.Fatalf("stale main item survived the terminal switch: %+v", ws.Review.Files())
	}
}

// Review finding: once git can be read again after an unconfirmed switch,
// every task on the checkout must follow the actual branch.
func TestRecoveredStatusSyncsBranchLabels(t *testing.T) {
	dir := newBranchRepo(t)
	mgr, fb := newFlakyManager(t, dir)
	ws := mgr.ActiveWorkspace()
	other, _ := mgr.CreateSharedWorkspace("other", PaneAgent)
	hook := filepath.Join(dir, ".git", "hooks", "post-checkout")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	fb.failStatusAfterSwitch.Store(true)
	err := switchTo(t, mgr, dir, "main")
	if !errors.Is(err, ErrCheckoutUnconfirmed) {
		t.Fatalf("expected an unconfirmed checkout, got %v", err)
	}
	if mgr.WorkspaceBranch(ws) != "feature" {
		t.Fatal("label should stay until the checkout is confirmed")
	}
	fb.failStatusAfterSwitch.Store(false)
	fb.failStatus.Store(false)
	if err := ws.Review.RefreshFromGit(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, w := range []*Workspace{ws, other} {
		if got := mgr.WorkspaceBranch(w); got != "main" {
			t.Fatalf("task %d label = %q after recovery, want main", w.ID, got)
		}
	}
	if len(ws.Review.Issues()) != 0 {
		t.Fatalf("recovered refresh should clear issues: %+v", ws.Review.Issues())
	}
}

// Review finding: an item already in the Diff must be re-validated when its
// working copy turns binary, and Reject must not write over unseen content.
func TestExistingItemTurnsBinaryOrChangesIsNotRejected(t *testing.T) {
	dir := newBranchRepo(t)
	mgr := newRepoManager(t, dir)
	ws := mgr.ActiveWorkspace()
	ctx := context.Background()
	a := filepath.Join(dir, "a.txt")
	writeFile(t, a, "feature edited\n")
	if err := ws.Review.RefreshFromGit(ctx); err != nil {
		t.Fatal(err)
	}

	// Edited after the refresh: Reject refuses instead of discarding it.
	writeFile(t, a, "edited again\n")
	if err := ws.Review.RejectFile(0); !errors.Is(err, ErrFileChanged) {
		t.Fatalf("expected ErrFileChanged, got %v", err)
	}
	if got := readFile(t, a); got != "edited again\n" {
		t.Fatalf("unseen edit lost: %q", got)
	}

	// Turned binary: the item is dropped with an issue on refresh.
	writeFile(t, a, "bin\x00ary")
	if err := ws.Review.RefreshFromGit(ctx); err != nil {
		t.Fatal(err)
	}
	if n := ws.Review.Summary().PendingFiles; n != 0 {
		t.Fatalf("binary working copy must not stay reviewable, got %d", n)
	}
	if is := ws.Review.Issues(); len(is) != 1 || is[0].Path != "a.txt" {
		t.Fatalf("issues = %+v", is)
	}
	_ = ws.Review.RejectFile(0)
	if got := readFile(t, a); got != "bin\x00ary" {
		t.Fatalf("binary content overwritten: %q", got)
	}
}
