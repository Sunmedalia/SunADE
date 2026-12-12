package core

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"sync"
	"unicode/utf8"

	"dodo/internal/syntax"
	"dodo/internal/workspace"
)

const maxPreviewFileBytes = 1 << 20 // 1 MiB read-only preview cap

// FilesController manages a workspace's read-only file tree and syntax-highlighted preview.
type FilesController struct {
	mu       sync.RWMutex
	root     string
	backend  workspace.Backend
	expanded map[string]bool
	entries  []workspace.TreeEntry
	allFiles []string

	currentPath string
	currentRel  string
	lines       []string
	lineSpans   [][]syntax.Span
	truncated   bool
	binary      bool
	loadErr     string
}

func NewFilesController(root string, backend workspace.Backend) *FilesController {
	fc := &FilesController{
		root:     filepath.Clean(root),
		backend:  backend,
		expanded: map[string]bool{},
	}
	_ = fc.RefreshTree(context.Background())
	return fc
}

func (f *FilesController) RefreshTree(ctx context.Context) error {
	if f == nil || f.backend == nil {
		return nil
	}
	f.mu.RLock()
	exp := make(map[string]bool, len(f.expanded))
	for k, v := range f.expanded {
		exp[k] = v
	}
	f.mu.RUnlock()

	entries, _, err := f.backend.ReadTree(ctx, f.root, exp, 2000)
	if err != nil {
		return err
	}
	allFiles, _ := f.backend.ListFiles(ctx, f.root)

	f.mu.Lock()
	f.entries = entries
	f.allFiles = allFiles
	f.mu.Unlock()
	return nil
}

func (f *FilesController) Entries(filter string) []workspace.TreeEntry {
	if f == nil {
		return nil
	}
	f.mu.RLock()
	defer f.mu.RUnlock()
	q := strings.ToLower(strings.TrimSpace(filter))
	if q == "" {
		out := make([]workspace.TreeEntry, len(f.entries))
		copy(out, f.entries)
		return out
	}
	// When filtering, search across all workspace files so nested files are immediately found.
	var out []workspace.TreeEntry
	for _, rel := range f.allFiles {
		if strings.Contains(strings.ToLower(rel), q) {
			out = append(out, workspace.TreeEntry{
				Path:  filepath.Join(f.root, filepath.FromSlash(rel)),
				Name:  rel,
				Depth: 0,
				Dir:   false,
			})
			if len(out) >= 200 {
				break
			}
		}
	}
	return out
}

func (f *FilesController) AllFiles() []string {
	if f == nil {
		return nil
	}
	f.mu.RLock()
	defer f.mu.RUnlock()
	out := make([]string, len(f.allFiles))
	copy(out, f.allFiles)
	return out
}

func (f *FilesController) ToggleDir(ctx context.Context, path string) {
	if f == nil {
		return
	}
	f.mu.Lock()
	if f.expanded[path] {
		delete(f.expanded, path)
	} else {
		f.expanded[path] = true
	}
	f.mu.Unlock()
	_ = f.RefreshTree(ctx)
}

func (f *FilesController) IsExpanded(path string) bool {
	if f == nil {
		return false
	}
	f.mu.RLock()
	defer f.mu.RUnlock()
	return f.expanded[path]
}

// OpenFile loads a file into the read-only viewer and computes syntax highlight spans.
func (f *FilesController) OpenFile(ctx context.Context, path string) error {
	if f == nil || f.backend == nil {
		return nil
	}
	abs := path
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(f.root, filepath.FromSlash(path))
	}
	abs = filepath.Clean(abs)
	rel := filepath.ToSlash(abs)
	if r, err := filepath.Rel(f.root, abs); err == nil && !strings.HasPrefix(r, "..") {
		rel = filepath.ToSlash(r)
	}

	preview, err := f.backend.ReadPreview(ctx, abs, maxPreviewFileBytes)
	if err != nil {
		f.mu.Lock()
		f.currentPath = abs
		f.currentRel = rel
		f.lines = nil
		f.lineSpans = nil
		f.truncated = false
		f.binary = false
		f.loadErr = err.Error()
		f.mu.Unlock()
		return err
	}

	if bytes.IndexByte(preview.Data, 0) >= 0 || !utf8.Valid(preview.Data) {
		f.mu.Lock()
		f.currentPath = abs
		f.currentRel = rel
		f.lines = nil
		f.lineSpans = nil
		f.truncated = preview.Truncated
		f.binary = true
		f.loadErr = ""
		f.mu.Unlock()
		return nil
	}

	decoded, _, _ := workspace.DecodeText(preview.Data)
	lines := strings.Split(decoded, "\n")
	lineSpans := computeLineSpans(abs, decoded, len(lines))

	f.mu.Lock()
	f.currentPath = abs
	f.currentRel = rel
	f.lines = lines
	f.lineSpans = lineSpans
	f.truncated = preview.Truncated
	f.binary = false
	f.loadErr = ""
	f.mu.Unlock()
	return nil
}

// FilePreviewSnapshot is an immutable snapshot of the currently viewed file.
type FilePreviewSnapshot struct {
	AbsPath   string
	RelPath   string
	Lines     []string
	LineSpans [][]syntax.Span
	Truncated bool
	Binary    bool
	LoadErr   string
}

func (f *FilesController) Snapshot() FilePreviewSnapshot {
	if f == nil {
		return FilePreviewSnapshot{}
	}
	f.mu.RLock()
	defer f.mu.RUnlock()
	return FilePreviewSnapshot{
		AbsPath:   f.currentPath,
		RelPath:   f.currentRel,
		Lines:     f.lines,
		LineSpans: f.lineSpans,
		Truncated: f.truncated,
		Binary:    f.binary,
		LoadErr:   f.loadErr,
	}
}

func computeLineSpans(path, content string, lineCount int) [][]syntax.Span {
	if lineCount <= 0 || len(content) == 0 {
		return nil
	}
	spans, ok := syntax.HighlightSource(path, []byte(content))
	if !ok || len(spans) == 0 {
		return nil
	}
	lineStarts := make([]int, 0, lineCount+1)
	lineStarts = append(lineStarts, 0)
	for i := 0; i < len(content); i++ {
		if content[i] == '\n' {
			lineStarts = append(lineStarts, i+1)
		}
	}
	lineStarts = append(lineStarts, len(content)+1)

	out := make([][]syntax.Span, lineCount)
	lineIdx := 0
	for _, sp := range spans {
		if sp.End <= sp.Start {
			continue
		}
		for lineIdx+1 < len(lineStarts) && lineStarts[lineIdx+1] <= sp.Start {
			lineIdx++
		}
		cur := lineIdx
		for cur < lineCount && lineStarts[cur] < sp.End {
			lStart := lineStarts[cur]
			lEnd := lineStarts[cur+1]
			if lEnd > 0 && lEnd-1 < len(content) && content[lEnd-1] == '\n' {
				lEnd--
			}
			s := max(sp.Start, lStart) - lStart
			e := min(sp.End, lEnd) - lStart
			if e > s {
				out[cur] = append(out[cur], syntax.Span{Start: s, End: e, Token: sp.Token})
			}
			cur++
		}
	}
	return out
}
