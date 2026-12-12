package harness

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"dodo/internal/agent"
	"dodo/internal/agent/llm"
	"dodo/internal/agent/skills"
	"dodo/internal/config"
)

const (
	maxProjectMemoryBytes = 24 * 1024
	microCompactKeepTail  = 6
	microCompactMinBytes  = 2048
)

// ProjectMemory holds progressively discovered project instructions & skill stubs.
type ProjectMemory struct {
	Instructions string
	SkillStubs   string
	Sources      []string
}

// LoadProjectMemory discovers repository instructions (DODO.md, AGENTS.md,
// CLAUDE.md, .dodo/rules/*.md) and skill metadata stubs using bounded reads.
func LoadProjectMemory(ctx context.Context, host agent.HostEnv) ProjectMemory {
	return LoadProjectMemoryWithSkills(ctx, host, nil)
}

// LoadProjectMemoryWithSkills discovers repository instructions and formats
// progressive-disclosure skill stubs from catalog (falling back to workspace scan when nil).
func LoadProjectMemoryWithSkills(ctx context.Context, host agent.HostEnv, catalog *skills.Catalog) ProjectMemory {
	root := host.WorkspaceRoot()
	ws := host.Backend()
	var pm ProjectMemory
	var instBuf strings.Builder
	remaining := maxProjectMemoryBytes

	tryFile := func(rel string) {
		if remaining <= 256 {
			return
		}
		abs := joinHostPath(root, rel, host.IsRemote())
		prev, err := ws.ReadPreview(ctx, abs, int64(min(remaining, 12*1024)))
		if err != nil || len(prev.Data) == 0 {
			return
		}
		text := strings.TrimSpace(string(prev.Data))
		if text == "" {
			return
		}
		fmt.Fprintf(&instBuf, "### Project Instructions (%s)\n%s\n\n", rel, text)
		pm.Sources = append(pm.Sources, rel)
		remaining -= len(text)
	}

	for _, name := range []string{"DODO.md", "AGENTS.md", "CLAUDE.md"} {
		tryFile(name)
	}

	// Load .dodo/rules/*.md in deterministic order.
	for _, relRulesDir := range []string{".dodo/rules"} {
		rulesDir := joinHostPath(root, relRulesDir, host.IsRemote())
		if entries, err := ws.ReadDir(ctx, rulesDir); err == nil {
			var names []string
			for _, e := range entries {
				if !e.IsDir && strings.HasSuffix(strings.ToLower(e.Name), ".md") {
					names = append(names, e.Name)
				}
			}
			sort.Strings(names)
			for _, name := range names {
				tryFile(relRulesDir + "/" + name)
			}
		}
	}

	if catalog != nil {
		pm.SkillStubs = catalog.FormatPromptCatalog()
	} else {
		// Fallback progressive skill disclosure when called standalone without a Catalog.
		var skillLines []string
		seenSkills := make(map[string]bool)
		for _, relSkillsDir := range []string{".dodo/skills"} {
			skillsDir := joinHostPath(root, relSkillsDir, host.IsRemote())
			if entries, err := ws.ReadDir(ctx, skillsDir); err == nil {
				for _, e := range entries {
					if !e.IsDir || seenSkills[e.Name] {
						continue
					}
					rel := relSkillsDir + "/" + e.Name + "/SKILL.md"
					abs := joinHostPath(root, rel, host.IsRemote())
					prev, perr := ws.ReadPreview(ctx, abs, 2048)
					if perr != nil || len(prev.Data) == 0 {
						continue
					}
					seenSkills[e.Name] = true
					desc := extractSkillSummary(string(prev.Data))
					skillLines = append(skillLines, fmt.Sprintf("- **%s** (`%s`): %s", e.Name, rel, desc))
				}
			}
		}
		sort.Strings(skillLines)
		if len(skillLines) > 0 {
			pm.SkillStubs = "### Available Workspace Skills (call load_skill or read SKILL.md when relevant)\n" + strings.Join(skillLines, "\n")
		}
	}

	pm.Instructions = strings.TrimSpace(instBuf.String())
	return pm
}

func extractSkillSummary(md string) string {
	lines := strings.Split(strings.ReplaceAll(md, "\r\n", "\n"), "\n")
	for _, l := range lines {
		t := strings.TrimSpace(l)
		if strings.HasPrefix(strings.ToLower(t), "description:") {
			return strings.TrimSpace(t[len("description:"):])
		}
	}
	for _, l := range lines {
		t := strings.TrimSpace(l)
		if t == "" || t == "---" || strings.HasPrefix(t, "#") {
			continue
		}
		if len(t) > 140 {
			return t[:140] + "…"
		}
		return t
	}
	return "Workspace skill instructions"
}

