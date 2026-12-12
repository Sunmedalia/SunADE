package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

const dodoHookCmdMarker = "hook emit --agent"

// ExternalHarnessStatus describes an external AI CLI harness detected on this
// machine along with its Dodo hook installation status.
type ExternalHarnessStatus struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Detected     bool   `json:"detected"`
	BinaryPath   string `json:"binaryPath,omitempty"`
	ConfigDirHit bool   `json:"configDirHit,omitempty"`
	SupportsHook bool   `json:"supportsHook"`
	Hooked       bool   `json:"hooked"`
	SettingsPath string `json:"settingsPath,omitempty"`
	Scope        string `json:"scope,omitempty"` // "user" | "project"
	ACPAgentID   string `json:"acpAgentId,omitempty"`
	Note         string `json:"note,omitempty"`
}

// HarnessDetectOptions controls how installed external harnesses and their
// hook configuration files are probed.
type HarnessDetectOptions struct {
	ProjectDir string
	Project    bool
	ExtraPaths []string
	HomeDir    string
	LookPath   func(name string) (string, error)
}

// InstallHookResult summarizes the result of installing Dodo hooks into an
// external harness's settings file.
type InstallHookResult struct {
	Agent            string
	Path             string
	Added            int
	AlreadyInstalled bool
	Preview          string
}

// UninstallHookResult summarizes the result of removing Dodo hooks from an
// external harness's settings file.
type UninstallHookResult struct {
	Agent    string
	Path     string
	Removed  int
	NotFound bool
}

type externalHarnessSpec struct {
	id           string
	name         string
	binaries     []string
	userDir      string // relative to home dir, e.g. ".claude"
	supportsHook bool
	acpAgentID   string
	note         string
}

var externalHarnessSpecs = []externalHarnessSpec{
	{
		id:           "claude",
		name:         "Claude Code",
		binaries:     []string{"claude", "claude-code"},
		userDir:      ".claude",
		supportsHook: true,
		acpAgentID:   "claude",
	},
	{
		id:           "gemini",
		name:         "Gemini CLI",
		binaries:     []string{"gemini", "gemini-cli"},
		userDir:      ".gemini",
		supportsHook: true,
		acpAgentID:   "gemini",
	},
	{
		id:           "codex",
		name:         "Codex CLI",
		binaries:     []string{"codex", "openai-codex"},
		userDir:      ".codex",
		supportsHook: true,
		acpAgentID:   "codex",
	},
	{
		id:           "cursor",
		name:         "Cursor Agent",
		binaries:     []string{"cursor-agent", "cursor"},
		userDir:      ".cursor",
		supportsHook: true,
	},
	{
		id:         "opencode",
		name:       "OpenCode",
		binaries:   []string{"opencode"},
		userDir:    filepath.Join(".config", "opencode"),
		acpAgentID: "opencode",
		note:       "Use /agent opencode (ACP) or dodo hook emit --agent opencode",
	},
	{
		id:         "goose",
		name:       "Goose",
		binaries:   []string{"goose"},
		acpAgentID: "goose",
		note:       "Use /agent goose (ACP) or dodo hook emit --agent goose",
	},
	{
		id:       "aider",
		name:     "Aider",
		binaries: []string{"aider", "aider-chat"},
		note:     "Run in Terminal pane; report status via dodo hook emit --agent aider",
	},
	{
		id:       "agy",
		name:     "Antigravity",
		binaries: []string{"agy", "antigravity"},
		note:     "Run in Terminal pane; report status via dodo hook emit --agent agy",
	},
	{
		id:       "qwen",
		name:     "Qwen Code",
		binaries: []string{"qwen", "qwen-code"},
		note:     "Run in Terminal pane; report status via dodo hook emit --agent qwen",
	},
	{
		id:       "kimi",
		name:     "Kimi CLI",
		binaries: []string{"kimi", "kimi-cli"},
		note:     "Run in Terminal pane; report status via dodo hook emit --agent kimi",
	},
	{
		id:       "cline",
		name:     "Cline",
		binaries: []string{"cline"},
		note:     "Run in Terminal pane; report status via dodo hook emit --agent cline",
	},
	{
		id:       "amp",
		name:     "Amp",
		binaries: []string{"amp"},
		note:     "Run in Terminal pane; report status via dodo hook emit --agent amp",
	},
	{
		id:       "kiro",
		name:     "Kiro",
		binaries: []string{"kiro-cli", "kiro"},
		note:     "Run in Terminal pane; report status via dodo hook emit --agent kiro",
	},
	{
		id:       "copilot",
		name:     "GitHub Copilot CLI",
		binaries: []string{"copilot"},
		note:     "Run in Terminal pane; report status via dodo hook emit --agent copilot",
	},
	{
		id:       "droid",
		name:     "Factory Droid",
		binaries: []string{"droid"},
		note:     "Run in Terminal pane; report status via dodo hook emit --agent droid",
	},
}

var claudeHookEvents = []string{
	"UserPromptSubmit",
	"PreToolUse",
	"PostToolUse",
	"PostToolUseFailure",
	"PermissionRequest",
	"Notification",
	"Stop",
	"SessionEnd",
}

var geminiHookEvents = []string{
	"BeforeAgent",
	"BeforeTool",
	"AfterTool",
	"AfterAgent",
	"SessionEnd",
}

