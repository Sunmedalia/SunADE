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

	"dodo/internal/agent/llm"
	"dodo/internal/config"
	"dodo/internal/daemon"
)

type stubLLMProvider struct {
	reply string
}

func (s *stubLLMProvider) ID() string   { return "stub" }
func (s *stubLLMProvider) Kind() string { return "openai" }
func (s *stubLLMProvider) Capabilities() llm.ProviderCapabilities {
	return llm.ProviderCapabilities{}
}
func (s *stubLLMProvider) Stream(_ context.Context, _ llm.StreamRequest, emit func(llm.StreamEvent)) (llm.Usage, string, error) {
	emit(llm.StreamEvent{Kind: llm.EventTextDelta, Text: s.reply})
	return llm.Usage{InputTokens: 12, OutputTokens: 8}, "end_turn", nil
}

func TestLayoutBSPSplitResizeNavigateRemove(t *testing.T) {
	root := &LayoutNode{PaneID: 1}
	if !root.SplitLeaf(1, SplitHorizontal, 2, 0.5) {
		t.Fatal("expected split leaf 1")
	}
	if !root.SplitLeaf(2, SplitVertical, 3, 0.5) {
		t.Fatal("expected split leaf 2")
	}
	ids := root.LeafIDs()
	if len(ids) != 3 || ids[0] != 1 || ids[1] != 2 || ids[2] != 3 {
		t.Fatalf("unexpected leaves: %v", ids)
	}
	rects, divs := root.Layout(Rect{0, 0, 100, 40}, 0)
	if len(rects) != 3 || len(divs) != 2 {
		t.Fatalf("unexpected layout: rects=%d divs=%d", len(rects), len(divs))
	}
	// Navigate right from pane 1 should hit pane 2 or 3.
	next, ok := NavigateRects(rects, 1, DirRight)
	if !ok || (next != 2 && next != 3) {
		t.Fatalf("Navigate right from 1 = (%d, %v)", next, ok)
	}
	// Navigate down from pane 2 should hit pane 3.
	next, ok = NavigateRects(rects, 2, DirDown)
	if !ok || next != 3 {
		t.Fatalf("Navigate down from 2 = (%d, %v)", next, ok)
	}
	if !ResizePane(root, 1, DirRight, 0.1) {
		t.Fatal("expected ResizePane to succeed")
	}
	newRoot, ok := RemoveLeaf(root, 2)
	if !ok || len(newRoot.LeafIDs()) != 2 {
		t.Fatalf("RemoveLeaf failed: ok=%v leaves=%v", ok, newRoot.LeafIDs())
	}
}

func TestWorkspaceTabsKeepPaneOperationsInTheirLayouts(t *testing.T) {
	mgr := NewWorkspaceManager(ManagerOptions{Root: t.TempDir(), SkipTermPTY: true})
	t.Cleanup(mgr.Close)
	ws := mgr.ActiveWorkspace()
	first := ws.WorkspaceTab
	agent := ws.ActivePane()
	term, err := mgr.SplitActive(SplitHorizontal, PaneTerminal)
	if err != nil {
		t.Fatal(err)
	}
	mgr.ToggleZoom()
	mgr.NewWorkspaceTab()
	second := ws.WorkspaceTab
	if second == first || ws.ActivePane() == agent || len(ws.Layout.LeafIDs()) != 1 {
		t.Fatal("expected an independent tab with its own Agent")
	}
	if !mgr.SwitchWorkspaceTab(ws.ID, first.ID) || ws.ActivePane() != term || ws.ZoomedPaneID != term.ID {
		t.Fatal("returning to a tab should restore its focused pane and zoom")
	}
	mgr.SwitchWorkspaceTab(ws.ID, second.ID)

	mgr.mu.Lock()
	err = mgr.closeTerminalTabLocked(ws, term, term.ActiveTerminal())
	mgr.mu.Unlock()
	if err != nil || ws.WorkspaceTab != second || first.ActivePaneID != agent.ID || first.ZoomedPaneID != 0 {
		t.Fatalf("closing a hidden terminal should only change its own layout, got %v", err)
	}
	target := fmt.Sprintf("%%%d", agent.ID)
	if _, err := mgr.muxSplit(daemon.MuxSplitRequest{Target: target, Kind: "files"}); err != nil {
		t.Fatal(err)
	}
	if ws.WorkspaceTab != second || len(second.Layout.LeafIDs()) != 1 || len(first.Layout.LeafIDs()) != 2 {
		t.Fatal("mux split should affect the targeted tab")
	}
	if list := mgr.muxList(daemon.MuxListRequest{}); list.TotalPanes != 3 {
		t.Fatalf("mux should list panes on every tab, got %d", list.TotalPanes)
	}
	if _, err := mgr.muxFocus(daemon.MuxTargetRequest{Target: target}); err != nil || ws.WorkspaceTab != first {
		t.Fatalf("mux focus should reveal the target tab, got %v", err)
	}
	if err := mgr.CloseWorkspaceTab(ws.ID, first.ID); err != nil || ws.WorkspaceTab != second || len(ws.Panes) != 1 {
		t.Fatalf("closing a tab should remove only its panes, got %v", err)
	}
	if err := mgr.CloseWorkspaceTab(ws.ID, second.ID); err == nil {
		t.Fatal("expected the last tab in the workspace to stay open")
	}
}

