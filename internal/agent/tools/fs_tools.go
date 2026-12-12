package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"dodo/internal/acp"
	"dodo/internal/agent"
)

const (
	defaultReadLimit = 2000
	maxLineChars     = 2000
	readMaxBytes     = 64 * 1024
	editContextLines = 3
	editSnippetMax   = 30
)

// ReadTracker remembers the on-disk hash of every file the model has Read (or
// written) in a session, so Edit/Write can refuse blind or stale overwrites.
// A nil tracker disables the read-before-write check.
type ReadTracker struct {
	mu     sync.Mutex
	hashes map[string][32]byte
}

func NewReadTracker() *ReadTracker { return &ReadTracker{hashes: map[string][32]byte{}} }

func (r *ReadTracker) set(path string, h [32]byte) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.hashes[path] = h
	r.mu.Unlock()
}

// check returns a model-facing error when path was never read or changed since.
func (r *ReadTracker) check(path, rel string, disk [32]byte) string {
	if r == nil {
		return ""
	}
	r.mu.Lock()
	h, ok := r.hashes[path]
	r.mu.Unlock()
	if !ok {
		return fmt.Sprintf("%s has not been read yet. Read it first, then retry.", rel)
	}
	if h != disk {
		return fmt.Sprintf("%s changed on disk since you last read it. Read it again, then retry.", rel)
	}
	return ""
}

// --- Read ---

type ReadTool struct{}

func (ReadTool) Name() string   { return "Read" }
func (ReadTool) Kind() string   { return "read" }
func (ReadTool) ReadOnly() bool { return true }
func (ReadTool) Description() string {
	return "Read a text file. Output lines are prefixed with their 1-based line number and a tab. Use offset/limit to page through large files."
}
func (ReadTool) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"file_path":{"type":"string","description":"Absolute or workspace-relative path"},"offset":{"type":"integer","description":"1-based line to start from"},"limit":{"type":"integer","description":"Max lines (default 2000)"}},"required":["file_path"]}`)
}

func (ReadTool) Execute(ctx context.Context, ec *ExecContext, raw json.RawMessage) ToolOutput {
	var in struct {
		FilePath string `json:"file_path"`
		Offset   int    `json:"offset"`
		Limit    int    `json:"limit"`
	}
	if err := json.Unmarshal(raw, &in); err != nil || strings.TrimSpace(in.FilePath) == "" {
		return ToolOutput{IsError: true, Text: `Read requires "file_path".`}
	}
	if spill, ok := scratchSpillPath(ec.ScratchDir, in.FilePath); ok {
		data, err := os.ReadFile(spill)
		if err != nil {
			return ToolOutput{IsError: true, Text: fmt.Sprintf("Read %s failed: %v", spill, err)}
		}
		body, _ := formatLines(strings.ToValidUTF8(string(data), "�"), in.Offset, in.Limit)
		return ToolOutput{Title: "Read " + filepath.Base(spill), Text: body}
	}
	resolved, rel, dt, errOut := openForRead(ctx, ec, in.FilePath, "Read")
	if errOut != nil {
		return *errOut
	}
	ec.Reads.set(resolved, dt.Hash)
	body, start := formatLines(dt.Text, in.Offset, in.Limit)
	return ToolOutput{
		Title:     "Read " + rel,
		Text:      body,
		Locations: []acp.ToolCallLocation{{Path: resolved, Line: &start}},
	}
}

// openForRead checks workspace access without granting read-before-write
// credit. Only Read should mark the returned disk hash as seen.
func openForRead(ctx context.Context, ec *ExecContext, path, verb string) (string, string, agent.DiskText, *ToolOutput) {
	resolved, err := ec.Host.PathGuard().ResolveRead(ctx, ec.Host.WorkspaceRoot(), path)
	if err != nil {
		return "", "", agent.DiskText{}, &ToolOutput{IsError: true, Text: fmt.Sprintf("%s denied: %v", verb, err)}
	}
	rel := relDisplay(displayRoot(ctx, ec), resolved, ec.Host.IsRemote())
	if denied := checkSensitiveRead(ctx, ec, resolved, rel); denied != nil {
		return "", "", agent.DiskText{}, denied
	}
	dt, err := agent.ReadDiskText(ec.Host, resolved)
	if err == nil && !dt.Exists {
		err = os.ErrNotExist
	}
	if err != nil {
		return "", "", agent.DiskText{}, &ToolOutput{IsError: true, Title: verb + " " + rel, Text: fmt.Sprintf("%s %s failed: %v", verb, rel, err)}
	}
	return resolved, rel, dt, nil
}

// formatLines renders `%6d\t<line>` for a window of text, bounded by line count
// and readMaxBytes, and appends a paging hint when the window is cut short.
func formatLines(text string, offset, limit int) (string, int) {
	if offset <= 0 {
		offset = 1
	}
	if limit <= 0 || limit > defaultReadLimit {
		limit = defaultReadLimit
	}
	if text == "" {
		return "(empty file)", offset
	}
	return renderLines(text, offset, limit, true), offset
}

// renderLines walks only as far as the requested window. Count remaining
// newlines for Read's paging hint, but skip that scan for Edit snippets.
func renderLines(text string, offset, limit int, paging bool) string {
	var sb strings.Builder
	var digits [20]byte
	end := 0
	for text != "" && end < offset-1 {
		_, text, _ = strings.Cut(text, "\n")
		end++
	}
	if text == "" {
		return fmt.Sprintf("(offset %d is past end of file; file has %d lines)", offset, end)
	}
	for text != "" && limit > 0 {
		line, rest, _ := strings.Cut(text, "\n")
		suffix := ""
		if len(line) > maxLineChars {
			line = validUTF8Prefix(line, maxLineChars)
			suffix = "…"
		}
		num := strconv.AppendInt(digits[:0], int64(end+1), 10)
		pad := max(0, 6-len(num))
		if sb.Len()+pad+len(num)+2+len(line)+len(suffix) > readMaxBytes {
			break
		}
		sb.WriteString("      "[:pad])
		sb.Write(num)
		sb.WriteByte('\t')
		sb.WriteString(line)
		sb.WriteString(suffix)
		sb.WriteByte('\n')
		text = rest
		end++
		limit--
	}
	if paging && text != "" {
		total := end + strings.Count(strings.TrimSuffix(text, "\n"), "\n") + 1
		fmt.Fprintf(&sb, "\n(showing lines %d-%d of %d; continue with offset=%d)", offset, end, total, end+1)
	}
	return sb.String()
}

// --- Edit ---

type EditTool struct{}

func (EditTool) Name() string   { return "Edit" }
func (EditTool) Kind() string   { return "edit" }
func (EditTool) ReadOnly() bool { return false }
func (EditTool) Description() string {
	return "Replace an exact string in a file. The file must have been Read first. old_string must match exactly (including indentation) and be unique unless replace_all is true."
}
func (EditTool) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"file_path":{"type":"string"},"old_string":{"type":"string","description":"Exact text to replace"},"new_string":{"type":"string","description":"Replacement text"},"replace_all":{"type":"boolean","description":"Replace every occurrence (default false)"}},"required":["file_path","old_string","new_string"]}`)
}