func joinHostPath(root, rel string, isRemote bool) string {
	if isRemote {
		return strings.TrimRight(root, "/") + "/" + strings.TrimLeft(rel, "/")
	}
	return filepath.Join(root, filepath.FromSlash(rel))
}

// BuildSystemSections assembles cache-friendly, layered system prompt sections:
//   - Section 0 (static, CachePoint=false): core Dodo Native Agent harness prompt + ACI rules
//   - Section 1 (session-static, CachePoint=true): workspace env + AGENTS.md/rules/skills + session-pinned RepoMap
//     (single cache breakpoint at the end of the static prefix covers Tools + Section 0 + Section 1)
//   - Section 2 (dynamic, CachePoint=false): active mode directive so switching between Plan/Auto/Bypass
//     never invalidates the static prefix above it.
func BuildSystemSections(mode string, host agent.HostEnv, pm ProjectMemory, repoMap string) []llm.SystemSection {
	core := strings.TrimSpace(`You are dodo, an autonomous software engineering agent running inside Dodo.

Core Operating Rules:
1. Verify before claiming: inspect real code with tools before proposing changes, and run tests/build checks after edits whenever possible.
2. Tools: Read (line-numbered, page with offset/limit), Edit (exact old_string -> new_string; Read the file first; old_string must be unique or use replace_all), Write (create or fully overwrite; Read first when overwriting), Glob (find files), Grep (regex search), Bash (shell).
   - Use ListDir for one directory, Glob/Grep for recursive searches, and Outline to locate declarations before a targeted Read. Batch independent read-only calls together.
   - Prefer MultiEdit for several exact replacements in one previously Read file. Edits run in order and save once if all match.
   - If Edit reports the file changed or old_string was not found, Read the file again before retrying.
3. After editing, verify with Bash (build/tests/linters) when possible.
4. Use update_plan for multi-step work, keeping one step in_progress at a time.
5. When a listed Skill applies to the task, call load_skill(name=...) first and follow its instructions; when MCP resources are relevant, use mcp_read_resource.
6. Delegate broad read-only codebase exploration or review to spawn_subagent when helpful so your main context stays focused.
7. Respect security boundaries: never attempt to escape the workspace root or modify .git internals.`)

	var proj strings.Builder
	fmt.Fprintf(&proj, "Workspace root: %s\nTarget OS: %s", host.WorkspaceRoot(), host.TargetOS())
	if host.IsRemote() {
		proj.WriteString(" (Remote-SSH)")
	}
	if pm.Instructions != "" {
		proj.WriteString("\n\n")
		proj.WriteString(pm.Instructions)
	}
	if pm.SkillStubs != "" {
		proj.WriteString("\n\n")
		proj.WriteString(pm.SkillStubs)
	}
	if strings.TrimSpace(repoMap) != "" {
		proj.WriteString("\n\n")
		proj.WriteString(strings.TrimSpace(repoMap))
	}

	normMode, ok := config.NormalizeAgentMode(mode)
	if !ok || normMode == "" {
		normMode = "auto"
	}
	var modeDirective string
	switch normMode {
	case "plan":
		modeDirective = "CURRENT MODE: PLAN (READ-ONLY). Research the codebase thoroughly using parallel read-only tools and update_plan, then produce a concrete, actionable implementation plan (Goal, Files to Change, Step-by-Step Design, Risks, and Verification). Do NOT attempt to edit files or run mutating commands."
	case "bypass":
		modeDirective = "CURRENT MODE: BYPASS (AUTONOMOUS — PERMISSION PROMPTS BYPASSED). You have direct authorization to read, edit files, and run workspace commands without interactive confirmation prompts. Work methodically, verify edits with diagnostics/tests, stay strictly inside the workspace boundary, and conclude with a concise summary of changes and verification results."
	case "ask":
		modeDirective = "CURRENT MODE: ASK (STRICTLY READ-ONLY). Answer questions accurately grounded in workspace code without modifying files or running shell commands. Batch parallel read-only tool calls (ListDir, Outline, Read, Glob, Grep, and explore subagents) to inspect code quickly in minimal turns."
	case "review":
		modeDirective = "CURRENT MODE: REVIEW (READ-ONLY). Inspect diffs and code critically for bugs, regressions, security issues, and missing tests without modifying files."
	default: // "auto"
		modeDirective = "CURRENT MODE: AUTO. You may read, plan, edit files, and run verification commands (commands run automatically; only high-risk commands — destructive deletes, privilege escalation, git history rewrite or force push, publishing/deploying, remote-script execution, and code the classifier cannot inspect such as inline interpreter programs (python -c, node -e, perl -e) or text piped into a shell — require user approval, and if one is rejected choose a safer approach instead of retrying it). Batch independent reads, verify with builds/tests, and finish with a clear summary of changes."
	}

	return []llm.SystemSection{
		{Text: core, CachePoint: false},
		{Text: proj.String(), CachePoint: true},
		{Text: modeDirective, CachePoint: false},
	}
}