// NormalizeHookAgentID canonicalizes an external harness ID that supports
// automatic Dodo hook installation.
func NormalizeHookAgentID(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "claude", "claude-code":
		return "claude", nil
	case "gemini", "gemini-cli":
		return "gemini", nil
	case "codex", "openai-codex":
		return "codex", nil
	case "cursor", "cursor-agent":
		return "cursor", nil
	default:
		return "", fmt.Errorf("unsupported agent %q (expected claude, gemini, codex, or cursor)", raw)
	}
}

// HookableHarnessIDs returns the ordered list of external harness IDs that
// support automatic Dodo hook installation.
func HookableHarnessIDs() []string {
	return []string{"claude", "gemini", "codex", "cursor"}
}

// ExternalHookSettingsPath returns the settings file path for an external
// harness in either user scope or project scope.
func ExternalHookSettingsPath(agentID string, project bool, projectDir, homeDir string) (string, error) {
	id, err := NormalizeHookAgentID(agentID)
	if err != nil {
		return "", err
	}
	if project {
		base := strings.TrimSpace(projectDir)
		if base == "" {
			base, err = os.Getwd()
			if err != nil {
				return "", err
			}
		}
		switch id {
		case "claude":
			return filepath.Join(base, ".claude", "settings.local.json"), nil
		case "gemini":
			return filepath.Join(base, ".gemini", "settings.json"), nil
		case "codex":
			return filepath.Join(base, ".codex", "config.toml"), nil
		case "cursor":
			return filepath.Join(base, ".cursor", "hooks.json"), nil
		}
	}
	home := strings.TrimSpace(homeDir)
	if home == "" {
		home, err = os.UserHomeDir()
		if err != nil {
			return "", err
		}
	}
	switch id {
	case "claude":
		return filepath.Join(home, ".claude", "settings.json"), nil
	case "gemini":
		return filepath.Join(home, ".gemini", "settings.json"), nil
	case "codex":
		return filepath.Join(home, ".codex", "config.toml"), nil
	case "cursor":
		return filepath.Join(home, ".cursor", "hooks.json"), nil
	default:
		return "", fmt.Errorf("unsupported agent %q", agentID)
	}
}

// DetectExternalHarnesses probes the local machine for installed external AI
// CLI harnesses and checks whether Dodo hooks are installed for each hookable
// harness in the requested scope.
func DetectExternalHarnesses(opts HarnessDetectOptions) []ExternalHarnessStatus {
	home := strings.TrimSpace(opts.HomeDir)
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	lookPath := opts.LookPath
	if lookPath == nil {
		lookPath = func(bin string) (string, error) {
			if p, err := exec.LookPath(bin); err == nil && p != "" {
				return p, nil
			}
			for _, dir := range opts.ExtraPaths {
				dir = strings.TrimSpace(dir)
				if dir == "" {
					continue
				}
				cand := filepath.Join(dir, bin)
				if info, err := os.Stat(cand); err == nil && !info.IsDir() {
					return cand, nil
				}
			}
			return "", exec.ErrNotFound
		}
	}
	scope := "user"
	if opts.Project {
		scope = "project"
	}

	var hookable []ExternalHarnessStatus
	var others []ExternalHarnessStatus
	for _, spec := range externalHarnessSpecs {
		st := ExternalHarnessStatus{
			ID:           spec.id,
			Name:         spec.name,
			SupportsHook: spec.supportsHook,
			Scope:        scope,
			ACPAgentID:   spec.acpAgentID,
			Note:         spec.note,
		}
		for _, bin := range spec.binaries {
			if p, err := lookPath(bin); err == nil && p != "" {
				st.Detected = true
				st.BinaryPath = p
				break
			}
		}
		if home != "" && spec.userDir != "" {
			if info, err := os.Stat(filepath.Join(home, spec.userDir)); err == nil && info.IsDir() {
				st.ConfigDirHit = true
				if spec.supportsHook {
					st.Detected = true
				}
			}
		}
		if spec.supportsHook {
			if sp, err := ExternalHookSettingsPath(spec.id, opts.Project, opts.ProjectDir, home); err == nil {
				st.SettingsPath = sp
				st.Hooked = IsExternalHookInstalled(spec.id, sp)
			}
			hookable = append(hookable, st)
		} else if st.Detected {
			others = append(others, st)
		}
	}

	// Keep hookable harnesses at the top: hooked first, then detected, then not found.
	rank := func(s ExternalHarnessStatus) int {
		if s.Hooked {
			return 0
		}
		if s.Detected {
			return 1
		}
		return 2
	}
	sort.SliceStable(hookable, func(i, j int) bool {
		return rank(hookable[i]) < rank(hookable[j])
	})
	return append(hookable, others...)
}

// DodoHookCommand formats the shell command that external agents invoke to emit
// hook events back to Dodo.
func DodoHookCommand(binary, agent string) string {
	bin := strings.TrimSpace(binary)
	if bin == "" {
		bin = "dodo"
	}
	if strings.ContainsAny(bin, " \t") {
		bin = fmt.Sprintf("%q", bin)
	}
	return fmt.Sprintf("%s hook emit --agent %s", bin, agent)
}

