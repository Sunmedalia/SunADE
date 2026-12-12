package harness

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dodo/internal/agent"
	"dodo/internal/agent/llm"
	"dodo/internal/agent/tools"
	"dodo/internal/config"
)

func TestWorkbenchAttachmentsAndVerification(t *testing.T) {
	root := t.TempDir()
	for name, body := range map[string]string{"a.txt": "omit\nselected\nignored\n", ".env": "sensitive"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	cfg := config.DefaultNativeAgentConfig()
	cfg.SensitiveFilePolicy = "block"
	var events []Event
	p := &funcProvider{fn: func(i int, req llm.StreamRequest) (string, []llm.ContentPart) {
		if i == 0 {
			parts := req.Messages[len(req.Messages)-1].Parts
			if len(parts) != 2 || !strings.Contains(parts[0].Text, "selected") || strings.Contains(parts[0].Text, "ignored") {
				t.Fatalf("reference parts %+v", parts)
			}
			return "", []llm.ContentPart{toolCall("one", "Edit", `{"file_path":"a.txt","old_string":"selected","new_string":"updated"}`)}
		}
		if i == 2 && !strings.Contains(req.Messages[len(req.Messages)-1].Parts[0].Text, "Dodo verification") {
			t.Fatal("missing reminder")
		}
		return "done", nil
	}}
	s, err := NewSession(Options{Interactive: true, Provider: p, ProviderID: "mock", Model: "demo", SessionDir: t.TempDir(), CheckpointDir: t.TempDir(), Host: agent.NewLocalHostEnv(root, false, true), Config: cfg, OnEvent: func(e Event) { events = append(events, e) }})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err = s.Prompt(context.Background(), "edit", nil, []string{"a.txt:L2-L2", ".env", "../outside", "a.txt:L8-L1"}); err != nil {
		t.Fatal(err)
	}
	var statuses []string
	for _, e := range events {
		if e.Kind == EventVerification {
			statuses = append(statuses, e.Status)
		}
	}
	if len(p.reqs()) != 3 || strings.Join(statuses, ",") != "running,unverified" {
		t.Fatalf("requests=%d status=%v events=%+v", len(p.reqs()), statuses, events)
	}
}

func TestOnlyExecutedChecksCount(t *testing.T) {
	var v verification
	for _, cs := range []struct {
		cmd    string
		failed bool
		want   string
	}{
		{"echo ok", false, ""}, {"go test ./... || true", false, ""}, {"go test ./...", true, "failed"}, {"go build ./...", false, "failed"}, {"go test ./...", false, "passed"},
	} {
		v.observe(tools.ToolOutput{Metadata: map[string]any{"executedCommand": cs.cmd}, IsError: cs.failed})
		if v.result != cs.want {
			t.Errorf("%s: %q", cs.cmd, v.result)
		}
	}
}

func TestQueuedReferencesResolvedAtDelivery(t *testing.T) {
	var session *Session
	var order []string
	p := &funcProvider{fn: func(i int, req llm.StreamRequest) (string, []llm.ContentPart) {
		switch i {
		case 0:
			if !session.FollowUpInput(QueuedInput{Text: "later", Labels: []string{"note.txt:L2"}}) || !session.SteerInput(QueuedInput{Text: "now", Labels: []string{"note.txt:L1"}}) {
				t.Fatal("queue rejected")
			}
		case 1, 2:
			parts := req.Messages[len(req.Messages)-1].Parts
			if len(parts) != 2 || !strings.Contains(parts[0].Text, []string{"", "first", "second"}[i]) {
				t.Fatalf("request %d: %+v", i, parts)
			}
		default:
			t.Fatal("unexpected extra call")
		}
		return "answer", nil
	}}
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "note.txt"), []byte("first\nsecond\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var err error
	session, err = NewSession(Options{Interactive: true, Provider: p, ProviderID: "mock", Model: "demo", SessionDir: t.TempDir(), CheckpointDir: t.TempDir(), Host: agent.NewLocalHostEnv(root, false, true), Config: config.DefaultNativeAgentConfig(), OnEvent: func(e Event) {
		if e.Kind == EventUserMessageInjected {
			order = append(order, e.Text)
		}
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	if _, err := session.Prompt(context.Background(), "ask", nil, nil); err != nil {
		t.Fatal(err)
	}
	if strings.Join(order, ",") != "now,later" || len(p.reqs()) != 3 {
		t.Fatal(order)
	}
}