func prunedResult(p llm.ContentPart, prior []llm.Message) string {
	preview := safeUTF8Prefix(p.Text, 240)
	var hint string
	switch p.ToolName {
	case "Read", "Edit", "MultiEdit", "Write":
		if len(prior) > 0 {
			for _, call := range prior[len(prior)-1].Parts {
				if call.Type != "tool_use" || call.ToolCallID != p.ToolCallID {
					continue
				}
				var args struct {
					Path          string `json:"file_path"`
					Offset, Limit int
				}
				if json.Unmarshal(call.Input, &args) == nil {
					hint = safeUTF8Prefix(args.Path, 160)
					if p.ToolName == "Read" {
						hint += fmt.Sprintf(" offset=%d limit=%d", args.Offset, args.Limit)
					}
				}
				break
			}
		}
	case "Bash":
		preview = safeUTF8Prefix(p.Text, 120) + "\n...\n" + safeUTF8Suffix(p.Text, 360)
	case "Grep", "Glob":
		preview = safeUTF8Prefix(p.Text, 320) + "\n...\n" + safeUTF8Suffix(p.Text, 100)
	case "spawn_subagent":
		var result SubagentResult
		if json.Unmarshal([]byte(p.Text), &result) == nil {
			preview = result.Status + " " + result.StopReason + "\n" + safeUTF8Prefix(result.Report, 360)
		}
	default:
		if p.IsError {
			preview += "\n" + safeUTF8Suffix(p.Text, 160)
		}
	}
	return fmt.Sprintf("%s\n... [pruned %s output: %d bytes total, sha256=%x %s]", preview, p.ToolName, len(p.Text), sha256.Sum256([]byte(p.Text)), hint)
}

// MicroCompactUpTo applies pressure-gated non-destructive pruning on a copy of
// messages, compacting oversized tool_result payloads ONLY for indices < cutoff.
// Keeping cutoff fixed (0 during normal operation) keeps the prompt prefix
// byte-identical across turns and preserves provider KV cache hit rates.
func MicroCompactUpTo(messages []llm.Message, cutoff int) ([]llm.Message, int) {
	if cutoff <= 0 || len(messages) == 0 {
		return messages, 0
	}
	if cutoff > len(messages) {
		cutoff = len(messages)
	}
	var out []llm.Message
	compactedCount := 0
	for i := 0; i < cutoff; i++ {
		m := messages[i]
		if m.Role != llm.RoleTool {
			continue
		}
		var newParts []llm.ContentPart
		for j, p := range m.Parts {
			if p.Type == "tool_result" && len(p.Text) > microCompactMinBytes {
				if newParts == nil {
					newParts = append([]llm.ContentPart(nil), m.Parts...)
				}
				newParts[j].Text = prunedResult(p, messages[:i])
				compactedCount++
			}
		}
		if newParts != nil {
			if out == nil {
				out = append([]llm.Message(nil), messages...)
			}
			out[i] = llm.Message{Role: m.Role, Parts: newParts}
		}
	}
	if out == nil {
		return messages, 0
	}
	return out, compactedCount
}

// MicroCompact applies MicroCompactUpTo keeping the recent tail untouched.
func MicroCompact(messages []llm.Message) ([]llm.Message, int) {
	if len(messages) <= microCompactKeepTail {
		return messages, 0
	}
	return MicroCompactUpTo(messages, len(messages)-microCompactKeepTail)
}

func estimateSingleMessageTokens(m llm.Message) int {
	total := 6
	for _, p := range m.Parts {
		total += llm.EstimateTokens(p.Text) + llm.EstimateTokens(string(p.Input)) + llm.EstimateTokens(p.ToolName) + 6
	}
	return total
}