// IsExternalHookInstalled reports whether path already contains Dodo-managed
// hook entries for agentID.
func IsExternalHookInstalled(agentID, path string) bool {
	if strings.TrimSpace(path) == "" {
		return false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	content := string(data)
	id, err := NormalizeHookAgentID(agentID)
	if err != nil {
		return strings.Contains(content, dodoHookCmdMarker) && strings.Contains(content, agentID)
	}
	if id == "codex" {
		return codexHasDodoNotify(content)
	}
	var root map[string]any
	if err := json.Unmarshal(data, &root); err == nil {
		hooksObj, _ := root["hooks"].(map[string]any)
		for _, rawList := range hooksObj {
			if list, ok := rawList.([]any); ok && hookListHasDodo(list, id) {
				return true
			}
		}
		return false
	}
	return isDodoHookCmd(content, id)
}

// ExternalHookConfigSnippet returns a ready-to-paste hook configuration snippet
// for the given external agent (claude|gemini|codex|cursor|generic).
func ExternalHookConfigSnippet(agent, binary string) (string, error) {
	bin := strings.TrimSpace(binary)
	if bin == "" {
		bin = "dodo"
	}
	switch strings.ToLower(strings.TrimSpace(agent)) {
	case "claude", "claude-code":
		b, err := json.MarshalIndent(buildStandardJSONHooksMap("claude", bin, claudeHookEvents), "", "  ")
		return string(b) + "\n", err
	case "gemini", "gemini-cli":
		b, err := json.MarshalIndent(buildStandardJSONHooksMap("gemini", bin, geminiHookEvents), "", "  ")
		return string(b) + "\n", err
	case "cursor", "cursor-agent":
		b, err := json.MarshalIndent(buildCursorHooksMap(bin), "", "  ")
		return string(b) + "\n", err
	case "codex", "openai-codex":
		return fmt.Sprintf("# Add to ~/.codex/config.toml\nnotify = [%q, \"hook\", \"emit\", \"--agent\", \"codex\"]\n", bin), nil
	case "generic":
		cmd := DodoHookCommand(bin, "my-agent")
		var sb strings.Builder
		sb.WriteString("# Forward any external agent lifecycle event into Dodo:\n")
		fmt.Fprintf(&sb, "%s --event PreToolUse --tool Bash --message \"go test\"\n", cmd)
		fmt.Fprintf(&sb, "%s --event PermissionRequest --message \"Approve command\"\n", cmd)
		fmt.Fprintf(&sb, "%s --event PostEdit --file main.go\n", cmd)
		fmt.Fprintf(&sb, "%s --event Stop\n", cmd)
		return sb.String(), nil
	default:
		return "", fmt.Errorf("unsupported agent %q (expected claude, gemini, codex, cursor, or generic)", agent)
	}
}

// InstallExternalHook idempotently merges Dodo hooks into the target settings
// file for agentID, preserving existing user configuration and custom hooks.
func InstallExternalHook(agentID, path, binary string, dryRun bool) (InstallHookResult, error) {
	id, err := NormalizeHookAgentID(agentID)
	if err != nil {
		return InstallHookResult{}, err
	}
	switch id {
	case "codex":
		return installCodexHookFile(path, binary, dryRun)
	case "cursor":
		return installCursorHookFile(path, binary, dryRun)
	case "gemini":
		return installStandardJSONHookFile(path, "gemini", binary, geminiHookEvents, dryRun)
	default:
		return installStandardJSONHookFile(path, "claude", binary, claudeHookEvents, dryRun)
	}
}

// UninstallExternalHook removes only Dodo-managed hook entries from path while
// preserving all other settings and user-defined hooks.
func UninstallExternalHook(agentID, path string) (UninstallHookResult, error) {
	id, err := NormalizeHookAgentID(agentID)
	if err != nil {
		return UninstallHookResult{}, err
	}
	switch id {
	case "codex":
		return uninstallCodexHookFile(path)
	default:
		return uninstallJSONHookFile(path, id)
	}
}

func buildStandardJSONHooksMap(agent, binary string, events []string) map[string]any {
	cmd := DodoHookCommand(binary, agent)
	hooks := make(map[string]any, len(events))
	for _, ev := range events {
		entry := map[string]any{
			"hooks": []any{
				map[string]any{
					"type":    "command",
					"command": cmd,
				},
			},
		}
		switch ev {
		case "PreToolUse", "PostToolUse", "PostToolUseFailure", "PermissionRequest", "BeforeTool", "AfterTool":
			entry["matcher"] = "*"
		}
		hooks[ev] = []any{entry}
	}
	return map[string]any{"hooks": hooks}
}

func cursorHookSpecs(binary string) [][2]string {
	base := DodoHookCommand(binary, "cursor")
	return [][2]string{
		{"beforeShellExecution", base + " --event PreToolUse --tool Bash"},
		{"afterFileEdit", base + " --event PostEdit --tool Edit"},
		{"stop", base + " --event Stop"},
	}
}

func buildCursorHooksMap(binary string) map[string]any {
	hooks := map[string]any{}
	for _, spec := range cursorHookSpecs(binary) {
		hooks[spec[0]] = []any{
			map[string]any{"command": spec[1]},
		}
	}
	return map[string]any{
		"version": 1,
		"hooks":   hooks,
	}
}

func installStandardJSONHookFile(path, agent, binary string, events []string, dryRun bool) (InstallHookResult, error) {
	root := map[string]any{}
	if data, err := os.ReadFile(path); err == nil {
		if len(strings.TrimSpace(string(data))) > 0 {
			if err := json.Unmarshal(data, &root); err != nil {
				return InstallHookResult{}, fmt.Errorf("parse %s: %w", path, err)
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return InstallHookResult{}, err
	}

	var hooksObj map[string]any
	if rawHooks, exists := root["hooks"]; exists && rawHooks != nil {
		m, ok := rawHooks.(map[string]any)
		if !ok {
			return InstallHookResult{}, fmt.Errorf("parse %s: expected \"hooks\" to be a JSON object", path)
		}
		hooksObj = m
	} else {
		hooksObj = map[string]any{}
	}
	cmd := DodoHookCommand(binary, agent)
	added := 0
	for _, ev := range events {
		existing, _ := hooksObj[ev].([]any)
		if hookListHasDodo(existing, agent) {
			continue
		}
		entry := map[string]any{
			"hooks": []any{
				map[string]any{
					"type":    "command",
					"command": cmd,
				},
			},
		}
		switch ev {
		case "PreToolUse", "PostToolUse", "PostToolUseFailure", "PermissionRequest", "BeforeTool", "AfterTool":
			entry["matcher"] = "*"
		}
		hooksObj[ev] = append(existing, entry)
		added++
	}
	root["hooks"] = hooksObj

	encoded, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return InstallHookResult{}, err
	}
	encoded = append(encoded, '\n')
	res := InstallHookResult{
		Agent:            agent,
		Path:             path,
		Added:            added,
		AlreadyInstalled: added == 0,
		Preview:          string(encoded),
	}
	if dryRun || added == 0 {
		return res, nil
	}
	if err := writeHookFileAtomic(path, encoded, 0o600); err != nil {
		return InstallHookResult{}, err
	}
	return res, nil
}

func installCursorHookFile(path, binary string, dryRun bool) (InstallHookResult, error) {
	root := map[string]any{}
	if data, err := os.ReadFile(path); err == nil {
		if len(strings.TrimSpace(string(data))) > 0 {
			if err := json.Unmarshal(data, &root); err != nil {
				return InstallHookResult{}, fmt.Errorf("parse %s: %w", path, err)
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return InstallHookResult{}, err
	}
	if _, ok := root["version"]; !ok {
		root["version"] = 1
	}
	var hooksObj map[string]any
	if rawHooks, exists := root["hooks"]; exists && rawHooks != nil {
		m, ok := rawHooks.(map[string]any)
		if !ok {
			return InstallHookResult{}, fmt.Errorf("parse %s: expected \"hooks\" to be a JSON object", path)
		}
		hooksObj = m
	} else {
		hooksObj = map[string]any{}
	}
	added := 0
	for _, spec := range cursorHookSpecs(binary) {
		ev, cmd := spec[0], spec[1]
		existing, _ := hooksObj[ev].([]any)
		if hookListHasDodo(existing, "cursor") {
			continue
		}
		hooksObj[ev] = append(existing, map[string]any{"command": cmd})
		added++
	}
	root["hooks"] = hooksObj

	encoded, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return InstallHookResult{}, err
	}
	encoded = append(encoded, '\n')
	res := InstallHookResult{
		Agent:            "cursor",
		Path:             path,
		Added:            added,
		AlreadyInstalled: added == 0,
		Preview:          string(encoded),
	}
	if dryRun || added == 0 {
		return res, nil
	}
	if err := writeHookFileAtomic(path, encoded, 0o600); err != nil {
		return InstallHookResult{}, err
	}
	return res, nil
}

type codexNotifyKind int

const (
	codexNotifyCustom codexNotifyKind = iota
	codexNotifyStandaloneDodo
	codexNotifyCompositeDodo
)

type codexNotifyRange struct {
	startLine int // inclusive line index
	endLine   int // inclusive line index
	kind      codexNotifyKind
}

// tomlScanState tracks cross-line TOML constructs (multiline basic/literal
// strings, multiline arrays, and inline tables) so lines inside a literal are
// never mistaken for top-level table headers or `notify = ...` assignments.
type tomlScanState struct {
	inMultiBasic   bool // inside """..."""
	inMultiLiteral bool // inside '''...'''
	arrayDepth     int  // inside [...]
	braceDepth     int  // inside {...}
}

func (st *tomlScanState) inContinuation() bool {
	return st.inMultiBasic || st.inMultiLiteral || st.arrayDepth > 0 || st.braceDepth > 0
}

// advance scans a single line (or value slice) and updates st for subsequent
// lines, respecting TOML escapes, multiline string quote runs (3..5 quotes),
// single-line strings, comments, and array bracket depth.
func (st *tomlScanState) advance(s string) {
	inBasic := false
	inLiteral := false
	for i := 0; i < len(s); {
		if st.inMultiBasic {
			if s[i] == '\\' {
				i += 2
				continue
			}
			if s[i] == '"' {
				run := 0
				for i+run < len(s) && s[i+run] == '"' {
					run++
				}
				if run >= 3 {
					// TOML allows 1-2 extra quotes directly before the closing """ (3..5 total).
					if run > 5 {
						run = 5
					}
					st.inMultiBasic = false
					i += run
					continue
				}
				i += run
				continue
			}
			i++
			continue
		}
		if st.inMultiLiteral {
			if s[i] == '\'' {
				run := 0
				for i+run < len(s) && s[i+run] == '\'' {
					run++
				}
				if run >= 3 {
					if run > 5 {
						run = 5
					}
					st.inMultiLiteral = false
					i += run
					continue
				}
				i += run
				continue
			}
			i++
			continue
		}
		if inBasic {
			if s[i] == '\\' {
				i += 2
				continue
			}
			if s[i] == '"' {
				inBasic = false
			}
			i++
			continue
		}
		if inLiteral {
			if s[i] == '\'' {
				inLiteral = false
			}
			i++
			continue
		}
		switch s[i] {
		case '#':
			return
		case '"':
			if i+2 < len(s) && s[i+1] == '"' && s[i+2] == '"' {
				st.inMultiBasic = true
				i += 3
				continue
			}
			inBasic = true
			i++
		case '\'':
			if i+2 < len(s) && s[i+1] == '\'' && s[i+2] == '\'' {
				st.inMultiLiteral = true
				i += 3
				continue
			}
			inLiteral = true
			i++
		case '[':
			st.arrayDepth++
			i++
		case ']':
			if st.arrayDepth > 0 {
				st.arrayDepth--
			}
			i++
		case '{':
			st.braceDepth++
			i++
		case '}':
			if st.braceDepth > 0 {
				st.braceDepth--
			}
			i++
		default:
			i++
		}
	}
}

// findTopLevelCodexNotify scans TOML statements (tracking multiline strings,
// arrays, and inline tables) and locates:
//   - Any top-level `notify` assignment (bare `notify`, double-quoted `"notify"`,
//     or single-quoted `'notify'`), with its full line span and whether its
//     command arguments invoke Dodo's codex hook.
//   - Any top-level conflicting `notify.*` dotted key or `[notify]` / `[[notify]]`
//     table header (marked isDodo: false) so installation never creates invalid
//     duplicate-key TOML.
func findTopLevelCodexNotify(content string) []codexNotifyRange {
	lines := strings.Split(content, "\n")
	var found []codexNotifyRange
	var st tomlScanState
	inTopLevel := true
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		if i == 0 {
			line = strings.TrimPrefix(line, "\uFEFF")
		}
		if st.inContinuation() {
			st.advance(line)
			continue
		}
		trim := strings.TrimSpace(line)
		if trim == "" || strings.HasPrefix(trim, "#") {
			continue
		}
		// Any [table] or [[array_table]] header leaves the top-level section.
		if strings.HasPrefix(trim, "[") {
			inTopLevel = false
			if rootKey, ok := parseTOMLTableRootKey(trim); ok && rootKey == "notify" {
				found = append(found, codexNotifyRange{
					startLine: i,
					endLine:   i,
					kind:      codexNotifyCustom,
				})
			}
			continue
		}
		rootKey, dotted, val, ok := parseTOMLKeyAssignment(line)
		if !ok {
			continue
		}
		if !inTopLevel || rootKey != "notify" {
			st.advance(val)
			continue
		}
		end := i
		valBuf := stripTOMLInlineComment(val)
		var notifySt tomlScanState
		notifySt.advance(val)
		for notifySt.inContinuation() && end+1 < len(lines) {
			end++
			part := lines[end]
			if !notifySt.inMultiBasic && !notifySt.inMultiLiteral {
				valBuf += "\n" + stripTOMLInlineComment(part)
			} else {
				valBuf += "\n" + part
			}
			notifySt.advance(part)
		}
		kind := codexNotifyCustom
		if !dotted {
			kind = classifyCodexNotifyValue(valBuf)
		}
		found = append(found, codexNotifyRange{
			startLine: i,
			endLine:   end,
			kind:      kind,
		})
		i = end
	}
	return found
}

// parseTOMLKeyToken parses a single TOML key segment (bare, double-quoted
// basic string with escapes, or single-quoted literal string) from s.
func parseTOMLKeyToken(s string) (key string, rest string, ok bool) {
	s = strings.TrimLeft(s, " \t")
	if s == "" {
		return "", "", false
	}
	switch s[0] {
	case '"':
		i := 1
		var sb strings.Builder
		for i < len(s) {
			c := s[i]
			i++
			if c == '"' {
				return sb.String(), s[i:], true
			}
			if c == '\\' {
				if i >= len(s) {
					return "", "", false
				}
				esc := s[i]
				i++
				switch esc {
				case '"', '\\':
					sb.WriteByte(esc)
				case 'b':
					sb.WriteByte('\b')
				case 't':
					sb.WriteByte('\t')
				case 'n':
					sb.WriteByte('\n')
				case 'f':
					sb.WriteByte('\f')
				case 'r':
					sb.WriteByte('\r')
				case 'u':
					if i+4 > len(s) {
						return "", "", false
					}
					v, err := strconv.ParseUint(s[i:i+4], 16, 32)
					if err != nil || !utf8.ValidRune(rune(v)) {
						return "", "", false
					}
					sb.WriteRune(rune(v))
					i += 4
				case 'U':
					if i+8 > len(s) {
						return "", "", false
					}
					v, err := strconv.ParseUint(s[i:i+8], 16, 32)
					if err != nil || !utf8.ValidRune(rune(v)) {
						return "", "", false
					}
					sb.WriteRune(rune(v))
					i += 8
				default:
					return "", "", false
				}
				continue
			}
			sb.WriteByte(c)
		}
		return "", "", false

	case '\'':
		end := strings.IndexByte(s[1:], '\'')
		if end < 0 {
			return "", "", false
		}
		return s[1 : 1+end], s[2+end:], true

	default:
		i := 0
		for i < len(s) {
			c := s[i]
			if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' || c == '-' {
				i++
				continue
			}
			break
		}
		if i == 0 {
			return "", "", false
		}
		return s[:i], s[i:], true
	}
}

func parseTOMLTableRootKey(trim string) (string, bool) {
	rest := trim
	if strings.HasPrefix(rest, "[[") {
		rest = rest[2:]
	} else if strings.HasPrefix(rest, "[") {
		rest = rest[1:]
	} else {
		return "", false
	}
	key, _, ok := parseTOMLKeyToken(rest)
	return key, ok
}

func parseTOMLKeyAssignment(line string) (rootKey string, dotted bool, val string, ok bool) {
	trim := strings.TrimSpace(line)
	if trim == "" || strings.HasPrefix(trim, "#") {
		return "", false, "", false
	}
	first, rest, parsed := parseTOMLKeyToken(trim)
	if !parsed {
		return "", false, "", false
	}
	rest = strings.TrimLeft(rest, " \t")
	for strings.HasPrefix(rest, ".") {
		dotted = true
		_, nextRest, nextOK := parseTOMLKeyToken(rest[1:])
		if !nextOK {
			return "", false, "", false
		}
		rest = strings.TrimLeft(nextRest, " \t")
	}
	if !strings.HasPrefix(rest, "=") {
		return "", false, "", false
	}
	return first, dotted, strings.TrimSpace(rest[1:]), true
}

func stripTOMLInlineComment(s string) string {
	inDouble := false
	inSingle := false
	escaped := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if escaped {
			escaped = false
			continue
		}
		if inDouble {
			if c == '\\' {
				escaped = true
			} else if c == '"' {
				inDouble = false
			}
			continue
		}
		if inSingle {
			if c == '\'' {
				inSingle = false
			}
			continue
		}
		switch c {
		case '"':
			inDouble = true
		case '\'':
			inSingle = true
		case '#':
			return strings.TrimSpace(s[:i])
		}
	}
	return strings.TrimSpace(s)
}

