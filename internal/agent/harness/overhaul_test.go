package harness

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dodo/internal/agent"
	"dodo/internal/agent/llm"
	"dodo/internal/agent/tools"
	"dodo/internal/config"
)

func TestSessionSetLeafPersistsAcrossReload(t *testing.T) {
	dir := t.TempDir()
	store, err := OpenSessionStore(dir, "ws-key", "sess-leaf")
	if err != nil {
		t.Fatal(err)
	}
	m1 := llm.Message{Role: llm.RoleUser, Parts: []llm.ContentPart{{Type: "text", Text: "first"}}}
	n1, err := store.Append(SessionNode{Kind: NodeMessage, Message: &m1})
	if err != nil {
		t.Fatal(err)
	}
	m2 := llm.Message{Role: llm.RoleAssistant, Parts: []llm.ContentPart{{Type: "text", Text: "second"}}}
	if _, err := store.Append(SessionNode{Kind: NodeMessage, Message: &m2}); err != nil {
		t.Fatal(err)
	}
	if !store.SetLeaf(n1.ID) {
		t.Fatal("SetLeaf failed")
	}

	reloaded, err := OpenSessionStore(dir, "ws-key", "sess-leaf")
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.LeafID() != n1.ID {
		t.Fatalf("expected persisted leaf %q after reload, got %q", n1.ID, reloaded.LeafID())
	}
	if msgs := reloaded.ActiveMessages(); len(msgs) != 1 || msgs[0].Parts[0].Text != "first" {
		t.Fatalf("unexpected active messages after reload: %+v", msgs)
	}
}

func TestGuardrailsExtractFilePathTargetAndFallbackSummary(t *testing.T) {
	if got := extractTarget(json.RawMessage(`{"file_path":"src/app.go"}`)); got != "src/app.go" {
		t.Fatalf("expected file_path target, got %q", got)
	}
	if got := extractTarget(json.RawMessage(`{"pattern":"TODO"}`)); got != "TODO" {
		t.Fatalf("expected pattern target, got %q", got)
	}
	summary := BuildExtractiveFallbackSummary([]llm.Message{
		{Role: llm.RoleUser, Parts: []llm.ContentPart{{Type: "text", Text: "fix bug"}}},
		{Role: llm.RoleAssistant, Parts: []llm.ContentPart{{Type: "tool_use", ToolName: "Edit", Input: json.RawMessage(`{"file_path":"internal/main.go"}`)}}},
	}, "")
	if !strings.Contains(summary, "internal/main.go") {
		t.Fatalf("expected fallback summary to capture file_path, got:\n%s", summary)
	}
}

func TestCheckCommandAllowsCdAndModernRunners(t *testing.T) {
	var v verification
	v.edited = true
	for _, cmd := range []string{
		"cd web && npx vitest run",
		"CGO_ENABLED=0 go test ./...",
		"pytest -q",
		"tsc --noEmit",
	} {
		v.result = ""
		v.observe(tools.ToolOutput{Metadata: map[string]any{"executedCommand": cmd}})
		if v.result != "passed" {
			t.Fatalf("expected %q to be recognized as check command, got %q", cmd, v.result)
		}
	}
	// Compound command after check must still be rejected.
	v.result = ""
	v.observe(tools.ToolOutput{Metadata: map[string]any{"executedCommand": "go test ./... && rm -rf tmp"}})
	if v.result != "" {
		t.Fatalf("expected trailing compound command to be ignored, got %q", v.result)
	}
}

type thinkingSeqProvider struct{}

func (p *thinkingSeqProvider) ID() string   { return "stub" }
func (p *thinkingSeqProvider) Kind() string { return "openai-chat" }
func (p *thinkingSeqProvider) Capabilities() llm.ProviderCapabilities {
	return llm.ProviderCapabilities{SupportsThinking: true, SupportsTools: true}
}
func (p *thinkingSeqProvider) Stream(_ context.Context, _ llm.StreamRequest, onEvent func(llm.StreamEvent)) (llm.Usage, string, error) {
	onEvent(llm.StreamEvent{Kind: llm.EventThinkingDelta, Text: "reasoning..."})
	time.Sleep(15 * time.Millisecond)
	onEvent(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "final answer"})
	return llm.Usage{InputTokens: 10, OutputTokens: 5}, "end_turn", nil
}

func TestThinkingDoneEmitsBeforeTextDeltaAndEffortMemoryCommands(t *testing.T) {
	root := t.TempDir()
	_ = os.WriteFile(filepath.Join(root, "AGENTS.md"), []byte("# Guide\n"), 0644)
	var kinds []EventKind
	var lastText string
	sess, err := NewSession(Options{
		Interactive:   false, // verify EventThinkingDone also fires outside interactive TUI
		WorkspaceKey:  root,
		SessionDir:    t.TempDir(),
		CheckpointDir: t.TempDir(),
		Config:        config.DefaultNativeAgentConfig(),
		ProviderID:    "stub",
		Provider:      &thinkingSeqProvider{},
		Model:         "gpt-5",
		Host:          agent.NewLocalHostEnv(root, false, false),
		OnEvent: func(ev Event) {
			kinds = append(kinds, ev.Kind)
			if ev.Text != "" {
				lastText = ev.Text
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	if _, err := sess.Prompt(context.Background(), "hello", nil, nil); err != nil {
		t.Fatal(err)
	}
	doneIdx, textIdx := -1, -1
	for i, k := range kinds {
		if k == EventThinkingDone && doneIdx < 0 {
			doneIdx = i
		}
		if k == EventTextDelta && textIdx < 0 {
			textIdx = i
		}
	}
	if doneIdx < 0 || textIdx < 0 || doneIdx >= textIdx {
		t.Fatalf("expected EventThinkingDone before EventTextDelta, got kinds=%v", kinds)
	}

	if _, err := sess.Prompt(context.Background(), "/effort high", nil, nil); err != nil {
		t.Fatal(err)
	}
	if sess.ReasoningEffort() != "high" {
		t.Fatalf("expected effort high, got %q", sess.ReasoningEffort())
	}

	if _, err := sess.Prompt(context.Background(), "/memory", nil, nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(lastText, "AGENTS.md") {
		t.Fatalf("expected /memory to list AGENTS.md, got %q", lastText)
	}
}
