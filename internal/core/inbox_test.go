package core

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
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

func TestMuxInboxClearWorkspaceScopingOnline(t *testing.T) {
	dir := t.TempDir()
	mgr := NewWorkspaceManager(ManagerOptions{
		Root:        dir,
		Config:      config.Default(),
		InboxPath:   filepath.Join(dir, "inbox.jsonl"),
		SkipTermPTY: true,
	})
	defer mgr.Close()

	ws1 := mgr.ActiveWorkspace()
	ws2, _ := mgr.CreateSharedWorkspace("second", PaneAgent)

	mgr.PostInbox(inbox.Message{WorkspaceID: ws1.ID, From: "claude", Title: "ws1 msg"})
	mgr.PostInbox(inbox.Message{WorkspaceID: ws2.ID, From: "codex", Title: "ws2 msg"})

	// Active workspace is ws2; clear with AllWorkspaces=false must clear ONLY ws2 and keep ws1.
	raw, err := mgr.HandleControlRPC(context.Background(), daemon.ActionMuxInbox, mustMarshal(t, daemon.MuxInboxRequest{
		Action:        "clear",
		AllWorkspaces: false,
	}))
	if err != nil {
		t.Fatalf("mux.inbox clear active workspace failed: %v", err)
	}
	var res daemon.MuxInboxResponse
	_ = json.Unmarshal(raw, &res)
	if res.Affected != 1 {
		t.Fatalf("expected 1 message cleared for ws2, got %+v", res)
	}
	rem := mgr.ListInbox(inbox.Filter{})
	if len(rem) != 1 || rem[0].WorkspaceID != ws1.ID || rem[0].Title != "ws1 msg" {
		t.Fatalf("expected ws1 message preserved after clearing ws2, got %+v", rem)
	}

	// Re-add ws2 message and explicitly clear ws1 via WorkspaceID -> preserves ws2.
	mgr.PostInbox(inbox.Message{WorkspaceID: ws2.ID, From: "codex", Title: "ws2 msg 2"})
	if _, err := mgr.HandleControlRPC(context.Background(), daemon.ActionMuxInbox, mustMarshal(t, daemon.MuxInboxRequest{
		Action:        "clear",
		WorkspaceID:   ws1.ID,
		AllWorkspaces: false,
	})); err != nil {
		t.Fatalf("mux.inbox clear ws1 failed: %v", err)
	}
	rem = mgr.ListInbox(inbox.Filter{})
	if len(rem) != 1 || rem[0].WorkspaceID != ws2.ID {
		t.Fatalf("expected ws2 message preserved after clearing ws1, got %+v", rem)
	}

	// Clear with AllWorkspaces=true clears everything.
	mgr.PostInbox(inbox.Message{WorkspaceID: ws1.ID, From: "claude", Title: "ws1 msg 2"})
	if _, err := mgr.HandleControlRPC(context.Background(), daemon.ActionMuxInbox, mustMarshal(t, daemon.MuxInboxRequest{
		Action:        "clear",
		AllWorkspaces: true,
	})); err != nil {
		t.Fatalf("mux.inbox clear --all failed: %v", err)
	}
	if rem := mgr.ListInbox(inbox.Filter{}); len(rem) != 0 {
		t.Fatalf("expected empty inbox after AllWorkspaces=true clear, got %+v", rem)
	}
}

