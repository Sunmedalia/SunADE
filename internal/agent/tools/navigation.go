package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"dodo/internal/acp"
	"dodo/internal/syntax"
)

type ListDirTool struct{}

func (ListDirTool) Name() string   { return "ListDir" }
func (ListDirTool) Kind() string   { return "search" }
func (ListDirTool) ReadOnly() bool { return true }
func (ListDirTool) Description() string {
	return "List immediate entries including hidden names in a workspace directory. Directories end in /, symlinks in @. Use Glob for recursive searches."
}
func (ListDirTool) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"path":{"type":"string","description":"Defaults to workspace root"},"offset":{"type":"integer","description":"1-based entry index"},"limit":{"type":"integer","description":"Maximum entries, up to 200"}}}`)
}
func (ListDirTool) Execute(ctx context.Context, ec *ExecContext, raw json.RawMessage) ToolOutput {
	var in struct {
		Path          string
		Offset, Limit int
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return ToolOutput{IsError: true, Text: "ListDir expects path, offset and limit as optional arguments."}
	}
	dir, err := ec.Host.PathGuard().ResolveDir(ctx, in.Path)
	if err != nil {
		return ToolOutput{IsError: true, Text: fmt.Sprintf("ListDir denied: %v", err)}
	}
	entries, err := ec.Host.Backend().ReadDir(ctx, dir)
	if err != nil {
		return ToolOutput{IsError: true, Text: fmt.Sprintf("ListDir failed: %v", err)}
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name < entries[j].Name })
	start := max(1, in.Offset) - 1
	if in.Limit <= 0 || in.Limit > 200 {
		in.Limit = 200
	}
	var body strings.Builder
	for i := start; i < len(entries); i++ {
		e := entries[i]
		name := e.Name
		if strings.ContainsAny(name, "\r\n\t\x1b") {
			name = strconv.Quote(name)
		}
		if e.IsSymlink {
			name += "@"
		} else if e.IsDir {
			name += "/"
		}
		if i-start >= in.Limit || body.Len()+len(name) > defaultOutputMaxBytes {
			fmt.Fprintf(&body, "(%d more; continue with offset=%d)", len(entries)-i, i+1)
			break
		}
		body.WriteString(name + "\n")
	}
	if body.Len() == 0 {
		fmt.Fprintf(&body, "(no entries at this offset; %d total)", len(entries))
	}
	return ToolOutput{Title: fmt.Sprintf("ListDir %s (%d)", relDisplay(displayRoot(ctx, ec), dir, ec.Host.IsRemote()), len(entries)), Text: body.String()}
}

type OutlineTool struct{}

func (OutlineTool) Name() string   { return "Outline" }
func (OutlineTool) Kind() string   { return "read" }
func (OutlineTool) ReadOnly() bool { return true }
func (OutlineTool) Description() string {
	return "Show named declarations and 1-based line ranges in a source file. Use Read on relevant ranges before editing."
}
func (OutlineTool) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"file_path":{"type":"string"}},"required":["file_path"]}`)
}
func (OutlineTool) Execute(ctx context.Context, ec *ExecContext, raw json.RawMessage) ToolOutput {
	var in struct {
		FilePath string `json:"file_path"`
	}
	if err := json.Unmarshal(raw, &in); err != nil || strings.TrimSpace(in.FilePath) == "" {
		return ToolOutput{IsError: true, Text: "Outline requires file_path."}
	}
	path, rel, dt, errOut := openForRead(ctx, ec, in.FilePath, "Outline")
	if errOut != nil {
		return *errOut
	}
	out := ToolOutput{Title: "Outline " + rel, Locations: []acp.ToolCallLocation{{Path: path}}}
	if dt.Text == "" {
		out.Text = "(empty file)"
		return out
	}
	doc := syntax.Open(path, []byte(dt.Text))
	if doc == nil {
		return ToolOutput{IsError: true, Text: "Cannot parse " + rel + ". Use Read or Grep."}
	}
	defer doc.Close()
	symbols, truncated := doc.Outline(200)
	var body strings.Builder
	for _, s := range symbols {
		line := fmt.Sprintf("%d-%d\t%s %s\n", s.StartLine+1, s.EndLine+1, s.Kind, s.Name)
		if body.Len()+len(line) > defaultOutputMaxBytes {
			truncated = true
			break
		}
		body.WriteString(line)
	}
	if truncated {
		body.WriteString("(partial outline; use Grep or Read for more)")
	}
	if body.Len() == 0 {
		body.WriteString("No named declarations found. Use Read or Grep.")
	}
	out.Text = body.String()
	return out
}
