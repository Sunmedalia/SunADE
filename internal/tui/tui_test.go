package tui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dodo/internal/config"
	"dodo/internal/core"
	"github.com/gdamore/tcell/v3"
	"github.com/gdamore/tcell/v3/vt"
)

func newTestApp(t *testing.T, w, h int) (*App, tcell.Screen, vt.MockTerm, string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n\nfunc main() {\n\tprintln(\"hi\")\n}\n"), 0644); err != nil {
		t.Fatal(err)
	}
	mt := vt.NewMockTerm(vt.MockOptSize{X: vt.Col(w), Y: vt.Row(h)})
	scr, err := tcell.NewTerminfoScreenFromTty(mt)
	if err != nil {
		t.Fatal(err)
	}
	if err := scr.Init(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { scr.Fini() })

	cfg := config.Default()
	mgr := core.NewWorkspaceManager(core.ManagerOptions{
		Root:        dir,
		Config:      cfg,
		SkipTermPTY: true,
	})
	t.Cleanup(func() { mgr.Close() })

	app := New(AppOptions{
		Manager: mgr,
		Config:  cfg,
		Screen:  scr,
		Version: "0.2.0-test",
	})
	app.Draw()
	return app, scr, mt, dir
}

func screenText(scr tcell.Screen) string {
	w, h := scr.Size()
	var b strings.Builder
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			str, _, _ := scr.Get(x, y)
			if str == "" {
				b.WriteByte(' ')
			} else {
				b.WriteString(str)
			}
		}
		b.WriteByte('\n')
	}
	return b.String()
}

func TestInitialRenderWideAndNarrow(t *testing.T) {
	app, scr, mt, _ := newTestApp(t, 140, 40)
	txt := screenText(scr)
	if !strings.Contains(txt, "dodo") || !strings.Contains(txt, "WORKSPACES") {
		t.Fatalf("expected brand and WORKSPACES rail on wide screen:\n%s", txt)
	}
	// Narrow screen auto-hides sidebar without panicking
	mt.SetSize(vt.Coord{X: 72, Y: 20})
	scr.Sync()
	app.Draw()
	narrow := screenText(scr)
	if strings.Contains(narrow, "WORKSPACES") {
		t.Fatalf("expected WORKSPACES rail auto-hidden on narrow screen")
	}
}

func TestThreeTierInputRoutingAndPrefixParity(t *testing.T) {
	app, _, _, _ := newTestApp(t, 140, 40)
	if app.focus != FocusAgentInput {
		t.Fatalf("expected initial focus FocusAgentInput, got %v", app.focus)
	}

	// Tier 2: Alt+F opens Files companion
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "f", tcell.ModAlt))
	app.Draw()
	if app.focus != FocusFiles {
		t.Fatalf("expected FocusFiles after Alt+F, got %v", app.focus)
	}

	// Tier 2: Ctrl+Space prefix + 'd' switches to Diff even while focused in Files
	app.HandleEvent(tcell.NewEventKey(tcell.KeyNUL, "", tcell.ModCtrl))
	if app.prefix != "ctrl+space" {
		t.Fatalf("expected ctrl+space prefix armed, got %q", app.prefix)
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "d", tcell.ModNone))
	app.Draw()
	if app.focus != FocusDiff {
		t.Fatalf("expected FocusDiff after Ctrl+Space d, got %v", app.focus)
	}

	// Tier 1: Ctrl+K opens Command Palette and intercepts keys without changing underlying focus
	app.HandleEvent(tcell.NewEventKey(tcell.KeyCtrlK, "", tcell.ModCtrl))
	app.Draw()
	if app.modal == nil || app.modal.Title != "Command Palette" {
		t.Fatalf("expected Command Palette modal open")
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "t", tcell.ModNone))
	if app.modal.Input != "t" {
		t.Fatalf("expected modal to capture 't', got %q", app.modal.Input)
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEsc, "", tcell.ModNone))
	if app.modal != nil {
		t.Fatalf("expected Esc to close modal")
	}
}

