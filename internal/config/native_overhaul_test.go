package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUpdateNativeAgentConfigAndSaveThemePreservesOverrides(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	initial := `{
  "customKey": 42,
  "theme": {
    "name": "dodo",
    "background": "#101010",
    "accent": "#ff8800"
  }
}`
	if err := os.WriteFile(path, []byte(initial), 0600); err != nil {
		t.Fatal(err)
	}
	if err := SaveTheme(path, "dodo-paper"); err != nil {
		t.Fatalf("SaveTheme: %v", err)
	}
	if err := UpdateNativeAgentConfig(path, func(na *NativeAgentConfig) error {
		na.ReasoningEffort = "high"
		na.UI.ThinkingDisplay = ThinkingDisplayHidden
		return nil
	}); err != nil {
		t.Fatalf("UpdateNativeAgentConfig: %v", err)
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	if !strings.Contains(text, `"customKey": 42`) {
		t.Fatalf("expected unknown key preserved:\n%s", text)
	}
	if !strings.Contains(text, `"background": "#101010"`) || !strings.Contains(text, `"name": "dodo-paper"`) {
		t.Fatalf("expected SaveTheme to preserve custom color overrides:\n%s", text)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.NativeAgent.ReasoningEffort != "high" || cfg.NativeAgent.UI.EffectiveThinkingDisplay() != ThinkingDisplayHidden {
		t.Fatalf("unexpected reloaded nativeAgent: %+v", cfg.NativeAgent)
	}
}

func TestResolveDefaultModelWithoutDefaultProvider(t *testing.T) {
	na := NativeAgentConfig{
		DefaultModel: "custom-model-x",
		Providers:    DefaultNativeAgentProviders(),
	}
	pid, _, model := ResolveActiveNativeProvider(na, map[string]string{"openai": "sk-test"})
	if pid != "openai" || model != "custom-model-x" {
		t.Fatalf("expected openai / custom-model-x, got %s / %s", pid, model)
	}
}

func TestAllowInsecureHTTPForLANEndpoint(t *testing.T) {
	dir := t.TempDir()
	blockedPath := filepath.Join(dir, "blocked.json")
	_ = os.WriteFile(blockedPath, []byte(`{
  "nativeAgent": {
    "providers": {
      "lan": {
        "kind": "openai-chat",
        "baseURL": "http://192.168.1.50:11434/v1",
        "defaultModel": "qwen3:32b"
      }
    }
  }
}`), 0600)
	if _, err := Load(blockedPath); err == nil {
		t.Fatal("expected plain HTTP LAN endpoint without allowInsecureHTTP to be rejected")
	}

	allowedPath := filepath.Join(dir, "allowed.json")
	_ = os.WriteFile(allowedPath, []byte(`{
  "nativeAgent": {
    "providers": {
      "lan": {
        "kind": "openai-chat",
        "baseURL": "http://192.168.1.50:11434/v1",
        "allowInsecureHTTP": true,
        "defaultModel": "qwen3:32b"
      }
    }
  }
}`), 0600)
	cfg, err := Load(allowedPath)
	if err != nil {
		t.Fatalf("expected allowInsecureHTTP LAN endpoint to load, got %v", err)
	}
	if !cfg.NativeAgent.Providers["lan"].AllowInsecureHTTP {
		t.Fatal("expected AllowInsecureHTTP preserved")
	}
}

func TestDoctorShowsProvidersAndWarnings(t *testing.T) {
	cfg := Default()
	cfg.LoadWarnings = []string{"sample warning"}
	out := DoctorWithOptions(cfg, DoctorOptions{})
	if !strings.Contains(out, "Configured LLM Providers:") || !strings.Contains(out, "sample warning") {
		t.Fatalf("expected doctor output to include providers and warnings:\n%s", out)
	}
}