func parseTOMLStringArray(raw string) ([]string, bool) {
	s := strings.TrimSpace(raw)
	if !strings.HasPrefix(s, "[") || !strings.HasSuffix(s, "]") {
		return nil, false
	}
	inner := s[1 : len(s)-1]
	var out []string
	i := 0
	for i < len(inner) {
		for i < len(inner) && (inner[i] == ' ' || inner[i] == '\t' || inner[i] == '\r' || inner[i] == '\n' || inner[i] == ',') {
			i++
		}
		if i >= len(inner) {
			break
		}
		switch inner[i] {
		case '"':
			i++
			var sb strings.Builder
			closed := false
			for i < len(inner) {
				c := inner[i]
				i++
				if c == '\\' && i < len(inner) {
					esc := inner[i]
					i++
					switch esc {
					case '"', '\\':
						sb.WriteByte(esc)
					case 'n':
						sb.WriteByte('\n')
					case 't':
						sb.WriteByte('\t')
					case 'r':
						sb.WriteByte('\r')
					default:
						sb.WriteByte(esc)
					}
					continue
				}
				if c == '"' {
					closed = true
					break
				}
				sb.WriteByte(c)
			}
			if !closed {
				return nil, false
			}
			out = append(out, sb.String())
		case '\'':
			i++
			start := i
			for i < len(inner) && inner[i] != '\'' {
				i++
			}
			if i >= len(inner) {
				return nil, false
			}
			out = append(out, inner[start:i])
			i++
		default:
			return nil, false
		}
	}
	return out, true
}