func TestFilesVisualSelectSendsReferenceToAgent(t *testing.T) {
	app, _, _, _ := newTestApp(t, 140, 40)
	ws := app.mgr.ActiveWorkspace()
	fp := app.mgr.FocusKind(core.PaneFiles)
	fc := paneFilesCtrl(ws, fp)
	if err := fc.OpenFile(context.Background(), "main.go"); err != nil {
		t.Fatal(err)
	}
	fv := app.filesView(fp.ID)
	fv.focusTree = false
	fv.codeLine = 0
	fv.selAnchor = -1
	app.focus = FocusFiles
	app.Draw()

	// Visual select lines 1..3 (0-based 0..2) and press Enter to send @main.go:L1-L3 to Agent
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "v", tcell.ModNone))
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "j", tcell.ModNone))
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "j", tcell.ModNone))
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	app.Draw()

	if app.focus != FocusAgentInput {
		t.Fatalf("expected focus returned to FocusAgentInput, got %v", app.focus)
	}
	ap := ws.FindPaneByKind(core.PaneAgent)
	av := app.agentView(ap.ID)
	if !strings.Contains(string(av.input), "@main.go:L1-L3") {
		t.Fatalf("expected @main.go:L1-L3 in agent composer, got %q", string(av.input))
	}
}

func TestAgentSlashAutocompleteAndDiffReviewFlow(t *testing.T) {
	app, _, _, dir := newTestApp(t, 140, 40)
	ws := app.mgr.ActiveWorkspace()
	ap := ws.FindPaneByKind(core.PaneAgent)
	av := app.agentView(ap.ID)

	// Type "/mo" -> triggers slash completion popup -> Tab accepts "/mode "
	for _, ch := range "/mo" {
		app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, string(ch), tcell.ModNone))
	}
	if av.acMode != "/" || len(av.acItems) == 0 {
		t.Fatalf("expected slash autocomplete items for /mo")
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyTab, "", tcell.ModNone))
	if !strings.HasPrefix(string(av.input), "/mode") {
		t.Fatalf("expected /mode completion, got %q", string(av.input))
	}

	// Simulate an agent file edit and accept its hunk in Diff Review pane
	path := filepath.Join(dir, "main.go")
	ws.Review.RecordAgentWrite(path, "package main\n", true, "package main\n// edited\n", "dodo-native")
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "d", tcell.ModAlt))
	app.Draw()
	if ws.Review.Summary().PendingFiles != 1 {
		t.Fatalf("expected 1 pending diff file")
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "a", tcell.ModNone))
	app.Draw()
	if ws.Review.Summary().PendingFiles != 0 {
		t.Fatalf("expected 0 pending diff files after accepting hunk")
	}
}

func TestTerminalCanBeClosedAllWays(t *testing.T) {
	app, _, _, _ := newTestApp(t, 140, 40)
	ws := app.mgr.ActiveWorkspace()

	// 1. Open Terminal via Alt+T, then close via Alt+W
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "t", tcell.ModAlt))
	app.Draw()
	if ws.FindPaneByKind(core.PaneTerminal) == nil || app.focus != FocusTerminal {
		t.Fatalf("expected terminal open and focused")
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "w", tcell.ModAlt))
	app.Draw()
	if ws.FindPaneByKind(core.PaneTerminal) != nil || app.focus != FocusAgentInput {
		t.Fatalf("expected Alt+W to close terminal and return focus to Agent")
	}

	// 2. Open Terminal, focus Agent, then click pane [×] button with mouse jitter (should fire only once)
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "t", tcell.ModAlt))
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "a", tcell.ModAlt))
	app.Draw()
	tp := ws.FindPaneByKind(core.PaneTerminal)
	if tp == nil {
		t.Fatalf("expected terminal pane open")
	}
	closeX := tp.Rect.X + tp.Rect.W - 3
	closeY := tp.Rect.Y
	// Press + slight motion while button still held + release
	app.HandleEvent(tcell.NewEventMouse(closeX, closeY, tcell.Button1, tcell.ModNone))
	app.HandleEvent(tcell.NewEventMouse(closeX, closeY, tcell.Button1, tcell.ModNone))
	app.HandleEvent(tcell.NewEventMouse(closeX, closeY, tcell.ButtonNone, tcell.ModNone))
	app.Draw()
	if ws.FindPaneByKind(core.PaneTerminal) != nil {
		t.Fatalf("expected clicking pane [×] to close terminal")
	}

	// 3. Exited terminal closes cleanly on Enter/Esc
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "t", tcell.ModAlt))
	app.Draw()
	tp = ws.FindPaneByKind(core.PaneTerminal)
	tp.ActiveTerminal().Exited = true
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEsc, "", tcell.ModNone))
	app.Draw()
	if ws.FindPaneByKind(core.PaneTerminal) != nil || app.focus != FocusAgentInput {
		t.Fatalf("expected Esc on exited terminal to close pane and focus Agent")
	}
}

