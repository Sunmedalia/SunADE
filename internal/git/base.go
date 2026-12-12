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

// ReadReviewBase returns the baseline of relPath for Diff review: its content
// in HEAD, or in the index when the repository has no commits yet.
//
// Unlike ReadBaseContent, which is tolerant for editor gutters, it reports
// exists=false only after confirming the path is absent from that tree. Any
// failure to read an existing entry is returned as an error, because a review
// item with a wrong "absent" baseline would let Reject delete the file.
func ReadReviewBase(ctx context.Context, root, relPath string, fromHEAD bool) (string, bool, error) {
	if root == "" || relPath == "" {
		return "", false, errors.New("empty path")
	}
	var listing, spec string
	var err error
	if fromHEAD {
		listing, err = Run(ctx, root, "ls-tree", "-z", "HEAD", "--", relPath)
		spec = "HEAD:" + relPath
	} else {
		listing, err = Run(ctx, root, "ls-files", "-z", "--stage", "--", relPath)
		spec = ":0:" + relPath
	}
	if err != nil {
		return "", false, err
	}
	if strings.Trim(listing, "\x00\n ") == "" {
		return "", false, nil
	}
	raw, err := Run(ctx, root, "cat-file", "blob", spec)
	if err != nil {
		return "", false, err
	}
	if len(raw) > MaxGutterBytes || !utf8.ValidString(raw) || strings.ContainsRune(raw, 0) {
		return "", true, ErrBaseNotText
	}
	return normalizeText(raw), true, nil
}
