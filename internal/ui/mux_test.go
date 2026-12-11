package ui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gdamore/tcell/v3"
	"github.com/gdamore/tcell/v3/vt"
)

func TestMuxMinimalistChromeRoundedFramesAndUnfocusedCompactComposer(t *testing.T) {
	a, mt := testApp(t)
	mt.SetSize(vt.Coord{X: 132, Y: 36})
	a.screen.Sync()
	a.ade = nil
	a.mux = nil
	a.enterADEMode()
	a.draw()

	// 1. Minimalist chrome: no legacy Activity Bar (activityRect is zero), Drawer hidden by default.
	if a.activityRect != (rect{}) {
		t.Fatalf("expected legacy VS Code activity bar removed, got %+v", a.activityRect)
	}
	if a.sidebar {
		t.Fatalf("expected drawer sidebar hidden by default in minimalist TUI")
	}

	// 2. Single-row top workspace bar (row 0) and single-row bottom status bar (row H-1).
	topRow := screenRowText(a, 0)
	if !strings.Contains(topRow, "◆ dodo") || !strings.Contains(topRow, "+") || !strings.Contains(topRow, "F1") {
		t.Fatalf("unexpected top workspace bar: %q", topRow)
	}
	botRow := screenRowText(a, 35)
	if !strings.Contains(botRow, "AGENT") {
		t.Fatalf("expected AGENT mode badge on single-row bottom bar, got %q", botRow)
	}

	// 3. Rounded frame border + signature terracotta left focus rail (┃) around active pane.
	ap := a.activeMuxPane()
	if ap == nil || ap.OuterRect.W <= 0 || ap.InnerRect.W <= 0 {
		t.Fatalf("expected valid active pane geometry, got %+v", ap)
	}
	tl, _, _ := a.screen.Get(ap.OuterRect.X, ap.OuterRect.Y)
	if tl != "╭" {
		t.Fatalf("expected rounded top-left frame glyph '╭', got %q", tl)
	}
	rail, _, _ := a.screen.Get(ap.OuterRect.X, ap.OuterRect.Y+1)
	if rail != "┃" {
		t.Fatalf("expected signature left focus rail '┃' on active pane, got %q", rail)
	}

	// 4. Split right with a second Agent pane: unfocused Agent pane collapses composer to 1 row!
	p2, err := a.splitActiveMuxPane(splitHorizontal, muxPaneAgent)
	if err != nil || p2 == nil {
		t.Fatalf("splitActiveMuxPane failed: %v", err)
	}
	a.draw()
	if ap.Lane.ACP.composerRect.H != 1 {
		t.Fatalf("expected unfocused multi-pane Agent composer to collapse to 1 row, got %d", ap.Lane.ACP.composerRect.H)
	}
	if p2.Lane.ACP.composerRect.H <= 1 {
		t.Fatalf("expected focused Agent composer to stay expanded (>1 row), got %d", p2.Lane.ACP.composerRect.H)
	}
}

