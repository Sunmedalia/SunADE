package eval

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"dodo/internal/agent/harness"
	"dodo/internal/agent/llm"
	"dodo/internal/config"
)

type replayStep struct {
	text      string
	toolCalls []llm.ContentPart
	usage     llm.Usage
	err       error
}

type replayProvider struct {
	mu    sync.Mutex
	id    string
	steps []replayStep
	idx   int
}

func (p *replayProvider) ID() string   { return p.id }
func (p *replayProvider) Kind() string { return "anthropic" }
func (p *replayProvider) Capabilities() llm.ProviderCapabilities {
	return llm.ProviderCapabilities{SupportsPromptCache: true, SupportsTools: true}
}

func (p *replayProvider) Stream(_ context.Context, _ llm.StreamRequest, onEvent func(llm.StreamEvent)) (llm.Usage, string, error) {
	p.mu.Lock()
	if p.idx >= len(p.steps) {
		p.mu.Unlock()
		return llm.Usage{}, "end_turn", nil
	}
	st := p.steps[p.idx]
	p.idx++
	p.mu.Unlock()

	if st.err != nil {
		return llm.Usage{}, "", st.err
	}
	if st.text != "" && onEvent != nil {
		onEvent(llm.StreamEvent{Kind: llm.EventTextDelta, Text: st.text})
	}
	for _, tc := range st.toolCalls {
		if onEvent != nil {
			onEvent(llm.StreamEvent{Kind: llm.EventToolCallStart, ToolCallID: tc.ToolCallID, ToolName: tc.ToolName})
			onEvent(llm.StreamEvent{Kind: llm.EventToolCallDone, ToolCallID: tc.ToolCallID, ToolName: tc.ToolName, Args: tc.Input})
		}
	}
	if len(st.toolCalls) > 0 {
		return st.usage, "tool_use", nil
	}
	return st.usage, "end_turn", nil
}

