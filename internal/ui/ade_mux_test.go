package ui

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gdamore/tcell/v3"
	"github.com/gdamore/tcell/v3/vt"
	"sunade/internal/acp"
	"sunade/internal/agent/llm"
	"sunade/internal/agent/tools"
	"sunade/internal/config"
	"sunade/internal/text"
)

func configureMockNativeProvider(t *testing.T, a *App, factory func(id string) llm.Provider) {
	t.Helper()
	a.cfg.FilePath = filepath.Join(t.TempDir(), "config.json")
	a.cfg.NativeAgent = config.DefaultNativeAgentConfig()
	a.cfg.NativeAgent.DefaultProvider = "anthropic"
	a.cfg.NativeAgent.DefaultModel = "claude-sonnet-4-5"
	a.cfg.AgentSecrets = map[string]string{"anthropic": "sk-test-ade-key"}
	a.nativeProviderFactory = func(id string, _ config.LLMProviderConfig, _, _ string) (llm.Provider, error) {
		return factory(id), nil
	}
}

type adeStreamingMockProvider struct {
	mu      sync.Mutex
	reply   string
	delay   time.Duration
	failErr error
	calls   int
}

func (p *adeStreamingMockProvider) ID() string   { return "anthropic" }
func (p *adeStreamingMockProvider) Kind() string { return "anthropic" }
func (p *adeStreamingMockProvider) Capabilities() llm.ProviderCapabilities {
	return llm.ProviderCapabilities{SupportsPromptCache: true, SupportsThinking: true, SupportsTools: true}
}
func (p *adeStreamingMockProvider) Stream(ctx context.Context, _ llm.StreamRequest, onEvent func(llm.StreamEvent)) (llm.Usage, string, error) {
	p.mu.Lock()
	p.calls++
	reply := p.reply
	delay := p.delay
	failErr := p.failErr
	p.mu.Unlock()
	if delay > 0 {
		select {
		case <-time.After(delay):
		case <-ctx.Done():
			return llm.Usage{}, "", ctx.Err()
		}
	}
	if failErr != nil {
		return llm.Usage{}, "", failErr
	}
	if reply != "" && onEvent != nil {
		onEvent(llm.StreamEvent{Kind: llm.EventTextDelta, Text: reply})
	}
	return llm.Usage{InputTokens: 100, OutputTokens: 20}, "end_turn", nil
}

func drainUIUpdates(a *App) {
	for {
		select {
		case fn := <-a.updates:
			fn()
		default:
			return
		}
	}
}

