package core

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"unicode/utf8"

	"dodo/internal/agent"
	gitservice "dodo/internal/git"
	"dodo/internal/review"
	"dodo/internal/workspace"
)

// ReviewController tracks multi-file agent and git working-tree edits for a workspace,
// supporting hunk-level and file-level accept/reject with atomic disk writes.
//
// Baselines belong to one checkout (HEAD commit and branch). Every successful
// git status read is compared with that checkout; when it moved, by the
// workbench or a terminal, the session is rebuilt from the new HEAD instead
// of being recomputed, and Accept/Reject verify the checkout before acting.
type ReviewController struct {
	mu         sync.RWMutex
	root       string
	backend    workspace.Backend
	session    *review.Session
	selfWrites *review.SelfWriteTracker
	onChange   func()
	// onCheckout reports the branch seen by a successful status read so the
	// manager can keep every task on this checkout labelled correctly.
	onCheckout func(branch string)
	// rebaseHolds counts in-flight checkout changes. While it is positive,
	// Accept, Reject and incremental refreshes are refused; each holder
	// releases exactly once through EndRebase, so one switch finishing can
	// never unfreeze the review for another that is still running.
	rebaseHolds int
	// issues lists changed files that are not offered for review because
	// their baseline or working copy could not be read safely.
	issues []ReviewIssue
	// snap is the checkout the session's baselines belong to. mustConfirm is
	// set when baselines were dropped because git could not be read; the next
	// successful read rebuilds the session and records a new snap.
	snap        checkout
	mustConfirm bool
}

// checkout identifies the commit and branch a set of baselines was taken from.
type checkout struct {
	known                bool
	head, branch         string
	detached, hasCommits bool
}

func checkoutOf(st gitservice.Status) checkout {
	return checkout{known: true, head: st.Head, branch: st.Branch, detached: st.Detached, hasCommits: st.HasCommits}
}

// ReviewIssue is a changed file left out of the review, or (with an empty
// Path) a failure to read the git status. Pressing g in the Diff pane retries.
type ReviewIssue struct {
	Path, Reason string
}

var (
	// ErrReviewReloading is returned while the review baseline is being rebuilt.
	ErrReviewReloading = errors.New("review baseline is reloading after a branch switch")
	// ErrCheckoutChanged is returned by Accept/Reject when HEAD or the branch
	// moved since the baselines were taken; the review has been rebuilt.
	ErrCheckoutChanged = errors.New("the checkout changed since this review was built; it was rebuilt, review it again")
	// ErrCheckoutUnverified is returned when a git checkout's state cannot be read.
	ErrCheckoutUnverified = errors.New("cannot confirm the current checkout")
	// ErrFileChanged is returned by Reject when the file on disk no longer
	// matches the reviewed snapshot.
	ErrFileChanged = errors.New("the file changed on disk since the last refresh; press g to refresh")
)

func NewReviewController(root string, backend workspace.Backend, onChange func()) *ReviewController {
	return &ReviewController{
		root:       filepath.Clean(root),
		backend:    backend,
		session:    review.NewSession("ws", review.SourceNativeAgent, "dodo"),
		selfWrites: review.NewSelfWriteTracker(0),
		onChange:   onChange,
	}
}

// RecordAgentWrite records an agent-initiated file edit into the review session.
func (r *ReviewController) RecordAgentWrite(absPath, oldText string, oldExists bool, newText string, agentName string) {
	if r == nil || absPath == "" {
		return
	}
	r.bindCheckout(context.Background())
	rel := r.relPath(absPath)
	r.mu.Lock()
	r.session.UpsertFile(absPath, rel, oldText, oldExists, newText, true, review.SourceNativeAgent, agentName)
	r.mu.Unlock()
	if r.onChange != nil {
		r.onChange()
	}
}

// bindCheckout records the current checkout for a session that has none yet,
// so baselines recorded before the first git refresh are bound too.
func (r *ReviewController) bindCheckout(ctx context.Context) {
	if r.backend == nil {
		return
	}
	r.mu.RLock()
	bound := r.snap.known || r.mustConfirm
	r.mu.RUnlock()
	if bound {
		return
	}
	st, err := r.backend.GitReadStatus(ctx, r.root)
	if err != nil {
		return // not a git checkout (or unreadable): nothing to bind to
	}
	r.mu.Lock()
	if !r.snap.known && !r.mustConfirm {
		r.snap = checkoutOf(st)
	}
	r.mu.Unlock()
}

