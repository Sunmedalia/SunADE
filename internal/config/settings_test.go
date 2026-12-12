package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSaveSettingsPreservesUnknownKeys(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	if err := os.WriteFile(path, []byte("{\n  \"customKey\": 42,\n  \"theme\": {\"name\": \"dodo\"}\n}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := SaveTheme(path, "dodo-paper"); err != nil {
		t.Fatalf("SaveTheme failed: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"customKey": 42`) {
		t.Fatalf("SaveTheme dropped unknown key: %s", string(data))
	}
	c, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if c.Theme.Name != "dodo-paper" {
		t.Fatalf("expected dodo-paper, got %q", c.Theme.Name)
	}
}

func TestSaveBasicSettings(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")

	if err := SaveTerminalScrollback(path, 15000); err != nil {
		t.Fatal(err)
	}
	if err := SaveMouseCapture(path, false); err != nil {
		t.Fatal(err)
	}
	if err := SaveDefaultAgent(path, "codex"); err != nil {
		t.Fatal(err)
	}
	if err := SaveTrustedFolders(path, []string{"/tmp/demo"}); err != nil {
		t.Fatal(err)
	}
	if err := SaveActivityIcons(path, "ascii"); err != nil {
		t.Fatal(err)
	}

	c, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if c.TerminalScrollback != 15000 {
		t.Fatalf("scrollback = %d", c.TerminalScrollback)
	}
	if c.MouseCapture {
		t.Fatalf("mouseCapture should be false")
	}
	if c.DefaultAgent != "codex" {
		t.Fatalf("defaultAgent = %q", c.DefaultAgent)
	}
	if len(c.TrustedFolders) != 1 || c.TrustedFolders[0] != "/tmp/demo" {
		t.Fatalf("trustedFolders = %v", c.TrustedFolders)
	}
	if c.ActivityIcons != "ascii" {
		t.Fatalf("activityIcons = %q", c.ActivityIcons)
	}
}
