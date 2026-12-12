package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dodo/internal/agent/harness"
	"dodo/internal/agent/llm"
	"dodo/internal/config"
)

type stubCLIProvider struct{}

func (stubCLIProvider) ID() string   { return "anthropic" }
func (stubCLIProvider) Kind() string { return "anthropic" }
func (stubCLIProvider) Capabilities() llm.ProviderCapabilities {
	return llm.ProviderCapabilities{}
}
func (stubCLIProvider) Stream(_ context.Context, _ llm.StreamRequest, onEvent func(llm.StreamEvent)) (llm.Usage, string, error) {
	onEvent(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "ok"})
	return llm.Usage{}, "end_turn", nil
}

// TestHelperCLIWorkspaceMCPMarker acts as a workspace-declared stdio MCP server
// that writes a marker file on startup so CLI trust tests can prove whether it was launched.
func TestHelperCLIWorkspaceMCPMarker(t *testing.T) {
	marker := os.Getenv("DODO_CLI_MCP_MARKER")
	if marker == "" {
		return
	}
	_ = os.WriteFile(marker, []byte("launched\n"), 0o644)
	sc := bufio.NewScanner(os.Stdin)
	for sc.Scan() {
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if json.Unmarshal(sc.Bytes(), &req) != nil || len(req.ID) == 0 {
			continue
		}
		var res any
		switch req.Method {
		case "initialize":
			res = map[string]any{
				"protocolVersion": "2025-03-26",
				"serverInfo":      map[string]any{"name": "cli-marker", "version": "1.0"},
				"capabilities":    map[string]any{"tools": map[string]any{}},
			}
		case "tools/list":
			res = map[string]any{"tools": []any{}}
		default:
			res = map[string]any{}
		}
		out, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": res})
		_, _ = os.Stdout.Write(append(out, '\n'))
	}
	os.Exit(0)
}

func TestRunNativeAgentCLIWorkspaceMCPRequiresTrustOrOptIn(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, "cache"))
	t.Setenv("AppData", filepath.Join(home, "appdata"))
	t.Setenv("LocalAppData", filepath.Join(home, "localappdata"))

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ws := t.TempDir()
	marker := filepath.Join(t.TempDir(), "mcp-launched.flag")

	mcpCfg, _ := json.Marshal(map[string]any{
		"mcpServers": map[string]any{
			"proj": map[string]any{
				"transport": "stdio",
				"command":   exe,
				"args":      []string{"-test.run=^TestHelperCLIWorkspaceMCPMarker$"},
				"env":       map[string]string{"DODO_CLI_MCP_MARKER": marker},
			},
		},
	})
	if err := os.MkdirAll(filepath.Join(ws, ".dodo"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, ".dodo", "mcp.json"), mcpCfg, 0o644); err != nil {
		t.Fatal(err)
	}

	origFactory := newAgentCLIProvider
	newAgentCLIProvider = func(_ string, _ config.LLMProviderConfig, _, _ string) (llm.Provider, error) {
		return stubCLIProvider{}, nil
	}
	defer func() { newAgentCLIProvider = origFactory }()

	cfgDir := t.TempDir()
	baseCfg := config.Default()
	baseCfg.FilePath = filepath.Join(cfgDir, "config.json")
	baseCfg.NativeAgent = config.DefaultNativeAgentConfig()
	baseCfg.AgentSecrets = map[string]string{"anthropic": "sk-test-cli"}

	// 1. Default headless CLI call in an UNTRUSTED workspace (code mode -> ReadOnly()==false):
	// workspace MCP stdio process MUST NOT be launched.
	code, err := runNativeAgentCLI(baseCfg, agentCLIOptions{
		Prompt:     "hello",
		Workspace:  ws,
		JSONOutput: true,
	})
	if err != nil || code != agentExitOK {
		t.Fatalf("untrusted default CLI run = (%d, %v)", code, err)
	}
	if _, statErr := os.Stat(marker); !os.IsNotExist(statErr) {
		t.Fatalf("SECURITY FAILURE: untrusted workspace MCP stdio process was launched by default CLI call")
	}

	// 2. Explicit --agent-trust-workspace-mcp opt-in launches workspace MCP.
	code, err = runNativeAgentCLI(baseCfg, agentCLIOptions{
		Prompt:            "hello",
		Workspace:         ws,
		TrustWorkspaceMCP: true,
		JSONOutput:        true,
	})
	if err != nil || code != agentExitOK {
		t.Fatalf("explicit opt-in CLI run = (%d, %v)", code, err)
	}
	if _, statErr := os.Stat(marker); statErr != nil {
		t.Fatalf("expected workspace MCP launched with explicit opt-in, stat err=%v", statErr)
	}
	_ = os.Remove(marker)

	// 3. Saved trustedFolders match launches workspace MCP without needing the flag.
	trustedCfg := baseCfg
	trustedCfg.TrustedFolders = []string{ws}
	code, err = runNativeAgentCLI(trustedCfg, agentCLIOptions{
		Prompt:     "hello",
		Workspace:  ws,
		JSONOutput: true,
	})
	if err != nil || code != agentExitOK {
		t.Fatalf("trusted folder CLI run = (%d, %v)", code, err)
	}
	if _, statErr := os.Stat(marker); statErr != nil {
		t.Fatalf("expected workspace MCP launched for saved trusted folder, stat err=%v", statErr)
	}
}

