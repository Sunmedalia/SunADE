package inbox

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestStorePostListMultiReaderAckAndPersistence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "inbox.jsonl")
	st, err := Open(path, 5)
	if err != nil {
		t.Fatal(err)
	}

	m1, err := st.Post(Message{
		WorkspaceID: 1,
		PaneID:      2,
		From:        "claude",
		To:          "*",
		Kind:        "done",
		Event:       "Stop",
		Title:       "Implemented auth fix",
		Body:        "All tests pass",
	})
	if err != nil || m1.ID != 1 {
		t.Fatalf("Post m1 failed: m=%+v err=%v", m1, err)
	}
	m2, err := st.Post(Message{
		WorkspaceID: 1,
		PaneID:      3,
		From:        "human",
		To:          "@codex",
		Kind:        "message",
		Title:       "Please review auth.go",
	})
	if err != nil || m2.ID != 2 || m2.To != "codex" {
		t.Fatalf("Post m2 failed: m=%+v err=%v", m2, err)
	}
	if _, err := st.Post(Message{
		WorkspaceID: 2,
		From:        "gemini",
		To:          "@claude",
		Kind:        "message",
		Title:       "Other workspace note",
	}); err != nil {
		t.Fatal(err)
	}

	// Sender is auto-marked as having read its own message; other readers still see it unread.
	if got := st.UnreadCount("codex", 1); got != 2 {
		t.Fatalf("expected codex unread=2 in ws1 (broadcast + direct), got %d", got)
	}
	if got := st.UnreadCount("claude", 1); got != 0 {
		t.Fatalf("expected claude unread=0 in ws1 (own broadcast, m2 is for codex), got %d", got)
	}
	if got := st.UnreadCount("human", 0); got != 2 {
		t.Fatalf("expected human unread=2 globally (m1 broadcast + m3 gemini->claude), got %d", got)
	}

	// DirectTo filters strictly to explicit recipient (excludes broadcast).
	directCodex := st.List(Filter{DirectTo: "codex", UnreadFor: "codex"})
	if len(directCodex) != 1 || directCodex[0].ID != m2.ID {
		t.Fatalf("expected only m2 direct to codex, got %+v", directCodex)
	}

	// Ack by codex does NOT affect human's unread state.
	n, err := st.Ack("codex", m2.ID, nil)
	if err != nil || n != 2 {
		t.Fatalf("Ack(codex) = (%d, %v), want 2", n, err)
	}
	if got := st.UnreadCount("codex", 1); got != 0 {
		t.Fatalf("expected codex unread=0 after ack, got %d", got)
	}
	if got := st.UnreadCount("human", 1); got != 1 {
		t.Fatalf("expected human still unread=1 (m1) after codex ack, got %d", got)
	}

	// Reload from JSONL file -> messages, nextID, and ReadBy persist.
	reloaded, err := Open(path, 5)
	if err != nil {
		t.Fatal(err)
	}
	if got := len(reloaded.List(Filter{})); got != 3 {
		t.Fatalf("expected 3 persisted messages, got %d", got)
	}
	if got := reloaded.UnreadCount("codex", 1); got != 0 {
		t.Fatalf("expected codex ack persisted across reload, got unread=%d", got)
	}

	// Retention bound (maxMsgs=5) trims oldest messages cleanly.
	for i := 0; i < 6; i++ {
		if _, err := reloaded.Post(Message{From: "dodo", Title: "burst"}); err != nil {
			t.Fatal(err)
		}
	}
	all := reloaded.List(Filter{})
	if len(all) != 5 || all[len(all)-1].ID != 9 {
		t.Fatalf("expected bounded 5 messages ending at ID 9, got len=%d last=%+v", len(all), all[len(all)-1])
	}

	// FormatDirectContext renders concise structured summary.
	ctxText := FormatDirectContext("codex", []Message{m2})
	if !strings.Contains(ctxText, "for @codex") || !strings.Contains(ctxText, "Please review auth.go") {
		t.Fatalf("unexpected FormatDirectContext:\n%s", ctxText)
	}
}
