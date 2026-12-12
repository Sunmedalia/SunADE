package core

import (
	"bytes"
	"context"
	"errors"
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
type ReviewController struct {
	mu         sync.RWMutex
	root       string
	backend    workspace.Backend
	session    *review.Session
	selfWrites *review.SelfWriteTracker
	onChange   func()
	// rebasing is set while the checkout moves to another commit. Accept,
	// Reject and incremental refreshes are refused until ResetToGit rebuilds
	// the baselines from the new HEAD.
	rebasing bool
}

// ErrReviewReloading is returned while the review baseline is being rebuilt.
var ErrReviewReloading = errors.New("review baseline is reloading after a branch switch")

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
	rel := r.relPath(absPath)
	r.mu.Lock()
	r.session.UpsertFile(absPath, rel, oldText, oldExists, newText, true, review.SourceNativeAgent, agentName)
	r.mu.Unlock()
	if r.onChange != nil {
		r.onChange()
	}
}

// RefreshFromGit reconciles the review session with git working-tree modifications
// so edits made by external CLI agents or shell commands are also reviewable.
func (r *ReviewController) RefreshFromGit(ctx context.Context) error {
	if r == nil || r.backend == nil {
		return nil
	}
	status, err := r.backend.GitReadStatus(ctx, r.root)
	if err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.rebasing {
		return ErrReviewReloading
	}
	seen := make(map[string]bool, len(status.Files))
	for _, gf := range status.Files {
		absPath := filepath.Join(r.root, filepath.FromSlash(gf.Path))
		seen[absPath] = true
		baseText, baseExists, _ := r.backend.GitReadBaseContent(ctx, r.root, gf.Path)
		currText, currExists := r.readTextFile(absPath)
		if f := r.session.FileByPath(absPath); f != nil {
			f.Recompute(currText, currExists)
		} else {
			r.session.UpsertFile(absPath, gf.Path, baseText, baseExists, currText, currExists, review.SourceWorkspaceGit, "git")
		}
	}
	// Recompute existing tracked files in case they were reverted externally.
	for _, f := range r.session.Files {
		if f == nil || seen[f.AbsPath] {
			continue
		}
		currText, currExists := r.readTextFile(f.AbsPath)
		f.Recompute(currText, currExists)
	}
	r.session.PruneClean()
	return nil
}

// BeginRebase freezes the review session before the checkout changes HEAD.
// It waits for an in-flight refresh, which holds the lock, to finish first.
func (r *ReviewController) BeginRebase() {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.rebasing = true
	r.mu.Unlock()
	if r.onChange != nil {
		r.onChange()
	}
}

// CancelRebase unfreezes the session when the checkout did not change.
func (r *ReviewController) CancelRebase() {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.rebasing = false
	r.mu.Unlock()
	if r.onChange != nil {
		r.onChange()
	}
}

// Reloading reports whether the baseline is being rebuilt after a checkout change.
func (r *ReviewController) Reloading() bool {
	if r == nil {
		return false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.rebasing
}

// ResetToGit discards every tracked baseline and reloads the uncommitted
// working-tree changes against the current HEAD. Use it after HEAD moves to
// another commit: old baselines would otherwise be written back by Reject.
func (r *ReviewController) ResetToGit(ctx context.Context) error {
	if r == nil {
		return nil
	}
	fresh := review.NewSession("ws", review.SourceNativeAgent, "dodo")
	var err error
	if r.backend != nil {
		var status gitservice.Status
		status, err = r.backend.GitReadStatus(ctx, r.root)
		if err == nil {
			for _, gf := range status.Files {
				absPath := filepath.Join(r.root, filepath.FromSlash(gf.Path))
				baseText, baseExists, _ := r.backend.GitReadBaseContent(ctx, r.root, gf.Path)
				currText, currExists := r.readTextFile(absPath)
				fresh.UpsertFile(absPath, gf.Path, baseText, baseExists, currText, currExists, review.SourceWorkspaceGit, "git")
			}
			fresh.PruneClean()
		}
	}
	// On a status error the old baselines are still wrong for the new HEAD,
	// so the session is cleared rather than kept.
	r.mu.Lock()
	r.session = fresh
	r.rebasing = false
	r.mu.Unlock()
	if r.onChange != nil {
		r.onChange()
	}
	return err
}

func (r *ReviewController) readTextFile(absPath string) (string, bool) {
	_, data, exists, _, err := r.backend.FileStore().OpenData(absPath)
	if err != nil || !exists {
		return "", false
	}
	if bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
		return "", true
	}
	txt, _, _ := workspace.DecodeText(data)
	return txt, true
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
func (r *ReviewController) AcceptHunk(fileIdx, hunkIdx int) bool {
	if r == nil {
		return false
	}
	r.mu.Lock()
	if r.rebasing || fileIdx < 0 || fileIdx >= len(r.session.Files) {
		r.mu.Unlock()
		return false
	}
	f := r.session.Files[fileIdx]
	ok := f.AcceptHunk(hunkIdx)
	if ok {
		r.session.PruneClean()
	}
	r.mu.Unlock()
	if ok && r.onChange != nil {
		r.onChange()
	}
	return ok
}

// AcceptFile accepts all pending hunks in fileIdx.
func (r *ReviewController) AcceptFile(fileIdx int) bool {
	if r == nil {
		return false
	}
	r.mu.Lock()
	if r.rebasing || fileIdx < 0 || fileIdx >= len(r.session.Files) {
		r.mu.Unlock()
		return false
	}
	f := r.session.Files[fileIdx]
	ok := f.AcceptAll()
	if ok {
		r.session.PruneClean()
	}
	r.mu.Unlock()
	if ok && r.onChange != nil {
		r.onChange()
	}
	return ok
}

// RejectHunk reverts a single hunk back to its baseline on disk.
func (r *ReviewController) RejectHunk(fileIdx, hunkIdx int) error {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	if r.rebasing {
		r.mu.Unlock()
		return ErrReviewReloading
	}
	if fileIdx < 0 || fileIdx >= len(r.session.Files) {
		r.mu.Unlock()
		return nil
	}
	f := r.session.Files[fileIdx]
	edit, ok := f.RejectHunkEdit(hunkIdx)
	if !ok {
		r.mu.Unlock()
		return nil
	}
	newText := review.ApplyByteEdit(f.CurrText, edit)
	absPath := f.AbsPath
	r.mu.Unlock()

	if err := r.writeDiskText(absPath, newText, true); err != nil {
		return err
	}
	r.mu.Lock()
	if tf := r.session.FileByPath(absPath); tf != nil {
		tf.Recompute(newText, true)
		r.session.PruneClean()
	}
	r.mu.Unlock()
	if r.onChange != nil {
		r.onChange()
	}
	return nil
}

// RejectFile reverts the entire file back to its baseline (or deletes it if newly created).
func (r *ReviewController) RejectFile(fileIdx int) error {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	if r.rebasing {
		r.mu.Unlock()
		return ErrReviewReloading
	}
	if fileIdx < 0 || fileIdx >= len(r.session.Files) {
		r.mu.Unlock()
		return nil
	}
	f := r.session.Files[fileIdx]
	absPath := f.AbsPath
	baseExists := f.BaseExists
	baseText := f.BaseText
	r.mu.Unlock()

	if err := r.writeDiskText(absPath, baseText, baseExists); err != nil {
		return err
	}
	r.mu.Lock()
	if tf := r.session.FileByPath(absPath); tf != nil {
		tf.Recompute(baseText, baseExists)
		r.session.PruneClean()
	}
	r.mu.Unlock()
	if r.onChange != nil {
		r.onChange()
	}
	return nil
}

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
