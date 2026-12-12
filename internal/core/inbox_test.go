package core

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dodo/internal/agent/tools"
	"dodo/internal/config"
	"dodo/internal/daemon"
	"dodo/internal/inbox"
)

func TestHookAutoDeliversHighSignalEventsAndTargetedAdditionalContext(t *testing.T) {
	dir := t.TempDir()
	inboxPath := filepath.Join(dir, "inbox.jsonl")
	mgr := NewWorkspaceManager(ManagerOptions{
		Root:        dir,
		Config:      config.Default(),
		InboxPath:   inboxPath,
		SkipTermPTY: true,
	})
	defer mgr.Close()

	termPane := mgr.FocusKind(PaneTerminal)
	evCh, unsub := mgr.events.Subscribe(0, 32)
	defer unsub()

	// 1. High-frequency PreToolUse must NOT auto-deliver to inbox.
	raw, err := mgr.HandleControlRPC(context.Background(), daemon.ActionMuxHook, mustMarshal(t, daemon.MuxHookRequest{
		Target:  "%" + intToStr(termPane.ID),
		Agent:   "claude",
		Event:   "PreToolUse",
		Tool:    "Read",
		Message: "main.go",
	}))
	if err != nil {
		t.Fatal(err)
	}
	var preResp daemon.MuxHookResponse
	_ = json.Unmarshal(raw, &preResp)
	if preResp.InboxID != 0 {
		t.Fatalf("expected PreToolUse not to spam inbox, got InboxID=%d", preResp.InboxID)
	}
	if len(mgr.ListInbox(inbox.Filter{})) != 0 {
		t.Fatal("expected empty inbox after noisy PreToolUse")
	}

	// 2. High-signal Stop hook DOES auto-deliver to inbox and increments UnreadInbox.
	raw, err = mgr.HandleControlRPC(context.Background(), daemon.ActionMuxHook, mustMarshal(t, daemon.MuxHookRequest{
		Target:  "%" + intToStr(termPane.ID),
		Agent:   "claude",
		Event:   "Stop",
		Message: "Finished refactoring auth middleware",
	}))
	if err != nil {
		t.Fatal(err)
	}
	var stopResp daemon.MuxHookResponse
	_ = json.Unmarshal(raw, &stopResp)
	if stopResp.InboxID == 0 {
		t.Fatalf("expected Stop hook to deliver to inbox, got %+v", stopResp)
	}
	if g := mgr.GlobalStats(); g.UnreadInbox != 1 {
		t.Fatalf("expected UnreadInbox=1, got %+v", g)
	}

	// Verify inbox.message event emitted on muxEventBus.
	gotInboxEv := false
	deadline := time.After(500 * time.Millisecond)
	for !gotInboxEv {
		select {
		case ev := <-evCh:
			if ev.Type == "inbox.message" {
				gotInboxEv = true
			}
		case <-deadline:
			t.Fatal("timed out waiting for inbox.message mux event")
		}
	}

	// 3. Another harness (codex) sends a direct message to @claude via mux.inbox RPC.
	sendRaw, err := mgr.HandleControlRPC(context.Background(), daemon.ActionMuxInbox, mustMarshal(t, daemon.MuxInboxRequest{
		Action: "send",
		From:   "codex",
		To:     "@claude",
		Body:   "Please fix nil check on line 42",
	}))
	if err != nil {
		t.Fatalf("mux.inbox send failed: %v", err)
	}
	var sendRes daemon.MuxInboxResponse
	_ = json.Unmarshal(sendRaw, &sendRes)
	if !sendRes.OK || sendRes.Message == nil || sendRes.Message.To != "claude" {
		t.Fatalf("unexpected mux.inbox send response: %+v", sendRes)
	}

	// 4. Claude triggers UserPromptSubmit -> receives AdditionalContext ONLY for its unread direct message, and auto-acks it.
	raw, err = mgr.HandleControlRPC(context.Background(), daemon.ActionMuxHook, mustMarshal(t, daemon.MuxHookRequest{
		Target: "%" + intToStr(termPane.ID),
		Agent:  "claude",
		Event:  "UserPromptSubmit",
	}))
	if err != nil {
		t.Fatal(err)
	}
	var submitResp daemon.MuxHookResponse
	_ = json.Unmarshal(raw, &submitResp)
	if !strings.Contains(submitResp.AdditionalContext, "Please fix nil check on line 42") {
		t.Fatalf("expected direct @claude message injected as AdditionalContext, got %q", submitResp.AdditionalContext)
	}
	if strings.Contains(submitResp.AdditionalContext, "Finished refactoring auth middleware") {
		t.Fatalf("broadcast message should not be injected as direct AdditionalContext: %q", submitResp.AdditionalContext)
	}

	// Second UserPromptSubmit does not re-inject the already-acked message.
	raw, err = mgr.HandleControlRPC(context.Background(), daemon.ActionMuxHook, mustMarshal(t, daemon.MuxHookRequest{
		Target: "%" + intToStr(termPane.ID),
		Agent:  "claude",
		Event:  "UserPromptSubmit",
	}))
	if err != nil {
		t.Fatal(err)
	}
	var submitResp2 daemon.MuxHookResponse
	_ = json.Unmarshal(raw, &submitResp2)
	if submitResp2.AdditionalContext != "" {
		t.Fatalf("expected no duplicate AdditionalContext after auto-ack, got %q", submitResp2.AdditionalContext)
	}

	// 5. Native agent Inbox tool handler can list and post messages through WorkspaceManager.
	ws := mgr.ActiveWorkspace()
	out, err := mgr.handleAgentInboxTool(context.Background(), ws.ID, ws.ActivePaneID, "dodo", tools.InboxRequest{
		Action:  "send",
		To:      "codex",
		Message: "Tests are green",
	})
	if err != nil || !strings.Contains(out, "dodo -> codex") {
		t.Fatalf("native Inbox tool send failed: out=%q err=%v", out, err)
	}
	listOut, err := mgr.handleAgentInboxTool(context.Background(), ws.ID, ws.ActivePaneID, "codex", tools.InboxRequest{
		Action:     "list",
		UnreadOnly: true,
	})
	if err != nil || !strings.Contains(listOut, "Tests are green") {
		t.Fatalf("native Inbox tool list for codex failed: out=%q err=%v", listOut, err)
	}
}