// classifyCodexNotifyValue distinguishes:
//   - codexNotifyStandaloneDodo: installer-generated standalone argv invocation
//     (`["dodo", "hook", "emit", "--agent", "codex", ...]`), safe to auto-remove.
//   - codexNotifyCompositeDodo: shell wrapper (`["sh", "-c", "... dodo hook emit --agent codex ..."]`)
//     that may chain user commands and must NEVER be deleted automatically.
//   - codexNotifyCustom: any other custom `notify` configuration.
func classifyCodexNotifyValue(raw string) codexNotifyKind {
	val := strings.TrimSpace(stripTOMLInlineComment(raw))
	args, ok := parseTOMLStringArray(val)
	if !ok || len(args) == 0 {
		return codexNotifyCustom
	}
	baseBin := strings.ToLower(filepath.Base(strings.TrimSpace(args[0])))
	if (baseBin == "sh" || baseBin == "bash" || baseBin == "zsh" || baseBin == "dash" || baseBin == "fish") &&
		len(args) >= 3 && (args[1] == "-c" || args[1] == "-lc") {
		if isDodoHookCmd(args[2], "codex") {
			return codexNotifyCompositeDodo
		}
		return codexNotifyCustom
	}
	// Accept ["dodo", "hook", "emit", "--agent", "codex", ...]
	// and ["dodo", "mux", "hook", "emit", "--agent", "codex", ...].
	idx := 1
	if len(args) > idx && strings.EqualFold(args[idx], "mux") {
		idx++
	}
	if len(args) >= idx+4 &&
		strings.EqualFold(args[idx], "hook") &&
		strings.EqualFold(args[idx+1], "emit") &&
		args[idx+2] == "--agent" &&
		strings.EqualFold(args[idx+3], "codex") {
		return codexNotifyStandaloneDodo
	}
	// Also accept ["--agent=codex"] form after `hook emit`.
	if len(args) >= idx+3 &&
		strings.EqualFold(args[idx], "hook") &&
		strings.EqualFold(args[idx+1], "emit") &&
		strings.EqualFold(args[idx+2], "--agent=codex") {
		return codexNotifyStandaloneDodo
	}
	return codexNotifyCustom
}