func TestWorkspaceManagerCompanionAndMuxRPC(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "hello.go"), []byte("package main\nfunc main() {}\n"), 0644); err != nil {
		t.Fatal(err)
	}
	mgr := NewWorkspaceManager(ManagerOptions{
		Root:        dir,
		Config:      config.Default(),
		SkipTermPTY: true,
	})
	defer mgr.Close()

	// Initial state: 1 workspace, 1 agent pane.
	ws := mgr.ActiveWorkspace()
	if ws == nil || ws.ActivePane().Kind != PaneAgent {
		t.Fatalf("expected initial agent pane")
	}

	// Toggle Files companion open -> 2 panes.
	fp := mgr.TogglePane(PaneFiles)
	if fp == nil || fp.Kind != PaneFiles || len(ws.Layout.LeafIDs()) != 2 {
		t.Fatalf("expected files companion open, leaves=%v", ws.Layout.LeafIDs())
	}

	// Open file and check syntax preview snapshot.
	if err := ws.Files.OpenFile(context.Background(), "hello.go"); err != nil {
		t.Fatalf("OpenFile: %v", err)
	}
	snap := ws.Files.Snapshot()
	if snap.RelPath != "hello.go" || len(snap.Lines) < 2 {
		t.Fatalf("unexpected file preview snapshot: %+v", snap)
	}

	// Toggle Files again while focused -> hides the companion (kept alive) and returns to Agent.
	mgr.TogglePane(PaneFiles)
	if len(ws.Layout.LeafIDs()) != 1 || ws.ActivePane().Kind != PaneAgent {
		t.Fatalf("expected toggle to hide companion and return to agent")
	}
	if ws.Panes[fp.ID] != fp || mgr.PaneState(PaneFiles) != PaneHidden {
		t.Fatalf("hidden Files pane should stay alive")
	}

	// Mux RPC: split + list + resize + zoom + layout + exec.
	splitPayload, _ := json.Marshal(daemon.MuxSplitRequest{Axis: "horizontal", Kind: "terminal"})
	raw, err := mgr.HandleControlRPC(context.Background(), daemon.ActionMuxSplit, splitPayload)
	if err != nil {
		t.Fatalf("mux.split: %v", err)
	}
	var splitRes daemon.MuxSplitResponse
	if err := json.Unmarshal(raw, &splitRes); err != nil || splitRes.Pane.Kind != "terminal" {
		t.Fatalf("unexpected split response: %s (%v)", string(raw), err)
	}

	raw, err = mgr.HandleControlRPC(context.Background(), daemon.ActionMuxList, nil)
	if err != nil {
		t.Fatalf("mux.list: %v", err)
	}
	var listRes daemon.MuxListResponse
	// agent + hidden files + terminal
	if err := json.Unmarshal(raw, &listRes); err != nil || listRes.TotalPanes != 3 {
		t.Fatalf("unexpected list response: %+v (%v)", listRes, err)
	}

	resizePayload, _ := json.Marshal(daemon.MuxResizeRequest{Dir: "left", Step: 0.1})
	if _, err := mgr.HandleControlRPC(context.Background(), daemon.ActionMuxResize, resizePayload); err != nil {
		t.Fatalf("mux.resize: %v", err)
	}

	execPayload, _ := json.Marshal(daemon.MuxExecRequest{Command: "echo hello-dodo"})
	raw, err = mgr.HandleControlRPC(context.Background(), daemon.ActionMuxExec, execPayload)
	if err != nil {
		t.Fatalf("mux.exec: %v", err)
	}
	var execRes daemon.MuxExecResponse
	if err := json.Unmarshal(raw, &execRes); err != nil || execRes.ExitCode != 0 || !strings.Contains(execRes.Output, "hello-dodo") {
		t.Fatalf("unexpected mux.exec response: %+v (%v)", execRes, err)
	}
}

