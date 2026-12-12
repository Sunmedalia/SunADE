package main

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"dodo/internal/daemon"
)

func TestInboxCLIOfflineSendListAckClearAndPath(t *testing.T) {
	inboxFile := filepath.Join(t.TempDir(), "inbox.jsonl")

	// 1. Send two messages (broadcast from claude, direct to codex from human).
	var out bytes.Buffer
	code, err := runInboxCLIWithGlobals(muxGlobalOpts{}, []string{
		"send", "--inbox-file", inboxFile, "--from", "claude", "--to", "*", "Build succeeded",
	}, muxCLIEnv{Stdout: &out, Stderr: &out})
	if err != nil || code != 0 || !strings.Contains(out.String(), "Posted inbox #1") {
		t.Fatalf("inbox send 1 failed: code=%d err=%v out=%q", code, err, out.String())
	}

	out.Reset()
	code, err = runInboxCLIWithGlobals(muxGlobalOpts{}, []string{
		"send", "--inbox-file", inboxFile, "--from", "human", "--to", "@codex", "Please review PR #13",
	}, muxCLIEnv{Stdout: &out, Stderr: &out})
	if err != nil || code != 0 {
		t.Fatalf("inbox send 2 failed: code=%d err=%v", code, err)
	}

	// 2. List unread for codex in JSON format.
	out.Reset()
	code, err = runInboxCLIWithGlobals(muxGlobalOpts{JSON: true}, []string{
		"list", "--inbox-file", inboxFile, "--to", "codex", "--unread",
	}, muxCLIEnv{Stdout: &out, Stderr: &out})
	if err != nil || code != 0 {
		t.Fatalf("inbox list failed: code=%d err=%v", code, err)
	}
	var listResp daemon.MuxInboxResponse
	if err := json.Unmarshal(out.Bytes(), &listResp); err != nil {
		t.Fatalf("unmarshal list json failed: %v\n%s", err, out.String())
	}
	if len(listResp.Messages) != 2 || listResp.Unread != 2 {
		t.Fatalf("expected 2 unread messages for codex, got %+v", listResp)
	}

	// 3. Ack for codex -> codex has 0 unread, human still has 1 unread (claude's broadcast).
	out.Reset()
	code, err = runInboxCLIWithGlobals(muxGlobalOpts{}, []string{
		"ack", "--inbox-file", inboxFile, "--reader", "codex", "--all",
	}, muxCLIEnv{Stdout: &out, Stderr: &out})
	if err != nil || code != 0 || !strings.Contains(out.String(), "Marked 2 message(s)") {
		t.Fatalf("inbox ack failed: code=%d err=%v out=%q", code, err, out.String())
	}

	out.Reset()
	code, err = runInboxCLIWithGlobals(muxGlobalOpts{JSON: true}, []string{
		"list", "--inbox-file", inboxFile, "--unread", "--reader", "human",
	}, muxCLIEnv{Stdout: &out, Stderr: &out})
	if err != nil || code != 0 {
		t.Fatalf("inbox list human failed: code=%d err=%v", code, err)
	}
	var humanResp daemon.MuxInboxResponse
	_ = json.Unmarshal(out.Bytes(), &humanResp)
	if len(humanResp.Messages) != 1 || humanResp.Messages[0].From != "claude" {
		t.Fatalf("expected human still to see 1 unread broadcast from claude, got %+v", humanResp)
	}

	// 4. Clear inbox.
	out.Reset()
	code, err = runInboxCLIWithGlobals(muxGlobalOpts{}, []string{
		"clear", "--inbox-file", inboxFile,
	}, muxCLIEnv{Stdout: &out, Stderr: &out})
	if err != nil || code != 0 || !strings.Contains(out.String(), "Cleared 2") {
		t.Fatalf("inbox clear failed: code=%d err=%v out=%q", code, err, out.String())
	}
}