// SelectCompactionSplit chooses splitIdx in [1..len(msgs)] such that msgs[:splitIdx]
// is summarized into the compaction handoff and msgs[splitIdx:] is preserved verbatim.
// It always respects tool_use/tool_result pairing (never starting the preserved tail
// on an orphaned RoleTool message) and guarantees forward progress.
func SelectCompactionSplit(msgs []llm.Message, tailTokenBudget int) int {
	n := len(msgs)
	if n <= 1 {
		return n
	}
	if tailTokenBudget <= 0 {
		return n
	}
	// Walk backward keeping recent messages within tailTokenBudget, but always
	// compact at least half the history (or at least 1 message for short histories).
	minCompact := 1
	if n >= 6 {
		minCompact = max(2, n/2)
	}
	splitIdx := n
	used := 0
	for i := n - 1; i >= minCompact; i-- {
		tok := estimateSingleMessageTokens(msgs[i])
		if splitIdx < n && used+tok > tailTokenBudget {
			break
		}
		used += tok
		splitIdx = i
	}
	// Never leave an orphaned RoleTool at the start of the preserved tail.
	for splitIdx < n && msgs[splitIdx].Role == llm.RoleTool {
		if splitIdx-1 >= minCompact && msgs[splitIdx-1].Role == llm.RoleAssistant {
			splitIdx--
			break
		}
		splitIdx++
	}
	// Avoid starting the preserved tail with a lone RoleAssistant containing only
	// tool_use without a matching user turn if we can cleanly step past or before it;
	// RoleAssistant following NodeCompaction (RoleUser) is valid as long as its
	// paired RoleTool is kept in the tail (which the loop above already ensures).
	if splitIdx < 1 {
		splitIdx = 1
	}
	if splitIdx > n {
		splitIdx = n
	}
	return splitIdx
}

// BuildCompactionTranscript formats messages into a bounded UTF-8-safe transcript
// that retains both the opening goal/handoff prefix and the most recent activity.
func BuildCompactionTranscript(msgs []llm.Message, maxBytes int) string {
	if maxBytes <= 0 {
		maxBytes = 64 * 1024
	}
	var transcript strings.Builder
	for _, m := range msgs {
		fmt.Fprintf(&transcript, "[%s]\n", strings.ToUpper(string(m.Role)))
		for _, p := range m.Parts {
			switch p.Type {
			case "text":
				txt := p.Text
				if len(txt) > 4000 {
					txt = safeUTF8Prefix(txt, 2500) + "\n… [truncated] …\n" + safeUTF8Suffix(txt, 1200)
				}
				transcript.WriteString(txt)
				transcript.WriteByte('\n')
			case "tool_use":
				args := string(p.Input)
				if len(args) > 400 {
					args = safeUTF8Prefix(args, 400) + "…"
				}
				fmt.Fprintf(&transcript, "-> call %s(%s)\n", p.ToolName, args)
			case "tool_result":
				txt := p.Text
				if len(txt) > 900 {
					txt = safeUTF8Prefix(txt, 500) + "\n…\n" + safeUTF8Suffix(txt, 300)
				}
				fmt.Fprintf(&transcript, "<- result %s (err=%v): %s\n", p.ToolName, p.IsError, txt)
			}
		}
		transcript.WriteByte('\n')
	}
	return limitCompactionTranscript(transcript.String(), maxBytes)
}

func limitCompactionTranscript(raw string, maxBytes int) string {
	if len(raw) <= maxBytes {
		return raw
	}
	// Preserve opening 20% (initial User Goal / prior handoff) + latest 78% (recent work).
	headCap := maxBytes / 5
	tailCap := maxBytes - headCap - 96
	if tailCap < 1024 {
		return safeUTF8Suffix(raw, maxBytes)
	}
	return safeUTF8Prefix(raw, headCap) +
		"\n\n... [middle transcript omitted for compaction budget] ...\n\n" +
		safeUTF8Suffix(raw, tailCap)
}