func TestMuxUnifiedBSPSplitSpatialNavResizeZoomAndPresets(t *testing.T) {
	a, mt := testApp(t)
	mt.SetSize(vt.Coord{X: 140, Y: 40})
	a.screen.Sync()
	a.ade = nil
	a.mux = nil
	a.enterADEMode()
	a.draw()

	pAgent := a.activeMuxPane()
	// Split right -> Terminal pane
	pTerm, err := a.splitActiveMuxPane(splitHorizontal, muxPaneTerminal)
	if err != nil {
		t.Fatalf("split Terminal failed: %v", err)
	}
	// Split down from Terminal -> Review pane (nested BSP: Agent left | Terminal top-right / Review bottom-right)
	pRev, err := a.splitActiveMuxPane(splitVertical, muxPaneReview)
	if err != nil {
		t.Fatalf("split Review failed: %v", err)
	}
	a.draw()

	ws := a.activeMuxWorkspace()
	if len(ws.leaves()) != 3 {
		t.Fatalf("expected 3 heterogeneous panes in BSP tree, got %d", len(ws.leaves()))
	}
	if rectsOverlap(pAgent.OuterRect, pTerm.OuterRect) || rectsOverlap(pTerm.OuterRect, pRev.OuterRect) || rectsOverlap(pAgent.OuterRect, pRev.OuterRect) {
		t.Fatalf("heterogeneous BSP panes overlap: agent=%+v term=%+v rev=%+v", pAgent.OuterRect, pTerm.OuterRect, pRev.OuterRect)
	}

	// Spatial navigation: Review -> Up -> Terminal -> Left -> Agent -> Right -> Terminal/Review
	a.focusMuxPane(pRev)
	a.draw()
	if !a.navigateMuxDir(muxDirUp) || a.activeMuxPane().ID != pTerm.ID {
		t.Fatalf("Alt+k from bottom-right Review should focus top-right Terminal, got %+v", a.activeMuxPane())
	}
	// Even while focused inside Terminal, Alt+h navigates out to Agent!
	a.key(tcell.NewEventKey(tcell.KeyRune, "h", tcell.ModAlt))
	if a.activeMuxPane().ID != pAgent.ID || a.focus != "acpInput" {
		t.Fatalf("Alt+h from Terminal should focus left Agent pane, got pane=%+v focus=%q", a.activeMuxPane(), a.focus)
	}

	// Keyboard resize: Alt+Shift+L widens left Agent pane.
	beforeW := pAgent.OuterRect.W
	a.key(tcell.NewEventKey(tcell.KeyRune, "L", tcell.ModAlt|tcell.ModShift))
	a.draw()
	if pAgent.OuterRect.W <= beforeW {
		t.Fatalf("expected Alt+Shift+L to widen left pane (%d -> %d)", beforeW, pAgent.OuterRect.W)
	}

	// Ctrl+Space prefix chord 'z' zooms active pane, and 'z' again restores all 3 panes.
	a.key(tcell.NewEventKey(tcell.KeyNUL, "", tcell.ModCtrl))
	if a.prefix != "ctrl+space" {
		t.Fatalf("expected ctrl+space prefix active, got %q", a.prefix)
	}
	a.key(tcell.NewEventKey(tcell.KeyRune, "z", tcell.ModNone))
	a.draw()
	if ws.ZoomedPaneID != pAgent.ID || !pTerm.Collapsed || !pRev.Collapsed {
		t.Fatalf("expected zoomed Agent pane with siblings collapsed, zoomed=%d termCollapsed=%v revCollapsed=%v", ws.ZoomedPaneID, pTerm.Collapsed, pRev.Collapsed)
	}
	a.toggleMuxZoom()
	a.draw()
	if ws.ZoomedPaneID != 0 || pTerm.Collapsed || pRev.Collapsed {
		t.Fatalf("expected unzoom to restore all 3 panes")
	}

	// Narrow terminal non-destructive collapse: shrinks to active pane, restores full 3-pane tree when widened.
	mt.SetSize(vt.Coord{X: 44, Y: 16})
	a.screen.Sync()
	a.draw()
	if pAgent.Collapsed || !pTerm.Collapsed {
		t.Fatalf("expected narrow terminal to collapse non-active siblings cleanly")
	}
	mt.SetSize(vt.Coord{X: 140, Y: 40})
	a.screen.Sync()
	a.draw()
	if pAgent.Collapsed || pTerm.Collapsed || pRev.Collapsed {
		t.Fatalf("expected widening terminal to restore all 3 panes intact")
	}
}

func TestMuxMultiWorkspaceTabsAndSessionV3RoundTrip(t *testing.T) {
	a, mt := testApp(t)
	mt.SetSize(vt.Coord{X: 132, Y: 36})
	a.screen.Sync()
	a.cfg.FilePath = filepath.Join(t.TempDir(), "config.json")
	a.ade = nil
	a.mux = nil
	a.enterADEMode()

	sample := filepath.Join(a.root, "app.go")
	if err := os.WriteFile(sample, []byte("package main\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := a.open(sample); err != nil {
		t.Fatal(err)
	}
	// Workspace 1 now has Agent + Code; create Workspace 2 via Alt+t and split Terminal in it.
	a.key(tcell.NewEventKey(tcell.KeyRune, "t", tcell.ModAlt))
	if len(a.mux.Workspaces) != 2 {
		t.Fatalf("Alt+t should create 2nd Workspace Tab, got %d", len(a.mux.Workspaces))
	}
	ws2 := a.activeMuxWorkspace()
	ws2.Title = "backend"
	if _, err := a.splitActiveMuxPane(splitVertical, muxPaneTerminal); err != nil {
		t.Fatalf("split terminal in ws2: %v", err)
	}
	a.draw()

	// Alt+1 switches back to Workspace 1 without evicting any pane!
	a.key(tcell.NewEventKey(tcell.KeyRune, "1", tcell.ModAlt))
	if a.activeMuxWorkspace().ID != a.mux.Workspaces[0].ID {
		t.Fatalf("Alt+1 should switch to Workspace 1")
	}
	a.key(tcell.NewEventKey(tcell.KeyRune, "2", tcell.ModAlt))
	if a.activeMuxWorkspace().ID != ws2.ID || len(ws2.leaves()) != 2 {
		t.Fatalf("Alt+2 should switch to Workspace 2 with both panes intact")
	}

	// Persist Session v3 and restore into fresh App.
	if err := a.saveSession(); err != nil {
		t.Fatalf("saveSession: %v", err)
	}
	a2, mt2 := testApp(t)
	mt2.SetSize(vt.Coord{X: 132, Y: 36})
	a2.screen.Sync()
	a2.root = a.root
	a2.cfg.FilePath = a.cfg.FilePath
	a2.readOnly = false
	if !a2.restoreSession() {
		t.Fatalf("restoreSession returned false")
	}
	if a2.mux == nil || len(a2.mux.Workspaces) != 2 {
		t.Fatalf("expected 2 restored workspaces in v3 session, got %+v", a2.mux)
	}
	if a2.activeMuxWorkspace().Title != "backend" || len(a2.activeMuxWorkspace().leaves()) != 2 {
		t.Fatalf("expected active restored workspace 'backend' with 2 panes, got title=%q panes=%d",
			a2.activeMuxWorkspace().Title, len(a2.activeMuxWorkspace().leaves()))
	}
}
