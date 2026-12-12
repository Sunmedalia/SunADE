package harness

import (
	"context"
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dodo/internal/agent"
	"dodo/internal/agent/llm"
	"dodo/internal/agent/tools"
	"dodo/internal/config"
)

func TestConflictPreflightAndResumableRewind(t *testing.T) {
	ctx := t.Context()
	root, dir := t.TempDir(), t.TempDir()
	host := agent.NewLocalHostEnv(root, false, true)
	open := func() *CheckpointStore {
		c, err := NewCheckpointStore(dir, root, "session")
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	write := func(name, text string) {
		if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	c := open()
	c.BeginTurn("turn", "two files", "parent")
	for _, name := range []string{"a", "z"} {
		write(name, "after")
		if err := c.RecordWritten(filepath.Join(root, name), agent.DiskText{}, sha256.Sum256([]byte("after"))); err != nil {
			t.Fatal(err)
		}
	}
	cp, err := c.CommitTurn()
	if err != nil {
		t.Fatal(err)
	}
	write("z", "external")
	if _, _, err := c.Rewind(ctx, host, cp.ID, "test", nil); !errors.Is(err, agent.ErrWriteConflict) {
		t.Fatalf("missing conflict: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(root, "a")); err != nil || string(data) != "after" {
		t.Fatal("partial mutation before validation")
	}
	write("z", "after")
	fail := errors.New("leaf unavailable")
	if _, restored, err := c.rewind(ctx, host, cp.ID, "test", nil, func(string) error { return fail }); !errors.Is(err, fail) || len(restored) != 2 {
		t.Fatalf("%v %v", err, restored)
	}
	c = open()
	if c.PendingRewind() != cp.ID {
		t.Fatal("lost rewind intent")
	}
	if node, restored, err := c.Rewind(ctx, host, cp.ID, "test", nil); err != nil || len(restored) != 0 || node != "parent" || len(c.List()) != 0 {
		t.Fatalf("%v %v %s", err, restored, node)
	}
	c.BeginTurn("legacy", "old", "")
	write("legacy", "old")
	if err := c.RecordBeforeWrite(filepath.Join(root, "legacy"), agent.DiskText{}); err != nil {
		t.Fatal(err)
	}
	cp, err = c.CommitTurn()
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.Rewind(ctx, host, cp.ID, "test", nil); err == nil || !strings.Contains(err.Error(), "confirm-legacy") {
		t.Fatal(err)
	}
	if _, _, err := c.Rewind(ctx, host, "--confirm-legacy "+cp.ID, "test", nil); err != nil {
		t.Fatal(err)
	}
}

func TestPreparedCompactionRetainsSuffixAndTask(t *testing.T) {
	p := &blockingProvider{started: make(chan struct{}), release: make(chan struct{})}
	s := newTestSession(t, agent.NewLocalHostEnv(t.TempDir(), false, true), p, config.DefaultNativeAgentConfig(), nil)
	store := s.Store()
	add := func(text string, state *TaskState) {
		if _, err := store.Append(SessionNode{Kind: NodeMessage, Task: state, Message: &llm.Message{Role: llm.RoleUser, Parts: []llm.ContentPart{{Type: "text", Text: text}}}}); err != nil {
			t.Fatal(err)
		}
	}
	add("initial", &TaskState{Goal: "keep public API"})
	for range 4 {
		add(strings.Repeat("old data ", 100), nil)
	}
	pending := s.prepareSummary(t.Context(), p, s.model, s.modelInfo, store, store.ActiveMessages())
	defer pending.stop()
	<-p.started
	add("post-snapshot", &TaskState{Steering: "preserve fixtures"})
	close(p.release)
	if _, err := s.compactPrepared(t.Context(), "", true, false, pending); err != nil {
		t.Fatal(err)
	}
	history := store.ActiveMessages()
	if history[len(history)-1].Parts[0].Text != "post-snapshot" || !strings.Contains(history[0].Parts[0].Text, "preserve fixtures") || !strings.Contains(history[0].Parts[0].Text, "keep public API") {
		t.Fatal("missing suffix or task")
	}
	if s.RequestMetrics().SummaryRequests != 1 {
		t.Fatal("summary generated twice")
	}
}

func TestUsageMetadataDoesNotChangeBranchOrRestoreBypass(t *testing.T) {
	base := t.TempDir()
	store, err := OpenSessionStore(base, "root", "test")
	if err != nil {
		t.Fatal(err)
	}
	n, err := store.Append(SessionNode{Kind: NodeMessage, Mode: "bypass", Message: &llm.Message{Role: llm.RoleUser}, Usage: &llm.Usage{InputTokens: 10}})
	if err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"summary", "attempt", "subagent"} {
		if _, err := store.Append(SessionNode{Kind: NodeMeta, MetaKind: "usage:" + kind, Usage: &llm.Usage{InputTokens: 2}}); err != nil {
			t.Fatal(err)
		}
	}
	reloaded, err := OpenSessionStore(base, "root", "test")
	if err != nil {
		t.Fatal(err)
	}
	s := &Session{mode: "auto", store: reloaded}
	s.restoreFromStore()
	if s.mode != "auto" || s.totalUsage.InputTokens != 16 || s.lastPromptTokens != 10 || reloaded.LeafID() != n.ID {
		t.Fatalf("restore mode=%s total=%+v leaf=%s", s.mode, s.totalUsage, reloaded.LeafID())
	}
}

func TestCheckEvidenceAndRepairLimit(t *testing.T) {
	var v verification
	v.changed([]tools.FileDiff{{Path: "a"}})
	check := tools.ToolOutput{Metadata: map[string]any{"executedCommand": "cd sub && go test ./...", "cwd": "root", "exitCode": 1}}
	v.observe(check)
	if v.checks[0].Directory != filepath.Join("root", "sub") || v.checks[0].Version != 1 {
		t.Fatal(v.checks)
	}
	for i := 0; i < 3; i++ {
		if (v.reminder(t.Context(), nil) != "") != (i < 2) {
			t.Fatal("repair limit")
		}
	}
	v.changed([]tools.FileDiff{{Path: "b"}})
	check.Metadata["exitCode"] = 0
	v.observe(check)
	if v.result != "passed" || v.checks[1].Version != 2 {
		t.Fatal(v)
	}
	v.changed(nil)
	v.observe(tools.ToolOutput{Metadata: map[string]any{"rejectedCommand": "cd sub && go test ./..."}})
	if v.result == "passed" || v.reason == "" || v.reminder(t.Context(), nil) != "" {
		t.Fatal("stale success or repeated approval")
	}
}

func TestPartialSubagentWrapHasEvidence(t *testing.T) {
	p := &scriptedProvider{id: "mock", steps: []scriptedStep{{toolCalls: []llm.ContentPart{{ToolCallID: "r", ToolName: "Read", Input: []byte(`{"file_path":"missing"}`)}}, stopReason: "tool_use"}, {text: "could not read"}}}
	s := newTestSession(t, agent.NewLocalHostEnv(t.TempDir(), false, true), p, config.DefaultNativeAgentConfig(), nil)
	var result SubagentResult
	_, err := s.runSubagentTurn(t.Context(), "turn", "auto", s.runtimeConfigSnapshot(), tools.SubagentRequest{Role: "explore", Prompt: "inspect", MaxSteps: 1}, &result)
	if err != nil || result.Status != "partial" || result.StopReason != "step_limit" || len(result.Evidence) != 1 || result.Diagnostic == "" || result.Report != "could not read" {
		t.Fatalf("%+v %v", result, err)
	}
	if len(p.requests) != 2 || len(p.requests[1].Tools) != 0 || p.requests[1].MaxOutputTokens <= 0 {
		t.Fatal("invalid wrap budget")
	}
}

func TestRelatedFilesRefreshesAndPreservesSpelling(t *testing.T) {
	root := t.TempDir()
	s := newTestSession(t, agent.NewLocalHostEnv(root, false, true), &scriptedProvider{id: "mock"}, config.DefaultNativeAgentConfig(), nil)
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(root, name), []byte("package sample\n"+body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("entry.go", "func EntryPoint(){WorkerCall()}\n")
	write("worker.go", "func WorkerCall(){}\n")
	related := func() string { return s.relatedFiles(t.Context(), "Explain EntryPoint", nil) }
	if got := related(); !strings.Contains(got, "WorkerCall") || !strings.Contains(got, "EntryPoint") {
		t.Fatalf("missing reference: %s", got)
	}
	write("entry.go", "func OtherName(){}\n")
	if got := related(); strings.Contains(got, "EntryPoint") {
		t.Fatalf("stale symbol: %s", got)
	}
}

func TestPrunedBashPreservesDiagnosticAndOriginal(t *testing.T) {
	raw := "go test ./...\n" + strings.Repeat("line\n", 1000) + "FAIL module/example"
	msgs := []llm.Message{{Role: llm.RoleTool, Parts: []llm.ContentPart{{Type: "tool_result", ToolName: "Bash", Text: raw}}}}
	compact, n := MicroCompactUpTo(msgs, 1)
	got := compact[0].Parts[0].Text
	if n != 1 || !strings.Contains(got, "FAIL module/example") || !strings.Contains(got, "sha256=") || len(got) >= len(raw) || msgs[0].Parts[0].Text != raw {
		t.Fatal("lost diagnostic or mutated original")
	}
}

func BenchmarkActiveSessionProjection(b *testing.B) {
	store, err := OpenSessionStore(b.TempDir(), "root", "bench")
	if err != nil {
		b.Fatal(err)
	}
	for range 500 {
		if _, err := store.Append(SessionNode{Kind: NodeMessage, Message: &llm.Message{Role: llm.RoleUser, Parts: []llm.ContentPart{{Type: "text", Text: "a short message"}}}}); err != nil {
			b.Fatal(err)
		}
	}
	for _, mode := range []string{"rebuild", "cached"} {
		b.Run(mode, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if mode == "rebuild" {
					store.projected = false
				}
				if len(store.ActiveMessages()) != 500 {
					b.Fatal("lost history")
				}
			}
		})
	}
}

func TestVerificationFailureScope(t *testing.T) {
	var final Event
	s := newTestSession(t, agent.NewLocalHostEnv(t.TempDir(), false, true), &scriptedProvider{id: "mock"}, config.DefaultNativeAgentConfig(), func(ev Event) {
		if ev.Kind == EventVerification {
			final = ev
		}
	})
	v := verification{remote: true}
	run := func(cmd string, code int) {
		v.observe(tools.ToolOutput{Metadata: map[string]any{"executedCommand": cmd, "cwd": "/work", "exitCode": code}})
	}
	v.changed(nil)
	run("go test -run TestFoo ./...", 1)
	run("cd sub && go test ./...", 1)
	run("go vet ./...", 0)
	v.finish(s, "turn")
	if final.Status != "failed" || !strings.Contains(final.Text, "cd sub") || final.Checks[1].Directory != "/work/sub" {
		t.Fatalf("unexpected failure: %+v", final)
	}
	v.changed(nil)
	run("go test ./...", 0)
	v.finish(s, "turn")
	if final.Status != "passed" || final.EditVersion != 2 || len(final.Checks) != 4 || v.reminder(t.Context(), s) != "" || v.snapshot().Failure != "" {
		t.Fatalf("stale failure: %+v", final)
	}
}

func TestPreparedSummaryRevalidation(t *testing.T) {
	for _, tc := range []struct {
		name        string
		first       scriptedStep
		focus       string
		full, large bool
	}{
		{name: "transient", first: scriptedStep{err: errors.New("temporary failure")}},
		{name: "empty"},
		{name: "focus", first: scriptedStep{text: "old"}, focus: "preserve tests"},
		{name: "force", first: scriptedStep{text: "old"}, full: true},
		{name: "large", first: scriptedStep{text: "old"}, large: true},
		{name: "cancel", first: scriptedStep{err: context.Canceled}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := &scriptedProvider{id: "mock", steps: []scriptedStep{tc.first, {text: "fresh"}}}
			s := newTestSession(t, agent.NewLocalHostEnv(t.TempDir(), false, true), p, config.DefaultNativeAgentConfig(), nil)
			store := s.Store()
			add := func(role llm.Role, part llm.ContentPart) {
				if _, err := store.Append(SessionNode{Kind: NodeMessage, Message: &llm.Message{Role: role, Parts: []llm.ContentPart{part}}}); err != nil {
					t.Fatal(err)
				}
			}
			for range 6 {
				add(llm.RoleUser, llm.ContentPart{Type: "text", Text: "before"})
			}
			pending := s.prepareSummary(t.Context(), p, s.model, s.modelInfo, store, store.ActiveMessages())
			<-pending.done
			if tc.large {
				add(llm.RoleAssistant, llm.ContentPart{Type: "tool_use", ToolName: "Read", ToolCallID: "r"})
				add(llm.RoleTool, llm.ContentPart{Type: "tool_result", ToolCallID: "r", Text: strings.Repeat("x", 200000)})
			}
			leaf := store.LeafID()
			got, err := s.compactPrepared(t.Context(), tc.focus, true, tc.full, pending)
			if tc.name == "cancel" {
				if !errors.Is(err, context.Canceled) || len(p.requests) != 1 || store.LeafID() != leaf {
					t.Fatalf("cancelled summary retried or installed: %v", err)
				}
				return
			}
			if err != nil || got != "fresh" || len(p.requests) != 2 {
				t.Fatalf("summary %q requests %d err %v", got, len(p.requests), err)
			}
			if (tc.full || tc.large) && len(store.ActiveMessages()) != 1 {
				t.Fatal("oversized or unwanted tail retained")
			}
		})
	}
}