func TestHidePaneKeepsResourcesAndRestoresInPlace(t *testing.T) {
	mgr := NewWorkspaceManager(ManagerOptions{Root: t.TempDir(), SkipTermPTY: true})
	t.Cleanup(mgr.Close)
	ws := mgr.ActiveWorkspace()
	agent := ws.ActivePane()

	term := mgr.TogglePane(PaneTerminal)
	diff := mgr.TogglePane(PaneDiff) // stacks below the terminal
	if got := ws.Layout.LeafIDs(); len(got) != 3 || got[0] != agent.ID || got[1] != term.ID || got[2] != diff.ID {
		t.Fatalf("unexpected layout %v", got)
	}
	ResizePane(ws.Layout, agent.ID, DirRight, 0.1)
	ratio := ws.Layout.Ratio
	termTab := term.ActiveTerminal()

	// Alt+T while terminal is unfocused focuses it; pressing again hides it.
	if p := mgr.TogglePane(PaneTerminal); p != term || ws.ActivePaneID != term.ID {
		t.Fatal("expected TogglePane to focus visible terminal first")
	}
	mgr.TogglePane(PaneTerminal)
	if mgr.PaneState(PaneTerminal) != PaneHidden || ws.Panes[term.ID] != term || ws.ActivePaneID != diff.ID {
		t.Fatalf("terminal should be hidden but alive, focus on its sibling; active=%d", ws.ActivePaneID)
	}
	if got := ws.Layout.LeafIDs(); len(got) != 2 {
		t.Fatalf("hidden pane should leave the layout, got %v", got)
	}
	if st := mgr.GlobalStats(); st.Terminals != 1 {
		t.Fatalf("hidden terminals still count as live, got %d", st.Terminals)
	}

	// Restore puts it back above the diff pane with the same session.
	if p := mgr.TogglePane(PaneTerminal); p != term || term.ActiveTerminal() != termTab {
		t.Fatal("restore should return the same pane and terminal session")
	}
	if got := ws.Layout.LeafIDs(); len(got) != 3 || got[1] != term.ID || got[2] != diff.ID {
		t.Fatalf("restore should return to original slot, got %v", got)
	}
	if ws.Layout.Ratio != ratio {
		t.Fatalf("outer split ratio changed: %v -> %v", ratio, ws.Layout.Ratio)
	}

	// Hidden agent pane on the left restores to the left side.
	if err := mgr.HidePane(agent.ID); err != nil {
		t.Fatal(err)
	}
	if mgr.FocusKind(PaneAgent) != agent || ws.Layout.LeafIDs()[0] != agent.ID {
		t.Fatalf("agent should restore on the left, got %v", ws.Layout.LeafIDs())
	}

	// Sibling closed while hidden -> fall back to the default companion slot.
	_ = mgr.HidePane(term.ID)
	if err := mgr.ClosePane(diff.ID); err != nil {
		t.Fatal(err)
	}
	mgr.TogglePaneVisibility(PaneTerminal)
	if got := ws.Layout.LeafIDs(); len(got) != 2 || got[1] != term.ID {
		t.Fatalf("expected fallback placement, got %v", got)
	}

	// Closing a hidden pane destroys it; closing a tab releases hidden panes too.
	_ = mgr.HidePane(term.ID)
	if err := mgr.ClosePane(term.ID); err != nil || ws.Panes[term.ID] != nil || len(ws.Hidden) != 0 {
		t.Fatalf("closing a hidden pane should remove it, err=%v", err)
	}
	mgr.NewWorkspaceTab()
	second := ws.WorkspaceTab
	mgr.TogglePane(PaneFiles)
	files := ws.ActivePane()
	mgr.TogglePane(PaneFiles)
	if err := mgr.CloseWorkspaceTab(ws.ID, second.ID); err != nil || ws.Panes[files.ID] != nil {
		t.Fatalf("closing a tab should release its hidden panes, err=%v", err)
	}
	if err := mgr.HidePane(agent.ID); err == nil {
		t.Fatal("the only visible pane must not be hidden")
	}
}

