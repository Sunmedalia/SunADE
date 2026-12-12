package core

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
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

func TestHotReloadUpdatesInitializedSessionDefaultModelAndProvider(t *testing.T) {
	cfg := config.Default()
	cfg.NativeAgent.DefaultProvider = "openai"
	cfg.NativeAgent.DefaultModel = "gpt-5"
	cfg.AgentSecrets = map[string]string{"openai": "sk-openai", "anthropic": "sk-anthropic"}

	ac := NewAgentController(t.TempDir(), cfg, nil, nil, nil)
	defer ac.Close()

	var factoryCalls atomic.Int32
	ac.SetProviderFactory(func(id string, _ config.LLMProviderConfig, _, _ string) (llm.Provider, error) {
		factoryCalls.Add(1)
		return &stubLLMProvider{reply: "reply from " + id}, nil
	})

	if err := ac.Send("hello", nil); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && ac.Snapshot().TurnActive {
		time.Sleep(10 * time.Millisecond)
	}
	if snap := ac.Snapshot(); snap.ProviderID != "openai" || snap.Model != "gpt-5" {
		t.Fatalf("unexpected initial state: %+v", snap)
	}

	// 1. Update defaultModel on an already-initialized session without manual override.
	cfg2 := cfg
	cfg2.NativeAgent = config.CloneNativeAgentConfig(cfg.NativeAgent)
	cfg2.NativeAgent.DefaultModel = "gpt-5-mini"
	ac.UpdateConfig(cfg2)
	if snap := ac.Snapshot(); snap.ProviderID != "openai" || snap.Model != "gpt-5-mini" {
		t.Fatalf("expected hot reload to update default model to gpt-5-mini, got %s / %s", snap.ProviderID, snap.Model)
	}
	nr := ac.runner.(*nativeRunner)
	if nr.sess.Model() != "gpt-5-mini" {
		t.Fatalf("expected live harness session model updated to gpt-5-mini, got %q", nr.sess.Model())
	}

	// 2. Switch defaultProvider + defaultModel and hot reload.
	cfg3 := cfg2
	cfg3.NativeAgent = config.CloneNativeAgentConfig(cfg2.NativeAgent)
	cfg3.NativeAgent.DefaultProvider = "anthropic"
	cfg3.NativeAgent.DefaultModel = "claude-sonnet-4-6"
	ac.UpdateConfig(cfg3)
	if snap := ac.Snapshot(); snap.ProviderID != "anthropic" || snap.Model != "claude-sonnet-4-6" {
		t.Fatalf("expected hot reload to switch provider/model to anthropic/claude-sonnet-4-6, got %s / %s", snap.ProviderID, snap.Model)
	}
	if nr.sess.ProviderID() != "anthropic" || nr.sess.Model() != "claude-sonnet-4-6" {
		t.Fatalf("expected live session switched to anthropic/claude-sonnet-4-6, got %s/%s", nr.sess.ProviderID(), nr.sess.Model())
	}

	// 3. Explicit manual model selection must not be overwritten by later UpdateConfig.
	if err := ac.SetNativeProviderModel("openai", "o4-mini"); err != nil {
		t.Fatal(err)
	}
	ac.UpdateConfig(cfg3)
	if snap := ac.Snapshot(); snap.ProviderID != "openai" || snap.Model != "o4-mini" {
		t.Fatalf("expected manual override openai/o4-mini preserved across UpdateConfig, got %s / %s", snap.ProviderID, snap.Model)
	}
}

type modelCaptureProvider struct {
	id        string
	onStream  func(model string)
	lastModel atomic.Value
	reply     string
}

func (p *modelCaptureProvider) ID() string   { return p.id }
func (p *modelCaptureProvider) Kind() string { return "openai-responses" }
func (p *modelCaptureProvider) Capabilities() llm.ProviderCapabilities {
	return llm.ProviderCapabilities{SupportsTools: true}
}
func (p *modelCaptureProvider) Stream(_ context.Context, req llm.StreamRequest, onEvent func(llm.StreamEvent)) (llm.Usage, string, error) {
	p.lastModel.Store(req.Model)
	if p.onStream != nil {
		p.onStream(req.Model)
	}
	onEvent(llm.StreamEvent{Kind: llm.EventTextDelta, Text: p.reply})
	return llm.Usage{InputTokens: 5, OutputTokens: 3}, "end_turn", nil
}

