package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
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
		return isCodexDodoNotifyLine(content)
	}
	return strings.Contains(content, dodoHookCmdMarker) && strings.Contains(content, id)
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

	hooksObj, _ := root["hooks"].(map[string]any)
	if hooksObj == nil {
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
	if dryRun {
		return res, nil
	}
	if err := writeHookFileAtomic(path, encoded, 0o644); err != nil {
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
	hooksObj, _ := root["hooks"].(map[string]any)
	if hooksObj == nil {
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
	if dryRun {
		return res, nil
	}
	if err := writeHookFileAtomic(path, encoded, 0o644); err != nil {
		return InstallHookResult{}, err
	}
	return res, nil
}

func isCodexDodoNotifyLine(line string) bool {
	return (strings.Contains(line, dodoHookCmdMarker) ||
		(strings.Contains(line, `"hook"`) && strings.Contains(line, `"emit"`) && strings.Contains(line, `"--agent"`))) &&
		strings.Contains(line, "codex")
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
	if isCodexDodoNotifyLine(existing) {
		return InstallHookResult{
			Agent:            "codex",
			Path:             path,
			Added:            0,
			AlreadyInstalled: true,
			Preview:          existing,
		}, nil
	}
	for _, ln := range strings.Split(existing, "\n") {
		trim := strings.TrimSpace(ln)
		if strings.HasPrefix(trim, "notify") && strings.Contains(trim, "=") {
			return InstallHookResult{}, fmt.Errorf("%s already defines a custom `notify` setting; add manually:\n  %s", path, line)
		}
	}
	updated := line + "\n"
	if strings.TrimSpace(existing) != "" {
		updated += "\n" + existing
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
	if err := writeHookFileAtomic(path, []byte(updated), 0o644); err != nil {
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
	var kept []string
	removed := 0
	for _, ln := range strings.Split(string(data), "\n") {
		if isCodexDodoNotifyLine(ln) {
			removed++
			continue
		}
		kept = append(kept, ln)
	}
	if removed == 0 {
		return UninstallHookResult{Agent: "codex", Path: path}, nil
	}
	if err := writeHookFileAtomic(path, []byte(strings.Join(kept, "\n")), 0o644); err != nil {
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
	for ev, rawList := range hooksObj {
		list, _ := rawList.([]any)
		var kept []any
		for _, item := range list {
			if hookEntryHasDodo(item, agent) {
				removed++
				continue
			}
			kept = append(kept, item)
		}
		if len(kept) == 0 {
			delete(hooksObj, ev)
		} else {
			hooksObj[ev] = kept
		}
	}
	if removed == 0 {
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
	if err := writeHookFileAtomic(path, encoded, 0o644); err != nil {
		return UninstallHookResult{}, err
	}
	return UninstallHookResult{Agent: agent, Path: path, Removed: removed}, nil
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
	return strings.Contains(cmd, dodoHookCmdMarker) && (agent == "" || strings.Contains(cmd, agent))
}

func writeHookFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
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
