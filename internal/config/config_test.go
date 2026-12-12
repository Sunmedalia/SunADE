package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadDefaultWhenMissing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	c, err := Load(path)
	if err != nil {
		t.Fatalf("Load missing file failed: %v", err)
	}
	if c.Theme.Name != "dodo" {
		t.Fatalf("expected default theme dodo, got %q", c.Theme.Name)
	}
	if c.TerminalScrollback != 10000 {
		t.Fatalf("expected default scrollback 10000, got %d", c.TerminalScrollback)
	}
	if !c.MouseCapture {
		t.Fatalf("expected MouseCapture default true")
	}
	if len(c.Agents) == 0 {
		t.Fatalf("expected default ACP agents populated")
	}
}

func TestLoadIgnoresLegacyIDEKeys(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	raw := `{
  "theme": { "name": "dodo-paper" },
  "tabSize": 2,
  "insertSpaces": false,
  "wordWrap": "on",
  "servers": { "go": { "command": "gopls" } },
  "ssh": { "binary": "ssh" },
  "formatters": { "ruff": { "command": "ruff" } },
  "ade": { "autoSwitchReview": "badge" },
  "terminalScrollback": 20000,
  "defaultAgent": "claude"
}`
	if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path)
	if err != nil {
		t.Fatalf("Load with legacy keys should succeed, got: %v", err)
	}
	if c.Theme.Name != "dodo-paper" {
		t.Fatalf("expected theme dodo-paper, got %q", c.Theme.Name)
	}
	if c.TerminalScrollback != 20000 {
		t.Fatalf("expected scrollback 20000, got %d", c.TerminalScrollback)
	}
	if c.DefaultAgent != "claude" {
		t.Fatalf("expected defaultAgent claude, got %q", c.DefaultAgent)
	}
}

func TestLoadRejectsInvalidScrollback(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	if err := os.WriteFile(path, []byte(`{"terminalScrollback": 10}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil {
		t.Fatal("expected error for invalid terminalScrollback")
	}
}

func TestDoctorOutput(t *testing.T) {
	out := Doctor(Default())
	if !strings.Contains(out, "dodo environment check") {
		t.Fatalf("unexpected doctor output: %s", out)
	}
	if !strings.Contains(out, "dodo (built-in agent):") || !strings.Contains(out, "External ACP Agents:") {
		t.Fatalf("missing expected doctor sections: %s", out)
	}
}