func TestMuxInboxSendExplicitWorkspaceAndNonInjectingAgentPreservesUnread(t *testing.T) {
	dir := t.TempDir()
	mgr := NewWorkspaceManager(ManagerOptions{
		Root:        dir,
		Config:      config.Default(),
		InboxPath:   filepath.Join(dir, "inbox.jsonl"),
		SkipTermPTY: true,
	})
	defer mgr.Close()

	ws1 := mgr.ActiveWorkspace()
	ws1Pane := ws1.ActivePane()
	ws2, _ := mgr.CreateSharedWorkspace("second", PaneAgent)

	// Send with explicit WorkspaceID=ws2.ID while Target points to ws1Pane -> must keep ws2.ID!
	raw, err := mgr.HandleControlRPC(context.Background(), daemon.ActionMuxInbox, mustMarshal(t, daemon.MuxInboxRequest{
		Action:      "send",
		Target:      fmt.Sprintf("%%%d", ws1Pane.ID),
		WorkspaceID: ws2.ID,
		From:        "claude",
		To:          "codex",
		Body:        "targeted for ws2",
	}))
	if err != nil {
		t.Fatalf("mux.inbox send failed: %v", err)
	}
	var sendResp daemon.MuxInboxResponse
	_ = json.Unmarshal(raw, &sendResp)
	if sendResp.Message == nil || sendResp.Message.WorkspaceID != ws2.ID {
		t.Fatalf("expected explicit WorkspaceID=%d preserved over Target, got %+v", ws2.ID, sendResp.Message)
	}

	// Turn-start hook for cursor (which does not inject additionalContext by default) must NOT ack @cursor unread messages.
	mgr.PostInbox(inbox.Message{WorkspaceID: ws2.ID, From: "claude", To: "cursor", Title: "for cursor"})
	cursorHookRaw, err := mgr.HandleControlRPC(context.Background(), daemon.ActionMuxHook, mustMarshal(t, daemon.MuxHookRequest{
		Agent: "cursor",
		Event: "UserPromptSubmit",
	}))
	if err != nil {
		t.Fatalf("mux.hook cursor failed: %v", err)
	}
	var cursorHookResp daemon.MuxHookResponse
	_ = json.Unmarshal(cursorHookRaw, &cursorHookResp)
	if cursorHookResp.AdditionalContext != "" {
		t.Fatalf("expected no AdditionalContext for cursor, got %q", cursorHookResp.AdditionalContext)
	}
	if unread := mgr.UnreadInboxCount("cursor", ws2.ID); unread != 1 {
		t.Fatalf("expected cursor direct message to remain unread (1), got %d", unread)
	}

	// Even for claude, explicit AcceptContext=false must preserve unread; subsequent default call injects once.
	mgr.PostInbox(inbox.Message{WorkspaceID: ws2.ID, From: "codex", To: "claude", Title: "for claude"})
	noCtx := false
	claudeNoCtxRaw, err := mgr.HandleControlRPC(context.Background(), daemon.ActionMuxHook, mustMarshal(t, daemon.MuxHookRequest{
		Agent:         "claude",
		Event:         "UserPromptSubmit",
		AcceptContext: &noCtx,
	}))
	if err != nil {
		t.Fatalf("mux.hook claude AcceptContext=false failed: %v", err)
	}
	var claudeNoCtxResp daemon.MuxHookResponse
	_ = json.Unmarshal(claudeNoCtxRaw, &claudeNoCtxResp)
	if claudeNoCtxResp.AdditionalContext != "" || mgr.UnreadInboxCount("claude", ws2.ID) != 1 {
		t.Fatalf("expected AcceptContext=false to preserve claude unread, resp=%+v unread=%d", claudeNoCtxResp, mgr.UnreadInboxCount("claude", ws2.ID))
	}
	claudeOnceRaw, err := mgr.HandleControlRPC(context.Background(), daemon.ActionMuxHook, mustMarshal(t, daemon.MuxHookRequest{
		Agent: "claude",
		Event: "UserPromptSubmit",
	}))
	if err != nil {
		t.Fatalf("mux.hook claude failed: %v", err)
	}
	var claudeOnceResp daemon.MuxHookResponse
	_ = json.Unmarshal(claudeOnceRaw, &claudeOnceResp)
	if !strings.Contains(claudeOnceResp.AdditionalContext, "for claude") {
		t.Fatalf("expected claude to receive direct context once, got %+v", claudeOnceResp)
	}
	claudeSecondRaw, _ := mgr.HandleControlRPC(context.Background(), daemon.ActionMuxHook, mustMarshal(t, daemon.MuxHookRequest{
		Agent: "claude",
		Event: "UserPromptSubmit",
	}))
	var claudeSecondResp daemon.MuxHookResponse
	_ = json.Unmarshal(claudeSecondRaw, &claudeSecondResp)
	if claudeSecondResp.AdditionalContext != "" {
		t.Fatalf("expected second claude prompt not to re-inject acked message, got %q", claudeSecondResp.AdditionalContext)
	}

	// Gemini BeforeAgent also injects once and acks.
	mgr.PostInbox(inbox.Message{WorkspaceID: ws2.ID, From: "codex", To: "gemini", Title: "for gemini"})
	gemOnceRaw, err := mgr.HandleControlRPC(context.Background(), daemon.ActionMuxHook, mustMarshal(t, daemon.MuxHookRequest{
		Agent: "gemini",
		Event: "BeforeAgent",
	}))
	if err != nil {
		t.Fatalf("mux.hook gemini failed: %v", err)
	}
	var gemOnceResp daemon.MuxHookResponse
	_ = json.Unmarshal(gemOnceRaw, &gemOnceResp)
	if !strings.Contains(gemOnceResp.AdditionalContext, "for gemini") {
		t.Fatalf("expected gemini to receive direct context once, got %+v", gemOnceResp)
	}
	gemSecondRaw, _ := mgr.HandleControlRPC(context.Background(), daemon.ActionMuxHook, mustMarshal(t, daemon.MuxHookRequest{
		Agent: "gemini",
		Event: "BeforeAgent",
	}))
	var gemSecondResp daemon.MuxHookResponse
	_ = json.Unmarshal(gemSecondRaw, &gemSecondResp)
	if gemSecondResp.AdditionalContext != "" {
		t.Fatalf("expected second gemini BeforeAgent not to re-inject acked message, got %q", gemSecondResp.AdditionalContext)
	}
}