func codexHasDodoNotify(content string) bool {
	for _, r := range findTopLevelCodexNotify(content) {
		if r.kind == codexNotifyStandaloneDodo || r.kind == codexNotifyCompositeDodo {
			return true
		}
	}
	return false
}

func installCodexHookFile(path, binary string, dryRun bool) (InstallHookResult, error) {
	bin := strings.TrimSpace(binary)
	if bin == "" {
		bin = "dodo"
	}
	line := fmt.Sprintf("notify = [%q, \"hook\", \"emit\", \"--agent\", \"codex\"]", bin)
	existing := ""
	if data, err := os.ReadFile(path); err == nil {
		existing = string(data)
	} else if !errors.Is(err, os.ErrNotExist) {
		return InstallHookResult{}, err
	}
	ranges := findTopLevelCodexNotify(existing)
	for _, r := range ranges {
		if r.kind == codexNotifyStandaloneDodo || r.kind == codexNotifyCompositeDodo {
			return InstallHookResult{
				Agent:            "codex",
				Path:             path,
				Added:            0,
				AlreadyInstalled: true,
				Preview:          existing,
			}, nil
		}
	}
	if len(ranges) > 0 {
		return InstallHookResult{}, fmt.Errorf("%s already defines a custom `notify` setting; add manually:\n  %s", path, line)
	}
	bom := ""
	body := existing
	if strings.HasPrefix(body, "\uFEFF") {
		bom = "\uFEFF"
		body = strings.TrimPrefix(body, "\uFEFF")
	}
	updated := bom + line + "\n"
	if strings.TrimSpace(body) != "" {
		updated += "\n" + body
	}
	res := InstallHookResult{
		Agent:   "codex",
		Path:    path,
		Added:   1,
		Preview: updated,
	}
	if dryRun {
		return res, nil
	}
	if err := writeHookFileAtomic(path, []byte(updated), 0o600); err != nil {
		return InstallHookResult{}, err
	}
	return res, nil
}

