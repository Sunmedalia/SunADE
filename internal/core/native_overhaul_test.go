package core

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"dodo/internal/acp"
	"dodo/internal/agent/harness"
	"dodo/internal/agent/llm"
	"dodo/internal/config"
)

type writeTwiceProvider struct {
	readDone atomic.Bool
	v1Done   atomic.Bool
	v2Done   atomic.Bool
}

func (p *writeTwiceProvider) ID() string   { return "openai" }
func (p *writeTwiceProvider) Kind() string { return "openai-responses" }
func (p *writeTwiceProvider) Capabilities() llm.ProviderCapabilities {
	return llm.ProviderCapabilities{SupportsTools: true}
}
func (p *writeTwiceProvider) Stream(_ context.Context, req llm.StreamRequest, onEvent func(llm.StreamEvent)) (llm.Usage, string, error) {
	lastUser := ""
	for i := len(req.Messages) - 1; i >= 0; i-- {
		if req.Messages[i].Role == llm.RoleUser {
			for _, part := range req.Messages[i].Parts {
				if part.Type == "text" {
					lastUser += part.Text
				}
			}
			break
		}
	}
	if strings.Contains(lastUser, "write v1") {
		if !p.readDone.Swap(true) {
			args, _ := json.Marshal(map[string]any{"file_path": "note.txt"})
			onEvent(llm.StreamEvent{Kind: llm.EventToolCallStart, ToolCallID: "c1", ToolName: "Read"})
			onEvent(llm.StreamEvent{Kind: llm.EventToolCallDone, ToolCallID: "c1", ToolName: "Read", Args: args})
			return llm.Usage{InputTokens: 10, OutputTokens: 5}, "tool_use", nil
		}
		if !p.v1Done.Swap(true) {
			args, _ := json.Marshal(map[string]any{"file_path": "note.txt", "content": "v1\n"})
			onEvent(llm.StreamEvent{Kind: llm.EventToolCallStart, ToolCallID: "c2", ToolName: "Write"})
			onEvent(llm.StreamEvent{Kind: llm.EventToolCallDone, ToolCallID: "c2", ToolName: "Write", Args: args})
			return llm.Usage{InputTokens: 10, OutputTokens: 5}, "tool_use", nil
		}
	}
	if strings.Contains(lastUser, "write v2") && !p.v2Done.Swap(true) {
		args, _ := json.Marshal(map[string]any{"file_path": "note.txt", "content": "v2\n"})
		onEvent(llm.StreamEvent{Kind: llm.EventToolCallStart, ToolCallID: "c3", ToolName: "Write"})
		onEvent(llm.StreamEvent{Kind: llm.EventToolCallDone, ToolCallID: "c3", ToolName: "Write", Args: args})
		return llm.Usage{InputTokens: 10, OutputTokens: 5}, "tool_use", nil
	}
	onEvent(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "done"})
	return llm.Usage{InputTokens: 10, OutputTokens: 5}, "end_turn", nil
}

func TestNativeRewindSelectsLatestCheckpoint(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "note.txt")
	if err := os.WriteFile(path, []byte("v0\n"), 0644); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.NativeAgent.DefaultProvider = "openai"
	cfg.NativeAgent.DefaultModel = "gpt-5"
	cfg.NativeAgent.DefaultMode = "bypass"
	cfg.AgentSecrets = map[string]string{"openai": "sk-test"}

	ac := NewAgentController(dir, cfg, nil, nil, nil)
	defer ac.Close()
	prov := &writeTwiceProvider{}
	ac.SetProviderFactory(func(string, config.LLMProviderConfig, string, string) (llm.Provider, error) {
		return prov, nil
	})

	waitIdle := func() {
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if !ac.Snapshot().TurnActive {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("timed out waiting for agent turn")
	}

	if err := ac.Send("write v1", nil); err != nil {
		t.Fatal(err)
	}
	waitIdle()
	if err := ac.Send("write v2", nil); err != nil {
		t.Fatal(err)
	}
	waitIdle()

	// Rewinding once must roll back ONLY the latest checkpoint (v2 -> v1), NOT all the way to v0.
	if _, err := ac.Rewind(context.Background()); err != nil {
		t.Fatalf("Rewind: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "v1\n" {
		t.Fatalf("expected rewind to restore latest checkpoint (v1), got %q", string(got))
	}
}

func TestAllowAlwaysRuleMemoryAndPermissionTimeout(t *testing.T) {
	cfg := config.Default()
	cfg.NativeAgent.PermissionTimeoutSec = 1
	ac := NewAgentController(t.TempDir(), cfg, nil, nil, nil)
	defer ac.Close()

	req := acp.RequestPermissionParams{
		ToolCall: acp.ToolCallSummary{
			Title:    "Run command: go test ./...",
			Kind:     "execute",
			RawInput: json.RawMessage(`{"command":"go test ./..."}`),
		},
		Options: []acp.PermissionOption{
			{OptionID: "once", Kind: acp.PermissionAllowOnce},
			{OptionID: "always", Kind: acp.PermissionAllowAlways},
		},
	}

	// First request approved with allow_always.
	done := make(chan acp.RequestPermissionResult, 1)
	go func() {
		res, err := ac.requestPermission(context.Background(), req)
		if err != nil {
			t.Errorf("requestPermission: %v", err)
		}
		done <- res
	}()
	for len(ac.Snapshot().Permissions) == 0 {
		time.Sleep(time.Millisecond)
	}
	if !ac.ResolvePermission("", "allow_always") {
		t.Fatal("ResolvePermission allow_always failed")
	}
	if res := <-done; res.Outcome.OptionID != "always" {
		t.Fatalf("expected always, got %+v", res)
	}

	// Second identical request must be auto-approved immediately without blocking.
	res, err := ac.requestPermission(context.Background(), req)
	if err != nil || res.Outcome.OptionID != "always" {
		t.Fatalf("expected auto-approved allow_always rule, got (%+v, %v)", res, err)
	}

	// Different request without user action must cancel cleanly when its deadline expires.
	req2 := req
	req2.ToolCall.RawInput = json.RawMessage(`{"command":"rm -rf build"}`)
	shortCtx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := ac.requestPermission(shortCtx, req2); err == nil {
		t.Fatal("expected timeout error when permission goes unanswered")
	}
}

func TestRedactedThinkingCreatesCollapsedItem(t *testing.T) {
	ac := NewAgentController(t.TempDir(), config.Default(), nil, nil, nil)
	defer ac.Close()
	ac.handleHarnessEvent(harness.Event{Kind: harness.EventThinkingDone, Redacted: true, DurationMs: 120})
	items := ac.Snapshot().Items
	if len(items) != 1 || items[0].Kind != ItemThinking || !items[0].Collapsed || !strings.Contains(items[0].Text, "redacted") {
		t.Fatalf("expected standalone redacted thinking item, got %+v", items)
	}
}
