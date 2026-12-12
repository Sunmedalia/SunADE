package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"dodo/internal/acp"
	"dodo/internal/search"
)

const (
	globMaxResults   = 200
	grepDefaultLimit = 100
	grepMaxBytes     = 24 * 1024
)

// --- Glob ---

type GlobTool struct{}

func (GlobTool) Name() string   { return "Glob" }
func (GlobTool) Kind() string   { return "search" }
func (GlobTool) ReadOnly() bool { return true }
func (GlobTool) Description() string {
	return "Find files by glob pattern (e.g. **/*.go, src/**/*_test.ts). A pattern without \"/\" matches file names at any depth. Respects ignore rules."
}
func (GlobTool) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"pattern":{"type":"string"},"path":{"type":"string","description":"Directory to search (default workspace root)"}},"required":["pattern"]}`)
}

func (GlobTool) Execute(ctx context.Context, ec *ExecContext, raw json.RawMessage) ToolOutput {
	var in struct {
		Pattern string `json:"pattern"`
		Path    string `json:"path"`
	}
	if err := json.Unmarshal(raw, &in); err != nil || strings.TrimSpace(in.Pattern) == "" {
		return ToolOutput{IsError: true, Text: `Glob requires "pattern".`}
	}
	root := displayRoot(ctx, ec)
	dir, err := ec.Host.PathGuard().ResolveDir(ctx, in.Path)
	if err != nil {
		return ToolOutput{IsError: true, Text: fmt.Sprintf("Glob denied: %v", err)}
	}
	files, err := ec.Host.Backend().ListFiles(ctx, dir)
	if err != nil {
		return ToolOutput{IsError: true, Text: fmt.Sprintf("Glob failed: %v", err)}
	}
	pattern := strings.TrimPrefix(strings.TrimSpace(in.Pattern), "./")
	var matched []string
	for _, f := range files {
		if globMatch(pattern, relDisplay(dir, f, ec.Host.IsRemote())) {
			matched = append(matched, relDisplay(root, f, ec.Host.IsRemote()))
		}
	}
	sort.Strings(matched)
	total := len(matched)
	if total == 0 {
		return ToolOutput{Title: "Glob " + in.Pattern, Text: "No files found."}
	}
	matched = matched[:min(total, globMaxResults)]
	text := strings.Join(matched, "\n")
	if total > globMaxResults {
		text += fmt.Sprintf("\n(%d more; narrow the pattern or path)", total-globMaxResults)
	}
	return ToolOutput{Title: fmt.Sprintf("Glob %s (%d)", in.Pattern, total), Text: text}
}

// globMatch matches a slash-separated relative path against pattern, where
// "**" spans zero or more path segments. Patterns without "/" match the base name.
func globMatch(pattern, name string) bool {
	if !strings.Contains(pattern, "/") {
		ok, _ := path.Match(pattern, path.Base(name))
		return ok
	}
	return matchSegs(strings.Split(pattern, "/"), strings.Split(name, "/"))
}

func matchSegs(pat, segs []string) bool {
	for len(pat) > 0 {
		if pat[0] == "**" {
			for i := 0; i <= len(segs); i++ {
				if matchSegs(pat[1:], segs[i:]) {
					return true
				}
			}
			return false
		}
		if len(segs) == 0 {
			return false
		}
		if ok, _ := path.Match(pat[0], segs[0]); !ok {
			return false
		}
		pat, segs = pat[1:], segs[1:]
	}
	return len(segs) == 0
}

// --- Grep ---

type GrepTool struct{}

func (GrepTool) Name() string   { return "Grep" }
func (GrepTool) Kind() string   { return "search" }
func (GrepTool) ReadOnly() bool { return true }
func (GrepTool) Description() string {
	return "Search file contents with a regular expression (ripgrep / RE2 syntax). output_mode: files_with_matches (default), content (path:line:text), or count."
}
func (GrepTool) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"pattern":{"type":"string","description":"Regular expression"},"path":{"type":"string","description":"File or directory to search (default workspace root)"},"glob":{"type":"string","description":"Filter files, e.g. *.go or *.{ts,tsx}"},"ignore_case":{"type":"boolean"},"output_mode":{"type":"string","enum":["files_with_matches","content","count"]},"head_limit":{"type":"integer","description":"Max output entries (default 100)"}},"required":["pattern"]}`)
}