func TestMuxInboxSendPersistenceFailureReturnsErrorAndPublishesNoEvent(t *testing.T) {
	dir := t.TempDir()
	inboxPath := filepath.Join(dir, "inbox.jsonl")
	mgr := NewWorkspaceManager(ManagerOptions{
		Root:        dir,
		Config:      config.Default(),
		InboxPath:   inboxPath,
		SkipTermPTY: true,
	})
	defer mgr.Close()

	evCh, unsub := mgr.events.Subscribe(0, 16)
	defer unsub()

	// Replace the JSONL file path with a directory of the same name to force disk failure.
	_ = os.Remove(inboxPath)
	if err := os.Mkdir(inboxPath, 0o700); err != nil {
		t.Fatal(err)
	}

	_, err := mgr.HandleControlRPC(context.Background(), daemon.ActionMuxInbox, mustMarshal(t, daemon.MuxInboxRequest{
		Action: "send",
		From:   "claude",
		Body:   "must fail on disk error",
	}))
	if err == nil {
		t.Fatal("expected mux.inbox send to return an error when inbox path is replaced by a directory")
	}

	// Ensure no inbox.message event was published.
	select {
	case ev := <-evCh:
		if ev.Type == "inbox.message" {
			t.Fatalf("expected no inbox.message event on persistence failure, got %+v", ev)
		}
	case <-time.After(50 * time.Millisecond):
	}

	// Ensure failed message was not committed to in-memory store.
	if msgs := mgr.ListInbox(inbox.Filter{}); len(msgs) != 0 {
		t.Fatalf("expected in-memory inbox unchanged (0 msgs) on persistence failure, got %+v", msgs)
	}

	// Also ensure mux.inbox ack [0] returns an error rather than marking all read.
	if _, err := mgr.HandleControlRPC(context.Background(), daemon.ActionMuxInbox, mustMarshal(t, daemon.MuxInboxRequest{
		Action: "ack",
		Reader: "human",
		IDs:    []uint64{0},
	})); err == nil {
		t.Fatal("expected mux.inbox ack with ID 0 to fail")
	}
}
