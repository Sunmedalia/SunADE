package core

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"dodo/internal/acp"
	"dodo/internal/agent/harness"
	"dodo/internal/agent/llm"
	"dodo/internal/config"
)

type waitingModel struct {
	stubLLMProvider
	started chan struct{}
}

func (m *waitingModel) Stream(ctx context.Context, _ llm.StreamRequest, _ func(llm.StreamEvent)) (llm.Usage, string, error) {
	close(m.started)
	<-ctx.Done()
	return llm.Usage{}, "", ctx.Err()
}

func TestWorkbenchQueueCancelAndMode(t *testing.T) {
	cfg := config.Default()
	cfg.NativeAgent.DefaultMode = "ask"
	cfg.NativeAgent.DefaultProvider = "openai"
	cfg.NativeAgent.DefaultModel = "gpt-5"
	a := NewAgentController(t.TempDir(), cfg, nil, nil, nil)
	defer a.Close()
	m := &waitingModel{started: make(chan struct{})}
	a.SetProviderFactory(func(string, config.LLMProviderConfig, string, string) (llm.Provider, error) { return m, nil })
	if err := a.Send("hello", nil); err != nil {
		t.Fatal(err)
	}
	select {
	case <-m.started:
	case <-time.After(4 * time.Second):
		t.Fatal("not started")
	}
	if err := a.SetMode("auto"); err == nil {
		t.Fatal("mode changed while busy")
	}
	if err := a.Clear(); err == nil {
		t.Fatal("cleared while busy")
	}
	if err := a.Queue("steer", nil, false); err != nil {
		t.Fatal(err)
	}
	if err := a.Queue("later", nil, true); err != nil {
		t.Fatal(err)
	}
	if a.Snapshot().Pending != 2 {
		t.Fatal("missing queue")
	}
	a.Cancel()
	until := time.Now().Add(4 * time.Second)
	for a.RunningNative() && time.Now().Before(until) {
		time.Sleep(time.Millisecond)
	}
	if a.Snapshot().State != "cancelled" || a.TakeDraft() != "steer\nlater" || a.TakeDraft() != "" {
		t.Fatalf("draft recovery %+v", a.Snapshot())
	}
	if err := a.SetMode("auto"); err != nil {
		t.Fatal(err)
	}
	if err := a.SetMode("invalid"); err == nil || a.Snapshot().Mode != "auto" {
		t.Fatal("invalid mode applied")
	}
	old := a.runner
	a.SetProviderFactory(func(string, config.LLMProviderConfig, string, string) (llm.Provider, error) {
		return nil, errors.New("bad provider")
	})
	if err := a.SetNativeProviderModel("openai", "other"); err == nil || a.Snapshot().Model != "gpt-5" || old != a.runner {
		t.Fatal("failed switch discarded session")
	}
}

func TestWorkbenchEvents(t *testing.T) {
	a := NewAgentController(t.TempDir(), config.Default(), nil, nil, nil)
	emit := a.handleHarnessEvent
	emit(harness.Event{Kind: harness.EventThinkingDelta, Text: "summary"})
	if a.Snapshot().Items[0].Collapsed {
		t.Fatal("should stream")
	}
	emit(harness.Event{Kind: harness.EventThinkingDone, DurationMs: 42})
	emit(harness.Event{Kind: harness.EventSubagentStart, SubagentID: "child", SubagentRole: "review", Text: "look"})
	emit(harness.Event{Kind: harness.EventSubagentDone, SubagentID: "child", Text: "done"})
	emit(harness.Event{Kind: harness.EventToolDone, ToolCallID: "r", ToolName: "Read", Text: strings.Repeat("测", 10000), IsError: true})
	items := a.Snapshot().Items
	if len(items) != 3 || !items[0].Collapsed || items[0].DurationMs != 42 || items[1].ToolStatus != "done" || items[2].Collapsed || !utf8.ValidString(items[2].Detail) || !strings.Contains(items[2].Detail, "truncated") {
		t.Fatal("event state")
	}
	c, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = a.requestPermission(c, acp.RequestPermissionParams{Options: []acp.PermissionOption{{OptionID: "once", Kind: acp.PermissionAllowOnce}}})
	}()
	for len(a.Snapshot().Permissions) == 0 && c.Err() == nil {
		time.Sleep(time.Millisecond)
	}
	if a.ResolvePermission("", "allow_always") || !a.ResolvePermission("", "allow_once") {
		t.Fatal("unexpected approval")
	}
	<-done

	invalid := strings.Repeat("\x80", 20000)
	got := boundedDetail(invalid)
	if !utf8.ValidString(got) || !strings.Contains(got, "truncated") {
		t.Fatalf("expected boundedDetail to safely truncate invalid UTF-8, got len=%d valid=%v", len(got), utf8.ValidString(got))
	}
}

func TestLegacyAliasACPAgentSelectedByController(t *testing.T) {
	cfg := config.Default()
	cfg.Agents["Native"] = config.AgentConfig{Name: "My Native ACP", Command: "my-acp-agent"}
	cfg.DefaultAgent = "Native"
	ctrl := NewAgentController(t.TempDir(), cfg, nil, nil, nil)
	if snap := ctrl.Snapshot(); snap.AgentID != "Native" {
		t.Fatalf("legacy-alias ACP agent must be selected, got %q", snap.AgentID)
	}
	if err := ctrl.SwitchAgent("dodo-native"); err != nil {
		t.Fatal(err)
	}
	if snap := ctrl.Snapshot(); snap.AgentID != config.NativeAgentID {
		t.Fatalf("dodo-native must switch to the built-in agent, got %q", snap.AgentID)
	}
}

func TestSubagentTerminalStatus(t *testing.T) {
	for outcome, want := range map[string]string{"completed": "done", "failed": "failed", "partial": "stopped", "cancelled": "stopped", "budget_exceeded": "stopped"} {
		a := NewAgentController(t.TempDir(), config.Default(), nil, nil, nil)
		a.handleHarnessEvent(harness.Event{Kind: harness.EventSubagentStart, SubagentID: "child", SubagentRole: "review", Text: "check"})
		a.handleHarnessEvent(harness.Event{Kind: harness.EventSubagentDone, SubagentID: "child", IsError: outcome == "cancelled" || outcome == "failed", Subagent: &harness.SubagentResult{Status: outcome}})
		item := a.Snapshot().Items[0]
		if item.ToolStatus != want || (want == "stopped" && !strings.Contains(item.Title, strings.ReplaceAll(outcome, "_", " "))) {
			t.Errorf("%s: %s %s", outcome, item.ToolStatus, item.Title)
		}
	}
}
