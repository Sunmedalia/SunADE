package tools

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

func TestInboxToolStandaloneFallback(t *testing.T) {
	inboxFile := filepath.Join(t.TempDir(), "inbox.jsonl")
	t.Setenv("DODO_INBOX_FILE", inboxFile)

	tool := InboxTool{}
	ec := &ExecContext{AgentName: "dodo"}

	// Send message from dodo -> @claude
	sendRaw, _ := json.Marshal(InboxRequest{
		Action:  "send",
		To:      "claude",
		Message: "Ready for review",
	})
	out := tool.Execute(context.Background(), ec, sendRaw)
	if out.IsError || !strings.Contains(out.Text, "dodo -> claude") {
		t.Fatalf("Inbox send failed: %+v", out)
	}

	// Peer reader (claude) lists unread messages
	listRaw, _ := json.Marshal(InboxRequest{
		Action:     "list",
		UnreadOnly: true,
	})
	claudeEC := &ExecContext{AgentName: "claude"}
	listOut := tool.Execute(context.Background(), claudeEC, listRaw)
	if listOut.IsError || !strings.Contains(listOut.Text, "Ready for review") {
		t.Fatalf("Inbox list failed: %+v", listOut)
	}

	// Ack with invalid ID 0 must fail and preserve unread state
	badAckRaw, _ := json.Marshal(InboxRequest{Action: "ack", IDs: []uint64{0}})
	badAckOut := tool.Execute(context.Background(), claudeEC, badAckRaw)
	if !badAckOut.IsError {
		t.Fatalf("expected Inbox ack [0] to return error, got %+v", badAckOut)
	}
	stillUnread := tool.Execute(context.Background(), claudeEC, listRaw)
	if stillUnread.IsError || !strings.Contains(stillUnread.Text, "Ready for review") {
		t.Fatalf("expected message still unread after ack [0], got %+v", stillUnread)
	}

	// Ack for claude
	ackRaw, _ := json.Marshal(InboxRequest{Action: "ack"})
	ackOut := tool.Execute(context.Background(), claudeEC, ackRaw)
	if ackOut.IsError || !strings.Contains(ackOut.Text, "Marked 1 message(s)") {
		t.Fatalf("Inbox ack failed: %+v", ackOut)
	}
}