// RefreshFromGit reconciles the review session with git working-tree modifications
// so edits made by external CLI agents or shell commands are also reviewable.
// If the checkout moved since the baselines were taken, the session is rebuilt.
func (r *ReviewController) RefreshFromGit(ctx context.Context) error {
	if r == nil || r.backend == nil {
		return nil
	}
	if r.Reloading() {
		return ErrReviewReloading
	}
	status, err := r.backend.GitReadStatus(ctx, r.root)
	if err != nil {
		r.mu.Lock()
		if r.rebaseHolds == 0 {
			r.issues = []ReviewIssue{{Reason: "git status: " + err.Error()}}
		}
		r.mu.Unlock()
		return err
	}
	r.mu.Lock()
	if r.rebaseHolds > 0 {
		r.mu.Unlock()
		return ErrReviewReloading
	}
	cur := checkoutOf(status)
	if r.mustConfirm || (r.snap.known && r.snap != cur) {
		r.rebuildLocked(ctx, status)
	} else {
		r.refreshLocked(ctx, status)
	}
	r.snap, r.mustConfirm = cur, false
	r.mu.Unlock()
	r.reportCheckout(status)
	if r.onChange != nil {
		r.onChange()
	}
	return nil
}

func (r *ReviewController) reportCheckout(status gitservice.Status) {
	if r.onCheckout != nil && status.Branch != "" {
		r.onCheckout(status.Branch)
	}
}

// refreshLocked recomputes tracked files and adds new changes for an unchanged checkout.
func (r *ReviewController) refreshLocked(ctx context.Context, status gitservice.Status) {
	r.issues = nil
	seen := make(map[string]bool, len(status.Files))
	for _, gf := range status.Files {
		absPath := filepath.Join(r.root, filepath.FromSlash(gf.Path))
		seen[absPath] = true
		r.applyGitFileLocked(ctx, status.HasCommits, gf.Path, absPath)
	}
	// Recompute other tracked files in case they were reverted externally.
	for _, f := range append([]*review.File(nil), r.session.Files...) {
		if f == nil || seen[f.AbsPath] {
			continue
		}
		r.recomputeLocked(f)
	}
	r.session.PruneClean()
}

// rebuildLocked discards every baseline and loads the changes against status's HEAD.
func (r *ReviewController) rebuildLocked(ctx context.Context, status gitservice.Status) {
	r.session = review.NewSession("ws", review.SourceNativeAgent, "dodo")
	r.issues = nil
	for _, gf := range status.Files {
		absPath := filepath.Join(r.root, filepath.FromSlash(gf.Path))
		r.applyGitFileLocked(ctx, status.HasCommits, gf.Path, absPath)
	}
	r.session.PruneClean()
}

// applyGitFileLocked adds or recomputes one changed file. A file whose working
// copy or baseline cannot be read as text is left out and recorded as an
// issue: an item with a guessed side could make Reject delete or overwrite
// real content.
func (r *ReviewController) applyGitFileLocked(ctx context.Context, fromHEAD bool, rel, absPath string) {
	if f := r.session.FileByPath(absPath); f != nil {
		r.recomputeLocked(f)
		return
	}
	w := r.readWorking(absPath)
	if w.err != nil {
		r.issues = append(r.issues, ReviewIssue{Path: rel, Reason: w.err.Error()})
		return
	}
	baseText, baseExists, err := r.backend.GitReadReviewBase(ctx, r.root, rel, fromHEAD)
	if err != nil {
		r.issues = append(r.issues, ReviewIssue{Path: rel, Reason: err.Error()})
		return
	}
	r.session.UpsertFile(absPath, rel, baseText, baseExists, w.text, w.exists, review.SourceWorkspaceGit, "git")
}

// recomputeLocked re-reads a tracked file. It drops the item, with an issue,
// when the working copy is no longer reviewable text.
func (r *ReviewController) recomputeLocked(f *review.File) {
	w := r.readWorking(f.AbsPath)
	if w.err != nil {
		r.session.RemoveFile(f.AbsPath)
		r.issues = append(r.issues, ReviewIssue{Path: f.RelPath, Reason: w.err.Error()})
		return
	}
	f.Recompute(w.text, w.exists)
}

// workingCopy is one read of a working-tree file. err is set when the file
// exists but is binary, too large or unreadable.
type workingCopy struct {
	text   string
	exists bool
	err    error
}

func (r *ReviewController) readWorking(absPath string) workingCopy {
	_, data, exists, _, err := r.backend.FileStore().OpenData(absPath)
	if err != nil {
		if os.IsNotExist(err) {
			return workingCopy{}
		}
		return workingCopy{err: fmt.Errorf("read: %w", err)}
	}
	if !exists {
		return workingCopy{}
	}
	if len(data) > gitservice.MaxGutterBytes || bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
		return workingCopy{exists: true, err: gitservice.ErrBaseNotText}
	}
	txt, _, _ := workspace.DecodeText(data)
	return workingCopy{text: txt, exists: true}
}

