package inbox

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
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

func TestInboxHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_INBOX_HELPER") != "1" {
		return
	}
	path := os.Getenv("INBOX_HELPER_PATH")
	msg := os.Getenv("INBOX_HELPER_MSG")
	st, err := Open(path, DefaultMaxMessages)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	if _, err := st.Post(Message{
		WorkspaceID: 1,
		From:        "claude",
		To:          "codex",
		Kind:        "message",
		Title:       msg,
		Body:        msg,
	}); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(3)
	}
	os.Exit(0)
}

func TestStoreConcurrentMultiProcessPostUniqueIDsAndSingleAck(t *testing.T) {
	path := filepath.Join(t.TempDir(), "concurrent-inbox.jsonl")
	const procs = 24

	var wg sync.WaitGroup
	errs := make(chan error, procs)
	for i := 0; i < procs; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			cmd := exec.Command(os.Args[0], "-test.run=^TestInboxHelperProcess$")
			cmd.Env = append(os.Environ(),
				"GO_WANT_INBOX_HELPER=1",
				"INBOX_HELPER_PATH="+path,
				fmt.Sprintf("INBOX_HELPER_MSG=msg-%02d", idx),
			)
			if out, err := cmd.CombinedOutput(); err != nil {
				errs <- fmt.Errorf("worker %d failed: %v\n%s", idx, err, string(out))
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}

	st, err := Open(path, DefaultMaxMessages)
	if err != nil {
		t.Fatal(err)
	}
	msgs := st.List(Filter{})
	if len(msgs) != procs {
		t.Fatalf("expected %d messages from concurrent processes, got %d", procs, len(msgs))
	}
	seenIDs := make(map[uint64]bool, procs)
	seenTitles := make(map[string]bool, procs)
	for _, m := range msgs {
		if m.ID == 0 || seenIDs[m.ID] {
			t.Fatalf("duplicate or zero message ID detected: %d (all=%+v)", m.ID, msgs)
		}
		seenIDs[m.ID] = true
		seenTitles[m.Title] = true
	}
	if len(seenTitles) != procs {
		t.Fatalf("expected %d distinct messages, got %d", procs, len(seenTitles))
	}

	// Single-ID ack marks strictly 1 message and leaves the other 23 unread.
	targetID := msgs[procs/2].ID
	n, err := st.Ack("codex", 0, []uint64{targetID})
	if err != nil || n != 1 {
		t.Fatalf("Ack single ID %d = (%d, %v), want (1, nil)", targetID, n, err)
	}
	if unread := st.UnreadCount("codex", 1); unread != procs-1 {
		t.Fatalf("expected %d unread remaining for codex after single-ID ack, got %d", procs-1, unread)
	}
}

func TestStoreAckZeroIDRejectedAndPreservesUnread(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ack-zero.jsonl")
	st, err := Open(path, DefaultMaxMessages)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Post(Message{From: "claude", Title: "one"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Post(Message{From: "codex", Title: "two"}); err != nil {
		t.Fatal(err)
	}

	if n, err := st.Ack("human", 0, []uint64{0}); err == nil || n != 0 {
		t.Fatalf("expected Ack with ID 0 to fail without marking anything, got (%d, %v)", n, err)
	}
	if unread := st.UnreadCount("human", 0); unread != 2 {
		t.Fatalf("expected both messages still unread (2) after Ack([0]), got %d", unread)
	}
	if n, err := st.Ack("human", 0, nil); err != nil || n != 2 {
		t.Fatalf("expected Ack all (nil ids) to mark 2, got (%d, %v)", n, err)
	}
	if unread := st.UnreadCount("human", 0); unread != 0 {
		t.Fatalf("expected 0 unread after Ack all, got %d", unread)
	}
}

func TestStoreMonotonicIDAfterClearAllAndWorkspaceClearReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "monotonic.jsonl")

	// 1. Post A (#1), reopen & Clear all, reopen & Post C -> must allocate #2 so SinceID=1 finds C.
	st1, err := Open(path, DefaultMaxMessages)
	if err != nil {
		t.Fatal(err)
	}
	mA, err := st1.Post(Message{WorkspaceID: 1, From: "claude", Title: "A"})
	if err != nil || mA.ID != 1 {
		t.Fatalf("post A = (%+v, %v), want ID 1", mA, err)
	}

	st2, err := Open(path, DefaultMaxMessages)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := st2.Clear(0); err != nil || n != 1 {
		t.Fatalf("clear all = (%d, %v), want (1, nil)", n, err)
	}

	st3, err := Open(path, DefaultMaxMessages)
	if err != nil {
		t.Fatal(err)
	}
	mC, err := st3.Post(Message{WorkspaceID: 1, From: "claude", Title: "C"})
	if err != nil || mC.ID <= mA.ID {
		t.Fatalf("expected C ID > %d after clear all + reopen, got (%+v, %v)", mA.ID, mC, err)
	}
	sinceA := st3.List(Filter{SinceID: mA.ID})
	if len(sinceA) != 1 || sinceA[0].Title != "C" || sinceA[0].ID != mC.ID {
		t.Fatalf("expected List(SinceID=%d) to return C, got %+v", mA.ID, sinceA)
	}

	// 2. Post ws2 B (highest ID #3), reopen & Clear(ws2) removing highest ID, reopen & Post ws1 D -> must allocate #4 so SinceID=3 finds D.
	mB, err := st3.Post(Message{WorkspaceID: 2, From: "codex", Title: "B"})
	if err != nil || mB.ID <= mC.ID {
		t.Fatalf("post B = (%+v, %v)", mB, err)
	}
	st4, err := Open(path, DefaultMaxMessages)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := st4.Clear(2); err != nil || n != 1 {
		t.Fatalf("clear ws2 = (%d, %v), want (1, nil)", n, err)
	}
	st5, err := Open(path, DefaultMaxMessages)
	if err != nil {
		t.Fatal(err)
	}
	mD, err := st5.Post(Message{WorkspaceID: 1, From: "gemini", Title: "D"})
	if err != nil || mD.ID <= mB.ID {
		t.Fatalf("expected D ID > %d after clearing ws2 holding max ID, got (%+v, %v)", mB.ID, mD, err)
	}
	sinceB := st5.List(Filter{SinceID: mB.ID})
	if len(sinceB) != 1 || sinceB[0].Title != "D" || sinceB[0].ID != mD.ID {
		t.Fatalf("expected List(SinceID=%d) to return D, got %+v", mB.ID, sinceB)
	}
}
