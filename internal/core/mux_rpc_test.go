package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"dodo/internal/acp"
	"dodo/internal/config"
	"dodo/internal/daemon"
)

func TestMuxTargetResolutionV2AndPredicates(t *testing.T) {
	root := t.TempDir()
	subDir := filepath.Join(root, "submod")
	if err := os.MkdirAll(subDir, 0755); err != nil {
		t.Fatal(err)
	}
	mgr := NewWorkspaceManager(ManagerOptions{
		Root:        root,
		Config:      config.Default(),
		DaemonID:    "d-test",
		DaemonSock:  "/tmp/d-test.sock",
		SkipTermPTY: true,
	})
	defer mgr.Close()

	// Verify agent self-orchestration env was injected on initial Agent pane.
	ws1 := mgr.ActiveWorkspace()
	ag1 := ws1.ActivePane()
	if ag1 == nil || ag1.Agent == nil {
		t.Fatal("expected initial agent pane")
	}
	ag1.Agent.mu.RLock()
	envJoined := strings.Join(ag1.Agent.muxEnv, ";")
	ag1.Agent.mu.RUnlock()
	for _, want := range []string{"DODO_DAEMON_ID=d-test", "DODO_DAEMON_SOCK=/tmp/d-test.sock", "DODO_WORKSPACE_ID=1", fmt.Sprintf("DODO_PANE_ID=%%%d", ag1.ID)} {
		if !strings.Contains(envJoined, want) {
			t.Fatalf("expected %q in agent muxEnv %q", want, envJoined)
		}
	}

	// Split terminal with custom dir & title.
	spRes, err := mgr.muxSplit(daemon.MuxSplitRequest{
		Axis:  "vertical",
		Kind:  "terminal",
		Dir:   "submod",
		Title: "runner",
	})
	if err != nil {
		t.Fatalf("muxSplit failed: %v", err)
	}
	if spRes.Pane.Title != "runner" || filepath.Clean(spRes.Pane.CWD) != filepath.Clean(subDir) {
		t.Fatalf("expected custom title/dir on split pane, got %+v", spRes.Pane)
	}
	termID := spRes.Pane.PaneID

	// Invalid dir should fail cleanly.
	if _, err := mgr.muxSplit(daemon.MuxSplitRequest{Kind: "terminal", Dir: "does-not-exist"}); err == nil {
		t.Fatal("expected error for nonexistent split dir")
	}

	// Hide terminal and verify `-t term` still resolves the hidden keep-alive pane!
	if _, err := mgr.muxHide(daemon.MuxTargetRequest{Target: fmt.Sprintf("%%%d", termID)}); err != nil {
		t.Fatalf("muxHide failed: %v", err)
	}
	mgr.mu.RLock()
	_, resolvedHidden, err := mgr.resolveTargetLocked("term")
	mgr.mu.RUnlock()
	if err != nil || resolvedHidden == nil || resolvedHidden.ID != termID {
		t.Fatalf("expected -t term to find hidden terminal %%%d, got %v err=%v", termID, resolvedHidden, err)
	}

	// Test "active", "state:hidden", "title:runner", "cwd:submod", "main:runner", and "last".
	cases := []struct {
		spec   string
		wantID int
	}{
		{"active", ag1.ID},
		{"state:hidden", termID},
		{"title:runner", termID},
		{"cwd:submod", termID},
		{"main:runner", termID},
		{"1:1.runner", termID},
	}
	for _, tc := range cases {
		mgr.mu.RLock()
		_, p, err := mgr.resolveTargetLocked(tc.spec)
		mgr.mu.RUnlock()
		if err != nil || p == nil || p.ID != tc.wantID {
			t.Fatalf("resolveTargetLocked(%q) = %v, %v; want %%%d", tc.spec, p, err, tc.wantID)
		}
	}

	// Restore and focus term -> "last" should resolve back to ag1.
	if _, err := mgr.muxShow(daemon.MuxTargetRequest{Target: fmt.Sprintf("%%%d", termID)}); err != nil {
		t.Fatalf("muxShow failed: %v", err)
	}
	mgr.mu.RLock()
	_, lastP, err := mgr.resolveTargetLocked("last")
	mgr.mu.RUnlock()
	if err != nil || lastP == nil || lastP.ID != ag1.ID {
		t.Fatalf("expected 'last' to resolve to %%%d, got %v err=%v", ag1.ID, lastP, err)
	}
}

