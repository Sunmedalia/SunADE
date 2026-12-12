package git

import (
	"context"
	"errors"
	"strings"
	"unicode/utf8"
)

// ErrBaseNotText marks a baseline that exists but cannot be reviewed as text
// (binary, invalid UTF-8 or larger than MaxGutterBytes).
var ErrBaseNotText = errors.New("binary or too large to review")

// ErrBaseUnmerged marks a path with only conflict stages in the index.
var ErrBaseUnmerged = errors.New("unmerged in the index; resolve the conflict first")

// ReadReviewBase returns the baseline of relPath for Diff review: its content
// in HEAD; for a path that HEAD does not have (or before the first commit),
// its staged content (index stage 0), so rejecting a staged new file restores
// what was staged instead of deleting it.
//
// Unlike ReadBaseContent, which is tolerant for editor gutters, it reports
// exists=false only after confirming the path is absent from both. Any
// failure to read an existing entry is returned as an error, because a review
// item with a wrong "absent" baseline would let Reject delete the file.
func ReadReviewBase(ctx context.Context, root, relPath string, fromHEAD bool) (string, bool, error) {
	if root == "" || relPath == "" {
		return "", false, errors.New("empty path")
	}
	if fromHEAD {
		listing, err := Run(ctx, root, "ls-tree", "-z", "HEAD", "--", relPath)
		if err != nil {
			return "", false, err
		}
		if strings.Trim(listing, "\x00\n ") != "" {
			return readBlob(ctx, root, "HEAD:"+relPath)
		}
	}
	listing, err := Run(ctx, root, "ls-files", "-z", "--stage", "--", relPath)
	if err != nil {
		return "", false, err
	}
	stage0, staged := false, false
	for _, entry := range strings.Split(listing, "\x00") {
		// "<mode> <object> <stage>\t<path>"
		meta, _, ok := strings.Cut(entry, "\t")
		if !ok {
			continue
		}
		staged = true
		if f := strings.Fields(meta); len(f) == 3 && f[2] == "0" {
			stage0 = true
		}
	}
	switch {
	case stage0:
		return readBlob(ctx, root, ":0:"+relPath)
	case staged:
		return "", false, ErrBaseUnmerged
	}
	return "", false, nil
}

func readBlob(ctx context.Context, root, spec string) (string, bool, error) {
	raw, err := Run(ctx, root, "cat-file", "blob", spec)
	if err != nil {
		return "", false, err
	}
	if len(raw) > MaxGutterBytes || !utf8.ValidString(raw) || strings.ContainsRune(raw, 0) {
		return "", true, ErrBaseNotText
	}
	return normalizeText(raw), true, nil
}
