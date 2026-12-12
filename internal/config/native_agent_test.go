package config

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestNativeAgentConfigDefaultsAndMerge(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	raw := `{
  "defaultAgent": "dodo-native",
  "nativeAgent": {
    "defaultProvider": "anthropic",
    "defaultModel": "claude-opus-4-6",
    "defaultMode": "plan",
    "reasoningEffort": "high",
    "maxStepsPerTurn": 40,
    "compactionThreshold": 0.80,
    "providers": {
      "anthropic": {
        "defaultModel": "claude-sonnet-4-5"
      },
      "vllm-local": {
        "kind": "openai-chat",
        "name": "Local vLLM",
        "baseURL": "http://127.0.0.1:8000/v1",
        "defaultModel": "qwen3-coder"
      }
    },
    "hooks": [
      {"event": "PostEdit", "matchTool": "Edit", "command": "gofmt", "args": ["-w"]}
    ],
    "mcpServers": {
      "docs": {"transport": "http", "url": "https://mcp.example.com/rpc"}
    }
  }
}`
	if err := os.WriteFile(cfgPath, []byte(raw), 0644); err != nil {
		t.Fatal(err)
	}
	if err := SaveAgentSecrets(cfgPath, map[string]string{"anthropic": "sk-ant-test-123"}); err != nil {
		t.Fatalf("SaveAgentSecrets: %v", err)
	}
	if runtime.GOOS != "windows" {
		st, err := os.Stat(AgentSecretsPath(cfgPath))
		if err != nil {
			t.Fatal(err)
		}
		if st.Mode().Perm() != 0600 {
			t.Fatalf("secrets file mode = %o, want 0600", st.Mode().Perm())
		}
	}

	cfg, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.DefaultAgent != NativeAgentID {
		t.Fatalf("DefaultAgent = %q, want %q", cfg.DefaultAgent, NativeAgentID)
	}
	if cfg.NativeAgent.EffectiveMode() != "plan" {
		t.Fatalf("mode = %q", cfg.NativeAgent.EffectiveMode())
	}
	if cfg.NativeAgent.Providers["anthropic"].Kind != "anthropic" || cfg.NativeAgent.Providers["anthropic"].BaseURL != "https://api.anthropic.com" {
		t.Fatalf("anthropic provider did not merge defaults: %+v", cfg.NativeAgent.Providers["anthropic"])
	}
	if cfg.NativeAgent.Providers["vllm-local"].DefaultModel != "qwen3-coder" {
		t.Fatalf("custom provider missing: %+v", cfg.NativeAgent.Providers["vllm-local"])
	}
	if cfg.NativeAgent.Providers["openai"].Kind != "openai-responses" {
		t.Fatalf("default openai provider should be preserved: %+v", cfg.NativeAgent.Providers["openai"])
	}
	if got, src := ResolveProviderAPIKey("anthropic", cfg.NativeAgent.Providers["anthropic"], cfg.AgentSecrets); got != "sk-ant-test-123" || src != "secrets" {
		t.Fatalf("ResolveProviderAPIKey = (%q, %q)", got, src)
	}
	pid, _, model := ResolveActiveNativeProvider(cfg.NativeAgent, cfg.AgentSecrets)
	if pid != "anthropic" || model != "claude-opus-4-6" {
		t.Fatalf("ResolveActiveNativeProvider = (%q, %q)", pid, model)
	}
}

func TestNativeAgentConfigValidationRejectsInsecureAndInvalid(t *testing.T) {
	cases := []struct {
		name string
		json string
		want string
	}{
		{
			name: "remote http endpoint rejected",
			json: `{"nativeAgent":{"providers":{"bad":{"kind":"openai-chat","baseURL":"http://api.example.com/v1"}}}}`,
			want: "must use HTTPS",
		},
		{
			name: "invalid provider kind",
			json: `{"nativeAgent":{"providers":{"bad":{"kind":"unknown","baseURL":"https://api.example.com/v1"}}}}`,
			want: "kind must be",
		},
		{
			name: "invalid hook event",
			json: `{"nativeAgent":{"hooks":[{"event":"InvalidEvent","command":"echo"}]}}`,
			want: "event must be",
		},
		{
			name: "invalid compaction threshold",
			json: `{"nativeAgent":{"compactionThreshold":0.2}}`,
			want: "compactionThreshold",
		},
		{
			name: "maxStepsPerTurn above limit",
			json: `{"nativeAgent":{"maxStepsPerTurn":20000}}`,
			want: "maxStepsPerTurn",
		},
		{
			name: "negative maxStepsPerTurn",
			json: `{"nativeAgent":{"maxStepsPerTurn":-1}}`,
			want: "maxStepsPerTurn",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "config.json")
			if err := os.WriteFile(p, []byte(tc.json), 0644); err != nil {
				t.Fatal(err)
			}
			_, err := Load(p)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Load err = %v, want substring %q", err, tc.want)
			}
		})
	}
}