func TestMuxCaptureSinceHashAndDiffFullAndOpen(t *testing.T) {
	root := t.TempDir()
	goFile := filepath.Join(root, "demo.go")
	if err := os.WriteFile(goFile, []byte("package demo\nfunc Hi() {}\n"), 0644); err != nil {
		t.Fatal(err)
	}
	mgr := NewWorkspaceManager(ManagerOptions{Root: root, Config: config.Default(), SkipTermPTY: true})
	defer mgr.Close()

	// Open file via muxOpen -> creates/focuses Files pane and loads file.
	openRes, err := mgr.muxOpen(context.Background(), daemon.MuxOpenRequest{Path: "demo.go", Line: 2})
	if err != nil {
		t.Fatalf("muxOpen: %v", err)
	}
	if openRes.Path != "demo.go" || openRes.PaneID == 0 {
		t.Fatalf("unexpected openRes: %+v", openRes)
	}

	cap1, err := mgr.muxCapture(daemon.MuxCaptureRequest{Target: fmt.Sprintf("%%%d", openRes.PaneID)})
	if err != nil || !cap1.Changed || !strings.Contains(cap1.Text, "func Hi()") {
		t.Fatalf("unexpected cap1: %+v err=%v", cap1, err)
	}
	// SinceHash unchanged must omit Text and Lines!
	cap2, err := mgr.muxCapture(daemon.MuxCaptureRequest{Target: fmt.Sprintf("%%%d", openRes.PaneID), SinceHash: cap1.Hash})
	if err != nil || cap2.Changed || cap2.Text != "" || len(cap2.Lines) != 0 {
		t.Fatalf("expected empty text/lines when hash unchanged, got changed=%v text=%q lines=%v", cap2.Changed, cap2.Text, cap2.Lines)
	}

	// Record an agent write so Diff pane has a hunk, then capture --full.
	ws := mgr.ActiveWorkspace()
	ws.Review.RecordAgentWrite(goFile, "package demo\nfunc Hi() {}\n", true, "package demo\nfunc Hi() { println(1) }\n", "dodo")
	if _, err := mgr.muxToggle(daemon.MuxToggleRequest{Kind: "diff"}); err != nil {
		t.Fatalf("toggle diff: %v", err)
	}
	diffCap, err := mgr.muxCapture(daemon.MuxCaptureRequest{Target: "diff", Full: true})
	if err != nil || !strings.Contains(diffCap.Text, "--- a/demo.go") || !strings.Contains(diffCap.Text, "+func Hi() { println(1) }") {
		t.Fatalf("expected full unified diff, got %q (err=%v)", diffCap.Text, err)
	}
}