func (GrepTool) Execute(ctx context.Context, ec *ExecContext, raw json.RawMessage) ToolOutput {
	var in struct {
		Pattern    string `json:"pattern"`
		Path       string `json:"path"`
		Glob       string `json:"glob"`
		IgnoreCase bool   `json:"ignore_case"`
		OutputMode string `json:"output_mode"`
		HeadLimit  int    `json:"head_limit"`
	}
	if err := json.Unmarshal(raw, &in); err != nil || in.Pattern == "" {
		return ToolOutput{IsError: true, Text: `Grep requires "pattern".`}
	}
	limit := in.HeadLimit
	if limit <= 0 {
		limit = grepDefaultLimit
	}
	root := ec.Host.WorkspaceRoot()
	disp := displayRoot(ctx, ec)
	isRemote := ec.Host.IsRemote()

	// path may name a directory (search root) or a single file (filter hits).
	searchRoot, onlyFile := root, ""
	if strings.TrimSpace(in.Path) != "" {
		target, err := ec.Host.PathGuard().ResolveRead(ctx, root, in.Path)
		if err != nil {
			return ToolOutput{IsError: true, Text: fmt.Sprintf("Grep denied: %v", err)}
		}
		if info, serr := ec.Host.Backend().Stat(ctx, target); serr == nil && !info.IsDir {
			onlyFile = target
			searchRoot = path.Dir(filepath.ToSlash(target))
			if !ec.Host.IsRemote() {
				searchRoot = filepath.Dir(target)
			}
		} else {
			searchRoot = target
		}
	}
	opts := search.Options{Regex: true, Case: !in.IgnoreCase, Include: expandBraces(in.Glob)}
	hits, _, err := ec.Host.Backend().Search(ctx, searchRoot, in.Pattern, opts, nil)
	if err != nil {
		return ToolOutput{IsError: true, Title: "Grep " + in.Pattern, Text: fmt.Sprintf("Grep failed: %v", err)}
	}

	// Group hits per file, dropping files Read would block or gate.
	var order []string
	byFile := map[string][]search.Hit{}
	withheld := 0
	for _, h := range hits {
		if onlyFile != "" && h.Path != onlyFile {
			continue
		}
		rel := relDisplay(root, h.Path, isRemote)
		if rel == h.Path {
			rel = relDisplay(disp, h.Path, isRemote)
		}
		if ec.SensitiveFilePolicy != "allow" && acp.IsSensitiveReadPath(rel) {
			if _, seen := byFile[rel]; !seen {
				withheld++
				byFile[rel] = nil
			}
			continue
		}
		if _, seen := byFile[rel]; !seen {
			order = append(order, rel)
		}
		byFile[rel] = append(byFile[rel], h)
	}
	if len(order) == 0 {
		return ToolOutput{Title: "Grep " + in.Pattern, Text: "No matches found." + withheldNote(withheld)}
	}

	var sb strings.Builder
	n := 0
	switch in.OutputMode {
	case "content":
		for _, rel := range order {
			for _, h := range byFile[rel] {
				if n >= limit {
					break
				}
				line := strings.TrimRight(h.Text, "\r\n")
				if len(line) > maxLineChars {
					line = validUTF8Prefix(line, maxLineChars) + "…"
				}
				fmt.Fprintf(&sb, "%s:%d:%s\n", rel, h.Line+1, line)
				n++
			}
		}
	case "count":
		for _, rel := range order[:min(len(order), limit)] {
			fmt.Fprintf(&sb, "%s:%d\n", rel, len(byFile[rel]))
			n++
		}
	default:
		for _, rel := range order[:min(len(order), limit)] {
			sb.WriteString(rel)
			sb.WriteByte('\n')
			n++
		}
	}
	if n >= limit {
		fmt.Fprintf(&sb, "(results capped at head_limit=%d)\n", limit)
	}
	sb.WriteString(withheldNote(withheld))
	body, spill := ShapeOutput(strings.TrimRight(sb.String(), "\n"), ec.ScratchDir, "grep", grepMaxBytes)
	return ToolOutput{
		Title:     fmt.Sprintf("Grep %s (%d files)", in.Pattern, len(order)),
		Text:      body,
		SpillPath: spill,
	}
}

func withheldNote(n int) string {
	if n == 0 {
		return ""
	}
	return fmt.Sprintf("\n(matches in %d sensitive file(s) withheld by policy)", n)
}

// expandBraces turns "*.{ts,tsx}" into the comma-separated include list
// ("*.ts,*.tsx") understood by search.Options.Include. One brace group only.
func expandBraces(glob string) string {
	glob = strings.TrimSpace(glob)
	open := strings.IndexByte(glob, '{')
	end := strings.IndexByte(glob, '}')
	if open < 0 || end < open {
		return glob
	}
	var out []string
	for _, alt := range strings.Split(glob[open+1:end], ",") {
		out = append(out, glob[:open]+alt+glob[end+1:])
	}
	return strings.Join(out, ",")
}