func TestHotReloadDuringInitialSessionInitNotLost(t *testing.T) {
	cfg := config.Default()
	cfg.NativeAgent.DefaultProvider = "openai"
	cfg.NativeAgent.DefaultModel = "gpt-5"
	cfg.AgentSecrets = map[string]string{"openai": "sk-openai", "anthropic": "sk-anthropic"}

	ac := NewAgentController(t.TempDir(), cfg, nil, nil, nil)
	defer ac.Close()

	enteredInit := make(chan struct{})
	releaseInit := make(chan struct{})
	var calls atomic.Int32
	var seenModels []string
	var seenMu sync.Mutex

	ac.SetProviderFactory(func(id string, _ config.LLMProviderConfig, _, _ string) (llm.Provider, error) {
		n := calls.Add(1)
		if n == 1 {
			close(enteredInit)
			<-releaseInit
		}
		return &modelCaptureProvider{
			id:    id,
			reply: "ok",
			onStream: func(model string) {
				seenMu.Lock()
				seenModels = append(seenModels, id+"/"+model)
				seenMu.Unlock()
			},
		}, nil
	})

	if err := ac.Send("first message", nil); err != nil {
		t.Fatal(err)
	}
	select {
	case <-enteredInit:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for initial provider factory call")
	}

	// Update defaultModel while initial session init is still blocked before runner installation.
	cfg2 := cfg
	cfg2.NativeAgent = config.CloneNativeAgentConfig(cfg.NativeAgent)
	cfg2.NativeAgent.DefaultModel = "gpt-5-mini"
	ac.UpdateConfig(cfg2)

	// Unblock initial provider construction and wait for the first turn to complete.
	close(releaseInit)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && ac.Snapshot().TurnActive {
		time.Sleep(10 * time.Millisecond)
	}
	if ac.Snapshot().TurnActive {
		t.Fatal("timed out waiting for first turn to finish")
	}

	if snap := ac.Snapshot(); snap.ProviderID != "openai" || snap.Model != "gpt-5-mini" {
		t.Fatalf("expected controller model gpt-5-mini after init-time hot reload, got %s / %s", snap.ProviderID, snap.Model)
	}
	nr, ok := ac.runner.(*nativeRunner)
	if !ok || nr == nil {
		t.Fatalf("expected installed nativeRunner, got %T", ac.runner)
	}
	if nr.sess.Model() != "gpt-5-mini" {
		t.Fatalf("expected live session model gpt-5-mini after init-time hot reload, got %q", nr.sess.Model())
	}
	seenMu.Lock()
	gotSeen := append([]string(nil), seenModels...)
	seenMu.Unlock()
	if len(gotSeen) == 0 || gotSeen[0] != "openai/gpt-5-mini" {
		t.Fatalf("expected first turn to use updated model openai/gpt-5-mini, got %v", gotSeen)
	}
}

type usageCacheProvider struct {
	usage llm.Usage
}

func (p *usageCacheProvider) ID() string   { return "anthropic" }
func (p *usageCacheProvider) Kind() string { return "anthropic" }
func (p *usageCacheProvider) Capabilities() llm.ProviderCapabilities {
	return llm.ProviderCapabilities{SupportsPromptCache: true, SupportsTools: true}
}
func (p *usageCacheProvider) Stream(_ context.Context, _ llm.StreamRequest, onEvent func(llm.StreamEvent)) (llm.Usage, string, error) {
	onEvent(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "done"})
	return p.usage, "end_turn", nil
}