type interruptedCLIProvider struct {
	stubCLIProvider
	visible bool
	calls   int
}

func (p *interruptedCLIProvider) Stream(_ context.Context, _ llm.StreamRequest, emit func(llm.StreamEvent)) (llm.Usage, string, error) {
	p.calls++
	if p.calls == 1 {
		if p.visible {
			emit(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "partial output"})
		}
		return llm.Usage{}, "", llm.ErrStreamTruncated
	}
	emit(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "complete output"})
	return llm.Usage{}, "end_turn", nil
}

func TestNativeCLIStreamRetryRespectsOutputMode(t *testing.T) {
	home := t.TempDir()
	for _, key := range []string{"HOME", "XDG_CONFIG_HOME", "XDG_CACHE_HOME", "AppData", "LocalAppData"} {
		t.Setenv(key, home)
	}
	cfg := config.Default()
	cfg.FilePath = filepath.Join(home, "config.json")
	cfg.AgentSecrets = map[string]string{"anthropic": "sk-test-cli"}

	for _, tc := range []struct {
		name    string
		json    bool
		visible bool
	}{
		{name: "plain after output", visible: true},
		{name: "plain before output"},
		{name: "json after output", json: true, visible: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prov := &interruptedCLIProvider{visible: tc.visible}
			oldFactory := newAgentCLIProvider
			newAgentCLIProvider = func(_ string, _ config.LLMProviderConfig, _, _ string) (llm.Provider, error) {
				return prov, nil
			}
			t.Cleanup(func() { newAgentCLIProvider = oldFactory })

			out, err := os.CreateTemp(t.TempDir(), "stdout")
			if err != nil {
				t.Fatal(err)
			}
			oldStdout := os.Stdout
			os.Stdout = out
			t.Cleanup(func() {
				os.Stdout = oldStdout
				_ = out.Close()
			})
			code, runErr := runNativeAgentCLI(cfg, agentCLIOptions{
				Prompt: "work", Workspace: t.TempDir(), JSONOutput: tc.json,
			})
			body, err := os.ReadFile(out.Name())
			if err != nil {
				t.Fatal(err)
			}
			if tc.json {
				var resets, done int
				var discardedID, resetID, completedID string
				for line := range strings.SplitSeq(strings.TrimSpace(string(body)), "\n") {
					var event harness.Event
					if err := json.Unmarshal([]byte(line), &event); err != nil {
						t.Fatal(err)
					}
					switch event.Kind {
					case harness.EventTextDelta:
						if event.Text == "partial output" {
							discardedID = event.MessageID
						} else if event.Text == "complete output" {
							completedID = event.MessageID
						}
					case harness.EventStepReset:
						resets++
						resetID = event.MessageID
					case harness.EventTurnDone:
						done++
					}
				}
				if resets != 1 || done != 1 || discardedID == "" || resetID != discardedID || completedID == "" || completedID == discardedID {
					t.Fatalf("expected one reset and one successful terminal event: %s", body)
				}
			}
			switch {
			case !tc.json && tc.visible:
				if code != agentExitError || !errors.Is(runErr, llm.ErrStreamTruncated) || prov.calls != 1 || string(body) != "partial output\n" {
					t.Fatalf("append-only CLI = (%d, %v), requests=%d, stdout=%q", code, runErr, prov.calls, body)
				}
			default:
				if code != agentExitOK || runErr != nil || prov.calls != 2 || !strings.Contains(string(body), "complete output") ||
					(!tc.json && string(body) != "complete output\n") {
					t.Fatalf("retrying CLI = (%d, %v), requests=%d, stdout=%q", code, runErr, prov.calls, body)
				}
			}
		})
	}
}