func TestADEFirstWorkbenchPreservesSessionAndOpenBuffers(t *testing.T) {
	a, mt := testApp(t)
	mt.SetSize(vt.Coord{X: 120, Y: 36})
	a.screen.Sync()

	f1 := filepath.Join(a.root, "one.go")
	f2 := filepath.Join(a.root, "two.go")
	if err := os.WriteFile(f1, []byte("package main\nfunc one() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f2, []byte("package main\nfunc two() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := a.open(f1); err != nil {
		t.Fatal(err)
	}
	doc1 := a.view().Doc
	doc1.Buffer.Apply([]text.Edit{{Start: doc1.Buffer.Len(), End: doc1.Buffer.Len(), Text: "// dirty edit\n"}}, nil, nil)
	if err := a.open(f2); err != nil {
		t.Fatal(err)
	}
	a.splitEditor()

	configureMockNativeProvider(t, a, func(string) llm.Provider {
		return &adeStreamingMockProvider{reply: "hello from ADE"}
	})
	a.selectACPAgent(config.NativeAgentID, "SunADE Native", config.AgentConfig{})
	origACP := a.acp
	origSess := origACP.nativeSession
	if origSess == nil {
		t.Fatal("expected live native session in ADE")
	}
	a.appendACPUserBlock("ADE prompt", nil)
	a.enterADEMode()
	a.draw()

	if !a.inADEMode() {
		t.Fatal("SunADE must always run in ADE mode")
	}
	if row0 := screenRowText(a, 0); !strings.Contains(row0, "SunADE") || !strings.Contains(row0, "+") {
		t.Fatalf("expected minimalist SunADE workspace bar with + on row 0, got %q", row0)
	}
	if status := screenRowText(a, 35); !strings.Contains(status, "AGENT") && !strings.Contains(status, "CODE") && !strings.Contains(status, "SUNADE") {
		t.Fatalf("expected mode pill on bottom status bar, got %q", status)
	}
	if a.adeMux == nil || a.activeADELane() == nil || a.acp != origACP || a.acp != a.activeADELane().ACP {
		t.Fatalf("ADE mux did not preserve existing a.acp session invariant")
	}
	if a.acp.nativeSession != origSess {
		t.Fatal("entering ADE unexpectedly replaced running Native Agent session")
	}
	if len(a.editorPanes()) != 2 {
		t.Fatalf("split editor panes in Code stage not preserved: got %d panes", len(a.editorPanes()))
	}
	if !doc1.Dirty() || !strings.Contains(doc1.Buffer.String(), "// dirty edit") {
		t.Fatal("unsaved edit in open document was lost")
	}
}

func TestADEMultiLaneExecutionMultiplexingAndRaceSafety(t *testing.T) {
	a, mt := testApp(t)
	mt.SetSize(vt.Coord{X: 130, Y: 36})
	a.screen.Sync()

	var mu sync.Mutex
	providerIdx := 0
	providers := []*adeStreamingMockProvider{
		{reply: "LANE_ONE_REPLY", delay: 30 * time.Millisecond},
		{reply: "LANE_TWO_BACKGROUND_REPLY", delay: 50 * time.Millisecond},
	}
	configureMockNativeProvider(t, a, func(string) llm.Provider {
		mu.Lock()
		defer mu.Unlock()
		p := providers[providerIdx%len(providers)]
		providerIdx++
		return p
	})

	a.enterADEMode()
	lane1 := a.activeADELane()
	a.selectACPAgent(config.NativeAgentID, "SunBook Native", config.AgentConfig{})

	// Create Lane #2 (Shared) and start its native session.
	lane2, err := a.createADELane("Backend", config.NativeAgentID, adeLaneShared, "", "", "")
	if err != nil {
		t.Fatalf("createADELane lane2: %v", err)
	}
	a.startNativeAgentSession("")

	// Switch back to Lane #1 while kicking off a prompt on Lane #2 and Lane #1 concurrently via broadcast!
	a.switchADELane(lane1.ID)
	a.broadcastADEPrompt([]int{lane1.ID, lane2.ID}, "run parallel check")

	// While both run, actively switch focus and redraw to exercise race safety.
	if a.acpRunningLaneCount() < 1 {
		t.Fatalf("expected running lanes > 0")
	}
	a.draw()

	waitNativeAgentUntil(t, a, 5*time.Second, func() bool {
		return !lane1.ACP.turnActive && !lane2.ACP.turnActive &&
			len(lane1.ACP.blocks) >= 3 && len(lane2.ACP.blocks) >= 3
	})

	// Verify invariant a.acp == activeLane.ACP and zero transcript bleed.
	if a.acp != lane1.ACP || a.activeADELane().ID != lane1.ID {
		t.Fatalf("a.acp invariant violated: activeLane=%v", a.activeADELane())
	}
	laneText := func(st *acpState) string {
		var sb strings.Builder
		for _, b := range st.blocks {
			sb.WriteString(b.Text.String())
			sb.WriteByte('\n')
		}
		return sb.String()
	}
	t1 := laneText(lane1.ACP)
	t2 := laneText(lane2.ACP)
	if !strings.Contains(t1, "LANE_ONE_REPLY") || strings.Contains(t1, "LANE_TWO_BACKGROUND_REPLY") {
		t.Fatalf("lane1 transcript bleed or missing reply: %q", t1)
	}
	if !strings.Contains(t2, "LANE_TWO_BACKGROUND_REPLY") || strings.Contains(t2, "LANE_ONE_REPLY") {
		t.Fatalf("lane2 transcript bleed or missing reply: %q", t2)
	}
	if !lane2.Unread {
		t.Fatal("expected background lane2.Unread == true after background turn finished")
	}
	if lane2.LastActivity.IsZero() {
		t.Fatal("expected lane2.LastActivity to be stamped")
	}

	// Switching to Lane #2 clears Unread and projects a.acp = lane2.ACP.
	a.switchADELane(lane2.ID)
	if lane2.Unread || a.acp != lane2.ACP {
		t.Fatalf("switchADELane did not clear unread or swap a.acp: unread=%v same=%v", lane2.Unread, a.acp == lane2.ACP)
	}

	// Shared-lane write conflict guard: Lane #1 writes shared.go, then Lane #2 writes shared.go
	// while Lane #1 still has unaccepted pending hunks -> ExternalConflict + warning block on Lane #2.
	sharedPath := filepath.Join(a.root, "shared.go")
	if err := os.WriteFile(sharedPath, []byte("package main\nvar x = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := lane1.ACP.nativeHost.WriteWorkspaceText(context.Background(), sharedPath, "package main\nvar x = 2\n", "SunBook Native"); err != nil {
		t.Fatalf("lane1 write failed: %v", err)
	}
	drainUIUpdates(a)
	rf := a.agentReview.Session.FileByPath(a.canonicalReviewPath(sharedPath))
	if rf == nil || rf.LaneID != lane1.ID {
		t.Fatalf("expected review file stamped with lane1 ID=%d, got %+v", lane1.ID, rf)
	}
	if _, err := lane2.ACP.nativeHost.WriteWorkspaceText(context.Background(), sharedPath, "package main\nvar x = 3\n", "SunBook Native"); err != nil {
		t.Fatalf("lane2 write failed: %v", err)
	}
	drainUIUpdates(a)
	rf = a.agentReview.Session.FileByPath(a.canonicalReviewPath(sharedPath))
	if rf == nil || !rf.ExternalConflict {
		t.Fatalf("expected ExternalConflict on shared-lane write collision, got %+v", rf)
	}
	if !strings.Contains(laneText(lane2.ACP), "Shared-lane write conflict") {
		t.Fatalf("expected shared-lane conflict warning block on lane2, got %q", laneText(lane2.ACP))
	}

	// Worktree lane uses its own WorkRoot & independent Review state.
	wtDir := t.TempDir()
	wtLane, err := a.createADELane("Feature WT", config.NativeAgentID, adeLaneWorktree, wtDir, "feat/wt", "main")
	if err != nil {
		t.Fatalf("createADELane worktree: %v", err)
	}
	if wtLane.Review == nil || wtLane.Review == a.agentReview {
		t.Fatal("expected worktree lane to own an independent Review state")
	}
	a.startNativeAgentSession("")
	if wtLane.ACP.nativeHost == nil || wtLane.ACP.nativeHost.root != wtDir {
		t.Fatalf("expected worktree nativeHost.root=%q, got %+v", wtDir, wtLane.ACP.nativeHost)
	}

	// Enforce maxLanes cap (default 6).
	for a.acpLaneCount() < 6 {
		if _, err := a.createADELane("", config.NativeAgentID, adeLaneShared, "", "", ""); err != nil {
			t.Fatalf("unexpected error before cap: %v", err)
		}
	}
	if _, err := a.createADELane("Overflow", config.NativeAgentID, adeLaneShared, "", "", ""); err == nil {
		t.Fatal("expected maxLanes cap error on 7th lane")
	}

	// Closing a running lane without force prompts confirmation modal; force closes cleanly.
	cur := a.activeADELane()
	cur.ACP.turnActive = true
	a.closeADELane(cur.ID, false)
	if a.modal == nil {
		t.Fatal("expected confirmation modal when closing running lane without force")
	}
	a.closeModal(true)
	beforeCount := a.acpLaneCount()
	a.closeADELane(cur.ID, true)
	if a.acpLaneCount() != beforeCount-1 {
		t.Fatalf("expected lane count %d after force close, got %d", beforeCount-1, a.acpLaneCount())
	}

	// Closing down to the last lane refuses removing the last lane and resets it instead.
	for a.acpLaneCount() > 1 {
		a.closeADELane(a.adeMux.lanes[len(a.adeMux.lanes)-1].ID, true)
	}
	lastID := a.adeMux.lanes[0].ID
	a.appendACPUserBlock("will be cleared", nil)
	a.closeADELane(lastID, true)
	if a.acpLaneCount() != 1 || len(a.adeMux.lanes[0].ACP.blocks) != 0 {
		t.Fatalf("closing last lane should reset transcript while keeping 1 lane, got count=%d blocks=%d", a.acpLaneCount(), len(a.adeMux.lanes[0].ACP.blocks))
	}
}

func TestADECrossLaneUnifiedPermissionQueue(t *testing.T) {
	a, mt := testApp(t)
	mt.SetSize(vt.Coord{X: 120, Y: 36})
	a.screen.Sync()
	a.enterADEMode()

	lane1 := a.activeADELane()
	lane1.ACP.agentName = "SunBook Native"
	lane1.ACP.connectSeq = 1
	lane2, err := a.createADELane("", "", adeLaneShared, "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	lane2.ACP.agentName = "Claude Code"
	lane2.ACP.connectSeq = 1
	a.switchADELane(lane1.ID)

	bridge2 := &acpHostBridge{
		app:       a,
		targetACP: lane2.ACP,
		laneID:    lane2.ID,
		laneTitle: a.laneDisplayName(lane2),
		seq:       1,
		root:      a.root,
		agentName: "Claude Code",
		agentCfg:  config.AgentConfig{Name: "Claude Code", PermissionTimeoutSec: 30},
	}
	bridge1 := &acpHostBridge{
		app:       a,
		targetACP: lane1.ACP,
		laneID:    lane1.ID,
		laneTitle: a.laneDisplayName(lane1),
		seq:       1,
		root:      a.root,
		agentName: "SunBook Native",
		agentCfg:  config.AgentConfig{Name: "SunBook Native", PermissionTimeoutSec: 30},
	}

	opts := []acp.PermissionOption{
		{OptionID: "allow_once", Name: "Allow once", Kind: acp.PermissionAllowOnce},
		{OptionID: "allow_always", Name: "Allow always", Kind: acp.PermissionAllowAlways},
		{OptionID: "reject_once", Name: "Reject", Kind: acp.PermissionRejectOnce},
	}

	// Background Lane #2 requests permission first, then Lane #1 requests second -> FIFO order!
	res2Ch := make(chan acp.RequestPermissionResult, 1)
	go func() {
		res, _ := bridge2.RequestPermission(context.Background(), acp.RequestPermissionParams{
			SessionID: "s2",
			ToolCall:  acp.ToolCallSummary{ToolCallID: "tc-bg", Title: "Run go test", Kind: "execute"},
			Options:   opts,
		})
		res2Ch <- res
	}()
	waitNativeAgentUntil(t, a, 2*time.Second, func() bool {
		return acpLanePendingPermCount(lane2.ACP) == 1 && len(a.adeMux.permOrder) == 1
	})

	res1Ch := make(chan acp.RequestPermissionResult, 1)
	go func() {
		res, _ := bridge1.RequestPermission(context.Background(), acp.RequestPermissionParams{
			SessionID: "s1",
			ToolCall:  acp.ToolCallSummary{ToolCallID: "tc-fg", Title: "Edit main.go", Kind: "edit"},
			Options:   opts,
		})
		res1Ch <- res
	}()
	waitNativeAgentUntil(t, a, 2*time.Second, func() bool {
		return a.acpPendingPermissionCount() == 2 && len(a.adeMux.permOrder) == 2
	})

	if !(acpPermissionOverlay{}).Active(a) {
		t.Fatal("expected permission overlay active for background lane request")
	}
	a.draw()

	// Verify rendered overlay header shows Lane #2 (Claude Code) and [1/2 pending].
	var screenDump strings.Builder
	for y := 0; y < 36; y++ {
		screenDump.WriteString(screenRowText(a, y))
		screenDump.WriteByte('\n')
	}
	dump := screenDump.String()
	if !strings.Contains(dump, "Lane #2") || !strings.Contains(dump, "Claude Code") || !strings.Contains(dump, "1/2") {
		t.Fatalf("expected source lane badge & 1/2 count in permission overlay:\n%s", dump)
	}
	// Verify Lane Tab Bar displays ⚠ on Lane #2.
	laneBarRow := screenRowText(a, a.adeMux.laneBarRect.Y)
	if !strings.Contains(laneBarRow, "⚠") {
		t.Fatalf("expected ⚠ permission indicator on Lane Tab Bar, got %q", laneBarRow)
	}

	// Esc minimizes across lanes; Ctrl+K P reopens.
	a.key(tcell.NewEventKey(tcell.KeyEsc, "", tcell.ModNone))
	if (acpPermissionOverlay{}).Active(a) {
		t.Fatal("Esc should minimize permission overlay")
	}
	a.execute("acp.permission")
	if !(acpPermissionOverlay{}).Active(a) {
		t.Fatal("acp.permission should reopen minimized permission overlay")
	}

	// Approve Lane #2's permission with 'y' -> resolves Lane #2 cleanly and advances to Lane #1.
	a.key(tcell.NewEventKey(tcell.KeyRune, "y", tcell.ModNone))
	select {
	case r2 := <-res2Ch:
		if r2.Outcome.Outcome != acp.OutcomeSelected || r2.Outcome.OptionID != "allow_once" {
			t.Fatalf("unexpected lane2 permission result: %+v", r2)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for lane2 permission resolution")
	}
	drainUIUpdates(a)
	if a.acpPendingPermissionCount() != 1 || acpLanePendingPermCount(lane2.ACP) != 0 {
		t.Fatalf("expected 1 pending remaining (lane1), got total=%d lane2=%d", a.acpPendingPermissionCount(), acpLanePendingPermCount(lane2.ACP))
	}
	// Confirm system block was appended to Lane #2, not Lane #1.
	foundOnLane2 := false
	for _, b := range lane2.ACP.blocks {
		if strings.Contains(b.Text.String(), "Run go test") {
			foundOnLane2 = true
		}
	}
	if !foundOnLane2 {
		t.Fatal("expected permission resolution block routed to Lane #2")
	}

	// Approve Lane #1 with 'a' (AllowAlways) -> records approval on Lane #1 and clears queue.
	a.key(tcell.NewEventKey(tcell.KeyRune, "a", tcell.ModNone))
	select {
	case r1 := <-res1Ch:
		if r1.Outcome.Outcome != acp.OutcomeSelected || r1.Outcome.OptionID != "allow_always" {
			t.Fatalf("unexpected lane1 permission result: %+v", r1)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for lane1 permission resolution")
	}
	drainUIUpdates(a)
	if a.acpPendingPermissionCount() != 0 {
		t.Fatalf("expected 0 pending permissions, got %d", a.acpPendingPermissionCount())
	}
	if lane1.ACP.approvals.Count() == 0 {
		t.Fatal("expected AllowAlways recorded on Lane #1 approvals")
	}
	if lane2.ACP.approvals.Count() != 0 {
		t.Fatal("Lane #1 AllowAlways must not bleed into Lane #2 approvals")
	}
}

func TestADEMultiLaneViewportLayoutsClickActivateAndDividers(t *testing.T) {
	a, mt := testApp(t)
	mt.SetSize(vt.Coord{X: 150, Y: 42})
	a.screen.Sync()
	a.enterADEMode()

	// Switching from 1-lane Focused to SplitH arranges lanes side-by-side in the unified mux tree!
	a.setADEMuxLayout(adeMuxSplitH)
	a.draw()
	if a.acpLaneCount() < 2 {
		t.Fatalf("expected at least 2 lanes on SplitH, got %d", a.acpLaneCount())
	}
	l1, l2 := a.adeMux.lanes[0], a.adeMux.lanes[1]
	if l1.PaneRect.W == 0 || l2.PaneRect.W == 0 || rectsOverlap(l1.PaneRect, l2.PaneRect) {
		t.Fatalf("invalid SplitH rects: l1=%+v l2=%+v", l1.PaneRect, l2.PaneRect)
	}
	if len(a.mux.Dividers) == 0 {
		t.Fatalf("expected at least 1 mux divider in SplitH, got %+v", a.mux.Dividers)
	}

	// Clicking inside inactive Lane #1 activates Lane #1 immediately.
	a.switchADELane(l2.ID)
	a.draw()
	click(a, l1.ACP.composerRect.X+2, l1.ACP.composerRect.Y)
	if a.activeADELane().ID != l1.ID || a.acp != l1.ACP || a.focus != "acpInput" {
		t.Fatalf("clicking inactive lane1 failed to activate it: active=%d focus=%q", a.activeADELane().ID, a.focus)
	}

	// Dragging a mux divider updates its tree node Ratio; double-click resets to 0.50.
	div := a.mux.Dividers[0]
	origRatio := div.Node.Ratio
	a.mouse(tcell.NewEventMouse(div.Rect.X, div.Rect.Y+2, tcell.Button1, tcell.ModNone))
	a.mouse(tcell.NewEventMouse(div.Rect.X+10, div.Rect.Y+2, tcell.Button1, tcell.ModNone))
	a.mouse(tcell.NewEventMouse(div.Rect.X+10, div.Rect.Y+2, 0, tcell.ModNone))
	if div.Node.Ratio <= origRatio+0.01 {
		t.Fatalf("expected mux divider Ratio > %.3f after dragging right, got %.3f", origRatio+0.01, div.Node.Ratio)
	}
	a.draw()
	div = a.mux.Dividers[0]
	a.mux.DivClickTime = time.Now()
	a.mux.DivClickNode = div.Node
	click(a, div.Rect.X, div.Rect.Y+2)
	if div.Node.Ratio != 0.5 {
		t.Fatalf("double-clicking mux divider did not reset Ratio to 0.5, got %.3f", div.Node.Ratio)
	}

	// SplitV layout.
	a.setADEMuxLayout(adeMuxSplitV)
	a.draw()
	if l1.PaneRect.H == 0 || l2.PaneRect.H == 0 || rectsOverlap(l1.PaneRect, l2.PaneRect) {
		t.Fatalf("invalid SplitV rects: l1=%+v l2=%+v", l1.PaneRect, l2.PaneRect)
	}
	if len(a.mux.Dividers) == 0 || a.mux.Dividers[0].Axis != splitVertical {
		t.Fatalf("expected vertical mux divider in SplitV, got %+v", a.mux.Dividers)
	}

	// Grid layout with 4 lanes.
	l3, _ := a.createADELane("Lane 3", "", adeLaneShared, "", "", "")
	l4, _ := a.createADELane("Lane 4", "", adeLaneShared, "", "", "")
	a.setADEMuxLayout(adeMuxGrid)
	a.draw()
	lanes := []*adeLane{l1, l2, l3, l4}
	for i, li := range lanes {
		if li.PaneRect.W <= 0 || li.PaneRect.H <= 0 {
			t.Fatalf("Grid lane %d has empty rect: %+v", i+1, li.PaneRect)
		}
		for j := i + 1; j < len(lanes); j++ {
			if rectsOverlap(li.PaneRect, lanes[j].PaneRect) {
				t.Fatalf("Grid lanes %d and %d overlap: %+v vs %+v", i+1, j+1, li.PaneRect, lanes[j].PaneRect)
			}
		}
	}

	// Alt+1 .. Alt+4 quick pane switching.
	a.key(tcell.NewEventKey(tcell.KeyRune, "3", tcell.ModAlt))
	if a.activeMuxPane() == nil {
		t.Fatalf("Alt+3 failed to focus a pane")
	}

	// Zoom maximizes active pane in Grid and restores cleanly.
	a.switchADELane(l3.ID)
	a.toggleADELaneZoom()
	a.draw()
	if a.activeMuxWorkspace().ZoomedPaneID == 0 || len(a.mux.Dividers) != 0 || l1.PaneRect.W != 0 || l3.PaneRect.W == 0 {
		t.Fatalf("toggleADELaneZoom failed: zoomed=%d divs=%d l1=%+v l3=%+v", a.activeMuxWorkspace().ZoomedPaneID, len(a.mux.Dividers), l1.PaneRect, l3.PaneRect)
	}
	a.toggleADELaneZoom()
	a.draw()
	if a.activeMuxWorkspace().ZoomedPaneID != 0 || len(a.mux.Dividers) == 0 {
		t.Fatalf("restoring zoom failed: zoomed=%d divs=%d", a.activeMuxWorkspace().ZoomedPaneID, len(a.mux.Dividers))
	}
}

func TestADEStageReuseCrossViewRoutingAndPin(t *testing.T) {
	a, mt := testApp(t)
	mt.SetSize(vt.Coord{X: 130, Y: 36})
	a.screen.Sync()
	a.ade = nil

	sampleFile := filepath.Join(a.root, "sample.go")
	if err := os.WriteFile(sampleFile, []byte("package main\n\nfunc Demo() int {\n\treturn 42\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	a.enterADEMode()
	a.draw()

	// Opening Overview stage spawns/focuses an Overview pane in the mux canvas.
	a.execute("ade.stageOverview")
	a.draw()
	if a.ade.stageTab != adeStageOverview || a.ade.overviewRect.W == 0 {
		t.Fatalf("expected ADE stage=overview, got tab=%q rect=%+v", a.ade.stageTab, a.ade.overviewRect)
	}

	// Switch to Review when empty -> crisp empty state with buttons.
	a.execute("ade.stageReview")
	a.draw()
	if a.ade.stageTab != adeStageReview || a.reviewingAgent() {
		t.Fatalf("expected empty Review stage, got tab=%q reviewing=%v", a.ade.stageTab, a.reviewingAgent())
	}
	var hasGitBtn, hasCodeBtn bool
	for _, b := range a.buttons {
		if b.Command == "review.workspace" {
			hasGitBtn = true
		}
		if b.Command == "ade.stageCode" {
			hasCodeBtn = true
		}
	}
	if !hasGitBtn || !hasCodeBtn {
		t.Fatalf("empty Review stage missing action buttons: git=%v code=%v", hasGitBtn, hasCodeBtn)
	}

	// Opening a file / jump automatically routes Stage to Code!
	a.jump(sampleFile, 2, 0)
	a.draw()
	if a.ade.stageTab != adeStageCode || a.editorArea.W == 0 {
		t.Fatalf("jump() should switch ADE stage to Code, got tab=%q editorArea=%+v", a.ade.stageTab, a.editorArea)
	}

	// Settings command in ADE mode routes Stage to Code without touching settings_tab.go!
	a.execute("ade.stageOverview")
	a.execute("app.settings")
	a.draw()
	if a.ade.stageTab != adeStageCode || !a.settingsTabActive() {
		t.Fatalf("app.settings in ADE mode did not open in Code stage: tab=%q active=%v", a.ade.stageTab, a.settingsTabActive())
	}
	a.closeSettingsTab()

	// Record agent edits across 2 lanes and verify Review stage + Lane tag + Lane filter toggle.
	l1 := a.activeADELane()
	a.onACPFileWritten(sampleFile, "package main\n\nfunc Demo() int {\n\treturn 42\n}\n", true, "package main\n\nfunc Demo() int {\n\treturn 99\n}\n", "SunBook Native")
	l2, _ := a.createADELane("Reviewer", "", adeLaneShared, "", "", "")
	otherFile := filepath.Join(a.root, "other.go")
	_ = os.WriteFile(otherFile, []byte("package main\n"), 0o644)
	a.onACPFileWritten(otherFile, "package main\n", true, "package main\n// lane2\n", "SunBook Native")

	a.openAgentReview()
	a.draw()
	if a.ade.stageTab != adeStageReview || !a.reviewingAgent() {
		t.Fatalf("openAgentReview should switch ADE stage to Review: tab=%q reviewing=%v", a.ade.stageTab, a.reviewingAgent())
	}
	if len(a.agentReview.Session.Files) != 2 {
		t.Fatalf("expected 2 review files across 2 lanes, got %d", len(a.agentReview.Session.Files))
	}
	allRows := len(a.agentReview.Rows)
	// Toggle lane filter -> shows only Lane #2's file.
	a.execute("ade.reviewFilterLane")
	a.draw()
	if a.agentReview.LaneFilterID != l2.ID || len(a.agentReview.Rows) >= allRows {
		t.Fatalf("expected lane filter to restrict rows to lane2: filter=%d rows=%d (was %d)", a.agentReview.LaneFilterID, len(a.agentReview.Rows), allRows)
	}
	a.execute("ade.reviewFilterLane")

	// F4 toggles focus between Terminal stage and acpInput without tearing down PTYs.
	a.execute("view.terminal")
	a.draw()
	if a.ade.stageTab != adeStageTerminal || a.focus != "terminal" {
		t.Fatalf("F4 should switch to Terminal stage and focus terminal: tab=%q focus=%q", a.ade.stageTab, a.focus)
	}
	termTab := a.terminalActive
	a.execute("view.terminal")
	if a.focus != "acpInput" {
		t.Fatalf("second F4 should return focus to acpInput, got %q", a.focus)
	}
	if termTab != nil && termTab.closed {
		t.Fatal("toggling F4 in ADE must not tear down terminal PTY")
	}

	// F6 cycles across visible workspace panes and visible Sidebar.
	a.sidebar = true
	a.sidebarView = "Explorer"
	a.adeSetStage(adeStageOverview, false)
	a.focusMuxPane(a.activeMuxWorkspace().leaves()[0])
	a.draw()
	seenSidebar := false
	seenOverview := false
	for range len(a.activeMuxWorkspace().leaves()) + 2 {
		a.cycleFocus()
		if a.focus == "adeOverview" {
			seenOverview = true
		}
		if sidebarFocus(a.focus) {
			seenSidebar = true
		}
	}
	if !seenOverview || !seenSidebar {
		t.Fatalf("F6 cycle did not visit Overview and visible Sidebar: overview=%v sidebar=%v", seenOverview, seenSidebar)
	}

	// Pin holds Right Stage steady across lane switches.
	a.switchADELane(l1.ID)
	a.adeSetStage(adeStageCode, false)
	a.switchADELane(l2.ID)
	a.adeSetStage(adeStageOverview, false)
	// Unpinned: switching back to l1 restores l1's Code stage.
	a.switchADELane(l1.ID)
	if a.ade.stageTab != adeStageCode {
		t.Fatalf("expected unpinned switch to l1 to restore Code stage, got %q", a.ade.stageTab)
	}
	// Pin on Code: switching to l2 keeps stage steady on Code!
	a.toggleADEStagePin()
	a.switchADELane(l2.ID)
	if a.ade.stageTab != adeStageCode {
		t.Fatalf("expected pinned stage to stay on Code across lane switch, got %q", a.ade.stageTab)
	}

	// Narrow terminal (64x24) non-destructively collapses sibling panes to keep active pane readable,
	// while still allowing instant switching to Code pane cleanly.
	mt.SetSize(vt.Coord{X: 64, Y: 24})
	a.screen.Sync()
	a.draw()
	if ap := a.activeMuxPane(); ap == nil || ap.Collapsed || ap.OuterRect.W <= 0 {
		t.Fatalf("expected active pane visible on 64-col narrow terminal, got %+v", ap)
	}
	a.execute("ade.stageCode")
	a.draw()
	if a.ade.stageTab != adeStageCode || a.activeMuxPane().Kind != muxPaneCode {
		t.Fatalf("switching to Code pane on narrow terminal failed: tab=%q activeKind=%v", a.ade.stageTab, a.activeMuxPane().Kind)
	}
}

func TestADECopyModeMultiLaneAndHiddenStageExclusion(t *testing.T) {
	a, mt := testApp(t)
	mt.SetSize(vt.Coord{X: 140, Y: 36})
	a.screen.Sync()

	a.enterADEMode()
	l1 := a.activeADELane()
	a.appendACPUserBlock("ALPHA_LANE_ONE", nil)

	l2, err := a.createADELane("Second", "", adeLaneShared, "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.appendACPUserBlock("BETA_LANE_TWO", nil)

	a.setADEMuxLayout(adeMuxSplitH)
	a.adeSetStage(adeStageOverview, false)
	a.draw()

	// Enter Copy Mode (Alt+M).
	a.toggleCopyMode()
	if !a.copyMode {
		t.Fatal("failed to enter Copy Mode in ADE")
	}

	// Copy box detection inside Lane #1 and Lane #2 returns distinct PaneIDs.
	cr1 := a.acpContentRectFor(l1.ACP)
	cr2 := a.acpContentRectFor(l2.ACP)
	if cr1.W == 0 || cr2.W == 0 {
		t.Fatalf("expected non-empty content rects in SplitH: cr1=%+v cr2=%+v", cr1, cr2)
	}
	ref1, _ := a.copyBoxAt(cr1.X+1, cr1.Y+1)
	ref2, _ := a.copyBoxAt(cr2.X+1, cr2.Y+1)
	if ref1.Kind != copyBoxACP || ref1.PaneID != l1.ID {
		t.Fatalf("copyBoxAt lane1 = %+v, want {copyBoxACP %d}", ref1, l1.ID)
	}
	if ref2.Kind != copyBoxACP || ref2.PaneID != l2.ID {
		t.Fatalf("copyBoxAt lane2 = %+v, want {copyBoxACP %d}", ref2, l2.ID)
	}

	// Hidden Editor/Terminal panes MUST NOT match copyBoxAt while Stage is Overview!
	ovRef, _ := a.copyBoxAt(a.ade.overviewRect.X+2, a.ade.overviewRect.Y+2)
	if ovRef.Kind != copyBoxNone {
		t.Fatalf("hidden Stage panes leaked into copyBoxAt on Overview stage: %+v", ovRef)
	}

	// Find the rendered line containing BETA_LANE_TWO in Lane #2 and triple-click to select & copy.
	betaRow := -1
	for i, ml := range l2.ACP.renderedLines {
		if strings.Contains(markdownLinePlainText(ml), "BETA_LANE_TWO") {
			betaRow = i - l2.ACP.scrollTop
			break
		}
	}
	if betaRow < 0 {
		t.Fatal("could not locate BETA_LANE_TWO in lane2 renderedLines")
	}
	tx, ty := cr2.X+2, cr2.Y+betaRow
	// Triple-click to select whole line in Copy Mode.
	click(a, tx, ty)
	click(a, tx, ty)
	click(a, tx, ty)
	if !strings.Contains(a.clipboard.Internal(), "BETA_LANE_TWO") {
		t.Fatalf("expected Copy Mode triple-click in lane2 to copy BETA_LANE_TWO, got %q", a.clipboard.Internal())
	}

	// Switching Stage to Code exposes editor copy box cleanly.
	a.adeSetStage(adeStageCode, false)
	a.draw()
	ed := a.activeEditorPane()
	edCR := a.editorContentRect(ed)
	edRef, _ := a.copyBoxAt(edCR.X+1, edCR.Y)
	if edRef.Kind != copyBoxEditor || edRef.PaneID != ed.ID {
		t.Fatalf("expected copyBoxEditor on Code stage, got %+v", edRef)
	}
}

func TestADESafetyGuardsReadOnlyWorkspaceSwitchAndTinyTerminal(t *testing.T) {
	a, mt := testApp(t)
	mt.SetSize(vt.Coord{X: 120, Y: 36})
	a.screen.Sync()

	// 1. Read-Only workspace keeps ADE layout on Code stage while blocking agent start.
	a.setReadOnly(true)
	a.execute("acp.toggle")
	if a.modal == nil || !strings.Contains(a.modal.Title, "Trust folder") {
		t.Fatalf("expected Trust folder modal on Read-Only agent toggle, got %+v", a.modal)
	}
	a.closeModal(true)

	// 2. setReadOnly(true) stops all lanes, cancels queued permissions, and moves stage to Code.
	a.setReadOnly(false)
	configureMockNativeProvider(t, a, func(string) llm.Provider {
		return &adeStreamingMockProvider{reply: "ok"}
	})
	a.enterADEMode()
	l1 := a.activeADELane()
	a.startNativeAgentSession("")
	l2, err := a.createADELane("Lane 2", config.NativeAgentID, adeLaneShared, "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.startNativeAgentSession("")
	perm := l2.ACP.permQueue.Enqueue("SunADE Native", acp.RequestPermissionParams{
		SessionID: "s2",
		ToolCall:  acp.ToolCallSummary{ToolCallID: "t1", Title: "Write file", Kind: "edit"},
		Options:   []acp.PermissionOption{{OptionID: "allow", Name: "Allow", Kind: acp.PermissionAllowOnce}},
	})
	a.recordADEPermissionEnqueued(l2.ACP, perm.ID)
	host1 := l1.ACP.nativeHost
	host2 := l2.ACP.nativeHost

	a.setReadOnly(true)
	if !a.inADEMode() || a.ade.stageTab != adeStageCode {
		t.Fatalf("setReadOnly(true) should keep ADE layout on Code stage, got inADE=%v stage=%q", a.inADEMode(), a.ade.stageTab)
	}
	if a.adeMux != nil || a.acpActiveCount() != 0 || a.acpPendingPermissionCount() != 0 {
		t.Fatalf("setReadOnly(true) did not stop all ADE lanes: mux=%v active=%d perms=%d", a.adeMux, a.acpActiveCount(), a.acpPendingPermissionCount())
	}
	if !host1.ReadOnly() || !host2.ReadOnly() {
		t.Fatal("setReadOnly(true) did not propagate readOnly flag to all lanes' nativeHosts")
	}
	if res := <-perm.ResultChan(); res.Outcome.Outcome != acp.OutcomeCancelled {
		t.Fatalf("expected lane2 permission cancelled on setReadOnly(true), got %+v", res)
	}

	// 3. Workspace switch stops all lanes & resets mux; read-only switch exits ADE.
	a.setReadOnly(false)
	a.enterADEMode()
	_, _ = a.createADELane("Extra", config.NativeAgentID, adeLaneShared, "", "", "")
	a.setADEMuxLayout(adeMuxSplitH)
	a.draw()

	nextTrusted := a.canonicalFolderPath(t.TempDir())
	a.sessionTrusted = append(a.sessionTrusted, nextTrusted)
	a.applySwitchWorkspaceNoSave(nextTrusted, false, nil)
	if !a.inADEMode() || a.acpLaneCount() != 1 || a.adeMux == nil {
		t.Fatalf("trusted workspace switch in ADE should reset to 1 fresh lane, got inADE=%v count=%d", a.inADEMode(), a.acpLaneCount())
	}

	// 4. Tiny terminal 16x5 zeroes ALL ADE & mux transient rects cleanly.
	_, _ = a.createADELane("Second", config.NativeAgentID, adeLaneShared, "", "", "")
	a.setADEMuxLayout(adeMuxSplitH)
	a.draw()
	if a.mux.TopBarRect.W == 0 || a.mux.CanvasRect.W == 0 {
		t.Fatal("precondition: expected non-zero mux rects on 120x36")
	}
	mt.SetSize(vt.Coord{X: 16, Y: 5})
	a.screen.Sync()
	a.draw()

	if a.mux.TopBarRect != (rect{}) || a.mux.CanvasRect != (rect{}) || len(a.mux.Dividers) != 0 {
		t.Fatalf("mux transient rects not zeroed on 16x5 tiny terminal: top=%+v canvas=%+v divs=%+v", a.mux.TopBarRect, a.mux.CanvasRect, a.mux.Dividers)
	}

	if a.ade.stageBarRect != (rect{}) || a.ade.stageBodyRect != (rect{}) || a.ade.stageDividerRect != (rect{}) ||
		a.ade.overviewRect != (rect{}) || a.ade.narrowBarRect != (rect{}) ||
		len(a.ade.stageTabHits) != 0 || len(a.ade.overviewHits) != 0 || len(a.ade.narrowHits) != 0 {
		t.Fatalf("ADE transient rects not zeroed on 16x5 tiny terminal: %+v", a.ade)
	}
	if a.adeMux.laneBarRect != (rect{}) || len(a.adeMux.laneDividers) != 0 {
		t.Fatalf("adeMux transient rects not zeroed on 16x5 tiny terminal: bar=%+v divs=%+v", a.adeMux.laneBarRect, a.adeMux.laneDividers)
	}
	for i, l := range a.adeMux.lanes {
		if l.TabRect != (rect{}) || l.PaneRect != (rect{}) || l.ACP.panelRect != (rect{}) {
			t.Fatalf("lane %d transient rects not zeroed on 16x5: tab=%+v pane=%+v panel=%+v", i+1, l.TabRect, l.PaneRect, l.ACP.panelRect)
		}
	}

	// Switching to a read-only workspace keeps ADE layout on Code stage safely.
	roDir := a.canonicalFolderPath(t.TempDir())
	a.applySwitchWorkspaceNoSave(roDir, true, nil)
	if !a.inADEMode() || a.ade.stageTab != adeStageCode {
		t.Fatalf("switching to a read-only workspace should keep ADE on Code stage, got inADE=%v stage=%q", a.inADEMode(), a.ade.stageTab)
	}
}

func TestADEMultiLaneNativeAgentEditWithHashlineAndReviewTagging(t *testing.T) {
	a, mt := testApp(t)
	mt.SetSize(vt.Coord{X: 130, Y: 36})
	a.screen.Sync()

	fpath := filepath.Join(a.root, "calc.go")
	orig := "package main\n\nfunc Add() int {\n\treturn 1\n}\n"
	if err := os.WriteFile(fpath, []byte(orig), 0o644); err != nil {
		t.Fatal(err)
	}
	anchor4 := "4:" + tools.LineHash("\treturn 1")
	editArgs, _ := json.Marshal(map[string]any{
		"path":  "calc.go",
		"edits": []tools.HashlineOp{{Op: "replace", StartAnchor: anchor4, NewText: "\treturn 2"}},
	})
	mockProv := &uiMockProvider{
		steps: []struct {
			think string
			text  string
			calls []llm.ContentPart
			usage llm.Usage
		}{
			{
				calls: []llm.ContentPart{{Type: "tool_use", ToolCallID: "ed1", ToolName: "edit_file", Input: editArgs}},
			},
			{
				text: "Changed Add() to return 2.",
			},
		},
	}
	configureMockNativeProvider(t, a, func(string) llm.Provider { return mockProv })

	a.enterADEMode()
	l1 := a.activeADELane()
	l2, err := a.createADELane("Calc Lane", config.NativeAgentID, adeLaneShared, "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.startNativeAgentSession("")
	// Switch focus away to Lane #1 right after dispatching prompt on Lane #2!
	a.withACPSession(l2.ACP, func() {
		l2.ACP.input = "Make Add return 2"
		a.sendACPPrompt()
	})
	a.switchADELane(l1.ID)

	waitNativeAgentUntil(t, a, 5*time.Second, func() bool {
		return !l2.ACP.turnActive && a.agentReview != nil && a.agentReview.Session.FileByPath(a.canonicalReviewPath(fpath)) != nil
	})
	rf := a.agentReview.Session.FileByPath(a.canonicalReviewPath(fpath))
	if rf.LaneID != l2.ID || !strings.Contains(rf.LaneTitle, "Calc Lane") {
		t.Fatalf("expected background edit tagged with Lane #2 (Calc Lane), got ID=%d Title=%q", rf.LaneID, rf.LaneTitle)
	}
	if !l2.Unread {
		t.Fatal("expected background lane2 marked Unread after edit turn finished")
	}
}
