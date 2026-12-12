package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"dodo/internal/config"
	"dodo/internal/core"
	"dodo/internal/daemon"
)

func TestHookCLIConfigAndInstallUninstallRoundTrip(t *testing.T) {
	tmp := t.TempDir()

	// 1. Config snippet output
	for _, ag := range []string{"claude", "gemini", "codex", "generic"} {
		var out bytes.Buffer
		code, err := runHookCLIWithEnv([]string{"config", ag}, muxCLIEnv{Stdout: &out, Stderr: &out})
		if err != nil || code != 0 {
			t.Fatalf("hook config %s failed: code=%d err=%v", ag, code, err)
		}
		if !strings.Contains(out.String(), "hook") {
			t.Fatalf("hook config %s output unexpected:\n%s", ag, out.String())
		}
	}

	// 2. Claude settings.json install (preserving existing user settings and hooks), idempotent, then uninstall.
	claudePath := filepath.Join(tmp, "claude-settings.json")
	seed := `{"theme":"dark","hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"my-custom-check"}]}]}}`
	if err := os.WriteFile(claudePath, []byte(seed), 0o644); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	code, err := runHookCLIWithEnv([]string{"install", "claude", "--config-file", claudePath}, muxCLIEnv{Stdout: &out, Stderr: &out})
	if err != nil || code != 0 {
		t.Fatalf("install claude failed: code=%d err=%v", code, err)
	}
	data, err := os.ReadFile(claudePath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "my-custom-check") || !strings.Contains(string(data), "dodo hook emit --agent claude") || !strings.Contains(string(data), `"theme": "dark"`) {
		t.Fatalf("expected merged claude settings preserving user config:\n%s", string(data))
	}

	// Re-installing is idempotent (0 newly added).
	out.Reset()
	code, err = runHookCLIWithEnv([]string{"install", "claude", "--config-file", claudePath}, muxCLIEnv{Stdout: &out, Stderr: &out})
	if err != nil || code != 0 || !strings.Contains(out.String(), "already installed") {
		t.Fatalf("expected idempotent re-install, code=%d err=%v out=%q", code, err, out.String())
	}

	// Uninstall removes only dodo hooks and keeps custom hooks & settings.
	out.Reset()
	code, err = runHookCLIWithEnv([]string{"uninstall", "claude", "--config-file", claudePath}, muxCLIEnv{Stdout: &out, Stderr: &out})
	if err != nil || code != 0 {
		t.Fatalf("uninstall claude failed: code=%d err=%v", code, err)
	}
	data, err = os.ReadFile(claudePath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "dodo hook emit") || !strings.Contains(string(data), "my-custom-check") || !strings.Contains(string(data), `"theme": "dark"`) {
		t.Fatalf("expected uninstall to remove only dodo hooks:\n%s", string(data))
	}

	// 3. Codex TOML install & uninstall.
	codexPath := filepath.Join(tmp, "codex.toml")
	if err := os.WriteFile(codexPath, []byte("model = \"gpt-5\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if code, err := runHookCLIWithEnv([]string{"install", "codex", "--config-file", codexPath}, muxCLIEnv{Stdout: &out, Stderr: &out}); err != nil || code != 0 {
		t.Fatalf("install codex failed: code=%d err=%v", code, err)
	}
	rawCodex, _ := os.ReadFile(codexPath)
	if !strings.Contains(string(rawCodex), `notify = ["dodo", "hook", "emit", "--agent", "codex"]`) || !strings.Contains(string(rawCodex), `model = "gpt-5"`) {
		t.Fatalf("unexpected codex config:\n%s", string(rawCodex))
	}
	if code, err := runHookCLIWithEnv([]string{"uninstall", "codex", "--config-file", codexPath}, muxCLIEnv{Stdout: &out, Stderr: &out}); err != nil || code != 0 {
		t.Fatalf("uninstall codex failed: code=%d err=%v", code, err)
	}
	rawCodex, _ = os.ReadFile(codexPath)
	if strings.Contains(string(rawCodex), "hook") || !strings.Contains(string(rawCodex), `model = "gpt-5"`) {
		t.Fatalf("expected codex notify removed while keeping model:\n%s", string(rawCodex))
	}
}

func TestHookCLIEmitSilentNoOpWithoutDaemon(t *testing.T) {
	var out bytes.Buffer
	code, err := runHookCLIWithEnv(
		[]string{"emit", "--agent", "claude", "--event", "Stop", "--socket", filepath.Join(t.TempDir(), "missing.sock")},
		muxCLIEnv{Stdout: &out, Stderr: &out, Stdin: strings.NewReader(`{"hook_event_name":"Stop"}`)},
	)
	if err != nil || code != 0 {
		t.Fatalf("expected silent no-op without daemon, got code=%d err=%v", code, err)
	}
}

func TestHookCLIEmitEndToEndWithDaemonAndDenyDecision(t *testing.T) {
	if !daemon.Supported() || runtime.GOOS == "windows" {
		t.Skip("unix daemon socket required")
	}
	root := t.TempDir()
	cfg := config.Default()
	claudeCfg := cfg.Agents["claude"]
	claudeCfg.Hooks = []config.AgentHookConfig{
		{
			Event:     "PreToolUse",
			MatchTool: "Command",
			Command:   "/bin/sh",
			Args:      []string{"-c", `echo '{"decision":"deny","reason":"no dangerous bash"}'`},
		},
	}
	cfg.Agents["claude"] = claudeCfg

	sockDir, err := os.MkdirTemp("/tmp", "dodo-hook-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
	sockPath := filepath.Join(sockDir, "dodo.sock")
	metaPath := filepath.Join(sockDir, "dodo.json")
	srv, err := daemon.NewServer("test-hook-daemon", sockPath, metaPath, filepath.Join(root, "config.json"), "0.2.0-test", root)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	mgr := core.NewWorkspaceManager(core.ManagerOptions{
		Root:        root,
		Config:      cfg,
		DaemonID:    "test-hook-daemon",
		DaemonSock:  sockPath,
		SkipTermPTY: true,
	})
	defer mgr.Close()
	termPane := mgr.FocusKind(core.PaneTerminal)
	srv.SetControlHandler(mgr.HandleControlRPC)
	srv.Start(0)

	// 1. Claude Code stdin JSON -> triggers configured PreToolUse deny hook -> exit 2 + Claude permissionDecision JSON.
	stdinJSON := `{"hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"command":"rm -rf /"},"cwd":` + mustJSONStr(root) + `}`
	var out bytes.Buffer
	code, err := runHookCLIWithEnv(
		[]string{"emit", "--strict", "--agent", "claude", "--socket", sockPath, "-t", "%" + itoa(termPane.ID)},
		muxCLIEnv{Stdout: &out, Stderr: &out, Stdin: strings.NewReader(stdinJSON)},
	)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if code != 2 {
		t.Fatalf("expected exit code 2 on PreToolUse deny, got %d (out=%s)", code, out.String())
	}
	if !strings.Contains(out.String(), `"permissionDecision":"deny"`) || !strings.Contains(out.String(), "no dangerous bash") {
		t.Fatalf("expected Claude native deny JSON on stdout, got:\n%s", out.String())
	}

	// 2. Codex positional JSON payload -> marks terminal pane completed.
	out.Reset()
	codexPayload := `{"type":"agent-turn-complete","last-assistant-message":"All tests pass","cwd":` + mustJSONStr(root) + `}`
	code, err = runHookCLIWithEnv(
		[]string{"emit", "--agent", "codex", "--socket", sockPath, "-t", "%" + itoa(termPane.ID), "--json", codexPayload},
		muxCLIEnv{Stdout: &out, Stderr: &out},
	)
	if err != nil || code != 0 {
		t.Fatalf("codex hook emit failed: code=%d err=%v out=%s", code, err, out.String())
	}
	if termPane.ExternalAgent == nil || termPane.ExternalAgent.Agent != "codex" || termPane.ExternalAgent.State != "completed" {
		t.Fatalf("expected terminal pane updated with codex completed state, got %+v", termPane.ExternalAgent)
	}
}

func mustJSONStr(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func itoa(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}