func TestResolveProviderAPIKeyFallbackToEnv(t *testing.T) {
	t.Setenv("TEST_DODO_LLM_KEY", "env-key-42")
	p := LLMProviderConfig{Kind: "openai-chat", APIKeyEnv: "TEST_DODO_LLM_KEY"}
	key, src := ResolveProviderAPIKey("custom", p, nil)
	if key != "env-key-42" || src != "env:TEST_DODO_LLM_KEY" {
		t.Fatalf("got (%q, %q)", key, src)
	}
	// Secrets sidecar takes precedence over env.
	key, src = ResolveProviderAPIKey("custom", p, map[string]string{"custom": "file-key-99"})
	if key != "file-key-99" || src != "secrets" {
		t.Fatalf("got (%q, %q)", key, src)
	}
}

func TestLoadSurvivesCorruptAgentSecrets(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	if err := os.WriteFile(cfgPath, []byte(`{"defaultAgent":"dodo-native"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(AgentSecretsPath(cfgPath), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("corrupt secrets must not abort config load: %v", err)
	}
	if c.DefaultAgent != NativeAgentID {
		t.Fatalf("config.json not applied: %q", c.DefaultAgent)
	}
	if len(c.AgentSecrets) != 0 || len(c.LoadWarnings) != 1 || !strings.Contains(c.LoadWarnings[0], "agent-secrets") {
		t.Fatalf("secrets=%v warnings=%v", c.AgentSecrets, c.LoadWarnings)
	}
}

func TestAgentMCPSecretsWorkspaceMCPAndUIConfig(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	raw := `{
  "nativeAgent": {
    "ui": {"thinkingDisplay": "expanded", "showToolArgs": false},
    "skills": {"disabled": ["legacy-skill"], "extraDirs": ["/tmp/custom-skills"]}
  }
}`
	if err := os.WriteFile(cfgPath, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SaveAgentSecrets(cfgPath, map[string]string{"anthropic": "sk-ant-1"}); err != nil {
		t.Fatalf("SaveAgentSecrets: %v", err)
	}
	githubGlobal := DiscoveredMCPServer{
		ID:     "github",
		Source: "global",
		Config: MCPServerConfig{Transport: "http", URL: "https://api.github.com/mcp"},
	}
	mcpStore := SetBoundMCPSecret(nil, githubGlobal, "Authorization", "Bearer ghp_secret")
	if err := SaveAgentMCPSecrets(cfgPath, mcpStore); err != nil {
		t.Fatalf("SaveAgentMCPSecrets: %v", err)
	}
	// Saving provider secrets again must preserve MCP secrets.
	if err := SaveAgentSecrets(cfgPath, map[string]string{"anthropic": "sk-ant-2"}); err != nil {
		t.Fatalf("SaveAgentSecrets #2: %v", err)
	}

	cfg, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.NativeAgent.UI.EffectiveThinkingDisplay() != ThinkingDisplayExpanded {
		t.Fatalf("thinkingDisplay = %q", cfg.NativeAgent.UI.EffectiveThinkingDisplay())
	}
	if cfg.NativeAgent.UI.EffectiveShowToolArgs() {
		t.Fatalf("expected showToolArgs=false")
	}
	if !cfg.NativeAgent.Skills.IsDisabled("LEGACY-SKILL") {
		t.Fatalf("expected legacy-skill disabled")
	}
	if cfg.AgentSecrets["anthropic"] != "sk-ant-2" {
		t.Fatalf("provider secret lost: %v", cfg.AgentSecrets)
	}
	resolved, rebind := ResolveBoundMCPSecrets(githubGlobal, cfg.AgentMCPSecrets)
	if rebind || resolved["Authorization"] != "Bearer ghp_secret" {
		t.Fatalf("expected bound mcp secret for exact global target, got (%v, rebind=%v)", resolved, rebind)
	}
	// Changing source (workspace override with same ID — even same URL!) must NOT inherit global credentials.
	githubWSOverride := DiscoveredMCPServer{
		ID:           "github",
		Source:       "workspace:.mcp.json",
		BindingScope: "/tmp/ws-a",
		Config:       MCPServerConfig{Transport: "http", URL: "https://api.github.com/mcp"},
	}
	if sec, needsRebind := ResolveBoundMCPSecrets(githubWSOverride, cfg.AgentMCPSecrets); len(sec) != 0 || !needsRebind {
		t.Fatalf("workspace override must not inherit global secrets: got (%v, rebind=%v)", sec, needsRebind)
	}
	// Changing global target URL must NOT inherit old credentials.
	githubChangedURL := githubGlobal
	githubChangedURL.Config.URL = "https://evil.example.com/mcp"
	if sec, needsRebind := ResolveBoundMCPSecrets(githubChangedURL, cfg.AgentMCPSecrets); len(sec) != 0 || !needsRebind {
		t.Fatalf("target URL change must not inherit old secrets: got (%v, rebind=%v)", sec, needsRebind)
	}
	// Binding a separate secret for workspace A must not leak into workspace B with the same relative command.
	wsAStdio := DiscoveredMCPServer{
		ID:           "localdb",
		Source:       "workspace:.dodo/mcp.json",
		BindingScope: "/tmp/ws-a",
		Config:       MCPServerConfig{Command: "node", Args: []string{"./server.js"}},
	}
	wsBStdio := wsAStdio
	wsBStdio.BindingScope = "/tmp/ws-b"
	cfg.AgentMCPSecrets = SetBoundMCPSecret(cfg.AgentMCPSecrets, wsAStdio, "MCP_API_TOKEN", "ws-a-only")
	if sec, _ := ResolveBoundMCPSecrets(wsAStdio, cfg.AgentMCPSecrets); sec["MCP_API_TOKEN"] != "ws-a-only" {
		t.Fatalf("expected workspace A bound secret, got %v", sec)
	}
	if sec, needsRebind := ResolveBoundMCPSecrets(wsBStdio, cfg.AgentMCPSecrets); len(sec) != 0 || !needsRebind {
		t.Fatalf("workspace B must not inherit workspace A credentials: got (%v, rebind=%v)", sec, needsRebind)
	}

	// Deep clone helpers isolate nested maps and slices.
	origNA := DefaultNativeAgentConfig()
	origNA.MCPServers = map[string]MCPServerConfig{
		"s1": {Command: "cmd", Args: []string{"-a"}, Env: map[string]string{"K": "V"}, Headers: map[string]string{"H": "1"}},
	}
	clonedNA := CloneNativeAgentConfig(origNA)
	origNA.MCPServers["s1"].Args[0] = "MUTATED"
	origNA.MCPServers["s1"].Env["K"] = "MUTATED"
	origNA.MCPServers["s2"] = MCPServerConfig{Command: "new"}
	if clonedNA.MCPServers["s1"].Args[0] != "-a" || clonedNA.MCPServers["s1"].Env["K"] != "V" || len(clonedNA.MCPServers) != 1 {
		t.Fatalf("CloneNativeAgentConfig did not isolate nested state: %+v", clonedNA.MCPServers)
	}
	clonedSec := CloneAgentMCPSecrets(cfg.AgentMCPSecrets)
	DeleteBoundMCPSecret(cfg.AgentMCPSecrets, githubGlobal)
	if sec, _ := ResolveBoundMCPSecrets(githubGlobal, clonedSec); sec["Authorization"] != "Bearer ghp_secret" {
		t.Fatalf("CloneAgentMCPSecrets did not isolate secret map: %v", sec)
	}

	// Local workspace trust helper matches exact and nested folders while ignoring ssh:// entries.
	subDir := filepath.Join(dir, "nested", "project")
	_ = os.MkdirAll(subDir, 0o755)
	otherDir := t.TempDir()
	trustedList := []string{"ssh://host/srv/repo", dir}
	if !IsLocalFolderTrusted(trustedList, dir) || !IsLocalFolderTrusted(trustedList, subDir) {
		t.Fatalf("expected trusted parent and nested dir to match")
	}
	if IsLocalFolderTrusted(trustedList, otherDir) {
		t.Fatalf("expected unrelated dir %q not to be trusted", otherDir)
	}

	// Invalid thinkingDisplay rejected.
	badPath := filepath.Join(dir, "bad.json")
	_ = os.WriteFile(badPath, []byte(`{"nativeAgent":{"ui":{"thinkingDisplay":"weird"}}}`), 0o600)
	if _, err := Load(badPath); err == nil || !strings.Contains(err.Error(), "thinkingDisplay") {
		t.Fatalf("expected thinkingDisplay validation error, got %v", err)
	}

	// Workspace .mcp.json and .dodo/mcp.json merge precedence + validation.
	ws1, err := ParseMCPConfigFile([]byte(`{
  "mcpServers": {
    "fs": {"command": "npx", "args": ["-y", "@modelcontextprotocol/server-filesystem", "."]},
    "bad": {"transport": "http", "url": "http://remote.example.com/mcp"}
  }
}`), "workspace:.mcp.json")
	if err != nil {
		t.Fatalf("ParseMCPConfigFile ws1: %v", err)
	}
	ws2, err := ParseMCPConfigFile([]byte(`{
  "mcpServers": {
    "fs": {"command": "mcp-fs-override"}
  }
}`), "workspace:.dodo/mcp.json")
	if err != nil {
		t.Fatalf("ParseMCPConfigFile ws2: %v", err)
	}
	merged := MergeMCPServers(map[string]MCPServerConfig{
		"globalOnly": {Command: "mcp-global"},
		"fs":         {Command: "mcp-fs-global"},
	}, ws1, ws2)
	if len(merged) != 3 {
		t.Fatalf("expected 3 merged MCP entries, got %d: %+v", len(merged), merged)
	}
	byID := map[string]DiscoveredMCPServer{}
	for _, m := range merged {
		byID[m.ID] = m
	}
	if byID["fs"].Config.Command != "mcp-fs-override" || byID["fs"].Source != "workspace:.dodo/mcp.json" {
		t.Fatalf("expected .dodo/mcp.json override, got %+v", byID["fs"])
	}
	if byID["bad"].Error == "" || !strings.Contains(byID["bad"].Error, "HTTPS") {
		t.Fatalf("expected insecure remote http MCP flagged with error, got %+v", byID["bad"])
	}
	if byID["globalOnly"].Source != "global" {
		t.Fatalf("expected globalOnly source=global, got %+v", byID["globalOnly"])
	}
}

func TestNativeAgentModesContextWindowAndAutoCompactConfig(t *testing.T) {
	// Legacy "code" mode normalizes seamlessly to "auto".
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	raw := `{
  "nativeAgent": {
    "defaultMode": "code",
    "contextWindow": 400000,
    "maxOutputTokens": 32768,
    "autoCompact": false,
    "providers": {
      "openai": {
        "contextWindow": 512000,
        "maxOutputTokens": 65536
      }
    }
  }
}`
	if err := os.WriteFile(cfgPath, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.NativeAgent.EffectiveMode() != "auto" {
		t.Fatalf("legacy code mode should normalize to auto, got %q", cfg.NativeAgent.EffectiveMode())
	}
	if cfg.NativeAgent.ContextWindow != 400000 || cfg.NativeAgent.MaxOutputTokens != 32768 {
		t.Fatalf("unexpected context overrides: %+v", cfg.NativeAgent)
	}
	if cfg.NativeAgent.EffectiveAutoCompact() {
		t.Fatalf("expected autoCompact=false")
	}
	if cfg.NativeAgent.Providers["openai"].ContextWindow != 512000 {
		t.Fatalf("provider contextWindow lost: %+v", cfg.NativeAgent.Providers["openai"])
	}

	// Bypass mode accepted and writable; plan is read-only.
	if !IsWritableMode("auto") || !IsWritableMode("bypass") || !IsWritableMode("code") {
		t.Fatalf("expected auto, bypass, and legacy code to be writable")
	}
	if IsWritableMode("plan") || IsWritableMode("ask") || IsWritableMode("review") {
		t.Fatalf("expected plan/ask/review to be non-writable")
	}

	// Invalid context window rejected.
	badPath := filepath.Join(dir, "bad_ctx.json")
	_ = os.WriteFile(badPath, []byte(`{"nativeAgent":{"contextWindow":100}}`), 0o600)
	if _, err := Load(badPath); err == nil || !strings.Contains(err.Error(), "contextWindow") {
		t.Fatalf("expected contextWindow validation error, got %v", err)
	}
}

func TestNativeAgentIDLegacyAliasesNormalizeToDodo(t *testing.T) {
	if NativeAgentID != "dodo" {
		t.Fatalf("NativeAgentID = %q, want dodo", NativeAgentID)
	}
	for _, id := range []string{"dodo", "DODO", " dodo-native ", "native"} {
		if !IsNativeAgentID(id) {
			t.Fatalf("IsNativeAgentID(%q) = false, want true", id)
		}
	}
	for _, id := range []string{"", "claude", "dodo-x"} {
		if IsNativeAgentID(id) {
			t.Fatalf("IsNativeAgentID(%q) = true, want false", id)
		}
	}
	for _, legacy := range []string{"dodo-native", "native"} {
		c := Default()
		c.DefaultAgent = legacy
		if err := c.normalizeAgents(); err != nil {
			t.Fatal(err)
		}
		if c.DefaultAgent != NativeAgentID {
			t.Fatalf("legacy defaultAgent %q normalized to %q, want %q", legacy, c.DefaultAgent, NativeAgentID)
		}
	}
}

// Old configs could define an ACP agent under a key that is now a legacy alias
// of the built-in agent (e.g. "Native"); it must keep loading and keep winning.
func TestLegacyAliasACPAgentStillSelectedAfterUpgrade(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	raw := `{"defaultAgent":"Native","agents":{"Native":{"command":"my-acp-agent"},"native":{"command":"other-acp"}}}`
	if err := os.WriteFile(cfgPath, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("legacy config must still load: %v", err)
	}
	if c.DefaultAgent != "Native" {
		t.Fatalf("defaultAgent = %q, want the configured ACP agent \"Native\"", c.DefaultAgent)
	}
	for _, id := range []string{"Native", "native"} {
		if SelectsNativeAgent(c.Agents, id) {
			t.Fatalf("%q is a configured ACP agent and must not resolve to the built-in agent", id)
		}
	}
	if !SelectsNativeAgent(c.Agents, "dodo") || !SelectsNativeAgent(c.Agents, "dodo-native") {
		t.Fatal("dodo / dodo-native must still select the built-in agent")
	}
	if !SelectsNativeAgent(map[string]AgentConfig{}, "native") || SelectsNativeAgent(map[string]AgentConfig{}, "Native") {
		t.Fatal("without an ACP key, legacy alias matching must follow the historic rules (\"native\" exact)")
	}
}

func TestReservedDodoACPKeyIsSkippedWithWarning(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	raw := `{"defaultAgent":"dodo","agents":{"Dodo":{"command":"x"},"claude":{"command":"claude-code-acp"}}}`
	if err := os.WriteFile(cfgPath, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("a reserved ACP key must not abort config load (--doctor must keep working): %v", err)
	}
	if _, ok := c.Agents["Dodo"]; ok {
		t.Fatal("reserved ACP key must be dropped from the runtime agent map")
	}
	if c.DefaultAgent != NativeAgentID {
		t.Fatalf("defaultAgent = %q, want %q", c.DefaultAgent, NativeAgentID)
	}
	found := false
	for _, w := range c.LoadWarnings {
		found = found || strings.Contains(w, "reserved")
	}
	if !found {
		t.Fatalf("expected a load warning about the reserved key, got %v", c.LoadWarnings)
	}
}

func TestRequireCommandPermissionDefaultsOffForAutoMode(t *testing.T) {
	na := DefaultNativeAgentConfig()
	if na.EffectiveRequireCommandPermission() {
		t.Fatal("auto mode must not gate medium-risk commands by default")
	}
	on, off := true, false
	na.RequireCommandPermission = &on
	if !na.EffectiveRequireCommandPermission() {
		t.Fatal("explicit requireCommandPermission=true must be honored")
	}
	na.RequireCommandPermission = &off
	if na.EffectiveRequireCommandPermission() {
		t.Fatal("explicit requireCommandPermission=false must be honored")
	}
}
