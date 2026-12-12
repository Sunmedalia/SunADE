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

	// 4. Clear inbox explicitly with --all.
	out.Reset()
	code, err = runInboxCLIWithGlobals(muxGlobalOpts{}, []string{
		"clear", "--all", "--inbox-file", inboxFile,
	}, muxCLIEnv{Stdout: &out, Stderr: &out})
	if err != nil || code != 0 || !strings.Contains(out.String(), "Cleared 2") {
		t.Fatalf("inbox clear failed: code=%d err=%v out=%q", code, err, out.String())
	}
}

func TestInboxCLIClearWorkspaceScopingOffline(t *testing.T) {
	t.Setenv("DODO_WORKSPACE_ID", "")
	inboxFile := filepath.Join(t.TempDir(), "inbox-clear.jsonl")

	var out bytes.Buffer
	if code, err := runInboxCLIWithGlobals(muxGlobalOpts{}, []string{
		"send", "--inbox-file", inboxFile, "--workspace", "1", "--from", "claude", "ws1 message",
	}, muxCLIEnv{Stdout: &out, Stderr: &out}); err != nil || code != 0 {
		t.Fatalf("seed ws1 failed: code=%d err=%v", code, err)
	}
	if code, err := runInboxCLIWithGlobals(muxGlobalOpts{}, []string{
		"send", "--inbox-file", inboxFile, "--workspace", "2", "--from", "codex", "ws2 message",
	}, muxCLIEnv{Stdout: &out, Stderr: &out}); err != nil || code != 0 {
		t.Fatalf("seed ws2 failed: code=%d err=%v", code, err)
	}

	// 1. Offline clear with --all=false and no workspace ID must REFUSE to delete.
	out.Reset()
	code, err := runInboxCLIWithGlobals(muxGlobalOpts{}, []string{
		"clear", "--all=false", "--inbox-file", inboxFile,
	}, muxCLIEnv{Stdout: &out, Stderr: &out})
	if err == nil || code == 0 {
		t.Fatalf("expected clear --all=false without workspace to refuse, got code=%d err=%v out=%q", code, err, out.String())
	}
	// Verify both messages are still intact.
	out.Reset()
	if code, err := runInboxCLIWithGlobals(muxGlobalOpts{JSON: true}, []string{
		"list", "--inbox-file", inboxFile,
	}, muxCLIEnv{Stdout: &out, Stderr: &out}); err != nil || code != 0 {
		t.Fatalf("list after refused clear failed: %v", err)
	}
	var listResp daemon.MuxInboxResponse
	_ = json.Unmarshal(out.Bytes(), &listResp)
	if len(listResp.Messages) != 2 {
		t.Fatalf("expected both messages preserved after refused clear, got %+v", listResp.Messages)
	}

	// 2. Offline clear with --all=false --workspace 1 deletes ONLY workspace 1 and keeps workspace 2.
	out.Reset()
	code, err = runInboxCLIWithGlobals(muxGlobalOpts{}, []string{
		"clear", "--all=false", "--workspace", "1", "--inbox-file", inboxFile,
	}, muxCLIEnv{Stdout: &out, Stderr: &out})
	if err != nil || code != 0 || !strings.Contains(out.String(), "Cleared 1") {
		t.Fatalf("clear --workspace 1 failed: code=%d err=%v out=%q", code, err, out.String())
	}
	out.Reset()
	_, _ = runInboxCLIWithGlobals(muxGlobalOpts{JSON: true}, []string{
		"list", "--inbox-file", inboxFile,
	}, muxCLIEnv{Stdout: &out, Stderr: &out})
	listResp = daemon.MuxInboxResponse{}
	_ = json.Unmarshal(out.Bytes(), &listResp)
	if len(listResp.Messages) != 1 || listResp.Messages[0].WorkspaceID != 2 || listResp.Messages[0].Title != "ws2 message" {
		t.Fatalf("expected workspace 2 message preserved, got %+v", listResp.Messages)
	}

	// 3. Offline list honors --workspace and --all overrides.
	if code, err := runInboxCLIWithGlobals(muxGlobalOpts{}, []string{
		"send", "--inbox-file", inboxFile, "--workspace", "1", "--from", "claude", "ws1 back",
	}, muxCLIEnv{Stdout: &out, Stderr: &out}); err != nil || code != 0 {
		t.Fatalf("re-seed ws1 failed: code=%d err=%v", code, err)
	}
	out.Reset()
	if code, err := runInboxCLIWithGlobals(muxGlobalOpts{JSON: true}, []string{
		"list", "--inbox-file", inboxFile, "--workspace", "2",
	}, muxCLIEnv{Stdout: &out, Stderr: &out}); err != nil || code != 0 {
		t.Fatalf("list --workspace 2 failed: code=%d err=%v", code, err)
	}
	listResp = daemon.MuxInboxResponse{}
	_ = json.Unmarshal(out.Bytes(), &listResp)
	if len(listResp.Messages) != 1 || listResp.Messages[0].WorkspaceID != 2 {
		t.Fatalf("expected only workspace 2 message, got %+v", listResp.Messages)
	}
	out.Reset()
	if code, err := runInboxCLIWithGlobals(muxGlobalOpts{JSON: true}, []string{
		"list", "--inbox-file", inboxFile, "--workspace", "2", "--all",
	}, muxCLIEnv{Stdout: &out, Stderr: &out}); err != nil || code != 0 {
		t.Fatalf("list --all failed: code=%d err=%v", code, err)
	}
	listResp = daemon.MuxInboxResponse{}
	_ = json.Unmarshal(out.Bytes(), &listResp)
	if len(listResp.Messages) != 2 {
		t.Fatalf("expected --all to return both workspaces (2), got %+v", listResp.Messages)
	}
}