type replacement struct {
	OldString  string  `json:"old_string"`
	NewString  *string `json:"new_string"`
	ReplaceAll bool    `json:"replace_all"`
}

func (EditTool) Execute(ctx context.Context, ec *ExecContext, raw json.RawMessage) ToolOutput {
	var in struct {
		FilePath string `json:"file_path"`
		replacement
	}
	if err := json.Unmarshal(raw, &in); err != nil || strings.TrimSpace(in.FilePath) == "" || in.OldString == "" || in.NewString == nil {
		return ToolOutput{IsError: true, Text: `Edit requires "file_path", non-empty "old_string" and "new_string".`}
	}
	return applyEdits(ctx, ec, "Edit", in.FilePath, []replacement{in.replacement})
}

type MultiEditTool struct{}

func (MultiEditTool) Name() string   { return "MultiEdit" }
func (MultiEditTool) Kind() string   { return "edit" }
func (MultiEditTool) ReadOnly() bool { return false }
func (MultiEditTool) Description() string {
	return "Apply up to 32 exact Edits to one previously Read file in order. Each sees earlier changes. A failed match cancels the whole batch. Saves once."
}
func (MultiEditTool) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"file_path":{"type":"string"},"edits":{"type":"array","minItems":1,"maxItems":32,"items":{"type":"object","properties":{"old_string":{"type":"string"},"new_string":{"type":"string"},"replace_all":{"type":"boolean"}},"required":["old_string","new_string"]}}},"required":["file_path","edits"]}`)
}
func (MultiEditTool) Execute(ctx context.Context, ec *ExecContext, raw json.RawMessage) ToolOutput {
	var in struct {
		FilePath string        `json:"file_path"`
		Edits    []replacement `json:"edits"`
	}
	if err := json.Unmarshal(raw, &in); err != nil || strings.TrimSpace(in.FilePath) == "" || len(in.Edits) < 1 || len(in.Edits) > 32 {
		return ToolOutput{IsError: true, Text: "MultiEdit requires file_path and 1-32 edits."}
	}
	return applyEdits(ctx, ec, "MultiEdit", in.FilePath, in.Edits)
}

func applyEdits(ctx context.Context, ec *ExecContext, verb, path string, edits []replacement) ToolOutput {
	resolved, rel, dt, errOut := openForWrite(ctx, ec, path, verb)
	if errOut != nil {
		return *errOut
	}
	fail := func(msg string) ToolOutput { return ToolOutput{IsError: true, Title: verb + " " + rel, Text: msg} }
	if !dt.Exists {
		return fail(fmt.Sprintf("%s does not exist; use Write to create it.", rel))
	}
	if msg := ec.Reads.check(resolved, rel, dt.Hash); msg != "" {
		return fail(msg)
	}
	updated := dt.Text
	var total, startLn, endLn int
	for i, e := range edits {
		if err := ctx.Err(); err != nil {
			return fail(err.Error())
		}
		if e.OldString == "" || e.NewString == nil {
			return fail(fmt.Sprintf("Edit %d requires non-empty old_string and explicit new_string.", i+1))
		}
		oldS := strings.ReplaceAll(e.OldString, "\r\n", "\n")
		newS := strings.ReplaceAll(*e.NewString, "\r\n", "\n")
		if oldS == newS {
			return fail(fmt.Sprintf("Edit %d: old_string and new_string are identical.", i+1))
		}
		count := strings.Count(updated, oldS)
		switch {
		case count == 0:
			return fail(fmt.Sprintf("Edit %d: old_string not found in %s. Read the file and copy the exact text.", i+1, rel))
		case count > 1 && !e.ReplaceAll:
			return fail(fmt.Sprintf("Edit %d: old_string matches %d times in %s (lines %s). Add surrounding context to make it unique, or set replace_all=true.", i+1, count, rel, matchLines(updated, oldS, 8)))
		}
		// Check expansion before allocating a potentially huge replace_all result.
		if growth := len(newS) - len(oldS); growth > 0 && count > (acp.MaxWriteFileBytes-len(updated))/growth {
			return fail(fmt.Sprintf("Edit %d would exceed the file size limit.", i+1))
		}
		if len(edits) == 1 {
			startLn = strings.Count(updated[:strings.Index(updated, oldS)], "\n") + 1
			endLn = startLn + strings.Count(newS, "\n")
		}
		updated = strings.Replace(updated, oldS, newS, count)
		total += count
	}
	if updated == dt.Text {
		return ToolOutput{Title: verb + " " + rel + " (no change)", Text: "Edits cancel out. No changes written."}
	}
	if err := acp.ValidateTextPayload(updated, acp.MaxWriteFileBytes); err != nil {
		return fail(err.Error())
	}
	if err := ctx.Err(); err != nil {
		return fail(err.Error())
	}
	out, ok := commitWrite(ctx, ec, resolved, rel, updated, dt, verb)
	if !ok {
		return out
	}
	out.Text = fmt.Sprintf("Edited %s (%d replacement(s), +%d -%d).%s", rel, total, out.Diffs[0].Added, out.Diffs[0].Removed, out.Text)
	if len(edits) == 1 {
		out.Text += "\n\n" + snippet(updated, startLn-editContextLines, endLn+editContextLines)
	}
	return out
}

func matchLines(text, needle string, max int) string {
	var locs []string
	for off := 0; len(locs) < max; {
		i := strings.Index(text[off:], needle)
		if i < 0 {
			break
		}
		locs = append(locs, fmt.Sprint(strings.Count(text[:off+i], "\n")+1))
		off += i + len(needle)
	}
	return strings.Join(locs, ", ")
}

func snippet(text string, from, to int) string {
	from = max(from, 1)
	to = min(to, from+editSnippetMax-1)
	if text == "" {
		return "(empty file)"
	}
	body := renderLines(text, from, to-from+1, false)
	return strings.TrimRight(body, "\n")
}

// --- Write ---

type WriteTool struct{}

func (WriteTool) Name() string   { return "Write" }
func (WriteTool) Kind() string   { return "edit" }
func (WriteTool) ReadOnly() bool { return false }
func (WriteTool) Description() string {
	return "Create a file or fully overwrite one. Overwriting an existing file requires reading it first. Prefer Edit for changes to existing files."
}
func (WriteTool) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"file_path":{"type":"string"},"content":{"type":"string"}},"required":["file_path","content"]}`)
}