func TestWorkspaceTabTitlesAndCycling(t *testing.T) {
	mgr := NewWorkspaceManager(ManagerOptions{Root: t.TempDir(), SkipTermPTY: true})
	t.Cleanup(mgr.Close)
	ws := mgr.ActiveWorkspace()
	first := ws.WorkspaceTab
	mgr.NewWorkspaceTab()
	mgr.NewWorkspaceTab()
	if mgr.CycleWorkspaceTab(1); ws.WorkspaceTab != first {
		t.Fatal("next tab should wrap to the first")
	}
	if mgr.CycleWorkspaceTab(-1); ws.WorkspaceTab == first {
		t.Fatal("prev tab should wrap to the last")
	}
	mgr.RenameWorkspaceTab("  review  ")
	_, tabs := mgr.WorkspaceTabs()
	if tabs[2].Title != "review" || tabs[2].Label() != "3 review" || tabs[0].Title == "" {
		t.Fatalf("unexpected titles %+v", tabs)
	}
	mgr.RenameWorkspaceTab("")
	if _, tabs = mgr.WorkspaceTabs(); tabs[2].Title == "review" {
		t.Fatal("empty rename should restore the auto title")
	}
}

func TestReviewControllerAcceptAndRejectHunk(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sample.txt")
	if err := os.WriteFile(path, []byte("line1\nline2-new\nline3\n"), 0644); err != nil {
		t.Fatal(err)
	}
	mgr := NewWorkspaceManager(ManagerOptions{
		Root:        dir,
		Config:      config.Default(),
		SkipTermPTY: true,
	})
	defer mgr.Close()

	rev := mgr.ActiveWorkspace().Review
	rev.RecordAgentWrite(path, "line1\nline2\nline3\n", true, "line1\nline2-new\nline3\n", "dodo-native")
	if sum := rev.Summary(); sum.PendingFiles != 1 || sum.Added != 1 || sum.Removed != 1 {
		t.Fatalf("unexpected review summary: %+v", sum)
	}
	if err := rev.RejectHunk(0, 0); err != nil {
		t.Fatalf("RejectHunk: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "line1\nline2\nline3\n" {
		t.Fatalf("expected reverted disk content, got %q", string(got))
	}
	if sum := rev.Summary(); sum.PendingFiles != 0 {
		t.Fatalf("expected 0 pending files after reject, got %+v", sum)
	}
}

func TestNativeAgentControllerRoundTrip(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Default()
	cfg.NativeAgent.DefaultProvider = "openai"
	cfg.NativeAgent.DefaultModel = "gpt-5"
	cfg.AgentSecrets = map[string]string{"openai": "sk-test"}

	mgr := NewWorkspaceManager(ManagerOptions{
		Root:        dir,
		Config:      cfg,
		SkipTermPTY: true,
	})
	defer mgr.Close()

	ag := mgr.ActiveWorkspace().PrimaryAgent()
	ag.SetProviderFactory(func(_ string, _ config.LLMProviderConfig, _, _ string) (llm.Provider, error) {
		return &stubLLMProvider{reply: "Hello from dodo-native!"}, nil
	})

	if err := ag.Send("say hi", nil); err != nil {
		t.Fatalf("Send: %v", err)
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		snap := ag.Snapshot()
		if !snap.TurnActive && len(snap.Items) >= 2 {
			found := false
			for _, it := range snap.Items {
				if it.Kind == ItemAssistant && strings.Contains(it.Text, "Hello from dodo-native!") {
					found = true
				}
			}
			if found {
				return
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for assistant reply; snapshot=%+v", ag.Snapshot())
}

func TestAddTerminalTabRestoresHiddenAndSpawnsNewTab(t *testing.T) {
	mgr := NewWorkspaceManager(ManagerOptions{
		Root:        t.TempDir(),
		Config:      config.Default(),
		SkipTermPTY: true,
	})
	defer mgr.Close()

	termPane := mgr.TogglePane(PaneTerminal)
	if termPane == nil || len(termPane.Terms) != 1 {
		t.Fatalf("expected 1 terminal tab initially, got %v", termPane)
	}
	if err := mgr.HideActivePane(); err != nil {
		t.Fatalf("HideActivePane: %v", err)
	}
	if mgr.PaneState(PaneTerminal) != PaneHidden {
		t.Fatalf("expected terminal to be hidden, got %v", mgr.PaneState(PaneTerminal))
	}

	tab := mgr.AddTerminalTab()
	if tab == nil {
		t.Fatal("expected AddTerminalTab to create a new terminal tab")
	}
	if mgr.PaneState(PaneTerminal) != PaneVisible {
		t.Fatalf("expected terminal to be restored visible, got %v", mgr.PaneState(PaneTerminal))
	}
	if len(termPane.Terms) != 2 {
		t.Fatalf("expected 2 terminal tabs after AddTerminalTab on hidden terminal, got %d", len(termPane.Terms))
	}
}