func TestInboxCLIAckZeroRejectedAndAckAllStillWorks(t *testing.T) {
	t.Setenv("DODO_WORKSPACE_ID", "")
	inboxFile := filepath.Join(t.TempDir(), "inbox-ack-zero.jsonl")

	var out bytes.Buffer
	for _, msg := range []string{"first unread", "second unread"} {
		if code, err := runInboxCLIWithGlobals(muxGlobalOpts{}, []string{
			"send", "--inbox-file", inboxFile, "--from", "claude", msg,
		}, muxCLIEnv{Stdout: &out, Stderr: &out}); err != nil || code != 0 {
			t.Fatalf("seed failed: code=%d err=%v", code, err)
		}
	}

	// `dodo inbox ack 0` must be rejected and leave both messages unread.
	out.Reset()
	if code, err := runInboxCLIWithGlobals(muxGlobalOpts{}, []string{
		"ack", "--inbox-file", inboxFile, "0",
	}, muxCLIEnv{Stdout: &out, Stderr: &out}); err == nil || code == 0 {
		t.Fatalf("expected ack 0 to fail, got code=%d err=%v out=%q", code, err, out.String())
	}
	out.Reset()
	if code, err := runInboxCLIWithGlobals(muxGlobalOpts{JSON: true}, []string{
		"list", "--inbox-file", inboxFile, "--unread", "--reader", "human",
	}, muxCLIEnv{Stdout: &out, Stderr: &out}); err != nil || code != 0 {
		t.Fatalf("list after rejected ack 0 failed: code=%d err=%v", code, err)
	}
	var listResp daemon.MuxInboxResponse
	_ = json.Unmarshal(out.Bytes(), &listResp)
	if len(listResp.Messages) != 2 || listResp.Unread != 2 {
		t.Fatalf("expected both messages still unread after ack 0, got %+v", listResp)
	}

	// `dodo inbox ack --up-to 0` must also be rejected.
	out.Reset()
	if code, err := runInboxCLIWithGlobals(muxGlobalOpts{}, []string{
		"ack", "--inbox-file", inboxFile, "--up-to", "0",
	}, muxCLIEnv{Stdout: &out, Stderr: &out}); err == nil || code == 0 {
		t.Fatalf("expected ack --up-to 0 to fail, got code=%d err=%v out=%q", code, err, out.String())
	}

	// `dodo inbox ack --all` still marks all messages read.
	out.Reset()
	if code, err := runInboxCLIWithGlobals(muxGlobalOpts{}, []string{
		"ack", "--inbox-file", inboxFile, "--all",
	}, muxCLIEnv{Stdout: &out, Stderr: &out}); err != nil || code != 0 || !strings.Contains(out.String(), "Marked 2 message(s)") {
		t.Fatalf("expected ack --all to mark 2 messages, got code=%d err=%v out=%q", code, err, out.String())
	}
}

