package git

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// WorktreeChange is one uncommitted entry that a forced worktree removal would
// discard. Digest fingerprints the file's current on-disk state and Index its
// staged state, so re-staging or editing the same path is still detected.
type WorktreeChange struct {
	Status string // porcelain XY, e.g. " M", "??", "R "
	Path   string // path relative to the worktree root
	Orig   string // source path of a rename / copy
	Digest string
	Index  string // index entries ("mode object stage") of Path and Orig
}

// WorktreeSnapshot is the exact set of changes a forced removal would discard.
// Confirm against one snapshot, then re-take it right before removing: if the
// two differ, the user has not agreed to discard what is there now.
type WorktreeSnapshot struct {
	Changes []WorktreeChange
}

// Len reports the number of changed entries.
func (s WorktreeSnapshot) Len() int { return len(s.Changes) }

// Equal reports whether both snapshots describe identical changes.
func (s WorktreeSnapshot) Equal(o WorktreeSnapshot) bool {
	return slices.Equal(s.Changes, o.Changes)
}

// Summary lists up to max changed paths, e.g. "a.go, b.txt +3 more".
func (s WorktreeSnapshot) Summary(max int) string {
	var names []string
	for i, c := range s.Changes {
		if i == max {
			names = append(names, fmt.Sprintf("+%d more", len(s.Changes)-max))
			break
		}
		names = append(names, c.Path)
	}
	return strings.Join(names, ", ")
}

// SnapshotWorktreeChanges records every uncommitted change in worktreePath,
// using the same status flags as WorktreeDirty (untracked files listed one by
// one; ignored files excluded, matching what `git worktree remove` checks).
func SnapshotWorktreeChanges(ctx context.Context, worktreePath string) (WorktreeSnapshot, error) {
	if strings.TrimSpace(worktreePath) == "" {
		return WorktreeSnapshot{}, errors.New("worktree path is empty")
	}
	out, err := runStdout(ctx, worktreePath, "--no-optional-locks", "status", "--porcelain", "-z", "--untracked-files=all", "--ignore-submodules=none")
	if err != nil {
		return WorktreeSnapshot{}, err
	}
	var snap WorktreeSnapshot
	fields := strings.Split(out, "\x00")
	for i := 0; i < len(fields); i++ {
		entry := fields[i]
		if len(entry) < 4 {
			continue
		}
		c := WorktreeChange{Status: entry[:2], Path: entry[3:]}
		if strings.ContainsAny(c.Status, "RC") && i+1 < len(fields) {
			i++
			c.Orig = fields[i]
		}
		if c.Digest, err = digestPath(ctx, filepath.Join(worktreePath, filepath.FromSlash(c.Path))); err != nil {
			return WorktreeSnapshot{}, err
		}
		snap.Changes = append(snap.Changes, c)
	}
	if len(snap.Changes) > 0 {
		index, err := indexEntries(ctx, worktreePath)
		if err != nil {
			return WorktreeSnapshot{}, err
		}
		for i := range snap.Changes {
			c := &snap.Changes[i]
			c.Index = strings.Join(index[c.Path], ";")
			if c.Orig != "" {
				c.Index += "|" + strings.Join(index[c.Orig], ";")
			}
		}
	}
	slices.SortFunc(snap.Changes, func(a, b WorktreeChange) int { return strings.Compare(a.Path, b.Path) })
	return snap, nil
}

// indexEntries maps each indexed path to its "mode object stage" entries
// (several while a merge conflict is unresolved), from `git ls-files --stage -z`.
// Porcelain status alone cannot tell two different staged versions apart.
func indexEntries(ctx context.Context, worktreePath string) (map[string][]string, error) {
	out, err := runStdout(ctx, worktreePath, "--no-optional-locks", "ls-files", "--stage", "-z")
	if err != nil {
		return nil, err
	}
	entries := make(map[string][]string)
	for _, rec := range strings.Split(out, "\x00") {
		meta, path, ok := strings.Cut(rec, "\t")
		if !ok {
			continue
		}
		entries[path] = append(entries[path], meta)
	}
	return entries, nil
}

// digestPath fingerprints a file, symlink or directory (an untracked nested
// repository is reported as a single directory entry).
func digestPath(ctx context.Context, path string) (string, error) {
	fi, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "missing", nil
	}
	if err != nil {
		return "", err
	}
	switch {
	case fi.Mode()&fs.ModeSymlink != 0:
		target, err := os.Readlink(path)
		if err != nil {
			return "", err
		}
		return "link:" + target, nil
	case fi.IsDir():
		h := sha256.New()
		err := filepath.WalkDir(path, func(p string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			rel, _ := filepath.Rel(path, p)
			sub, err := digestEntry(p, d)
			if err != nil {
				return err
			}
			fmt.Fprintf(h, "%s\x00%s\x00", filepath.ToSlash(rel), sub)
			return nil
		})
		if err != nil {
			return "", err
		}
		return "dir:" + hex.EncodeToString(h.Sum(nil)), nil
	default:
		return digestFile(path, fi.Mode())
	}
}

func digestEntry(path string, d fs.DirEntry) (string, error) {
	if d.IsDir() {
		return "d", nil
	}
	if d.Type()&fs.ModeSymlink != 0 {
		target, err := os.Readlink(path)
		return "link:" + target, err
	}
	fi, err := d.Info()
	if err != nil {
		return "", err
	}
	return digestFile(path, fi.Mode())
}

func digestFile(path string, mode fs.FileMode) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return fmt.Sprintf("%o:%s", mode.Perm(), hex.EncodeToString(h.Sum(nil))), nil
}