func TestAgentSnapshotExposesInitialContextWindowAndCacheTelemetry(t *testing.T) {
	cfg := config.Default()
	cfg.NativeAgent.DefaultProvider = "anthropic"
	cfg.NativeAgent.DefaultModel = "claude-sonnet-4-6"
	cfg.AgentSecrets = map[string]string{"anthropic": "sk-ant"}

	ac := NewAgentController(t.TempDir(), cfg, nil, nil, nil)
	defer ac.Close()

	// Before any turn, Snapshot must already expose the model's known context window so TUI can show 0% 0/200k.
	initial := ac.Snapshot()
	if initial.ContextWindow <= 0 || initial.LastPrompt != 0 || initial.LastCacheRead != 0 {
		t.Fatalf("expected initial known ContextWindow>0 and zero usage, got win=%d lastPrompt=%d lastCache=%d",
			initial.ContextWindow, initial.LastPrompt, initial.LastCacheRead)
	}

	ac.SetProviderFactory(func(_ string, _ config.LLMProviderConfig, _, _ string) (llm.Provider, error) {
		return &usageCacheProvider{
			usage: llm.Usage{
				InputTokens:      6_000,
				CacheReadTokens:  78_000,
				CacheWriteTokens: 0,
				OutputTokens:     500,
			},
		}, nil
	})

	if err := ac.Send("hello", nil); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && ac.Snapshot().TurnActive {
		time.Sleep(10 * time.Millisecond)
	}
	after := ac.Snapshot()
	if after.LastPrompt != 84_000 {
		t.Fatalf("expected LastPrompt=84000, got %d", after.LastPrompt)
	}
	if after.LastCacheRead != 78_000 {
		t.Fatalf("expected LastCacheRead=78000, got %d", after.LastCacheRead)
	}
	if after.CacheReadTokens != 78_000 {
		t.Fatalf("expected CacheReadTokens=78000, got %d", after.CacheReadTokens)
	}
	if after.ContextWindow != 200_000 {
		t.Fatalf("expected ContextWindow=200000, got %d", after.ContextWindow)
	}
}

func TestCycleModeIncludesBypass(t *testing.T) {
	cfg := config.Default()
	ac := NewAgentController(t.TempDir(), cfg, nil, nil, nil)
	defer ac.Close()

	wantOrder := []string{"plan", "ask", "review", "bypass", "auto"}
	for _, want := range wantOrder {
		got, err := ac.CycleMode()
		if err != nil {
			t.Fatalf("CycleMode() error: %v", err)
		}
		if got != want {
			t.Fatalf("CycleMode() = %q, want %q", got, want)
		}
	}
}

func TestNativeStepResetRemovesOnlyTheFailedAttempt(t *testing.T) {
	ac := NewAgentController(t.TempDir(), config.Default(), nil, nil, nil)
	defer ac.Close()

	ac.handleHarnessEvent(harness.Event{Kind: harness.EventTextDelta, TurnID: "turn", MessageID: "previous", Text: "prior committed text"})
	ac.handleHarnessEvent(harness.Event{Kind: harness.EventThinkingDelta, TurnID: "turn", MessageID: "failed", Text: "partial thought"})
	ac.handleHarnessEvent(harness.Event{Kind: harness.EventTextDelta, TurnID: "turn", MessageID: "failed", Text: "partial reply"})
	ac.handleHarnessEvent(harness.Event{Kind: harness.EventToolStart, TurnID: "turn", MessageID: "failed", ToolCallID: "speculative", ToolName: "Read"})
	ac.handleHarnessEvent(harness.Event{Kind: harness.EventStepReset, TurnID: "turn", MessageID: "failed"})
	ac.handleHarnessEvent(harness.Event{Kind: harness.EventTextDelta, TurnID: "turn", MessageID: "retry", Text: "complete reply"})
	ac.handleHarnessEvent(harness.Event{Kind: harness.EventTurnDone, TurnID: "turn", StopReason: acp.StopReasonEndTurn})

	items := ac.Snapshot().Items
	if len(items) != 2 || items[0].Text != "prior committed text" || items[1].Text != "complete reply" {
		t.Fatalf("unexpected transcript: %+v", items)
	}
}
