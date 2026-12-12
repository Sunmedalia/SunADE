package config

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestDetectExternalHarnessesAndInstallUninstallCursorAndClaude(t *testing.T) {
	home := t.TempDir()
	proj := t.TempDir()

	// Create fake ~/.codex dir to test ConfigDirHit detection too.
	if err := os.MkdirAll(filepath.Join(home, ".codex"), 0o755); err != nil {
		t.Fatal(err)
	}

	fakeBins := map[string]string{
		"claude":       "/usr/local/bin/claude",
		"cursor-agent": "/usr/local/bin/cursor-agent",
		"opencode":     "/usr/local/bin/opencode",
		"goose":        "/usr/local/bin/goose",
	}
	lookPath := func(name string) (string, error) {
		if p, ok := fakeBins[name]; ok {
			return p, nil
		}
		return "", exec.ErrNotFound
	}

	// 1. Initial detection in user scope: claude, cursor, codex (via dir), and opencode detected; none hooked yet.
	list := DetectExternalHarnesses(HarnessDetectOptions{
		ProjectDir: proj,
		Project:    false,
		HomeDir:    home,
		LookPath:   lookPath,
	})
	byID := map[string]ExternalHarnessStatus{}
	for _, st := range list {
		byID[st.ID] = st
	}
	if !byID["claude"].Detected || byID["claude"].BinaryPath != "/usr/local/bin/claude" || byID["claude"].Hooked {
		t.Fatalf("unexpected claude detection: %+v", byID["claude"])
	}
	if !byID["cursor"].Detected || !byID["cursor"].SupportsHook || byID["cursor"].Hooked {
		t.Fatalf("unexpected cursor detection: %+v", byID["cursor"])
	}
	if !byID["codex"].Detected || !byID["codex"].ConfigDirHit {
		t.Fatalf("expected codex detected via ~/.codex dir: %+v", byID["codex"])
	}
	if byID["gemini"].Detected {
		t.Fatalf("did not expect gemini detected: %+v", byID["gemini"])
	}
	if !byID["opencode"].Detected || !byID["opencode"].SupportsHook {
		t.Fatalf("expected opencode detected as hookable harness: %+v", byID["opencode"])
	}
	if !byID["goose"].Detected || byID["goose"].SupportsHook {
		t.Fatalf("expected goose detected as non-hookable CLI harness: %+v", byID["goose"])
	}
	if _, ok := byID["aider"]; ok {
		t.Fatalf("did not expect undetected non-hookable harness aider in list")
	}

	// 2. Install Cursor hook in user scope -> re-detect reports Hooked=true and preserves custom entries.
	cursorPath := byID["cursor"].SettingsPath
	if err := os.MkdirAll(filepath.Dir(cursorPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cursorPath, []byte(`{"version":1,"hooks":{"stop":[{"command":"echo custom"}]}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := InstallExternalHook("cursor", cursorPath, "dodo", false)
	if err != nil || res.Added != 3 {
		t.Fatalf("InstallExternalHook(cursor) = %+v, err=%v", res, err)
	}
	if !IsExternalHookInstalled("cursor", cursorPath) {
		t.Fatal("expected cursor hook installed")
	}
	raw, _ := os.ReadFile(cursorPath)
	if !strings.Contains(string(raw), "echo custom") || !strings.Contains(string(raw), "dodo hook emit --agent cursor") {
		t.Fatalf("expected merged cursor hooks.json:\n%s", string(raw))
	}

	// 3. Uninstall Cursor hook -> removes only dodo entries, keeps custom command.
	ures, err := UninstallExternalHook("cursor", cursorPath)
	if err != nil || ures.Removed != 3 {
		t.Fatalf("UninstallExternalHook(cursor) = %+v, err=%v", ures, err)
	}
	if IsExternalHookInstalled("cursor", cursorPath) {
		t.Fatal("expected cursor hook uninstalled")
	}
	raw, _ = os.ReadFile(cursorPath)
	if !strings.Contains(string(raw), "echo custom") || strings.Contains(string(raw), "dodo hook emit") {
		t.Fatalf("expected custom cursor hook preserved:\n%s", string(raw))
	}

	// 4. Project scope resolves settings inside project dir.
	projList := DetectExternalHarnesses(HarnessDetectOptions{
		ProjectDir: proj,
		Project:    true,
		HomeDir:    home,
		LookPath:   lookPath,
	})
	for _, st := range projList {
		if st.ID == "claude" {
			want := filepath.Join(proj, ".claude", "settings.local.json")
			if st.SettingsPath != want || st.Scope != "project" {
				t.Fatalf("expected project claude path %q, got %+v", want, st)
			}
		}
	}
}

func TestUninstallClaudeMixedHookGroupPreservesUserCommandAndMatcher(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".claude", "settings.local.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	mixed := `{
  "hooks": {
    "PreToolUse": [
      {
        "matcher": "Bash",
        "timeout": 30,
        "hooks": [
          {"type": "command", "command": "dodo hook emit --agent claude"},
          {"type": "command", "command": "my-check"}
        ]
      }
    ],
    "Stop": [
      {
        "hooks": [
          {"type": "command", "command": "dodo hook emit --agent claude"}
        ]
      }
    ]
  }
}`
	if err := os.WriteFile(path, []byte(mixed), 0o600); err != nil {
		t.Fatal(err)
	}

	res, err := UninstallExternalHook("claude", path)
	if err != nil || res.Removed != 2 {
		t.Fatalf("UninstallExternalHook(claude) = %+v, err=%v", res, err)
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "dodo hook emit") {
		t.Fatalf("expected all dodo hook commands removed:\n%s", string(raw))
	}
	var parsed map[string]any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatal(err)
	}
	hooksObj, ok := parsed["hooks"].(map[string]any)
	if !ok {
		t.Fatalf("expected hooks object preserved for PreToolUse:\n%s", string(raw))
	}
	if _, hasStop := hooksObj["Stop"]; hasStop {
		t.Fatalf("expected emptied Stop group deleted:\n%s", string(raw))
	}
	preList, ok := hooksObj["PreToolUse"].([]any)
	if !ok || len(preList) != 1 {
		t.Fatalf("expected PreToolUse matcher group preserved:\n%s", string(raw))
	}
	grp := preList[0].(map[string]any)
	if grp["matcher"] != "Bash" || grp["timeout"] != float64(30) {
		t.Fatalf("expected matcher and custom fields preserved, got %+v", grp)
	}
	sub := grp["hooks"].([]any)
	if len(sub) != 1 || sub[0].(map[string]any)["command"] != "my-check" {
		t.Fatalf("expected sibling user command my-check preserved, got %+v", sub)
	}
}

func TestExternalHookFilePermissionsPreservedAndDefault0600(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX file mode bits are not enforced on Windows")
	}
	dir := t.TempDir()

	// 1. Newly created settings file defaults to 0600.
	newPath := filepath.Join(dir, "new-claude.json")
	if _, err := InstallExternalHook("claude", newPath, "dodo", false); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(newPath)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("expected newly created hook settings mode 0600, got %04o", perm)
	}

	// 2. Existing 0600 file retains 0600 across install AND uninstall.
	strictPath := filepath.Join(dir, "strict-claude.json")
	if err := os.WriteFile(strictPath, []byte(`{"theme":"dark"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := InstallExternalHook("claude", strictPath, "dodo", false); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(strictPath); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 preserved after install, err=%v mode=%04o", err, info.Mode().Perm())
	}
	if _, err := UninstallExternalHook("claude", strictPath); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(strictPath); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 preserved after uninstall, err=%v mode=%04o", err, info.Mode().Perm())
	}

	// 3. Existing 0640 file retains 0640 across install AND uninstall (including Codex TOML).
	codexPath := filepath.Join(dir, "codex.toml")
	if err := os.WriteFile(codexPath, []byte("model = \"gpt-5\"\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(codexPath, 0o640); err != nil {
		t.Fatal(err)
	}
	if _, err := InstallExternalHook("codex", codexPath, "dodo", false); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(codexPath); err != nil || info.Mode().Perm() != 0o640 {
		t.Fatalf("expected 0640 preserved after codex install, err=%v mode=%04o", err, info.Mode().Perm())
	}
	if _, err := UninstallExternalHook("codex", codexPath); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(codexPath); err != nil || info.Mode().Perm() != 0o640 {
		t.Fatalf("expected 0640 preserved after codex uninstall, err=%v mode=%04o", err, info.Mode().Perm())
	}
}

func TestCodexHookCommentsAndPrefixKeysAndJSONValidation(t *testing.T) {
	dir := t.TempDir()

	// 1. Plain string key mentioning dodo hook command must NOT be detected or deleted.
	descPath := filepath.Join(dir, "desc-codex.toml")
	descOrig := "description = \"dodo hook emit --agent codex\"\n"
	if err := os.WriteFile(descPath, []byte(descOrig), 0o600); err != nil {
		t.Fatal(err)
	}
	if IsExternalHookInstalled("codex", descPath) {
		t.Fatal("unrelated description string must not be treated as installed")
	}
	if uRes, err := UninstallExternalHook("codex", descPath); err != nil || uRes.Removed != 0 {
		t.Fatalf("uninstall must not touch unrelated description key: res=%+v err=%v", uRes, err)
	}
	if got, _ := os.ReadFile(descPath); string(got) != descOrig {
		t.Fatalf("file was modified on no-op uninstall: %q", string(got))
	}
	if res, err := InstallExternalHook("codex", descPath, "dodo", false); err != nil || res.Added != 1 || res.AlreadyInstalled {
		t.Fatalf("install on file with description string failed: res=%+v err=%v", res, err)
	}
	if uRes, err := UninstallExternalHook("codex", descPath); err != nil || uRes.Removed != 1 {
		t.Fatalf("uninstall real notify failed: res=%+v err=%v", uRes, err)
	}
	if got, _ := os.ReadFile(descPath); string(got) != descOrig {
		t.Fatalf("expected description preserved after install+uninstall:\ngot:\n%q\nwant:\n%q", string(got), descOrig)
	}

	// 2. Comments, prefix keys (notify_sound), and notify inside [tables] must be ignored.
	codexPath := filepath.Join(dir, "codex.toml")
	orig := strings.Join([]string{
		`# notify = ["dodo", "hook", "emit", "--agent", "codex"]`,
		`description = "dodo hook emit --agent codex"`,
		`notify_sound = true`,
		`model = "gpt-5"`,
		``,
		`[profiles.work]`,
		`notify = ["dodo", "hook", "emit", "--agent", "codex"]`,
		``,
		`[notifications]`,
		`notify = ["custom-notifier"]`,
		``,
	}, "\n")
	if err := os.WriteFile(codexPath, []byte(orig), 0o600); err != nil {
		t.Fatal(err)
	}

	if IsExternalHookInstalled("codex", codexPath) {
		t.Fatal("comment/string/table-scoped notify must not be treated as top-level installed")
	}
	res, err := InstallExternalHook("codex", codexPath, "dodo", false)
	if err != nil {
		t.Fatalf("install codex with comment/table-scoped notify failed: %v", err)
	}
	if res.Added != 1 || res.AlreadyInstalled {
		t.Fatalf("expected Added=1 AlreadyInstalled=false, got %+v", res)
	}
	if !IsExternalHookInstalled("codex", codexPath) {
		t.Fatal("expected codex hook detected after top-level install")
	}
	uRes, err := UninstallExternalHook("codex", codexPath)
	if err != nil {
		t.Fatal(err)
	}
	if uRes.Removed != 1 {
		t.Fatalf("expected strictly 1 top-level notify removed, got %+v", uRes)
	}
	after, _ := os.ReadFile(codexPath)
	if string(after) != orig {
		t.Fatalf("expected exact round-trip preserving comments, description, notify_sound, and table-scoped notify:\ngot:\n%q\nwant:\n%q", string(after), orig)
	}

	// 3. Top-level custom notify mentioning "codex" as an argument to another tool must NOT be treated as Dodo hook.
	customPath := filepath.Join(dir, "custom-codex.toml")
	customOrig := "notify = [\"my-notifier\", \"--note\", \"dodo hook emit --agent codex\"]\n"
	if err := os.WriteFile(customPath, []byte(customOrig), 0o600); err != nil {
		t.Fatal(err)
	}
	if IsExternalHookInstalled("codex", customPath) {
		t.Fatal("custom top-level notify mentioning dodo string in an arg must not match Dodo hook")
	}
	if _, err := InstallExternalHook("codex", customPath, "dodo", false); err == nil {
		t.Fatal("expected install to refuse overwriting custom top-level notify")
	}
	if uRes, err := UninstallExternalHook("codex", customPath); err != nil || uRes.Removed != 0 {
		t.Fatalf("uninstall must not remove custom top-level notify: res=%+v err=%v", uRes, err)
	}

	// 4. Multi-line top-level Dodo notify array is recognized and removed cleanly.
	multiPath := filepath.Join(dir, "multi-codex.toml")
	multiContent := "notify = [\n  \"dodo\",\n  \"hook\",\n  \"emit\",\n  \"--agent\",\n  \"codex\",\n]\n\nmodel = \"gpt-5\"\n"
	if err := os.WriteFile(multiPath, []byte(multiContent), 0o600); err != nil {
		t.Fatal(err)
	}
	if !IsExternalHookInstalled("codex", multiPath) {
		t.Fatal("expected multi-line top-level Dodo notify to be detected")
	}
	if uRes, err := UninstallExternalHook("codex", multiPath); err != nil || uRes.Removed != 1 {
		t.Fatalf("expected multi-line notify removed: res=%+v err=%v", uRes, err)
	}
	if got, _ := os.ReadFile(multiPath); string(got) != "model = \"gpt-5\"\n" {
		t.Fatalf("unexpected content after multi-line notify removal: %q", string(got))
	}

	// 5. Verify agent boundary matching does not confuse binary path containing another agent name.
	if isDodoHookCmd("/Users/claude/bin/dodo hook emit --agent gemini", "claude") {
		t.Fatal("binary path containing 'claude' must not match --agent gemini")
	}
	if !isDodoHookCmd("/Users/claude/bin/dodo hook emit --agent gemini --event Stop", "gemini") {
		t.Fatal("expected --agent gemini to match")
	}

	// 6. Verify malformed non-object "hooks" value returns an error instead of clobbering user config.
	badPath := filepath.Join(dir, "bad-claude.json")
	if err := os.WriteFile(badPath, []byte(`{"hooks":"not-an-object"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := InstallExternalHook("claude", badPath, "dodo", false); err == nil {
		t.Fatal("expected error when existing hooks field is not a JSON object")
	}
}

func TestCodexHookMultilineStringExamplePreservedByteForByte(t *testing.T) {
	dir := t.TempDir()

	// 1. Exact review reproduction: notify example inside """...""" and '''...''' multiline strings.
	cfgPath := filepath.Join(dir, "codex-multiline.toml")
	orig := strings.Join([]string{
		`developer_instructions = """`,
		`notify = ["dodo", "hook", "emit", "--agent", "codex"]`,
		`escaped \"\"\" still inside:`,
		`notify = ["dodo", "hook", "emit", "--agent", "codex"]`,
		`"""`,
		``,
		`literal_example = '''`,
		`[profiles.fake]`,
		`notify = ["dodo", "hook", "emit", "--agent", "codex"]`,
		`'''`,
		``,
	}, "\n")
	if err := os.WriteFile(cfgPath, []byte(orig), 0o600); err != nil {
		t.Fatal(err)
	}

	if IsExternalHookInstalled("codex", cfgPath) {
		t.Fatal("notify example inside TOML multiline string must not be treated as installed")
	}
	uRes, err := UninstallExternalHook("codex", cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if uRes.Removed != 0 {
		t.Fatalf("expected 0 hooks removed for multiline-string example, got %+v", uRes)
	}
	got, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != orig {
		t.Fatalf("file must remain byte-for-byte identical after uninstall:\ngot:\n%q\nwant:\n%q", string(got), orig)
	}

	// 2. Installing adds real top-level notify, and uninstalling removes only it while preserving multiline strings.
	inRes, err := InstallExternalHook("codex", cfgPath, "dodo", false)
	if err != nil || inRes.Added != 1 {
		t.Fatalf("expected real install to add 1 hook, res=%+v err=%v", inRes, err)
	}
	if !IsExternalHookInstalled("codex", cfgPath) {
		t.Fatal("expected codex hook detected after install")
	}
	uRes, err = UninstallExternalHook("codex", cfgPath)
	if err != nil || uRes.Removed != 1 {
		t.Fatalf("expected uninstall to remove 1 real hook, res=%+v err=%v", uRes, err)
	}
	got, _ = os.ReadFile(cfgPath)
	if string(got) != orig {
		t.Fatalf("expected byte-for-byte round-trip preserving multiline strings:\ngot:\n%q\nwant:\n%q", string(got), orig)
	}

	// 3. A fake [table] header inside a multiline string must NOT stop detection of a real top-level notify below it.
	belowPath := filepath.Join(dir, "codex-below.toml")
	belowContent := "note = '''\n[not_a_real_table]\n'''\nnotify = [\"dodo\", \"hook\", \"emit\", \"--agent\", \"codex\"]\n"
	if err := os.WriteFile(belowPath, []byte(belowContent), 0o600); err != nil {
		t.Fatal(err)
	}
	if !IsExternalHookInstalled("codex", belowPath) {
		t.Fatal("expected top-level notify after multiline string containing [not_a_real_table] to be detected")
	}
	if uRes, err := UninstallExternalHook("codex", belowPath); err != nil || uRes.Removed != 1 {
		t.Fatalf("expected top-level notify removed, res=%+v err=%v", uRes, err)
	}
	if got, _ := os.ReadFile(belowPath); string(got) != "note = '''\n[not_a_real_table]\n'''\n" {
		t.Fatalf("unexpected content after removing notify below multiline string: %q", string(got))
	}
}

func TestCodexHookQuotedAndConflictingTopLevelNotifyKeys(t *testing.T) {
	dir := t.TempDir()

	// 1. Custom top-level notify under bare, double-quoted, single-quoted, unicode-escaped,
	// dotted, and [notify] table forms must all block install and leave files byte-for-byte unchanged.
	conflictCases := []struct {
		name    string
		content string
	}{
		{name: "bare", content: "notify = [\"my-notifier\"]\n"},
		{name: "double_quoted", content: "\"notify\" = [\"my-notifier\"]\n"},
		{name: "single_quoted", content: "'notify' = [\"my-notifier\"]\n"},
		{name: "unicode_escaped", content: "\"\\u006eotify\" = [\"my-notifier\"]\n"},
		{name: "dotted", content: "notify.enabled = true\n"},
		{name: "table_header", content: "[profiles.work]\nmodel = \"gpt-5\"\n\n[notify]\nenabled = true\n"},
		{name: "quoted_table_header", content: "[\"notify\"]\nenabled = true\n"},
	}
	for _, tc := range conflictCases {
		t.Run("conflict_"+tc.name, func(t *testing.T) {
			p := filepath.Join(dir, "conflict-"+tc.name+".toml")
			if err := os.WriteFile(p, []byte(tc.content), 0o600); err != nil {
				t.Fatal(err)
			}
			if IsExternalHookInstalled("codex", p) {
				t.Fatalf("%s: custom/conflicting notify must not report installed", tc.name)
			}
			if _, err := InstallExternalHook("codex", p, "dodo", false); err == nil {
				t.Fatalf("%s: expected install to refuse duplicate/conflicting notify key", tc.name)
			}
			got, err := os.ReadFile(p)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tc.content {
				t.Fatalf("%s: file was modified despite refused install:\ngot:\n%q\nwant:\n%q", tc.name, string(got), tc.content)
			}
			if uRes, err := UninstallExternalHook("codex", p); err != nil || uRes.Removed != 0 {
				t.Fatalf("%s: uninstall must not touch custom/conflicting notify: res=%+v err=%v", tc.name, uRes, err)
			}
		})
	}

	// 2. Quoted top-level Dodo notify keys ("notify" and 'notify') are detected as installed and cleanly uninstalled.
	dodoQuotedCases := []struct {
		name    string
		content string
	}{
		{name: "double_quoted_dodo", content: "\"notify\" = [\"dodo\", \"hook\", \"emit\", \"--agent\", \"codex\"]\n\nmodel = \"gpt-5\"\n"},
		{name: "single_quoted_dodo", content: "'notify' = [\"dodo\", \"hook\", \"emit\", \"--agent\", \"codex\"]\n\nmodel = \"gpt-5\"\n"},
	}
	for _, tc := range dodoQuotedCases {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(dir, tc.name+".toml")
			if err := os.WriteFile(p, []byte(tc.content), 0o600); err != nil {
				t.Fatal(err)
			}
			if !IsExternalHookInstalled("codex", p) {
				t.Fatalf("%s: expected quoted Dodo notify detected as installed", tc.name)
			}
			if res, err := InstallExternalHook("codex", p, "dodo", false); err != nil || !res.AlreadyInstalled || res.Added != 0 {
				t.Fatalf("%s: expected AlreadyInstalled=true, got res=%+v err=%v", tc.name, res, err)
			}
			if uRes, err := UninstallExternalHook("codex", p); err != nil || uRes.Removed != 1 {
				t.Fatalf("%s: expected uninstall to remove 1 quoted Dodo notify, got res=%+v err=%v", tc.name, uRes, err)
			}
			if got, _ := os.ReadFile(p); string(got) != "model = \"gpt-5\"\n" {
				t.Fatalf("%s: unexpected remaining content: %q", tc.name, string(got))
			}
		})
	}
}

func TestUninstallPreservesCombinedCommandsAndRemovesStandalone(t *testing.T) {
	dir := t.TempDir()

	// 1. Codex combined `sh -c` notify must be preserved byte-for-byte and prompt manual removal.
	combinedCodex := filepath.Join(dir, "codex-combined.toml")
	combinedContent := "notify = [\"sh\", \"-c\", \"my-notifier && dodo hook emit --agent codex\"]\n"
	if err := os.WriteFile(combinedCodex, []byte(combinedContent), 0o600); err != nil {
		t.Fatal(err)
	}
	if !IsExternalHookInstalled("codex", combinedCodex) {
		t.Fatal("expected combined codex notify to report hooked")
	}
	if inRes, err := InstallExternalHook("codex", combinedCodex, "dodo", false); err != nil || !inRes.AlreadyInstalled {
		t.Fatalf("expected install on combined codex notify to be no-op AlreadyInstalled, got res=%+v err=%v", inRes, err)
	}
	uRes, err := UninstallExternalHook("codex", combinedCodex)
	if err == nil || uRes.Removed != 0 || !strings.Contains(strings.ToLower(err.Error()), "manually") {
		t.Fatalf("expected combined codex uninstall to refuse with manual removal hint, got res=%+v err=%v", uRes, err)
	}
	if got, _ := os.ReadFile(combinedCodex); string(got) != combinedContent {
		t.Fatalf("combined codex config must remain byte-for-byte identical:\ngot:\n%q\nwant:\n%q", string(got), combinedContent)
	}

	// 2. Standalone installer-generated Codex notify is still uninstalled cleanly.
	standaloneCodex := filepath.Join(dir, "codex-standalone.toml")
	if _, err := InstallExternalHook("codex", standaloneCodex, "dodo", false); err != nil {
		t.Fatal(err)
	}
	if uRes, err := UninstallExternalHook("codex", standaloneCodex); err != nil || uRes.Removed != 1 {
		t.Fatalf("expected standalone codex uninstall Removed=1, got res=%+v err=%v", uRes, err)
	}
	if IsExternalHookInstalled("codex", standaloneCodex) {
		t.Fatal("expected standalone codex hook removed")
	}

	// 3. Claude combined shell hook command is also preserved untouched on uninstall.
	combinedClaude := filepath.Join(dir, "claude-combined.json")
	claudeContent := "{\n  \"hooks\": {\n    \"Stop\": [\n      {\n        \"hooks\": [\n          {\n            \"type\": \"command\",\n            \"command\": \"my-notifier && dodo hook emit --agent claude\"\n          }\n        ]\n      }\n    ]\n  }\n}\n"
	if err := os.WriteFile(combinedClaude, []byte(claudeContent), 0o600); err != nil {
		t.Fatal(err)
	}
	if uRes, err := UninstallExternalHook("claude", combinedClaude); err == nil || uRes.Removed != 0 {
		t.Fatalf("expected combined claude hook uninstall to prompt manual removal, got res=%+v err=%v", uRes, err)
	}
	if got, _ := os.ReadFile(combinedClaude); string(got) != claudeContent {
		t.Fatalf("combined claude settings must remain byte-for-byte identical:\ngot:\n%q\nwant:\n%q", string(got), claudeContent)
	}
}

func TestClaudeHookOmitsInvalidStarMatcherAndRepairsLegacyConfig(t *testing.T) {
	dir := t.TempDir()
	fakeDodo := filepath.Join(dir, "my tools", "dodo")
	if err := os.MkdirAll(filepath.Dir(fakeDodo), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fakeDodo, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	// 1. Fresh Claude install omits matcher "*" (Claude treats matcher as JS regex) while Gemini retains matcher "*".
	claudePath := filepath.Join(dir, ".claude", "settings.json")
	res, err := InstallExternalHook("claude", claudePath, fakeDodo, false)
	if err != nil {
		t.Fatalf("InstallExternalHook(claude) failed: %v", err)
	}
	if res.Added != len(claudeHookEvents) || res.Updated != 0 {
		t.Fatalf("unexpected claude install result: %+v", res)
	}
	raw, err := os.ReadFile(claudePath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), `"matcher": "*"`) {
		t.Fatalf("claude settings must not contain invalid matcher \"*\":\n%s", string(raw))
	}
	wantCmd := DodoHookCommand(fakeDodo, "claude")
	insp := inspectExternalHookWithLookPath("claude", claudePath, func(string) (string, error) {
		return "", exec.ErrNotFound
	})
	if !insp.Installed || insp.NeedsRepair || len(insp.Issues) != 0 || len(insp.Commands) != 1 || insp.Commands[0] != wantCmd {
		t.Fatalf("expected healthy claude hook inspection with command %q, got %+v", wantCmd, insp)
	}

	geminiPath := filepath.Join(dir, ".gemini", "settings.json")
	if _, err := InstallExternalHook("gemini", geminiPath, fakeDodo, false); err != nil {
		t.Fatalf("InstallExternalHook(gemini) failed: %v", err)
	}
	gemRaw, _ := os.ReadFile(geminiPath)
	if !strings.Contains(string(gemRaw), `"matcher": "*"`) {
		t.Fatalf("expected gemini BeforeTool/AfterTool to keep matcher \"*\":\n%s", string(gemRaw))
	}

	// 2. Legacy broken Claude config with matcher "*" and bare "dodo" + partial events is flagged by Inspect
	// and repaired in-place by InstallExternalHook while preserving custom user hooks.
	legacyPath := filepath.Join(dir, "legacy-claude.json")
	legacyJSON := `{
  "theme": "dark",
  "hooks": {
    "PreToolUse": [
      {
        "matcher": "Bash",
        "hooks": [{"type": "command", "command": "my-custom-guard"}]
      },
      {
        "matcher": "*",
        "hooks": [{"type": "command", "command": "dodo hook emit --agent claude"}]
      }
    ],
    "Stop": [
      {
        "hooks": [{"type": "command", "command": "dodo hook emit --agent claude"}]
      }
    ]
  }
}`
	if err := os.WriteFile(legacyPath, []byte(legacyJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	legacyInsp := inspectExternalHookWithLookPath("claude", legacyPath, func(string) (string, error) {
		return "", exec.ErrNotFound
	})
	if !legacyInsp.Installed || !legacyInsp.NeedsRepair || len(legacyInsp.MissingEvents) == 0 {
		t.Fatalf("expected legacy config flagged for repair, got %+v", legacyInsp)
	}
	joinedIssues := strings.Join(legacyInsp.Issues, "\n")
	if !strings.Contains(joinedIssues, `matcher "*"`) || !strings.Contains(joinedIssues, `not found in PATH`) {
		t.Fatalf("expected matcher and binary issues reported, got %+v", legacyInsp.Issues)
	}

	repairRes, err := InstallExternalHook("claude", legacyPath, fakeDodo, false)
	if err != nil {
		t.Fatalf("repair install failed: %v", err)
	}
	if repairRes.AlreadyInstalled || repairRes.Updated != 2 || repairRes.Added != len(claudeHookEvents)-2 {
		t.Fatalf("expected 2 updated + %d added, got %+v", len(claudeHookEvents)-2, repairRes)
	}
	repairedRaw, _ := os.ReadFile(legacyPath)
	if strings.Contains(string(repairedRaw), `"matcher": "*"`) {
		t.Fatalf("expected legacy matcher \"*\" removed:\n%s", string(repairedRaw))
	}
	if !strings.Contains(string(repairedRaw), "my-custom-guard") || !strings.Contains(string(repairedRaw), `"theme": "dark"`) {
		t.Fatalf("expected user custom hook and settings preserved:\n%s", string(repairedRaw))
	}
	afterInsp := inspectExternalHookWithLookPath("claude", legacyPath, func(string) (string, error) {
		return "", exec.ErrNotFound
	})
	if !afterInsp.Installed || afterInsp.NeedsRepair || len(afterInsp.Issues) != 0 {
		t.Fatalf("expected repaired claude config healthy, got %+v", afterInsp)
	}

	// Re-installing again is now a clean no-op.
	noopRes, err := InstallExternalHook("claude", legacyPath, fakeDodo, false)
	if err != nil || !noopRes.AlreadyInstalled || noopRes.Added != 0 || noopRes.Updated != 0 {
		t.Fatalf("expected idempotent no-op after repair, got %+v err=%v", noopRes, err)
	}
}

func TestPlanUninstallExternalHookMatchesActualRemovalWithoutModifyingDisk(t *testing.T) {
	dir := t.TempDir()
	claudePath := filepath.Join(dir, "settings.json")
	seed := `{"theme":"dark","hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"my-check"}]}]}}`
	if err := os.WriteFile(claudePath, []byte(seed), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := InstallExternalHook("claude", claudePath, "/usr/local/bin/dodo", false); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(claudePath)

	plan, err := PlanUninstallExternalHook("claude", claudePath)
	if err != nil {
		t.Fatalf("PlanUninstallExternalHook failed: %v", err)
	}
	if !plan.DryRun || plan.Removed != len(claudeHookEvents) || len(plan.RemovedEvents) != len(claudeHookEvents) || !plan.PreservedUser {
		t.Fatalf("unexpected uninstall plan: %+v", plan)
	}
	if got, _ := os.ReadFile(claudePath); string(got) != string(before) {
		t.Fatal("PlanUninstallExternalHook must not modify file on disk")
	}

	actual, err := UninstallExternalHook("claude", claudePath)
	if err != nil {
		t.Fatalf("UninstallExternalHook failed: %v", err)
	}
	if actual.DryRun || actual.Removed != plan.Removed || len(actual.RemovedEvents) != len(plan.RemovedEvents) || !actual.PreservedUser {
		t.Fatalf("actual uninstall mismatch: actual=%+v plan=%+v", actual, plan)
	}
	for i := range plan.RemovedEvents {
		if actual.RemovedEvents[i] != plan.RemovedEvents[i] {
			t.Fatalf("removed events order mismatch at %d: %q vs %q", i, actual.RemovedEvents[i], plan.RemovedEvents[i])
		}
	}
}

func TestResolveDodoBinaryAndExtractShellCommandBinary(t *testing.T) {
	dir := t.TempDir()
	realBin := filepath.Join(dir, "dodo")
	if err := os.WriteFile(realBin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	// 1. Prefers real os.Executable() over PATH.
	wantRealBin := realBin
	if evaled, err := filepath.EvalSymlinks(realBin); err == nil {
		wantRealBin = evaled
	}
	bin, ok := resolveDodoBinaryWith("", func() (string, error) { return realBin, nil }, func(string) (string, error) { return "/usr/bin/dodo", nil })
	if !ok || bin != wantRealBin {
		t.Fatalf("expected real executable %q, got %q ok=%v", wantRealBin, bin, ok)
	}

	// 2. Ignores transient go-build / *.test binary and falls back to PATH.
	bin, ok = resolveDodoBinaryWith("", func() (string, error) { return "/var/folders/xx/go-build123/b001/config.test", nil }, func(string) (string, error) { return "/opt/homebrew/bin/dodo", nil })
	if !ok || bin != "/opt/homebrew/bin/dodo" {
		t.Fatalf("expected PATH fallback, got %q ok=%v", bin, ok)
	}

	// 3. Falls back to unresolved "dodo" when neither executable nor PATH is available.
	bin, ok = resolveDodoBinaryWith("", func() (string, error) { return "/tmp/go-build999/exe/dodo", nil }, func(string) (string, error) { return "", exec.ErrNotFound })
	if ok || bin != "dodo" {
		t.Fatalf("expected unresolved bare dodo fallback, got %q ok=%v", bin, ok)
	}

	// 4. Quoted paths with spaces round-trip through DodoHookCommand, ExtractShellCommandBinary, and isStandaloneDodoHookCmd.
	spaced := "/Applications/My Tools/dodo"
	cmd := DodoHookCommand(spaced, "claude")
	if got := ExtractShellCommandBinary(cmd); got != spaced {
		t.Fatalf("ExtractShellCommandBinary(%q) = %q, want %q", cmd, got, spaced)
	}
	if !isStandaloneDodoHookCmd(cmd, "claude") {
		t.Fatalf("expected quoted spaced command %q recognized as standalone", cmd)
	}
}

func TestInstallInspectRepairUninstallPiOpenCodeAndAGY(t *testing.T) {
	dir := t.TempDir()
	fakeDodo := filepath.Join(dir, "dodo")
	if err := os.WriteFile(fakeDodo, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	fakeDodo2 := filepath.Join(dir, "dodo-v2")
	if err := os.WriteFile(fakeDodo2, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	// 1. AGY hooks.json merges "dodo" block while preserving existing named user hooks.
	agyPath := filepath.Join(dir, ".agents", "hooks.json")
	if err := os.MkdirAll(filepath.Dir(agyPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(agyPath, []byte(`{"lint-check":{"PostToolUse":[{"matcher":"run_command","hooks":[{"type":"command","command":"./lint.sh"}]}]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	agyRes, err := InstallExternalHook("agy", agyPath, fakeDodo, false)
	if err != nil || agyRes.Added != len(agyHookEvents) {
		t.Fatalf("InstallExternalHook(agy) = %+v, err=%v", agyRes, err)
	}
	agyInsp := InspectExternalHook("agy", agyPath)
	if !agyInsp.Installed || agyInsp.NeedsRepair || len(agyInsp.Events) != len(agyHookEvents) {
		t.Fatalf("expected healthy agy inspection, got %+v", agyInsp)
	}
	// Upgrade binary path in-place.
	agyUp, err := InstallExternalHook("agy", agyPath, fakeDodo2, false)
	if err != nil || agyUp.Updated != len(agyHookEvents) || agyUp.AlreadyInstalled {
		t.Fatalf("expected agy binary upgrade, got %+v err=%v", agyUp, err)
	}
	// Plan + uninstall preserves lint-check.
	agyPlan, err := PlanUninstallExternalHook("agy", agyPath)
	if err != nil || !agyPlan.DryRun || agyPlan.Removed != len(agyHookEvents) || !agyPlan.PreservedUser {
		t.Fatalf("unexpected agy uninstall plan: %+v err=%v", agyPlan, err)
	}
	agyUn, err := UninstallExternalHook("agy", agyPath)
	if err != nil || agyUn.Removed != len(agyHookEvents) || !agyUn.PreservedUser {
		t.Fatalf("unexpected agy uninstall: %+v err=%v", agyUn, err)
	}
	agyRaw, _ := os.ReadFile(agyPath)
	if strings.Contains(string(agyRaw), "dodo hook emit") || !strings.Contains(string(agyRaw), "lint-check") {
		t.Fatalf("expected agy uninstall to preserve lint-check and remove dodo:\n%s", string(agyRaw))
	}

	// 2. Pi & OpenCode managed JS extension/plugin lifecycle + non-Dodo file safety.
	for _, tc := range []struct {
		agent  string
		path   string
		events int
	}{
		{"pi", filepath.Join(dir, ".pi", "extensions", "dodo-hook.js"), len(piHookEvents)},
		{"opencode", filepath.Join(dir, ".opencode", "plugins", "dodo-hook.js"), len(opencodeHookEvents)},
	} {
		t.Run(tc.agent, func(t *testing.T) {
			res, err := InstallExternalHook(tc.agent, tc.path, fakeDodo, false)
			if err != nil || res.Added != tc.events {
				t.Fatalf("InstallExternalHook(%s) = %+v, err=%v", tc.agent, res, err)
			}
			if !IsExternalHookInstalled(tc.agent, tc.path) {
				t.Fatalf("expected %s hook installed", tc.agent)
			}
			insp := InspectExternalHook(tc.agent, tc.path)
			if !insp.Installed || insp.NeedsRepair || len(insp.Events) != tc.events {
				t.Fatalf("expected healthy %s inspection, got %+v", tc.agent, insp)
			}
			// Idempotent re-install.
			noop, err := InstallExternalHook(tc.agent, tc.path, fakeDodo, false)
			if err != nil || !noop.AlreadyInstalled {
				t.Fatalf("expected idempotent %s install, got %+v err=%v", tc.agent, noop, err)
			}
			// Binary upgrade.
			up, err := InstallExternalHook(tc.agent, tc.path, fakeDodo2, false)
			if err != nil || up.Updated != tc.events {
				t.Fatalf("expected %s upgrade, got %+v err=%v", tc.agent, up, err)
			}
			// Plan does not delete file; uninstall removes it cleanly.
			plan, err := PlanUninstallExternalHook(tc.agent, tc.path)
			if err != nil || !plan.DryRun || plan.Removed != tc.events {
				t.Fatalf("unexpected %s plan: %+v err=%v", tc.agent, plan, err)
			}
			if _, err := os.Stat(tc.path); err != nil {
				t.Fatalf("plan must not remove %s file", tc.agent)
			}
			un, err := UninstallExternalHook(tc.agent, tc.path)
			if err != nil || un.Removed != tc.events {
				t.Fatalf("unexpected %s uninstall: %+v err=%v", tc.agent, un, err)
			}
			if _, err := os.Stat(tc.path); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("expected %s managed file removed, stat err=%v", tc.agent, err)
			}

			// Safety: refuse to overwrite or delete a user-authored file without Dodo marker.
			if err := os.MkdirAll(filepath.Dir(tc.path), 0o755); err != nil {
				t.Fatal(err)
			}
			userCode := "// custom user extension\nexport default function() {}\n"
			if err := os.WriteFile(tc.path, []byte(userCode), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := InstallExternalHook(tc.agent, tc.path, fakeDodo, false); err == nil {
				t.Fatalf("expected %s install to refuse overwriting non-Dodo file", tc.agent)
			}
			if _, err := UninstallExternalHook(tc.agent, tc.path); err == nil {
				t.Fatalf("expected %s uninstall to refuse deleting non-Dodo file", tc.agent)
			}
			if got, _ := os.ReadFile(tc.path); string(got) != userCode {
				t.Fatalf("non-Dodo %s file was modified!", tc.agent)
			}
		})
	}
}

func TestCodexHooksJSONInstallInspectAndUninstall(t *testing.T) {
	dir := t.TempDir()
	fakeDodo := filepath.Join(dir, "dodo")
	if err := os.WriteFile(fakeDodo, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	// Default Codex settings path is now hooks.json in both user and project scopes.
	projPath, err := ExternalHookSettingsPath("codex", true, dir, dir)
	if err != nil || projPath != filepath.Join(dir, ".codex", "hooks.json") {
		t.Fatalf("unexpected codex project path: %q err=%v", projPath, err)
	}
	userPath, err := ExternalHookSettingsPath("codex", false, dir, dir)
	if err != nil || userPath != filepath.Join(dir, ".codex", "hooks.json") {
		t.Fatalf("unexpected codex user path: %q err=%v", userPath, err)
	}

	// Seed existing user hook in hooks.json and install Dodo hooks.
	if err := os.MkdirAll(filepath.Dir(projPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(projPath, []byte(`{"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"my-codex-guard"}]}]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	res, err := InstallExternalHook("codex", projPath, fakeDodo, false)
	if err != nil || res.Added != len(codexHookEvents) {
		t.Fatalf("InstallExternalHook(codex hooks.json) = %+v, err=%v", res, err)
	}
	raw, _ := os.ReadFile(projPath)
	if !strings.Contains(string(raw), `"matcher": ".*"`) || !strings.Contains(string(raw), "my-codex-guard") {
		t.Fatalf("unexpected codex hooks.json:\n%s", string(raw))
	}
	insp := InspectExternalHook("codex", projPath)
	if !insp.Installed || insp.NeedsRepair || len(insp.Events) != len(codexHookEvents) {
		t.Fatalf("expected healthy codex hooks.json inspection, got %+v", insp)
	}
	plan, err := PlanUninstallExternalHook("codex", projPath)
	if err != nil || !plan.DryRun || plan.Removed != len(codexHookEvents) || !plan.PreservedUser {
		t.Fatalf("unexpected codex hooks.json uninstall plan: %+v err=%v", plan, err)
	}
	un, err := UninstallExternalHook("codex", projPath)
	if err != nil || un.Removed != len(codexHookEvents) || !un.PreservedUser {
		t.Fatalf("unexpected codex hooks.json uninstall: %+v err=%v", un, err)
	}
	after, _ := os.ReadFile(projPath)
	if strings.Contains(string(after), "dodo hook emit") || !strings.Contains(string(after), "my-codex-guard") {
		t.Fatalf("expected codex hooks.json uninstall to keep my-codex-guard:\n%s", string(after))
	}
}