// BuildExtractiveFallbackSummary builds a deterministic 6-section handoff summary
// without calling an LLM, used as a resilient safety net if LLM summarization fails
// during emergency overflow recovery.
func BuildExtractiveFallbackSummary(msgs []llm.Message, focus string) string {
	var userGoal string
	var latestUser string
	var filesMentioned []string
	seenFile := map[string]bool{}
	var recentTools []string
	var recentErrors []string

	for _, m := range msgs {
		switch m.Role {
		case llm.RoleUser:
			for i := len(m.Parts) - 1; i >= 0; i-- {
				if m.Parts[i].Type == "text" && strings.TrimSpace(m.Parts[i].Text) != "" {
					t := strings.TrimSpace(m.Parts[i].Text)
					if userGoal == "" {
						userGoal = safeUTF8Prefix(t, 400)
					}
					latestUser = safeUTF8Prefix(t, 400)
					break
				}
			}
		case llm.RoleAssistant:
			for _, p := range m.Parts {
				if p.Type == "tool_use" {
					entry := p.ToolName
					if len(p.Input) > 0 {
						arg := safeUTF8Prefix(string(p.Input), 140)
						entry += "(" + arg + ")"
						// Extract rough "file_path":"..." or "path":"..." hits.
						for _, key := range []string{`"file_path":"`, `"path":"`} {
							if idx := strings.Index(arg, key); idx >= 0 {
								rest := arg[idx+len(key):]
								if end := strings.IndexByte(rest, '"'); end > 0 {
									fp := rest[:end]
									if !seenFile[fp] && len(filesMentioned) < 20 {
										seenFile[fp] = true
										filesMentioned = append(filesMentioned, fp)
									}
									break
								}
							}
						}
					}
					recentTools = append(recentTools, entry)
				}
			}
		case llm.RoleTool:
			for _, p := range m.Parts {
				if p.Type == "tool_result" && p.IsError && strings.TrimSpace(p.Text) != "" {
					line, _, _ := strings.Cut(strings.TrimSpace(p.Text), "\n")
					recentErrors = append(recentErrors, p.ToolName+": "+safeUTF8Prefix(line, 180))
				}
			}
		}
	}
	if len(recentTools) > 12 {
		recentTools = recentTools[len(recentTools)-12:]
	}
	if len(recentErrors) > 5 {
		recentErrors = recentErrors[len(recentErrors)-5:]
	}

	var sb strings.Builder
	sb.WriteString("## 1. User Goal\n")
	if userGoal != "" {
		sb.WriteString(userGoal + "\n")
	} else {
		sb.WriteString("(continued session)\n")
	}
	if focus != "" {
		fmt.Fprintf(&sb, "Compaction focus: %s\n", focus)
	}
	sb.WriteString("\n## 2. Key Files & Symbols Discovered\n")
	if len(filesMentioned) > 0 {
		for _, f := range filesMentioned {
			fmt.Fprintf(&sb, "- `%s`\n", f)
		}
	} else {
		sb.WriteString("- (re-inspect workspace files as needed)\n")
	}
	sb.WriteString("\n## 3. Completed Changes\n")
	if len(recentTools) > 0 {
		for _, t := range recentTools {
			fmt.Fprintf(&sb, "- %s\n", t)
		}
	} else {
		sb.WriteString("- (no tool actions recorded before compaction)\n")
	}
	sb.WriteString("\n## 4. Verification & Diagnostics Status\n")
	if len(recentErrors) > 0 {
		for _, e := range recentErrors {
			fmt.Fprintf(&sb, "- Error: %s\n", e)
		}
	} else {
		sb.WriteString("- No recent tool errors captured; re-run diagnostics/tests after edits.\n")
	}
	sb.WriteString("\n## 5. Active Constraints & Decisions\n- Generated via deterministic extractive fallback to recover context capacity.\n")
	sb.WriteString("\n## 6. Immediate Next Steps\n")
	if latestUser != "" && latestUser != userGoal {
		fmt.Fprintf(&sb, "- Address latest user instruction: %s\n", latestUser)
	} else {
		sb.WriteString("- Continue from preserved recent messages.\n")
	}
	return sb.String()
}

func safeUTF8Prefix(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && (s[cut]&0xC0) == 0x80 {
		cut--
	}
	return s[:cut]
}

func safeUTF8Suffix(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	cut := len(s) - maxBytes
	for cut < len(s) && (s[cut]&0xC0) == 0x80 {
		cut++
	}
	return s[cut:]
}

const compactionSystemPrompt = `You are a Context Compaction Specialist for a coding agent harness.
Summarize the earlier conversation history so the agent can seamlessly continue without losing critical engineering state.
Output strictly in this structured 6-section Markdown format (be concise, exact, and preserve exact file paths, line numbers, symbol names, user decisions, and unresolved errors):

## 1. User Goal
## 2. Key Files & Symbols Discovered
## 3. Completed Changes
## 4. Verification & Diagnostics Status
## 5. Active Constraints & Decisions
## 6. Immediate Next Steps`