func (WriteTool) Execute(ctx context.Context, ec *ExecContext, raw json.RawMessage) ToolOutput {
	var in struct {
		FilePath string  `json:"file_path"`
		Content  *string `json:"content"`
	}
	if err := json.Unmarshal(raw, &in); err != nil || strings.TrimSpace(in.FilePath) == "" || in.Content == nil {
		return ToolOutput{IsError: true, Text: `Write requires "file_path" and "content".`}
	}
	content := strings.ReplaceAll(*in.Content, "\r\n", "\n")
	resolved, rel, dt, errOut := openForWrite(ctx, ec, in.FilePath, "Write")
	if errOut != nil {
		return *errOut
	}
	if dt.Exists {
		if msg := ec.Reads.check(resolved, rel, dt.Hash); msg != "" {
			return ToolOutput{IsError: true, Title: "Write " + rel, Text: msg}
		}
		if dt.Text == content {
			return ToolOutput{Title: "Write " + rel + " (no change)", Text: fmt.Sprintf("%s already has this content.", rel)}
		}
	}
	out, ok := commitWrite(ctx, ec, resolved, rel, content, dt, "Write")
	if !ok {
		return out
	}
	action := "Created"
	if dt.Exists {
		action = "Overwrote"
	}
	lines := 0
	if content != "" {
		lines = strings.Count(strings.TrimSuffix(content, "\n"), "\n") + 1
	}
	out.Text = fmt.Sprintf("%s %s (%d lines).%s", action, rel, lines, out.Text)
	return out
}

