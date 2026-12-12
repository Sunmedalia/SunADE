package harness

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dodo/internal/acp"
	"dodo/internal/agent"
	"dodo/internal/agent/llm"
	"dodo/internal/config"
)

func TestResumeRepairsIncompleteToolBatchWithoutReplaying(t *testing.T) {
	dir, root := t.TempDir(), t.TempDir()
	store, err := OpenSessionStore(dir, root, "old-session")
	if err != nil {
		t.Fatal(err)
	}
	appendMessage := func(role llm.Role, parts ...llm.ContentPart) SessionNode {
		t.Helper()
		node, err := store.Append(SessionNode{Kind: NodeMessage, Message: &llm.Message{Role: role, Parts: parts}})
		if err != nil {
			t.Fatal(err)
		}
		return node
	}
	user := appendMessage(llm.RoleUser, llm.ContentPart{Type: "text", Text: "initial request"})
	appendMessage(llm.RoleAssistant,
		toolCall("confirmed", "Read", `{"file_path":"before.txt"}`),
		toolCall("interrupted", "Write", `{"file_path":"must-not-exist","content":"unknown"}`),
	)
	result := llm.ContentPart{Type: "tool_result", ToolCallID: "confirmed", ToolName: "Read", Text: "confirmed old result"}
	partial := appendMessage(llm.RoleTool, result)
	appendMessage(llm.RoleAssistant, toolCall("also-interrupted", "Read", `{"file_path":"other.txt"}`))

	file, err := os.OpenFile(store.Path(), os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	_, writeErr := fmt.Fprint(file, `{"id":"torn","kind":"message","parentId":`)
	if err := errors.Join(writeErr, file.Close()); err != nil {
		t.Fatal(err)
	}

	provider := &scriptedProvider{id: "mock", steps: []scriptedStep{{text: "continued"}}}
	sess, err := NewSession(Options{
		Host: agent.NewLocalHostEnv(root, false, true), SessionID: store.SessionID(), SessionDir: dir,
		CheckpointDir: t.TempDir(), ScratchDir: t.TempDir(), Config: config.DefaultNativeAgentConfig(),
		ProviderID: provider.ID(), Provider: provider, Model: "claude-sonnet-4-5",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	if stop, err := sess.Prompt(context.Background(), "continue", nil, nil); err != nil || stop != acp.StopReasonEndTurn {
		t.Fatalf("resume = (%q, %v)", stop, err)
	}
	if _, err := os.Stat(filepath.Join(root, "must-not-exist")); !os.IsNotExist(err) {
		t.Fatalf("interrupted write replayed: %v", err)
	}
	request := provider.requests[0]
	if len(request.Messages) != 6 || request.Messages[5].Parts[0].Text != "continue" {
		t.Fatalf("resume lost the latest input or a tool result: %+v", request.Messages)
	}
	results := request.Messages[2].Parts
	if len(results) != 2 || results[0].ToolCallID != result.ToolCallID || results[0].Text != result.Text || results[0].IsError ||
		results[1].ToolCallID != "interrupted" || !results[1].IsError || !strings.Contains(results[1].Text, "outcome unknown") {
		t.Fatalf("repaired partial batch: %+v", results)
	}
	if got := request.Messages[4].Parts; len(got) != 1 || got[0].ToolCallID != "also-interrupted" || !got[0].IsError {
		t.Fatalf("repaired missing batch: %+v", got)
	}

	reopened, err := OpenSessionStore(dir, root, store.SessionID())
	if err != nil {
		t.Fatal(err)
	}
	nodes := reopened.Nodes()
	if len(nodes) != 6 || nodes[4].Message.Parts[0].Text != "continue" || len(nodes[2].Message.Parts) != 1 {
		t.Fatalf("unexpected journal after resuming: %+v", nodes)
	}
	fork, err := reopened.Fork(dir, root, partial.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := fork.ActiveMessages(); len(got) != 3 || len(got[2].Parts) != 2 {
		t.Fatalf("fork did not reconstruct the partial exchange: %+v", got)
	}
	if err := reopened.SetLeaf(user.ID); err != nil {
		t.Fatal(err)
	}
	if got := reopened.ActiveMessages(); len(got) != 1 || got[0].Parts[0].Text != "initial request" {
		t.Fatalf("branch rewind did not restore original history: %+v", got)
	}
}

func TestFailedTurnPersistsCheckpointAndSingleTerminalEvent(t *testing.T) {
	root := t.TempDir()
	provider := &scriptedProvider{id: "mock", steps: []scriptedStep{
		{toolCalls: []llm.ContentPart{toolCall("write", "Write", `{"file_path":"created.txt","content":"partial work"}`)}},
		{err: errors.New("permanent model failure")},
	}}
	var events []Event
	sess := newTestSession(t, agent.NewLocalHostEnv(root, false, true), provider, config.DefaultNativeAgentConfig(), func(ev Event) {
		events = append(events, ev)
	})
	if stop, err := sess.Prompt(context.Background(), "create a file", nil, nil); stop != "error" || err == nil {
		t.Fatalf("Prompt = (%q, %v)", stop, err)
	}
	checkpoints := sess.Checkpoints()
	if len(checkpoints) != 1 {
		t.Fatalf("checkpoints = %+v", checkpoints)
	}
	nodes := sess.Store().Nodes()
	last := nodes[len(nodes)-1]
	if last.Kind != NodeCheckpoint || last.CheckpointID != checkpoints[0].ID {
		t.Fatalf("last session node = %+v", last)
	}
	done := 0
	for _, ev := range events {
		if ev.Kind == EventTurnDone {
			done++
			if ev.TurnID != events[0].TurnID || !ev.IsError || ev.StopReason != "error" {
				t.Fatalf("terminal event = %+v", ev)
			}
		}
	}
	if done != 1 || events[len(events)-1].Kind != EventTurnDone {
		t.Fatalf("expected one terminal event at the end, got %+v", events)
	}
	if _, err := sess.Rewind(context.Background(), checkpoints[0].ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "created.txt")); !os.IsNotExist(err) {
		t.Fatalf("checkpoint did not remove created file: %v", err)
	}
}

func TestSummaryRequestFitsSmallWindow(t *testing.T) {
	cfg := config.DefaultNativeAgentConfig()
	cfg.ContextWindow = 8192
	cfg.MaxOutputTokens = 4096
	prov := &scriptedProvider{id: "mock", steps: []scriptedStep{{text: "handoff"}}}
	sess := newTestSession(t, agent.NewLocalHostEnv(t.TempDir(), false, true), prov, cfg, nil)
	for i := range 30 {
		msg := llm.Message{Role: llm.RoleUser, Parts: []llm.ContentPart{{
			Type: "text", Text: fmt.Sprintf("message %d %s", i, strings.Repeat("上下文", 400)),
		}}}
		if _, err := sess.Store().Append(SessionNode{Kind: NodeMessage, Message: &msg}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := sess.Compact(context.Background()); err != nil {
		t.Fatal(err)
	}
	req := prov.requests[0]
	input := llm.EstimateMessagesTokens(req)
	t.Logf("summary estimate=%d, output reserve=%d, context window=%d", input, req.MaxOutputTokens, cfg.ContextWindow)
	if input+req.MaxOutputTokens > cfg.ContextWindow || !strings.Contains(req.Messages[0].Parts[0].Text, "message 0 ") {
		t.Fatal("summary exceeded its window or lost the initial goal")
	}
}

func TestCancelledTurnHasOneTerminalEvent(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var terminal []Event
	prov := &scriptedProvider{id: "mock"}
	sess := newTestSession(t, agent.NewLocalHostEnv(t.TempDir(), false, true), prov, config.DefaultNativeAgentConfig(), func(ev Event) {
		switch ev.Kind {
		case EventTurnStart:
			cancel()
		case EventTurnDone:
			terminal = append(terminal, ev)
		}
	})
	stop, err := sess.Prompt(ctx, "cancel", nil, nil)
	if err != nil || stop != acp.StopReasonCancelled || len(terminal) != 1 || terminal[0].StopReason != stop || len(prov.requests) != 0 {
		t.Fatalf("Prompt = (%s, %v), terminal events = %+v, requests = %d", stop, err, terminal, len(prov.requests))
	}
}