func uninstallCodexHookFile(path string) (UninstallHookResult, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return UninstallHookResult{Agent: "codex", Path: path, NotFound: true}, nil
	}
	if err != nil {
		return UninstallHookResult{}, err
	}
	content := string(data)
	ranges := findTopLevelCodexNotify(content)
	removeLine := map[int]bool{}
	removed := 0
	compositeFound := false
	lines := strings.Split(content, "\n")
	for _, r := range ranges {
		if r.kind == codexNotifyCompositeDodo {
			compositeFound = true
			continue
		}
		if r.kind != codexNotifyStandaloneDodo {
			continue
		}
		removed++
		for idx := r.startLine; idx <= r.endLine; idx++ {
			removeLine[idx] = true
		}
		// Remove the single blank separator line inserted after top-level notify
		// (only when followed by more content, preserving any trailing newline).
		if next := r.endLine + 1; next+1 < len(lines) && strings.TrimSpace(lines[next]) == "" {
			removeLine[next] = true
		}
	}
	if removed == 0 {
		if compositeFound {
			return UninstallHookResult{Agent: "codex", Path: path}, fmt.Errorf("%s uses a combined `notify` shell command; please remove the Dodo hook part manually to preserve your other command(s)", path)
		}
		return UninstallHookResult{Agent: "codex", Path: path}, nil
	}
	kept := make([]string, 0, len(lines))
	for i, ln := range lines {
		if removeLine[i] {
			continue
		}
		kept = append(kept, ln)
	}
	if err := writeHookFileAtomic(path, []byte(strings.Join(kept, "\n")), 0o600); err != nil {
		return UninstallHookResult{}, err
	}
	return UninstallHookResult{Agent: "codex", Path: path, Removed: removed}, nil
}

func uninstallJSONHookFile(path, agent string) (UninstallHookResult, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return UninstallHookResult{Agent: agent, Path: path, NotFound: true}, nil
	}
	if err != nil {
		return UninstallHookResult{}, err
	}
	root := map[string]any{}
	if err := json.Unmarshal(data, &root); err != nil {
		return UninstallHookResult{}, fmt.Errorf("parse %s: %w", path, err)
	}
	hooksObj, _ := root["hooks"].(map[string]any)
	if hooksObj == nil {
		return UninstallHookResult{Agent: agent, Path: path}, nil
	}
	removed := 0
	skippedCombined := 0
	for ev, rawList := range hooksObj {
		list, ok := rawList.([]any)
		if !ok {
			continue
		}
		var kept []any
		for _, item := range list {
			pruned, keep, n, combined := pruneDodoFromHookEntry(item, agent)
			removed += n
			skippedCombined += combined
			if keep {
				kept = append(kept, pruned)
			}
		}
		if len(kept) == 0 {
			delete(hooksObj, ev)
		} else {
			hooksObj[ev] = kept
		}
	}
	if removed == 0 {
		if skippedCombined > 0 {
			return UninstallHookResult{Agent: agent, Path: path}, fmt.Errorf("%s uses a combined shell command containing Dodo hooks; please remove the Dodo hook part manually to preserve your other command(s)", path)
		}
		return UninstallHookResult{Agent: agent, Path: path}, nil
	}
	if len(hooksObj) == 0 {
		delete(root, "hooks")
	} else {
		root["hooks"] = hooksObj
	}
	encoded, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return UninstallHookResult{}, err
	}
	encoded = append(encoded, '\n')
	if err := writeHookFileAtomic(path, encoded, 0o600); err != nil {
		return UninstallHookResult{}, err
	}
	return UninstallHookResult{Agent: agent, Path: path, Removed: removed}, nil
}

