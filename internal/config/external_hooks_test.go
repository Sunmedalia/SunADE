package config

import (
	"os"
	"os/exec"
	"path/filepath"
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
	if !byID["opencode"].Detected || byID["opencode"].SupportsHook {
		t.Fatalf("expected opencode detected as non-hookable CLI harness: %+v", byID["opencode"])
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