func TestMuxTabsHideSwapRenameAndBusyKillGuard(t *testing.T) {
	root := t.TempDir()
	mgr := NewWorkspaceManager(ManagerOptions{Root: root, Config: config.Default(), SkipTermPTY: true})
	defer mgr.Close()

	// Tabs CRUD.
	nt, err := mgr.muxNewTab(daemon.MuxNewTabRequest{Kind: "terminal", Title: "logs"})
	if err != nil || nt.Tab.Title != "logs" || nt.Tab.Index != 2 {
		t.Fatalf("muxNewTab unexpected: %+v err=%v", nt, err)
	}
	tabs, err := mgr.muxListTabs(daemon.MuxListTabsRequest{})
	if err != nil || len(tabs.Tabs) != 2 {
		t.Fatalf("muxListTabs unexpected: %+v err=%v", tabs, err)
	}
	if _, err := mgr.muxRenameTab(daemon.MuxRenameRequest{Tab: "logs", Title: "server"}); err != nil {
		t.Fatalf("muxRenameTab: %v", err)
	}
	if _, err := mgr.muxSwitchTab(daemon.MuxSwitchTabRequest{Tab: "1"}); err != nil {
		t.Fatalf("muxSwitchTab: %v", err)
	}
	if _, err := mgr.muxRenameWorkspace(daemon.MuxRenameRequest{Title: "backend"}); err != nil {
		t.Fatalf("muxRenameWorkspace: %v", err)
	}
	if got := mgr.ActiveWorkspace().DisplayTitle(); got != "backend" {
		t.Fatalf("expected workspace title 'backend', got %q", got)
	}

	// Split + swap panes + rename terminal pane.
	sp, err := mgr.muxSplit(daemon.MuxSplitRequest{Axis: "horizontal", Kind: "terminal", Title: "sh1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.muxRenamePane(daemon.MuxRenameRequest{Target: fmt.Sprintf("%%%d", sp.Pane.PaneID), Title: "build"}); err != nil {
		t.Fatalf("muxRenamePane: %v", err)
	}
	if _, err := mgr.muxSwapPane(daemon.MuxSwapPaneRequest{Source: "agent", Target: fmt.Sprintf("%%%d", sp.Pane.PaneID)}); err != nil {
		t.Fatalf("muxSwapPane: %v", err)
	}

	// Busy Agent pane kill guard: mark agent turn active -> kill-pane without force MUST fail with CodeControlBusy.
	ws := mgr.ActiveWorkspace()
	agPane := ws.FindPaneByKindAny(PaneAgent)
	agPane.Agent.mu.Lock()
	agPane.Agent.turnActive = true
	agPane.Agent.mu.Unlock()

	_, err = mgr.muxKillPane(daemon.MuxTargetRequest{Target: fmt.Sprintf("%%%d", agPane.ID)})
	var ce *daemon.ControlError
	if !errors.As(err, &ce) || ce.Code != daemon.CodeControlBusy {
		t.Fatalf("expected CodeControlBusy when killing busy agent without force, got %v", err)
	}
	// With Force: true -> succeeds.
	if _, err := mgr.muxKillPane(daemon.MuxTargetRequest{Target: fmt.Sprintf("%%%d", agPane.ID), Force: true}); err != nil {
		t.Fatalf("expected kill-pane --force to succeed, got %v", err)
	}

	// Kill tab 2 cleanly.
	if _, err := mgr.muxKillTab(daemon.MuxKillTabRequest{Tab: "server"}); err != nil {
		t.Fatalf("muxKillTab: %v", err)
	}
}

func TestMuxAgentPermissionsWaitAndStructuredCapture(t *testing.T) {
	mgr := NewWorkspaceManager(ManagerOptions{Root: t.TempDir(), Config: config.Default(), SkipTermPTY: true})
	defer mgr.Close()

	ws := mgr.ActiveWorkspace()
	agPane := ws.ActivePane()

	// Trigger a blocking permission request in background goroutine.
	permDone := make(chan acp.RequestPermissionResult, 1)
	go func() {
		res, _ := agPane.Agent.requestPermission(context.Background(), acp.RequestPermissionParams{
			ToolCall: acp.ToolCallSummary{
				Title: "Run rm -rf /tmp/foo",
				Kind:  "bash",
			},
			Options: []acp.PermissionOption{
				{OptionID: "allow-once", Kind: acp.PermissionAllowOnce, Name: "Allow once"},
				{OptionID: "reject-once", Kind: acp.PermissionRejectOnce, Name: "Reject"},
			},
		})
		permDone <- res
	}()

	// Event-driven wait --permission should wake up immediately!
	wRes, err := mgr.muxWait(context.Background(), daemon.MuxWaitRequest{
		Target:     "agent",
		Permission: true,
		TimeoutMs:  3000,
		Capture:    true,
	})
	if err != nil || !wRes.Matched || wRes.Reason != "permission" {
		t.Fatalf("expected permission wait wakeup, got %+v err=%v", wRes, err)
	}
	if wRes.Capture == nil || wRes.Capture.Agent == nil || len(wRes.Capture.Agent.Permissions) != 1 {
		t.Fatalf("expected structured agent capture with 1 permission, got %+v", wRes.Capture)
	}

	// List permissions via muxPermissions.
	perms, err := mgr.muxPermissions(daemon.MuxPermissionsRequest{})
	if err != nil || len(perms.Permissions) != 1 || perms.Permissions[0].Title != "Run rm -rf /tmp/foo" {
		t.Fatalf("unexpected permissions response: %+v err=%v", perms, err)
	}

	// Approve via muxApprove.
	appRes, err := mgr.muxApprove(daemon.MuxApproveRequest{
		PermissionID: perms.Permissions[0].ID,
		Decision:     "allow",
	})
	if err != nil || !appRes.OK || appRes.Decision != "allow_once" {
		t.Fatalf("muxApprove failed: %+v err=%v", appRes, err)
	}

	select {
	case res := <-permDone:
		if res.Outcome.OptionID != "allow-once" {
			t.Fatalf("expected allow-once outcome, got %+v", res)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for permission goroutine to unblock")
	}

	// Test muxAgent mode switch.
	agRes, err := mgr.muxAgent(context.Background(), daemon.MuxAgentRequest{
		Target: "agent",
		Op:     "mode",
		Value:  "plan",
	})
	if err != nil || agRes.Mode != "plan" {
		t.Fatalf("muxAgent mode plan failed: %+v err=%v", agRes, err)
	}
}

func TestMuxDumpApplyLayoutAndBatch(t *testing.T) {
	mgr := NewWorkspaceManager(ManagerOptions{Root: t.TempDir(), Config: config.Default(), SkipTermPTY: true})
	defer mgr.Close()

	// Build a 2-pane layout and dump it.
	if _, err := mgr.muxSplit(daemon.MuxSplitRequest{Axis: "vertical", Kind: "terminal", Title: "tests"}); err != nil {
		t.Fatal(err)
	}
	spec, err := mgr.muxDumpLayout(daemon.MuxTargetRequest{})
	if err != nil || len(spec.Tabs) != 1 || spec.Tabs[0].Layout == nil || spec.Tabs[0].Layout.Axis != "vertical" {
		t.Fatalf("unexpected dumped layout: %+v err=%v", spec, err)
	}

	// Apply dumped layout into a new workspace.
	applyRes, err := mgr.muxApplyLayout(context.Background(), daemon.MuxApplyLayoutRequest{
		NewWorkspace: true,
		Spec:         spec,
	})
	if err != nil || !applyRes.OK || len(applyRes.Workspace.Panes) != 2 {
		t.Fatalf("muxApplyLayout failed: %+v err=%v", applyRes, err)
	}

	// Test muxBatch (valid item + failing item + stopOnError).
	bRes, err := mgr.muxBatch(context.Background(), daemon.MuxBatchRequest{
		StopOnError: true,
		Items: []daemon.MuxBatchItem{
			{Action: daemon.ActionMuxList},
			{Action: daemon.ActionMuxFocus, Payload: json.RawMessage(`{"target":"%99999"}`)},
			{Action: daemon.ActionMuxList},
		},
	})
	if err != nil {
		t.Fatalf("muxBatch error: %v", err)
	}
	if bRes.OK || len(bRes.Results) != 2 || !bRes.Results[0].OK || bRes.Results[1].OK {
		t.Fatalf("unexpected batch result: %+v", bRes)
	}
}

func TestMuxRealPTYSendWaitIdleAntiRaceAndExecInPane(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell PTY integration test")
	}
	root := t.TempDir()
	subDir := filepath.Join(root, "nested")
	if err := os.MkdirAll(subDir, 0755); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Shell = "/bin/sh"
	cfg.ShellArgs = nil
	mgr := NewWorkspaceManager(ManagerOptions{Root: root, Config: cfg})
	defer mgr.Close()

	sp, err := mgr.muxSplit(daemon.MuxSplitRequest{Kind: "terminal", Title: "sh-live"})
	if err != nil {
		t.Fatalf("split terminal: %v", err)
	}
	target := fmt.Sprintf("%%%d", sp.Pane.PaneID)

	// Wait for initial shell prompt to settle.
	if _, err := mgr.muxWait(context.Background(), daemon.MuxWaitRequest{
		Target:    target,
		Idle:      true,
		TimeoutMs: 5000,
	}); err != nil {
		t.Fatalf("wait initial shell idle: %v", err)
	}

	// 1. Anti-race test: send "sleep 0.25; echo ANTI_RACE_DONE" Enter --wait-idle --capture
	// Must wait for sleep to finish and capture ANTI_RACE_DONE!
	sendRes, err := mgr.muxSend(context.Background(), daemon.MuxSendRequest{
		Target:    target,
		Args:      []string{"sleep 0.25; echo ANTI_RACE_DONE", "Enter"},
		WaitIdle:  true,
		Capture:   true,
		TimeoutMs: 8000,
	})
	if err != nil {
		t.Fatalf("muxSend wait-idle failed: %v", err)
	}
	if sendRes.Capture == nil || !strings.Contains(sendRes.Capture.Text, "ANTI_RACE_DONE") {
		t.Fatalf("expected ANTI_RACE_DONE in captured screen (race condition if missing), got:\n%v", sendRes.Capture)
	}

	// 2. Exec --in-pane preserves shell state (cd + export) and returns exact non-zero exit code without trailing blank line.
	ex1, err := mgr.muxExec(context.Background(), daemon.MuxExecRequest{
		Target:    target,
		InPane:    true,
		Command:   fmt.Sprintf("cd %q && export DODO_INPANE_FLAG=42 && echo OK1", subDir),
		TimeoutMs: 8000,
	})
	if err != nil || ex1.ExitCode != 0 || ex1.Output != "OK1" {
		t.Fatalf("in-pane exec 1 failed: %+v err=%v", ex1, err)
	}

	ex2, err := mgr.muxExec(context.Background(), daemon.MuxExecRequest{
		Target:    target,
		InPane:    true,
		Command:   `printf '%s:%s\n' "$(basename "$PWD")" "$DODO_INPANE_FLAG"; (exit 7)`,
		TimeoutMs: 8000,
	})
	if err != nil {
		t.Fatalf("in-pane exec 2 error: %v", err)
	}
	if ex2.ExitCode != 7 || ex2.Output != "nested:42" {
		t.Fatalf("expected nested:42 and exit 7, got exit=%d out=%q", ex2.ExitCode, ex2.Output)
	}

	// 2b. Exec --in-pane --create on a workspace with NO terminal pane auto-creates and runs cleanly.
	mgr2 := NewWorkspaceManager(ManagerOptions{Root: root, Config: cfg})
	defer mgr2.Close()
	exAuto, err := mgr2.muxExec(context.Background(), daemon.MuxExecRequest{
		InPane:    true,
		Create:    true,
		Command:   "echo AUTO_CREATED",
		TimeoutMs: 8000,
	})
	if err != nil || exAuto.ExitCode != 0 || exAuto.Output != "AUTO_CREATED" {
		t.Fatalf("in-pane --create failed: %+v err=%v", exAuto, err)
	}

	// 3. Stateless exec with invalid target MUST error (no silent fallback).
	if _, err := mgr.muxExec(context.Background(), daemon.MuxExecRequest{
		Target:  "%99999",
		Command: "echo nope",
	}); err == nil {
		t.Fatal("expected error for invalid target in stateless mux exec")
	}
}

func TestMuxSubscribeEventsAndFollow(t *testing.T) {
	mgr := NewWorkspaceManager(ManagerOptions{Root: t.TempDir(), Config: config.Default(), SkipTermPTY: true})
	defer mgr.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	evPayload, _ := json.Marshal(daemon.MuxSubscribeRequest{Kind: "events"})
	gotCh := make(chan daemon.MuxEvent, 16)
	readyCh := make(chan struct{})
	errCh := make(chan error, 1)

	go func() {
		errCh <- mgr.HandleSubscribeRPC(ctx, evPayload, func(raw json.RawMessage) error {
			if len(raw) == 0 {
				close(readyCh)
				return nil
			}
			var ev daemon.MuxEvent
			if json.Unmarshal(raw, &ev) == nil {
				gotCh <- ev
			}
			return nil
		})
	}()

	select {
	case <-readyCh:
	case <-time.After(2 * time.Second):
		t.Fatal("subscribe handshake did not complete promptly")
	}

	if _, err := mgr.muxSplit(daemon.MuxSplitRequest{Kind: "files"}); err != nil {
		t.Fatal(err)
	}

	foundCreated := false
	deadline := time.After(2 * time.Second)
	for !foundCreated {
		select {
		case ev := <-gotCh:
			if ev.Type == "pane.created" && ev.Detail == "files" {
				foundCreated = true
			}
		case <-deadline:
			t.Fatal("timed out waiting for pane.created event")
		}
	}
	cancel()
	if err := <-errCh; err != nil {
		t.Fatalf("HandleSubscribeRPC returned unexpected error: %v", err)
	}
}

func TestMuxReviewRegressions(t *testing.T) {
	root := t.TempDir()
	mgr := NewWorkspaceManager(ManagerOptions{Root: root, Config: config.Default(), SkipTermPTY: true})
	defer mgr.Close()

	// 1. Per-pane event bus isolation: noisy pane 999 cannot evict pane 1's events.
	ch1, unsub1 := mgr.events.Subscribe(1, 4)
	defer unsub1()
	mgr.events.Publish(daemon.MuxEvent{Type: "agent.permission", PaneID: 1, Detail: "important"})
	for i := 0; i < 200; i++ {
		mgr.events.Publish(daemon.MuxEvent{Type: "pane.output", PaneID: 999})
	}
	select {
	case ev := <-ch1:
		if ev.PaneID != 1 || ev.Type != "agent.permission" {
			t.Fatalf("unexpected event on pane 1 sub: %+v", ev)
		}
	default:
		t.Fatal("pane 1 event was evicted by noisy pane 999")
	}

	// 2. state:busy must NOT match an exited terminal pane (while state:exited MUST match).
	sp, err := mgr.muxSplit(daemon.MuxSplitRequest{Kind: "terminal", Title: "exited-term"})
	if err != nil {
		t.Fatal(err)
	}
	ws := mgr.ActiveWorkspace()
	termPane := ws.Panes[sp.Pane.PaneID]
	termPane.ActiveTerminal().Exited = true
	mgr.mu.RLock()
	_, busyP, busyErr := mgr.resolveTargetLocked("state:busy")
	_, exitP, exitErr := mgr.resolveTargetLocked("state:exited")
	mgr.mu.RUnlock()
	if busyErr == nil && busyP != nil && busyP.ID == termPane.ID {
		t.Fatal("state:busy must not match an exited terminal pane")
	}
	if exitErr != nil || exitP == nil || exitP.ID != termPane.ID {
		t.Fatalf("expected state:exited to match %%%d, got %v err=%v", termPane.ID, exitP, exitErr)
	}

	// 3. Cross-tab swap clears stale ZoomedPaneID and updates both tabs' ActivePaneID.
	tab1 := ws.WorkspaceTab
	agPane := ws.FindPaneByKindAny(PaneAgent)
	tab1.ActivePaneID = agPane.ID
	tab1.ZoomedPaneID = agPane.ID

	nt, err := mgr.muxNewTab(daemon.MuxNewTabRequest{Kind: "files", Title: "tab2"})
	if err != nil {
		t.Fatal(err)
	}
	tab2 := ws.WorkspaceTab
	if _, err := mgr.muxSwapPane(daemon.MuxSwapPaneRequest{
		Source: fmt.Sprintf("%%%d", agPane.ID),
		Target: fmt.Sprintf("%%%d", nt.Pane.PaneID),
	}); err != nil {
		t.Fatalf("cross-tab swap failed: %v", err)
	}
	if tab1.ZoomedPaneID != 0 {
		t.Fatalf("expected tab1 ZoomedPaneID cleared after moving zoomed pane out, got %d", tab1.ZoomedPaneID)
	}
	if tab1.ActivePaneID != nt.Pane.PaneID || tab2.ActivePaneID != agPane.ID {
		t.Fatalf("expected tab ActivePaneIDs updated after cross-tab swap: tab1=%d tab2=%d", tab1.ActivePaneID, tab2.ActivePaneID)
	}

	// 4. muxApplyLayout rejects nonexistent leaf dir BEFORE destroying existing panes.
	beforeCount := len(ws.Panes)
	_, err = mgr.muxApplyLayout(context.Background(), daemon.MuxApplyLayoutRequest{
		Spec: daemon.MuxLayoutSpec{
			Version: 1,
			Tabs: []daemon.MuxTabLayoutSpec{
				{Layout: &daemon.MuxLayoutNodeSpec{Kind: "terminal", Dir: "no-such-subdir"}},
			},
		},
	})
	if err == nil {
		t.Fatal("expected error for nonexistent dir in apply-layout")
	}
	if len(ws.Panes) != beforeCount {
		t.Fatalf("existing panes were destroyed despite upfront validation error: before=%d after=%d", beforeCount, len(ws.Panes))
	}

	// 5. diffAppendedLines handles scrolling + partial last-line completion without re-dumping whole buffer.
	prev := []string{"L1", "L2", "L3", "building "}
	cur := []string{"L3", "building done", "L5"}
	if got := diffAppendedLines(prev, cur); got != "building done\nL5" {
		t.Fatalf("expected only completed/new tail lines, got %q", got)
	}

	// 6. muxApplyLayout respects busy guard on existing workspace unless Force=true,
	//    and does NOT try to recreate a worktree when NewWorkspace=false.
	agPane2 := ws.FindPaneByKindAny(PaneAgent)
	agPane2.Agent.mu.Lock()
	agPane2.Agent.turnActive = true
	agPane2.Agent.mu.Unlock()

	_, err = mgr.muxApplyLayout(context.Background(), daemon.MuxApplyLayoutRequest{
		Spec: daemon.MuxLayoutSpec{
			Version:  1,
			Worktree: "dodo/existing-branch",
			Tabs: []daemon.MuxTabLayoutSpec{
				{Layout: &daemon.MuxLayoutNodeSpec{Kind: "agent"}},
			},
		},
	})
	var ce *daemon.ControlError
	if !errors.As(err, &ce) || ce.Code != daemon.CodeControlBusy {
		t.Fatalf("expected CodeControlBusy when replacing busy workspace without Force, got %v", err)
	}
	resApply, err := mgr.muxApplyLayout(context.Background(), daemon.MuxApplyLayoutRequest{
		Force: true,
		Spec: daemon.MuxLayoutSpec{
			Version:  1,
			Worktree: "dodo/existing-branch",
			Tabs: []daemon.MuxTabLayoutSpec{
				{Layout: &daemon.MuxLayoutNodeSpec{Kind: "agent"}},
			},
		},
	})
	if err != nil || !resApply.OK {
		t.Fatalf("expected apply with Force=true on existing workspace (even with spec.Worktree set) to succeed, got %+v err=%v", resApply, err)
	}
}

func TestMuxRound2RealPTYExitHandling(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell PTY integration test")
	}
	root := t.TempDir()
	cfg := config.Default()
	cfg.Shell = "/bin/sh"
	cfg.ShellArgs = nil
	mgr := NewWorkspaceManager(ManagerOptions{Root: root, Config: cfg})
	defer mgr.Close()

	// 1. send "exit 0" Enter --wait-exit on an auto-closing terminal pane must return reason="exit" (not not_found).
	sp1, err := mgr.muxSplit(daemon.MuxSplitRequest{Kind: "terminal"})
	if err != nil {
		t.Fatal(err)
	}
	t1 := fmt.Sprintf("%%%d", sp1.Pane.PaneID)
	_, _ = mgr.muxWait(context.Background(), daemon.MuxWaitRequest{Target: t1, Idle: true, TimeoutMs: 5000})

	sendExit, err := mgr.muxSend(context.Background(), daemon.MuxSendRequest{
		Target:    t1,
		Args:      []string{"exit 0", "Enter"},
		WaitExit:  true,
		Capture:   true,
		TimeoutMs: 5000,
	})
	if err != nil || sendExit.Wait == nil || !sendExit.Wait.Matched || sendExit.Wait.Reason != "exit" {
		t.Fatalf("expected --wait-exit on exit 0 pane to succeed with reason=exit, got %+v err=%v", sendExit, err)
	}

	// 2. exec --in-pane running `exit 3` returns exitCode=3 promptly instead of hanging until timeout.
	sp2, err := mgr.muxSplit(daemon.MuxSplitRequest{Kind: "terminal"})
	if err != nil {
		t.Fatal(err)
	}
	t2 := fmt.Sprintf("%%%d", sp2.Pane.PaneID)
	_, _ = mgr.muxWait(context.Background(), daemon.MuxWaitRequest{Target: t2, Idle: true, TimeoutMs: 5000})

	exExit, err := mgr.muxExec(context.Background(), daemon.MuxExecRequest{
		Target:    t2,
		InPane:    true,
		Command:   "echo BYE; exit 3",
		TimeoutMs: 5000,
	})
	if err != nil || exExit.ExitCode != 3 {
		t.Fatalf("expected --in-pane shell exit 3 to return immediately with exitCode=3, got %+v err=%v", exExit, err)
	}
}