// pruneDodoFromHookEntry filters out only standalone Dodo-managed commands from
// a single hook entry. Combined shell commands (e.g. "my-cmd && dodo hook emit
// --agent claude") and non-Dodo sibling commands/outer fields are preserved;
// the outer entry is dropped only when its hooks slice becomes empty.
func pruneDodoFromHookEntry(item any, agent string) (any, bool, int, int) {
	m, ok := item.(map[string]any)
	if !ok {
		return item, true, 0, 0
	}
	if sub, hasSub := m["hooks"].([]any); hasSub {
		keptSub := make([]any, 0, len(sub))
		removed := 0
		combined := 0
		for _, h := range sub {
			if hm, ok := h.(map[string]any); ok {
				if cmd, ok := hm["command"].(string); ok {
					if isStandaloneDodoHookCmd(cmd, agent) {
						removed++
						continue
					}
					if isDodoHookCmd(cmd, agent) {
						combined++
					}
				}
			}
			keptSub = append(keptSub, h)
		}
		if removed == 0 {
			return item, true, 0, combined
		}
		if len(keptSub) == 0 {
			return nil, false, removed, combined
		}
		cp := make(map[string]any, len(m))
		for k, v := range m {
			cp[k] = v
		}
		cp["hooks"] = keptSub
		return cp, true, removed, combined
	}
	if cmd, ok := m["command"].(string); ok {
		if isStandaloneDodoHookCmd(cmd, agent) {
			return nil, false, 1, 0
		}
		if isDodoHookCmd(cmd, agent) {
			return item, true, 0, 1
		}
	}
	return item, true, 0, 0
}

func hookListHasDodo(list []any, agent string) bool {
	for _, item := range list {
		if hookEntryHasDodo(item, agent) {
			return true
		}
	}
	return false
}

func hookEntryHasDodo(item any, agent string) bool {
	m, ok := item.(map[string]any)
	if !ok {
		return false
	}
	if cmd, ok := m["command"].(string); ok && isDodoHookCmd(cmd, agent) {
		return true
	}
	sub, _ := m["hooks"].([]any)
	for _, h := range sub {
		if hm, ok := h.(map[string]any); ok {
			if cmd, ok := hm["command"].(string); ok && isDodoHookCmd(cmd, agent) {
				return true
			}
		}
	}
	return false
}

func isDodoHookCmd(cmd, agent string) bool {
	idx := strings.Index(cmd, dodoHookCmdMarker)
	if idx < 0 {
		return false
	}
	if agent == "" {
		return true
	}
	rest := strings.TrimSpace(cmd[idx+len(dodoHookCmdMarker):])
	if strings.HasPrefix(rest, "=") {
		rest = strings.TrimSpace(rest[1:])
	}
	fields := strings.Fields(rest)
	if len(fields) == 0 {
		return false
	}
	token := strings.Trim(fields[0], `"'`)
	return strings.EqualFold(token, agent)
}

// isStandaloneDodoHookCmd reports whether cmd is a standalone Dodo hook
// invocation (with no shell chaining, piping, redirection, or subshell
// operators outside quotes), safe to auto-remove during uninstall.
func isStandaloneDodoHookCmd(cmd, agent string) bool {
	if !isDodoHookCmd(cmd, agent) {
		return false
	}
	s := strings.TrimSpace(cmd)
	if s == "" {
		return false
	}
	inDouble := false
	inSingle := false
	escaped := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if escaped {
			escaped = false
			continue
		}
		if inSingle {
			if c == '\'' {
				inSingle = false
			}
			continue
		}
		if inDouble {
			if c == '\\' {
				escaped = true
			} else if c == '"' {
				inDouble = false
			} else if c == '`' || (c == '$' && i+1 < len(s) && s[i+1] == '(') {
				return false
			}
			continue
		}
		switch c {
		case '\\':
			escaped = true
		case '"':
			inDouble = true
		case '\'':
			inSingle = true
		case '&', '|', ';', '\n', '\r', '`', '>', '<', '(', ')':
			return false
		case '$':
			if i+1 < len(s) && s[i+1] == '(' {
				return false
			}
		}
	}
	rest := strings.TrimSpace(skipShellWord(s))
	if strings.HasPrefix(rest, "mux ") || strings.HasPrefix(rest, "mux\t") {
		rest = strings.TrimSpace(rest[3:])
	}
	return strings.HasPrefix(rest, dodoHookCmdMarker) && isDodoHookCmd(rest, agent)
}

func skipShellWord(s string) string {
	i := 0
	inDouble := false
	inSingle := false
	escaped := false
	for i < len(s) {
		c := s[i]
		if escaped {
			escaped = false
			i++
			continue
		}
		if inSingle {
			if c == '\'' {
				inSingle = false
			}
			i++
			continue
		}
		if inDouble {
			if c == '\\' {
				escaped = true
			} else if c == '"' {
				inDouble = false
			}
			i++
			continue
		}
		switch c {
		case '\\':
			escaped = true
			i++
		case '"':
			inDouble = true
			i++
		case '\'':
			inSingle = true
			i++
		case ' ', '\t':
			return s[i:]
		default:
			i++
		}
	}
	return ""
}

func writeHookFileAtomic(path string, data []byte, defaultPerm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	perm := defaultPerm
	if perm == 0 {
		perm = 0o600
	}
	if info, err := os.Stat(path); err == nil {
		perm = info.Mode().Perm()
	}
	tmp, err := os.CreateTemp(dir, ".dodo-hook-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return os.Rename(tmpName, path)
}