// Issues returns the changed files that are currently left out of the review.
func (r *ReviewController) Issues() []ReviewIssue {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return append([]ReviewIssue(nil), r.issues...)
}

// BeginRebase freezes the review session before the checkout changes HEAD.
// It waits for an in-flight refresh, which holds the lock, to finish first.
// Every call must be paired with exactly one EndRebase.
func (r *ReviewController) BeginRebase() {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.rebaseHolds++
	r.mu.Unlock()
	if r.onChange != nil {
		r.onChange()
	}
}

// EndRebase releases one BeginRebase hold. With rebuild it first discards
// every tracked baseline and reloads the uncommitted working-tree changes
// against the current HEAD; use it after HEAD moved, because old baselines
// would otherwise be written back by Reject. The session stays frozen while
// the rebuild runs and while other holds remain.
func (r *ReviewController) EndRebase(ctx context.Context, rebuild bool) error {
	if r == nil {
		return nil
	}
	var err error
	if rebuild {
		err = r.rebuildFromGit(ctx)
	}
	r.mu.Lock()
	if r.rebaseHolds > 0 {
		r.rebaseHolds--
	}
	r.mu.Unlock()
	if r.onChange != nil {
		r.onChange()
	}
	return err
}

func (r *ReviewController) rebuildFromGit(ctx context.Context) error {
	if r.backend == nil {
		return nil
	}
	status, err := r.backend.GitReadStatus(ctx, r.root)
	r.mu.Lock()
	if err != nil {
		// The old baselines are wrong for the new HEAD whatever happens next:
		// clear them, and rebuild on the next successful status read.
		r.session = review.NewSession("ws", review.SourceNativeAgent, "dodo")
		r.issues = []ReviewIssue{{Reason: "git status: " + err.Error()}}
		r.snap, r.mustConfirm = checkout{}, true
		r.mu.Unlock()
		return err
	}
	r.rebuildLocked(ctx, status)
	r.snap, r.mustConfirm = checkoutOf(status), false
	r.mu.Unlock()
	r.reportCheckout(status)
	return nil
}

// Reloading reports whether the baseline is being rebuilt after a checkout change.
func (r *ReviewController) Reloading() bool {
	if r == nil {
		return false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.rebaseHolds > 0
}

// verifyCheckout confirms that HEAD and the branch still match the checkout
// the baselines were taken from. If they moved, the session is rebuilt and
// ErrCheckoutChanged is returned so the caller does not act on stale hunks.
func (r *ReviewController) verifyCheckout(ctx context.Context) error {
	if r.backend == nil {
		return nil
	}
	r.mu.RLock()
	snap, mustConfirm, holds := r.snap, r.mustConfirm, r.rebaseHolds
	r.mu.RUnlock()
	if holds > 0 {
		return ErrReviewReloading
	}
	status, err := r.backend.GitReadStatus(ctx, r.root)
	if err != nil {
		if snap.known || mustConfirm {
			return fmt.Errorf("%w: %v", ErrCheckoutUnverified, err)
		}
		return nil // not a git checkout: agent baselines need no binding
	}
	cur := checkoutOf(status)
	if !snap.known && !mustConfirm {
		r.mu.Lock()
		if !r.snap.known && !r.mustConfirm {
			r.snap = cur
		}
		r.mu.Unlock()
		return nil
	}
	if mustConfirm || snap != cur {
		if err := r.RefreshFromGit(ctx); err != nil {
			return err
		}
		return ErrCheckoutChanged
	}
	return nil
}

func (r *ReviewController) relPath(absPath string) string {
	if rel, err := filepath.Rel(r.root, absPath); err == nil && !strings.HasPrefix(rel, "..") {
		return filepath.ToSlash(rel)
	}
	return filepath.ToSlash(absPath)
}

// Summary returns aggregate pending file/hunk/line counts.
func (r *ReviewController) Summary() review.SessionSummary {
	if r == nil {
		return review.SessionSummary{}
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.session.Summary()
}

// Files returns a snapshot slice of tracked review files.
func (r *ReviewController) Files() []*review.File {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]*review.File, len(r.session.Files))
	copy(out, r.session.Files)
	return out
}