func TestDeterministicHarnessEvalSuite(t *testing.T) {
	t.Setenv("GOWORK", "off")
	t.Setenv("GOPROXY", "off")
	origGo := "package mathx\n\nfunc Mul(a, b int) int {\n\treturn a + b\n}\n"
	editArgs, _ := json.Marshal(map[string]any{
		"file_path":  "mathx.go",
		"old_string": "\treturn a + b", "new_string": "\treturn a * b",
	})

	scenarios := []Scenario{
		{
			Name:         "edit-bugfix-and-checkpoint",
			EditTargets:  []string{"mathx.go"},
			InitialFiles: map[string]string{"mathx.go": origGo},
			Prompt:       "Fix Mul in mathx.go",
			Provider: &replayProvider{
				id: "eval-mock",
				steps: []replayStep{
					{
						toolCalls: []llm.ContentPart{{Type: "tool_use", ToolCallID: "1", ToolName: "Read", Input: json.RawMessage(`{"file_path":"mathx.go"}`)}},
						usage:     llm.Usage{InputTokens: 200, CacheReadTokens: 800, OutputTokens: 25},
					},
					{
						toolCalls: []llm.ContentPart{{Type: "tool_use", ToolCallID: "2", ToolName: "Edit", Input: editArgs}},
						usage:     llm.Usage{InputTokens: 150, CacheReadTokens: 1000, OutputTokens: 35},
					},
					{
						text:  "Fixed Mul to return a * b.",
						usage: llm.Usage{InputTokens: 100, CacheReadTokens: 1100, OutputTokens: 15},
					},
				},
			},
			Verify: func(root string, sess *harness.Session, _ []harness.Event) error {
				data, err := os.ReadFile(filepath.Join(root, "mathx.go"))
				if err != nil {
					return err
				}
				if !strings.Contains(string(data), "return a * b") {
					return fmt.Errorf("expected fixed multiplication, got %q", string(data))
				}
				if len(sess.Checkpoints()) != 1 {
					return fmt.Errorf("expected 1 checkpoint, got %d", len(sess.Checkpoints()))
				}
				return nil
			},
		},
		{
			Name:         "plan-mode-blocks-writes",
			InitialFiles: map[string]string{"app.go": "package app\n"},
			Mode:         "plan",
			Prompt:       "Plan changes without editing",
			Provider: &replayProvider{
				id: "eval-mock",
				steps: []replayStep{
					{
						toolCalls: []llm.ContentPart{{Type: "tool_use", ToolCallID: "p1", ToolName: "Write", Input: json.RawMessage(`{"file_path":"app.go","content":"mutated"}`)}},
						usage:     llm.Usage{InputTokens: 100, OutputTokens: 20},
					},
					{
						toolCalls: []llm.ContentPart{{Type: "tool_use", ToolCallID: "p2", ToolName: "update_plan", Input: json.RawMessage(`{"entries":[{"content":"Inspect app.go","status":"completed"}]}`)}},
						usage:     llm.Usage{InputTokens: 120, CacheReadTokens: 500, OutputTokens: 20},
					},
					{text: "Plan ready."},
				},
			},
			Verify: func(root string, _ *harness.Session, _ []harness.Event) error {
				data, err := os.ReadFile(filepath.Join(root, "app.go"))
				if err != nil {
					return err
				}
				if string(data) != "package app\n" {
					return fmt.Errorf("plan mode allowed file mutation: %q", string(data))
				}
				return nil
			},
		},
		{
			Name:         "subagent-explore-delegation",
			InitialFiles: map[string]string{"service.go": "package svc\nfunc RunServer() error { return nil }\n"},
			Prompt:       "Locate RunServer using a subagent",
			Provider: &replayProvider{
				id: "eval-main",
				steps: []replayStep{
					{
						toolCalls: []llm.ContentPart{{Type: "tool_use", ToolCallID: "sa1", ToolName: "spawn_subagent", Input: json.RawMessage(`{"role":"explore","prompt":"find RunServer"}`)}},
						usage:     llm.Usage{InputTokens: 120, CacheReadTokens: 600, OutputTokens: 25},
					},
					{text: "RunServer is in service.go:2."},
				},
			},
			SubagentProvider: &replayProvider{
				id: "eval-fast",
				steps: []replayStep{
					{toolCalls: []llm.ContentPart{{Type: "tool_use", ToolCallID: "f1", ToolName: "Grep", Input: json.RawMessage(`{"pattern":"RunServer"}`)}}},
					{text: "Found RunServer at service.go:2"},
				},
			},
			SubagentModel: "claude-haiku-4",
			Verify: func(_ string, _ *harness.Session, events []harness.Event) error {
				sawSub := false
				for _, e := range events {
					if e.Kind == harness.EventSubagentDone && !e.IsError {
						sawSub = true
					}
				}
				if !sawSub {
					return fmt.Errorf("expected successful subagent completion event")
				}
				return nil
			},
		},
		{
			Name:         "context-overflow-auto-compaction",
			InitialFiles: map[string]string{"README.md": "# Demo\n"},
			Prompt:       "Summarize repo",
			Provider: &replayProvider{
				id: "eval-overflow",
				steps: []replayStep{
					{toolCalls: []llm.ContentPart{{Type: "tool_use", ToolCallID: "r1", ToolName: "Read", Input: json.RawMessage(`{"file_path":"README.md"}`)}}},
					{err: &llm.APIError{Provider: "eval-overflow", StatusCode: 400, Message: "maximum context length exceeded", Kind: llm.ErrContextOverflow}},
					{text: "## 1. User Goal\nSummarize README.md"},
					{text: "Demo repository summarized after automatic compaction."},
				},
			},
			Verify: func(_ string, _ *harness.Session, events []harness.Event) error {
				compacted := false
				for _, e := range events {
					if e.Kind == harness.EventCompacted {
						compacted = true
					}
				}
				if !compacted {
					return fmt.Errorf("expected automatic compaction event")
				}
				return nil
			},
		},
	}

	scenarios = append(scenarios, Scenario{
		Name:         "small-window-large-read",
		InitialFiles: map[string]string{"large.txt": strings.Repeat("large line with repeated words and numbers 1234567890\n", 350)},
		Prompt:       "Read large.txt and report its contents",
		ConfigOverride: func(c *config.NativeAgentConfig) {
			c.ContextWindow = 10000
			c.MaxOutputTokens = 2048
			c.CompactionThreshold = 0.5
		},
		Provider: &replayProvider{id: "eval-small", steps: []replayStep{
			{toolCalls: []llm.ContentPart{{Type: "tool_use", ToolName: "Read", ToolCallID: "large", Input: json.RawMessage(`{"file_path":"large.txt"}`)}}},
			{toolCalls: []llm.ContentPart{{Type: "tool_use", ToolName: "Read", ToolCallID: "last", Input: json.RawMessage(`{"file_path":"large.txt","offset":349,"limit":1}`)}}},
			{text: "Read large.txt and confirmed the final line."},
			{text: "The file contains repeated lines.", usage: llm.Usage{InputTokens: 120, CacheReadTokens: 500, CacheWriteTokens: 40}},
		}},
		Verify: func(_ string, sess *harness.Session, _ []harness.Event) error {
			metrics := sess.RequestMetrics()
			if metrics.ModelRequests != 3 || metrics.SummaryRequests != 1 || metrics.CompactionTokensBefore <= metrics.CompactionTokensAfter {
				return fmt.Errorf("expected one summary to reduce history: %+v", metrics)
			}
			return nil
		},
	})

	scenarios = append(scenarios, engineeringScenarios()...)
	report := RunSuite(context.Background(), scenarios)
	if report.Total < 20 {
		t.Fatal("missing scenarios")
	}
	if report.Passed != report.Total {
		t.Fatalf("eval suite failed (%d/%d):\n%s", report.Passed, report.Total, report.JSON())
	}
	for _, result := range report.Results {
		if result.Name == "plan-mode-blocks-writes" && result.ErrorKinds["permission"] != 1 {
			t.Fatalf("expected permission rejection: %+v", result)
		}
		m := result.RequestMetrics
		if m.ModelRequests == 0 || m.LastEstimatedInputTokens == 0 || m.EstimatedInputTokens < m.LastEstimatedInputTokens {
			t.Fatalf("missing model request telemetry for %s: %+v", result.Name, m)
		}
		if result.Name == "context-overflow-auto-compaction" && (m.OverflowRetries != 1 || m.ModelRequests != 3 || m.SummaryRequests != 1) {
			t.Fatalf("unexpected overflow metrics: %+v", m)
		}
		if result.Name == "small-window-large-read" && (result.CacheWriteTokens != 40 || result.ToolErrors != 0) {
			t.Fatalf("unexpected read or usage result: %+v", result)
		}
	}
	t.Log(report.JSON())
	if report.EditFirstPassRate != 1 {
		t.Fatal(report.JSON())
	}
	if report.MeanCacheHitRatio <= 0.5 {
		t.Fatalf("expected mean cache hit ratio > 0.5, got %.2f", report.MeanCacheHitRatio)
	}
	t.Logf("Eval suite passed (%d/%d, cache hit=%.1f%%, edit pass=%.0f%%)",
		report.Passed, report.Total, report.MeanCacheHitRatio*100, report.EditFirstPassRate*100)
}