func TestAllPanesCoexistAndNarrowFilesBackNavigation(t *testing.T) {
	app, scr, mt, dir := newTestApp(t, 140, 40)
	if err := os.MkdirAll(filepath.Join(dir, "sub"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "sub", "nested.go"), []byte("package sub\n"), 0644); err != nil {
		t.Fatal(err)
	}
	ws := app.mgr.ActiveWorkspace()

	// Open Term, Diff, and Files -> all 4 panes (Agent + Term + Diff + Files) coexist as real panes!
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "t", tcell.ModAlt))
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "d", tcell.ModAlt))
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "f", tcell.ModAlt))
	app.Draw()
	if got := len(ws.Layout.LeafIDs()); got != 4 {
		t.Fatalf("expected 4 independent panes (Agent+Term+Diff+Files), got %d", got)
	}

	// Shrink terminal so the Files pane is narrow (< 44 cols) and verify open + back navigation!
	mt.SetSize(vt.Coord{X: 68, Y: 22})
	scr.Sync()
	fp := ws.FindPaneByKind(core.PaneFiles)
	fv := app.filesView(fp.ID)
	fc := paneFilesCtrl(ws, fp)
	_ = fc.RefreshTree(context.Background())
	fv.focusTree = true
	app.Draw()

	// Open main.go inside narrow Files pane -> shows code view with clickable [← Files] bar
	if err := fc.OpenFile(context.Background(), "main.go"); err != nil {
		t.Fatal(err)
	}
	fv.focusTree = false
	app.focus = FocusFiles
	app.Draw()
	txt := screenText(scr)
	if !strings.Contains(txt, "Files") {
		t.Fatalf("expected [← Files] back button visible in narrow Files pane:\n%s", txt)
	}

	// Press Esc from code viewer -> steps back to file tree (NOT straight out to Agent!)
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEsc, "", tcell.ModNone))
	app.Draw()
	if !fv.focusTree || app.focus != FocusFiles {
		t.Fatalf("expected Esc in code viewer to return to file tree; focusTree=%v focus=%v", fv.focusTree, app.focus)
	}

	// Switch back to code viewer and verify Backspace also returns to file tree
	fv.focusTree = false
	app.HandleEvent(tcell.NewEventKey(tcell.KeyBackspace, "", tcell.ModNone))
	app.Draw()
	if !fv.focusTree {
		t.Fatalf("expected Backspace in code viewer to return to file tree")
	}

	// Click [← Files] pill in narrow code viewer -> returns to file tree
	fv.focusTree = false
	app.Draw()
	backBtnX := fp.Rect.X + 3
	backBtnY := fp.Rect.Y + 1
	app.HandleEvent(tcell.NewEventMouse(backBtnX, backBtnY, tcell.Button1, tcell.ModNone))
	app.HandleEvent(tcell.NewEventMouse(backBtnX, backBtnY, tcell.ButtonNone, tcell.ModNone))
	app.Draw()
	if !fv.focusTree {
		t.Fatalf("expected clicking [← Files] button to return to file tree")
	}
}

func TestFilesMouseWheelScrollsCodeAndTree(t *testing.T) {
	app, _, _, dir := newTestApp(t, 140, 30)
	var sb strings.Builder
	for i := 1; i <= 120; i++ {
		sb.WriteString("line content\n")
	}
	if err := os.WriteFile(filepath.Join(dir, "long.go"), []byte(sb.String()), 0644); err != nil {
		t.Fatal(err)
	}
	ws := app.mgr.ActiveWorkspace()
	fp := app.mgr.FocusKind(core.PaneFiles)
	fc := paneFilesCtrl(ws, fp)
	if err := fc.OpenFile(context.Background(), "long.go"); err != nil {
		t.Fatal(err)
	}
	fv := app.filesView(fp.ID)
	fv.focusTree = false
	fv.codeLine = 0
	fv.codeScroll = 0
	app.Draw()

	// Wheel down inside code area must persist codeScroll across Draw() (not snap back to codeLine=0!)
	cx := fv.codeRect.X + 4
	cy := fv.codeRect.Y + 4
	app.HandleEvent(tcell.NewEventMouse(cx, cy, tcell.WheelDown, tcell.ModNone))
	app.Draw()
	if fv.codeScroll <= 0 {
		t.Fatalf("expected mouse wheel down to scroll file code view, got codeScroll=%d", fv.codeScroll)
	}
	firstScroll := fv.codeScroll
	app.HandleEvent(tcell.NewEventMouse(cx, cy, tcell.WheelDown, tcell.ModNone))
	app.Draw()
	if fv.codeScroll <= firstScroll {
		t.Fatalf("expected second wheel down to scroll further, got %d (was %d)", fv.codeScroll, firstScroll)
	}
}