func TestInboxCLIMonotonicIDAcrossClearAndSinceCursor(t *testing.T) {
	t.Setenv("DODO_WORKSPACE_ID", "")
	inboxFile := filepath.Join(t.TempDir(), "inbox-since.jsonl")

	// 1. send A (#1) -> clear --all -> send C (#2) -> list --since 1 sees C.
	var out bytes.Buffer
	if code, err := runInboxCLIWithGlobals(muxGlobalOpts{JSON: true}, []string{
		"send", "--inbox-file", inboxFile, "--workspace", "1", "--from", "claude", "A",
	}, muxCLIEnv{Stdout: &out, Stderr: &out}); err != nil || code != 0 {
		t.Fatalf("send A failed: code=%d err=%v", code, err)
	}
	var respA daemon.MuxInboxResponse
	_ = json.Unmarshal(out.Bytes(), &respA)
	if respA.Message == nil || respA.Message.ID != 1 {
		t.Fatalf("expected A to have ID 1, got %+v", respA)
	}

	out.Reset()
	if code, err := runInboxCLIWithGlobals(muxGlobalOpts{}, []string{
		"clear", "--all", "--inbox-file", inboxFile,
	}, muxCLIEnv{Stdout: &out, Stderr: &out}); err != nil || code != 0 {
		t.Fatalf("clear --all failed: code=%d err=%v", code, err)
	}

	out.Reset()
	if code, err := runInboxCLIWithGlobals(muxGlobalOpts{JSON: true}, []string{
		"send", "--inbox-file", inboxFile, "--workspace", "1", "--from", "claude", "C",
	}, muxCLIEnv{Stdout: &out, Stderr: &out}); err != nil || code != 0 {
		t.Fatalf("send C failed: code=%d err=%v", code, err)
	}
	var respC daemon.MuxInboxResponse
	_ = json.Unmarshal(out.Bytes(), &respC)
	if respC.Message == nil || respC.Message.ID <= respA.Message.ID {
		t.Fatalf("expected C ID > %d after clear --all, got %+v", respA.Message.ID, respC.Message)
	}

	out.Reset()
	if code, err := runInboxCLIWithGlobals(muxGlobalOpts{JSON: true}, []string{
		"list", "--inbox-file", inboxFile, "--since", "1",
	}, muxCLIEnv{Stdout: &out, Stderr: &out}); err != nil || code != 0 {
		t.Fatalf("list --since 1 failed: code=%d err=%v", code, err)
	}
	var listResp daemon.MuxInboxResponse
	_ = json.Unmarshal(out.Bytes(), &listResp)
	if len(listResp.Messages) != 1 || listResp.Messages[0].Title != "C" {
		t.Fatalf("expected list --since 1 to return C, got %+v", listResp)
	}

	// 2. send ws2 D (#3) -> clear --workspace 2 -> send ws1 E (#4) -> list --since 3 sees E.
	out.Reset()
	if code, err := runInboxCLIWithGlobals(muxGlobalOpts{JSON: true}, []string{
		"send", "--inbox-file", inboxFile, "--workspace", "2", "--from", "codex", "D",
	}, muxCLIEnv{Stdout: &out, Stderr: &out}); err != nil || code != 0 {
		t.Fatalf("send D failed: code=%d err=%v", code, err)
	}
	var respD daemon.MuxInboxResponse
	_ = json.Unmarshal(out.Bytes(), &respD)
	if respD.Message == nil || respD.Message.ID != 3 {
		t.Fatalf("expected D to have ID 3, got %+v", respD.Message)
	}

	out.Reset()
	if code, err := runInboxCLIWithGlobals(muxGlobalOpts{}, []string{
		"clear", "--workspace", "2", "--inbox-file", inboxFile,
	}, muxCLIEnv{Stdout: &out, Stderr: &out}); err != nil || code != 0 {
		t.Fatalf("clear --workspace 2 failed: code=%d err=%v", code, err)
	}

	out.Reset()
	if code, err := runInboxCLIWithGlobals(muxGlobalOpts{JSON: true}, []string{
		"send", "--inbox-file", inboxFile, "--workspace", "1", "--from", "gemini", "E",
	}, muxCLIEnv{Stdout: &out, Stderr: &out}); err != nil || code != 0 {
		t.Fatalf("send E failed: code=%d err=%v", code, err)
	}
	var respE daemon.MuxInboxResponse
	_ = json.Unmarshal(out.Bytes(), &respE)
	if respE.Message == nil || respE.Message.ID <= respD.Message.ID {
		t.Fatalf("expected E ID > %d after clearing ws2, got %+v", respD.Message.ID, respE.Message)
	}

	out.Reset()
	if code, err := runInboxCLIWithGlobals(muxGlobalOpts{JSON: true}, []string{
		"list", "--inbox-file", inboxFile, "--since", "3",
	}, muxCLIEnv{Stdout: &out, Stderr: &out}); err != nil || code != 0 {
		t.Fatalf("list --since 3 failed: code=%d err=%v", code, err)
	}
	listResp = daemon.MuxInboxResponse{}
	_ = json.Unmarshal(out.Bytes(), &listResp)
	if len(listResp.Messages) != 1 || listResp.Messages[0].Title != "E" {
		t.Fatalf("expected list --since 3 to return E, got %+v", listResp)
	}
}