// --- shared write path ---

// openForWrite resolves a write target and loads its current disk state.
// A binary/oversized existing file is reported as an error.
func openForWrite(ctx context.Context, ec *ExecContext, path, verb string) (string, string, agent.DiskText, *ToolOutput) {
	resolved, err := ec.Host.PathGuard().ResolveWrite(ctx, ec.Host.WorkspaceRoot(), path)
	if err != nil {
		return "", "", agent.DiskText{}, &ToolOutput{IsError: true, Text: fmt.Sprintf("%s denied: %v", verb, err)}
	}
	rel := relDisplay(displayRoot(ctx, ec), resolved, ec.Host.IsRemote())
	dt, err := agent.ReadDiskText(ec.Host, resolved)
	if err != nil {
		return "", "", agent.DiskText{}, &ToolOutput{IsError: true, Title: verb + " " + rel, Text: fmt.Sprintf("%s %s failed: %v", verb, rel, err)}
	}
	return resolved, rel, dt, nil
}

// commitWrite checkpoints and CAS-writes content (expecting the disk state in
// prev), updates the read tracker, and returns a ToolOutput carrying the diff.
// out.Text holds only an optional checkpoint warning for the caller to embed.
func commitWrite(ctx context.Context, ec *ExecContext, resolved, rel, content string, prev agent.DiskText, verb string) (ToolOutput, bool) {
	warn := recordCheckpoint(ec, resolved, rel, prev)
	outcome, err := ec.Host.WriteWorkspaceText(ctx, resolved, content, ec.AgentName, agent.WriteCondition{
		RequireOldState:  true,
		ExpectedOldExist: prev.Exists,
		ExpectedOldHash:  prev.Hash,
		HasExpectedHash:  prev.Exists,
	})
	if err != nil {
		if errors.Is(err, agent.ErrWriteConflict) {
			return ToolOutput{IsError: true, Title: verb + " " + rel + " (conflict)", Text: fmt.Sprintf("%s changed on disk while writing. Read it again, then retry.", rel)}, false
		}
		return ToolOutput{IsError: true, Title: verb + " " + rel, Text: fmt.Sprintf("%s %s failed: %v", verb, rel, err)}, false
	}
	if ec.RecordWritten != nil {
		if err := ec.RecordWritten(resolved, prev, outcome.NewHash); err != nil {
			warn += fmt.Sprintf(" Checkpoint unavailable for %s: %v", rel, err)
		}
	}
	ec.Reads.set(resolved, outcome.NewHash)
	return ToolOutput{
		Title:     fmt.Sprintf("%s %s (+%d -%d)", verb, rel, outcome.Added, outcome.Removed),
		Text:      warn,
		Locations: []acp.ToolCallLocation{{Path: resolved}},
		Diffs: []FileDiff{{
			Path:      resolved,
			OldText:   outcome.OldText,
			OldExists: outcome.OldExists,
			NewText:   outcome.NewText,
			Added:     outcome.Added,
			Removed:   outcome.Removed,
		}},
	}, true
}