func TestSubagentModelBudgets(t *testing.T) {
	for _, tc := range []struct {
		name, model         string
		providerLimit, want int
	}{
		{"independent", "gpt-4o", 0, 0},
		{"same", "", 0, 777},
		{"fallback", "", 512, 512},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := config.DefaultNativeAgentConfig()
			cfg.ContextWindow, cfg.MaxOutputTokens = 4096, 777
			p := &scriptedProvider{id: "mock", steps: []scriptedStep{{text: "done"}}}
			s := newTestSession(t, agent.NewLocalHostEnv(t.TempDir(), false, true), p, cfg, nil)
			s.providerCfg.MaxOutputTokens = tc.providerLimit
			s.SetSubagentProviderModel(p, tc.model)
			if _, err := s.runSubagent(t.Context(), "ask", tools.SubagentRequest{Prompt: "inspect"}); err != nil {
				t.Fatal(err)
			}
			want := tc.want
			if want == 0 {
				_, want = effectiveBudgets(llm.ResolveModelInfo(tc.model, config.LLMProviderConfig{}))
			}
			if got := p.requests[0].MaxOutputTokens; got != want {
				t.Fatalf("got %d want %d", got, want)
			}
		})
	}
}

func TestRemoteCheckpointPathAndTaskWords(t *testing.T) {
	if got := canonicalCheckpointPath("/work/", "/mnt/work", "/work/sub/a.go", true); got != "/mnt/work/sub/a.go" {
		t.Fatal(got)
	}
	if got := canonicalCheckpointPath("/work", "/mnt/work", "/workspace/a.go", true); got != "/workspace/a.go" {
		t.Fatal(got)
	}
	for prompt, want := range map[string]string{"Explain the preview pane": "Batch independent", "fix: tests": "Reproduce", "FIX\nbug": "Reproduce", "请修复这里": "Reproduce"} {
		if got := taskGuide("auto", prompt); !strings.Contains(got, want) {
			t.Errorf("%q: %q", prompt, got)
		}
	}
}