// AcceptHunk accepts one hunk in fileIdx, moving the baseline forward.
// It reports false with an error when the checkout moved or cannot be confirmed.
func (r *ReviewController) AcceptHunk(fileIdx, hunkIdx int) (bool, error) {
	return r.accept(fileIdx, func(f *review.File) bool { return f.AcceptHunk(hunkIdx) })
}

// AcceptFile accepts all pending hunks in fileIdx.
func (r *ReviewController) AcceptFile(fileIdx int) (bool, error) {
	return r.accept(fileIdx, func(f *review.File) bool { return f.AcceptAll() })
}

func (r *ReviewController) accept(fileIdx int, apply func(*review.File) bool) (bool, error) {
	if r == nil {
		return false, nil
	}
	if err := r.verifyCheckout(context.Background()); err != nil {
		return false, err
	}
	r.mu.Lock()
	if r.rebaseHolds > 0 {
		r.mu.Unlock()
		return false, ErrReviewReloading
	}
	if fileIdx < 0 || fileIdx >= len(r.session.Files) {
		r.mu.Unlock()
		return false, nil
	}
	ok := apply(r.session.Files[fileIdx])
	if ok {
		r.session.PruneClean()
	}
	r.mu.Unlock()
	if ok && r.onChange != nil {
		r.onChange()
	}
	return ok, nil
}

// RejectHunk reverts a single hunk back to its baseline on disk.
func (r *ReviewController) RejectHunk(fileIdx, hunkIdx int) error {
	return r.reject(fileIdx, func(f *review.File) (string, bool, bool) {
		edit, ok := f.RejectHunkEdit(hunkIdx)
		if !ok {
			return "", false, false
		}
		return review.ApplyByteEdit(f.CurrText, edit), true, true
	})
}

// RejectFile reverts the entire file back to its baseline (or deletes it if newly created).
func (r *ReviewController) RejectFile(fileIdx int) error {
	return r.reject(fileIdx, func(f *review.File) (string, bool, bool) {
		return f.BaseText, f.BaseExists, true
	})
}

// reject writes the text chosen by plan back to disk after verifying that the
// checkout and the file on disk still match what was reviewed.
func (r *ReviewController) reject(fileIdx int, plan func(*review.File) (text string, exists, ok bool)) error {
	if r == nil {
		return nil
	}
	if err := r.verifyCheckout(context.Background()); err != nil {
		return err
	}
	r.mu.Lock()
	if r.rebaseHolds > 0 {
		r.mu.Unlock()
		return ErrReviewReloading
	}
	if fileIdx < 0 || fileIdx >= len(r.session.Files) {
		r.mu.Unlock()
		return nil
	}
	f := r.session.Files[fileIdx]
	absPath, snapText, snapExists := f.AbsPath, f.CurrText, f.CurrExists
	newText, newExists, ok := plan(f)
	r.mu.Unlock()
	if !ok {
		return nil
	}

	// Never write over content the review has not seen (e.g. the file became
	// binary or was edited after the last refresh).
	w := r.readWorking(absPath)
	if w.err != nil || w.exists != snapExists || (w.exists && w.text != normalizeEOL(snapText)) {
		return ErrFileChanged
	}
	if err := r.writeDiskText(absPath, newText, newExists); err != nil {
		return err
	}
	r.mu.Lock()
	if tf := r.session.FileByPath(absPath); tf != nil {
		tf.Recompute(newText, newExists)
		r.session.PruneClean()
	}
	r.mu.Unlock()
	if r.onChange != nil {
		r.onChange()
	}
	return nil
}

func normalizeEOL(s string) string { return strings.ReplaceAll(s, "\r\n", "\n") }

func (r *ReviewController) writeDiskText(absPath, text string, shouldExist bool) error {
	if !shouldExist {
		err := os.Remove(absPath)
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		if inv, ok := r.backend.(workspace.SearchCacheInvalidator); ok {
			inv.InvalidateSearchCache([]string{absPath}, true)
		}
		return nil
	}
	_, data, exists, st, err := r.backend.FileStore().OpenData(absPath)
	if err != nil {
		return err
	}
	var bom, crlf bool
	if exists {
		_, bom, crlf = workspace.DecodeText(data)
	}
	encoded := agent.EncodeTextLike(strings.ReplaceAll(text, "\r\n", "\n"), bom, crlf)
	r.selfWrites.Record(absPath, encoded)
	_, err = r.backend.FileStore().SaveData(absPath, encoded, st.Hash, exists, true)
	if err != nil {
		return err
	}
	if inv, ok := r.backend.(workspace.SearchCacheInvalidator); ok {
		inv.InvalidateSearchCache([]string{absPath}, !exists)
	}
	return nil
}