// displayRoot returns the workspace root with symlinks resolved, so paths that
// PathGuard / ListFiles / Search return (already resolved) render relative.
func displayRoot(ctx context.Context, ec *ExecContext) string {
	root := ec.Host.WorkspaceRoot()
	if real, err := ec.Host.Backend().EvalSymlinks(ctx, root); err == nil && real != "" {
		return real
	}
	return root
}

// checkSensitiveRead applies SensitiveFilePolicy (block / confirm / allow).
func checkSensitiveRead(ctx context.Context, ec *ExecContext, resolved, rel string) *ToolOutput {
	if !acp.IsSensitiveReadPath(rel) || ec.BypassPermissions {
		return nil
	}
	switch ec.SensitiveFilePolicy {
	case "allow":
		return nil
	case "block":
		return &ToolOutput{IsError: true, Title: "Read blocked: " + rel, Text: fmt.Sprintf("reading sensitive file %s is blocked by policy", rel)}
	}
	rawIn, _ := json.Marshal(map[string]any{"file_path": rel})
	perm, err := ec.Host.RequestPermission(ctx, acp.RequestPermissionParams{
		ToolCall: acp.ToolCallSummary{
			ToolCallID: "native-read-" + sanitizeTag(rel),
			Title:      "Read sensitive file: " + rel,
			Kind:       "read",
			Locations:  []acp.ToolCallLocation{{Path: resolved}},
			RawInput:   rawIn,
		},
		Options: []acp.PermissionOption{
			{OptionID: "allow_once", Name: "Allow once", Kind: acp.PermissionAllowOnce},
			{OptionID: "allow_always", Name: "Allow always (this file)", Kind: acp.PermissionAllowAlways},
			{OptionID: "reject_once", Name: "Reject", Kind: acp.PermissionRejectOnce},
		},
	})
	if err != nil || perm.Outcome.Outcome != acp.OutcomeSelected || strings.HasPrefix(perm.Outcome.OptionID, "reject") {
		return &ToolOutput{IsError: true, Title: "Read rejected: " + rel, Text: fmt.Sprintf("user rejected reading sensitive file %s", rel)}
	}
	return nil
}

// recordCheckpoint snapshots a file before an agent write. A failure does not
// block the edit, but the model is told /rewind can't restore this file.
func recordCheckpoint(ec *ExecContext, resolved, rel string, prev agent.DiskText) string {
	if ec.RecordBeforeWrite == nil {
		return ""
	}
	if err := ec.RecordBeforeWrite(resolved, prev); err != nil {
		return fmt.Sprintf("\nWarning: checkpoint for %s failed (%v); /rewind will not be able to restore this file.", rel, err)
	}
	return ""
}

// scratchSpillPath reports whether requested names a file inside the local
// scratch directory where truncated tool output is spilled, so the model can
// page through "full output saved to ..." files that live outside the workspace.
func scratchSpillPath(scratchDir, requested string) (string, bool) {
	if strings.TrimSpace(scratchDir) == "" || !filepath.IsAbs(requested) {
		return "", false
	}
	base, err := filepath.EvalSymlinks(scratchDir)
	if err != nil {
		return "", false
	}
	target, err := filepath.EvalSymlinks(filepath.Clean(requested))
	if err != nil {
		return "", false
	}
	rel, err := filepath.Rel(base, target)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", false
	}
	if info, err := os.Lstat(target); err != nil || !info.Mode().IsRegular() {
		return "", false
	}
	return target, true
}
