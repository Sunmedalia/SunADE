package tui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dodo/internal/config"
	"dodo/internal/core"
	"dodo/internal/inbox"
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
	app.ascii = false // Glyph assertions are independent of the test runner terminal.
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
	lines := strings.Split(strings.TrimSuffix(txt, "\n"), "\n")
	header := lines[0]
	footer := lines[len(lines)-1]
	if controls := strings.Join(strings.Fields(header), " "); !strings.HasPrefix(controls, "◧ 1 dodo +") {
		t.Fatalf("expected top bar to focus on tabs and compact + button: %s", header)
	}
	if strings.Contains(header, "Menu") || strings.Contains(header, "◆ dodo") {
		t.Fatalf("expected Menu and brand moved out of top bar: %s", header)
	}
	if !strings.Contains(footer, "Menu ▾") || !strings.Contains(footer, "◆ dodo") {
		t.Fatalf("expected Menu and brand in bottom bar: %s", footer)
	}
	if app.canvasRect.Y != 1 {
		t.Fatalf("expected single-row top tab bar with canvas starting at 1, got %d", app.canvasRect.Y)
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

func TestCompactTopActionsRemainClickable(t *testing.T) {
	app, scr, _, _ := newTestApp(t, 28, 20)
	app.ascii = true
	app.Draw()
	lines := strings.Split(strings.TrimSuffix(screenText(scr), "\n"), "\n")
	top := lines[0]
	bottomRow := len(lines) - 1
	bottom := lines[bottomRow]
	if controls := strings.Join(strings.Fields(top), " "); !strings.HasPrefix(controls, "[|] ") || !strings.Contains(top, " + ") {
		t.Fatalf("expected compact sidebar toggle and + tab button in top bar: %s", top)
	}
	if controls := strings.Join(strings.Fields(bottom), " "); !strings.HasPrefix(controls, "= ") {
		t.Fatalf("expected compact unified menu button at the left edge of bottom bar: %s", bottom)
	}
	ws := app.mgr.ActiveWorkspace()
	for _, action := range []struct {
		label string
		kind  core.PaneKind
	}{
		{"Term", core.PaneTerminal},
		{"Diff", core.PaneDiff},
		{"Files", core.PaneFiles},
	} {
		footer := strings.Split(strings.TrimSuffix(screenText(scr), "\n"), "\n")[bottomRow]
		pos := strings.Index(footer, " = ")
		if pos < 0 {
			t.Fatalf("missing compact menu button in bottom bar: %s", footer)
		}
		x := displayWidth(footer[:pos]) + 1
		app.HandleEvent(tcell.NewEventMouse(x, bottomRow, tcell.Button1, tcell.ModNone))
		app.HandleEvent(tcell.NewEventMouse(x, bottomRow, tcell.ButtonNone, tcell.ModNone))
		if app.modal == nil || !app.modal.Dropdown {
			t.Fatalf("expected clicking compact menu button to open anchored dropdown, got %+v", app.modal)
		}
		found := false
		for idx, it := range app.modal.Visible {
			if strings.Contains(it.Label, action.label) {
				found = true
				app.activateModalItem(idx)
				break
			}
		}
		if !found {
			t.Fatalf("missing %q item in unified menu: %+v", action.label, app.modal.Visible)
		}
		app.Draw()
		if ws.ActivePane().Kind != action.kind {
			t.Fatalf("expected selecting %q from menu to open its pane", action.kind)
		}
	}
}

func TestWorkspaceSidebarAndTabButtons(t *testing.T) {
	app, scr, mt, _ := newTestApp(t, 140, 40)
	clickLabel := func(y int, label string) {
		t.Helper()
		row := strings.Split(screenText(scr), "\n")[y]
		pos := strings.Index(row, label)
		if pos < 0 {
			t.Fatalf("missing button %q on row %d: %s", label, y, row)
		}
		x := displayWidth(row[:pos])
		app.HandleEvent(tcell.NewEventMouse(x, y, tcell.Button1, tcell.ModNone))
		app.HandleEvent(tcell.NewEventMouse(x, y, tcell.ButtonNone, tcell.ModNone))
		app.Draw()
	}

	top := strings.Split(screenText(scr), "\n")[0]
	if !strings.HasPrefix(strings.TrimSpace(top), "◧") {
		t.Fatalf("expected sidebar toggle above the left sidebar: %s", top)
	}
	clickLabel(0, "◧")
	if app.sidebarRect.W != 0 {
		t.Fatal("expected Workspaces button to hide the sidebar")
	}
	clickLabel(0, "◧")
	if app.sidebarRect.W == 0 {
		t.Fatal("expected Workspaces button to show the sidebar")
	}

	ws := app.mgr.ActiveWorkspace()
	files := app.mgr.FocusKind(core.PaneFiles)
	app.Draw()
	// Bottom-bar Menu dropdown still works and opens above the bottom bar.
	clickLabel(39, "Menu")
	if app.modal == nil || !app.modal.Dropdown {
		t.Fatalf("expected clicking bottom Menu to open unified dropdown, got %+v", app.modal)
	}
	if app.modal.rect.Y+app.modal.rect.H > 39 {
		t.Fatalf("expected bottom Menu dropdown to open above bottom bar: rect=%+v", app.modal.rect)
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEsc, "", tcell.ModNone))
	app.Draw()

	// Clicking compact "+" directly in the top bar creates a new tab without adding a second header row.
	clickLabel(0, " + ")
	if ws.ActivePane().Kind != core.PaneAgent || ws.FindPaneByKind(core.PaneFiles) != nil || files.Rect.W != 0 {
		t.Fatal("expected a new tab with its own panes and mouse hitboxes")
	}
	if app.canvasRect.Y != 1 {
		t.Fatalf("expected tabs to stay in the single top bar row, canvas Y=%d", app.canvasRect.Y)
	}
	_, tabs := app.mgr.WorkspaceTabs()
	first, second := " "+fitLabel(tabs[0].Label(), tabLabelMax)+" ", " "+fitLabel(tabs[1].Label(), tabLabelMax)+" "
	tabRow := strings.Split(screenText(scr), "\n")[0]
	if !strings.Contains(tabRow, strings.TrimSpace(second)+" ×   + ") {
		t.Fatalf("expected compact + next to the new tab in top bar: %s", tabRow)
	}
	if strings.Contains(tabRow, "+ Tab") {
		t.Fatalf("expected + Tab replaced by + in top bar: %s", tabRow)
	}
	if !strings.Contains(screenText(scr), "Tab 2/2") {
		t.Fatal("expected the tab position in the bottom bar")
	}
	clickLabel(0, first)
	if ws.ActivePane() != files {
		t.Fatal("expected the first tab to restore its focused Files pane")
	}

	// Add a 3rd tab so narrow width (28 cols) overflows into the "Tabs" picker button.
	app.newWorkspaceTab()
	app.Draw()
	clickLabel(0, first)
	mt.SetSize(vt.Coord{X: 28, Y: 20})
	scr.Sync()
	app.Draw()
	clickLabel(0, "Tabs")
	clickLabel(app.modal.itemRect.Y+1, strings.TrimSpace(second))
	if ws.ActivePane().Kind != core.PaneAgent {
		t.Fatal("expected the tab picker to switch to the second tab")
	}
	clickLabel(0, "×")
	app.closeActiveTab()
	app.Draw()
	if ws.ActivePane() != files || app.canvasRect.Y != 1 {
		t.Fatal("expected closing extra tabs to return to the first")
	}
}

func TestTabShortcutsAndPrefixParity(t *testing.T) {
	app, _, _, _ := newTestApp(t, 140, 40)
	ws := app.mgr.ActiveWorkspace()
	first := ws.WorkspaceTab
	key := func(str string, mod tcell.ModMask) {
		app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, str, mod))
		app.Draw()
	}
	prefix := func(str string) {
		app.HandleEvent(tcell.NewEventKey(tcell.KeyNUL, "", tcell.ModCtrl))
		key(str, tcell.ModNone)
	}
	key("N", tcell.ModAlt) // Alt+Shift+N
	second := ws.WorkspaceTab
	if second == first {
		t.Fatal("expected Alt+Shift+N to open a new tab")
	}
	key(",", tcell.ModAlt)
	if ws.WorkspaceTab != first {
		t.Fatal("expected Alt+, to go to the previous tab")
	}
	key(".", tcell.ModAlt)
	if ws.WorkspaceTab != second {
		t.Fatal("expected Alt+. to go to the next tab")
	}
	prefix(",")
	if ws.WorkspaceTab != first {
		t.Fatal("expected Ctrl+Space , to go to the previous tab")
	}
	prefix("+")
	third := ws.WorkspaceTab
	if third == first || third == second {
		t.Fatal("expected Ctrl+Space + to open a tab")
	}
	key("W", tcell.ModAlt) // Alt+Shift+W, idle tab closes without asking
	if app.modal != nil || ws.WorkspaceTab == third {
		t.Fatal("expected Alt+Shift+W to close the idle tab")
	}
	prefix("&")
	if _, tabs := app.mgr.WorkspaceTabs(); len(tabs) != 1 {
		t.Fatalf("expected Ctrl+Space & to close a tab, got %d tabs", len(tabs))
	}
}

func TestCloseWorkspaceAsksForConfirmation(t *testing.T) {
	app, _, _, _ := newTestApp(t, 140, 40)
	app.mgr.CreateSharedWorkspace("scratch", core.PaneAgent)
	app.Draw()
	app.focus = FocusSidebar
	app.sidebarIdx = 1
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "x", tcell.ModNone))
	if app.modal == nil || !app.modal.Confirm {
		t.Fatal("expected closing a workspace to ask first")
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEsc, "", tcell.ModNone))
	if len(app.mgr.Workspaces()) != 2 {
		t.Fatal("Esc must keep the workspace")
	}
	app.focus = FocusSidebar
	app.sidebarIdx = 1
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "x", tcell.ModNone))
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "y", tcell.ModNone))
	if app.modal != nil || len(app.mgr.Workspaces()) != 1 {
		t.Fatal("y should confirm closing the workspace")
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
	ws.Review.RecordAgentWrite(path, "package main\n", true, "package main\n// edited\n", "dodo")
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

func TestPaneHeaderSplitButtons(t *testing.T) {
	app, scr, _, _ := newTestApp(t, 140, 40)
	ws := app.mgr.ActiveWorkspace()
	agent := ws.ActivePane()
	click := func(x, y int) {
		app.HandleEvent(tcell.NewEventMouse(x, y, tcell.Button1, tcell.ModNone))
		app.HandleEvent(tcell.NewEventMouse(x, y, tcell.ButtonNone, tcell.ModNone))
		app.Draw()
	}
	clickSplit := func(p *core.Pane, glyph, title string) {
		t.Helper()
		for x := p.Rect.X; x < p.Rect.X+p.Rect.W; x++ {
			if cell, _, _ := scr.Get(x, p.Rect.Y); cell == glyph {
				click(x, p.Rect.Y)
				if app.modal == nil || !strings.HasPrefix(app.modal.Title, title) {
					t.Fatalf("expected %s picker", title)
				}
				return
			}
		}
		t.Fatalf("missing %s button on pane %d", title, p.ID)
	}

	clickSplit(agent, "◫", "Split Right")
	click(app.modal.itemRect.X, app.modal.itemRect.Y+1)
	files := ws.ActivePane()
	if app.modal != nil || files.Kind != core.PaneFiles || ws.Layout.Axis != core.SplitHorizontal {
		t.Fatal("expected clicking Files in the picker to create a right split")
	}

	for x := agent.Rect.X; x < agent.Rect.X+agent.Rect.W; x++ {
		if cell, _, _ := scr.Get(x, agent.Rect.Y); cell == "⊟" {
			t.Fatal("split buttons should only appear on the focused pane")
		}
	}
	click(agent.Rect.X+4, agent.Rect.Y+3) // focus the Agent pane
	clickSplit(agent, "⊟", "Split Down")
	click(app.modal.itemRect.X, app.modal.itemRect.Y)
	left := ws.Layout.Left
	if app.modal != nil || left == nil || left.IsLeaf() || left.Axis != core.SplitVertical ||
		left.Left.PaneID != agent.ID || left.Right.PaneID != ws.ActivePaneID ||
		ws.Layout.Right.PaneID != files.ID || ws.ActivePane().Kind != core.PaneTerminal {
		t.Fatal("expected clicking the Agent header to split Agent down and focus the new Terminal")
	}
}

func TestTerminalCanBeClosedAllWays(t *testing.T) {
	app, scr, _, _ := newTestApp(t, 140, 40)
	ws := app.mgr.ActiveWorkspace()

	// 0. Alt+T on a focused terminal hides it without destroying it; Alt+T brings it back.
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "t", tcell.ModAlt))
	app.Draw()
	term := ws.FindPaneByKind(core.PaneTerminal)
	if term == nil || app.focus != FocusTerminal {
		t.Fatalf("expected terminal open and focused")
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "t", tcell.ModAlt))
	app.Draw()
	if ws.FindPaneByKind(core.PaneTerminal) != nil || ws.Panes[term.ID] != term || app.focus != FocusAgentInput {
		t.Fatalf("expected Alt+T to hide the terminal but keep it alive")
	}
	lines := strings.Split(strings.TrimSuffix(screenText(scr), "\n"), "\n")
	bottomRow := len(lines) - 1
	footer := lines[bottomRow]
	menuPos := strings.Index(footer, "Menu")
	if menuPos < 0 {
		t.Fatalf("expected Menu button in bottom bar: %s", footer)
	}
	mx := displayWidth(footer[:menuPos]) + 1
	app.HandleEvent(tcell.NewEventMouse(mx, bottomRow, tcell.Button1, tcell.ModNone))
	app.HandleEvent(tcell.NewEventMouse(mx, bottomRow, tcell.ButtonNone, tcell.ModNone))
	if app.modal == nil {
		t.Fatal("expected Menu dropdown to open")
	}
	hasHiddenTerm := false
	for _, it := range app.modal.Visible {
		if strings.Contains(it.Label, "Term•") && it.Badge == "hidden" {
			hasHiddenTerm = true
			break
		}
	}
	if !hasHiddenTerm {
		t.Fatalf("expected hidden Term• item in unified Menu dropdown, got %+v", app.modal.Visible)
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEsc, "", tcell.ModNone))
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "t", tcell.ModAlt))
	app.Draw()
	if ws.FindPaneByKind(core.PaneTerminal) != term || app.focus != FocusTerminal {
		t.Fatalf("expected Alt+T to restore the same terminal")
	}

	// 1. Close via Alt+W destroys it
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "w", tcell.ModAlt))
	app.Draw()
	if ws.FindPaneByKind(core.PaneTerminal) != nil || ws.Panes[term.ID] != nil || app.focus != FocusAgentInput {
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

func TestFilesMouseWheelScrollsCode(t *testing.T) {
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

	agentRect := ws.FindPaneByKind(core.PaneAgent).Rect
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "z", tcell.ModAlt))
	app.Draw()
	cx = fv.codeRect.X + 4
	cy = fv.codeRect.Y + 4
	if !agentRect.Contains(cx, cy) {
		t.Fatal("expected the zoomed file preview to cover the former Agent area")
	}
	if ws.FindPaneByKind(core.PaneAgent).Rect.Contains(cx, cy) {
		t.Fatal("hidden Agent pane still occupies the zoomed file preview")
	}
	scrollBeforeZoomedWheel := fv.codeScroll
	app.HandleEvent(tcell.NewEventMouse(cx, cy, tcell.WheelUp, tcell.ModNone))
	app.Draw()
	if fv.codeScroll >= scrollBeforeZoomedWheel {
		t.Fatalf("expected wheel up to scroll the zoomed file preview, got %d (was %d)", fv.codeScroll, scrollBeforeZoomedWheel)
	}
}

func TestWorkbenchResponsiveTranscript(t *testing.T) {
	for _, size := range [][2]int{{140, 40}, {120, 32}, {80, 24}, {60, 20}} {
		app, scr, _, _ := newTestApp(t, size[0], size[1])
		ws := app.mgr.ActiveWorkspace()
		p := ws.ActivePane()
		v := app.agentView(p.ID)
		v.insertText("请读 @\"my file.go\":L1-L3 和 @main.go")
		if got := mentions(string(v.input)); len(got) != 2 || got[0] != "my file.go:L1-L3" {
			t.Fatal(got)
		}
		v.removeMention("my file.go:L1-L3")
		if got := mentions(string(v.input)); len(got) != 1 || got[0] != "main.go" {
			t.Fatal(got)
		}
		for _, ascii := range []bool{true, false} {
			app.ascii = ascii
			if ascii {
				preset, _ := config.FindTheme("dodo-paper")
				app.palette, app.styles = buildTheme(preset.Theme)
			}
			app.Draw()
			if !strings.Contains(screenText(scr), "@main.go") {
				t.Fatal("reference missing")
			}
			r := core.Rect{X: 0, Y: 0, W: size[0], H: size[1]}
			snap := core.AgentSnapshot{Items: []core.TranscriptItem{
				{ID: "1", Kind: core.ItemUser, Text: "这是一个测试"},
				{ID: "2", Kind: core.ItemToolCall, ToolName: "Read", ToolStatus: "done", Title: "Read x"},
				{ID: "3", Kind: core.ItemToolCall, ToolName: "Grep", ToolStatus: "done", Title: "Find y"},
				{ID: "4", Kind: core.ItemAssistant, Text: "## Result\n- hello\n`code`\n| X | Y |\n|---|---|\n| 1 | 2 |\n```go\nfunc demo() {}\n```"},
			}}
			v.expanded = nil
			app.drawAgentTranscript(r, snap, v, p.Agent)
			if len(v.blocks) != 1 || v.blocks[0] != "group:2" || !strings.Contains(screenText(scr), "Explored") {
				t.Fatal("grouping failed")
			}
			v.selectBlock("[")
			v.toggle(p.Agent, v.selected)
			app.drawAgentTranscript(r, snap, v, p.Agent)
			if len(v.blocks) != 3 || !strings.Contains(screenText(scr), "Read x") {
				t.Fatal("expansion failed")
			}
		}
	}
}

func TestLongTranscriptAnchor(t *testing.T) {
	app, _, _, _ := newTestApp(t, 80, 24)
	ag := app.mgr.ActiveWorkspace().PrimaryAgent()
	for i := 0; i < 1000; i++ {
		ag.AppendSystem("history")
	}
	app.Draw()
	v := app.agentView(app.mgr.ActiveWorkspace().ActivePane().ID)
	v.scrollBy(50)
	app.Draw()
	ag.AppendSystem("another message")
	app.Draw()
	if v.scrollLines != 51 || len(v.cache) != 1001 {
		t.Fatalf("scroll=%d cache=%d", v.scrollLines, len(v.cache))
	}
	if err := ag.Clear(); err != nil {
		t.Fatal(err)
	}
	app.Draw()
	if len(v.cache) != 0 {
		t.Fatal("stale cache")
	}
}

func TestUppercaseLocalKeysReachTheirHandlers(t *testing.T) {
	app, _, _, dir := newTestApp(t, 140, 40)
	ws := app.mgr.ActiveWorkspace()
	for _, name := range []string{"a.go", "b.go"} {
		path := filepath.Join(dir, name)
		ws.Review.RecordAgentWrite(path, "package main\n", true, "package main\n// edited\n", "dodo")
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "d", tcell.ModAlt))
	app.Draw()
	dv := app.diffView(ws.ActivePane().ID)
	dv.focusFiles = false
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "n", tcell.ModNone))
	if dv.fileIdx != 1 {
		t.Fatalf("expected n to move to the next file's hunk, got file %d", dv.fileIdx)
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "N", tcell.ModNone))
	if dv.fileIdx != 0 {
		t.Fatalf("expected N to move back to the previous hunk, got file %d", dv.fileIdx)
	}

	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "a", tcell.ModAlt))
	app.focus = FocusAgentLog
	av := app.agentView(ws.ActivePane().ID)
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "g", tcell.ModNone))
	if av.scrollLines == 0 {
		t.Fatal("expected g to scroll to the top")
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "G", tcell.ModNone))
	if av.scrollLines != 0 {
		t.Fatalf("expected G to jump back to the bottom, got %d", av.scrollLines)
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "g", tcell.ModNone))
	av.selected = "block-1"
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "G", tcell.ModShift))
	if av.scrollLines != 0 || av.selected != "" {
		t.Fatalf("expected Shift+G to jump back to the bottom and clear selection, got scroll=%d selected=%q", av.scrollLines, av.selected)
	}
}

func TestCloseLastWorkspaceAndPaneSkipConfirm(t *testing.T) {
	app, _, _, _ := newTestApp(t, 140, 40)
	ws := app.mgr.ActiveWorkspace()
	app.closeWorkspace(ws.ID)
	if app.modal != nil {
		t.Fatal("expected closing the only workspace to skip confirmation modal")
	}
	if !strings.Contains(app.toast, "cannot close") {
		t.Fatalf("expected error toast for closing last workspace, got %q", app.toast)
	}
	app.toast = ""
	app.closePane(ws.ActivePaneID)
	if app.modal != nil {
		t.Fatal("expected closing the only pane to skip confirmation modal")
	}
}

func TestSidebarDragResizeClampedAndHide(t *testing.T) {
	app, _, _, _ := newTestApp(t, 140, 40)
	app.Draw()
	if app.sidebarRect.W != sidebarDefaultWidth || app.sidebarDivider.X != sidebarDefaultWidth {
		t.Fatalf("expected initial sidebar width %d and divider at x=%d, got rect=%+v div=%+v",
			sidebarDefaultWidth, sidebarDefaultWidth, app.sidebarRect, app.sidebarDivider)
	}

	// Start dragging the sidebar vertical divider.
	divX, divY := app.sidebarDivider.X, app.sidebarDivider.Y+2
	app.HandleEvent(tcell.NewEventMouse(divX, divY, tcell.Button1, tcell.ModNone))
	if !app.dragSidebar {
		t.Fatal("expected mouse press on sidebar divider to start sidebar drag")
	}

	// Drag right to 34 -> resizes to 34.
	app.HandleEvent(tcell.NewEventMouse(34, divY, tcell.Button1, tcell.ModNone))
	app.Draw()
	if app.sidebarRect.W != 34 {
		t.Fatalf("expected sidebar resized to 34, got %d", app.sidebarRect.W)
	}

	// Drag far right (x=120) -> clamped at sidebarMaxForScreen(140) == sidebarMaxWidth (44).
	app.HandleEvent(tcell.NewEventMouse(120, divY, tcell.Button1, tcell.ModNone))
	app.Draw()
	wantMax := sidebarMaxForScreen(140)
	if app.sidebarRect.W != wantMax {
		t.Fatalf("expected sidebar clamped to max %d, got %d", wantMax, app.sidebarRect.W)
	}

	// Drag left to x=6 (above hide threshold 4, below min 14) -> clamped at sidebarMinWidth (14).
	app.HandleEvent(tcell.NewEventMouse(6, divY, tcell.Button1, tcell.ModNone))
	app.Draw()
	if app.sidebarRect.W != sidebarMinWidth {
		t.Fatalf("expected sidebar clamped to min %d, got %d", sidebarMinWidth, app.sidebarRect.W)
	}

	// Drag left past hide threshold (x=3) -> collapses sidebar and leaves FocusSidebar.
	app.focus = FocusSidebar
	app.HandleEvent(tcell.NewEventMouse(3, divY, tcell.Button1, tcell.ModNone))
	app.Draw()
	if app.sidebarOpen || app.sidebarRect.W != 0 {
		t.Fatalf("expected dragging past hide threshold to hide sidebar, open=%v rect=%+v", app.sidebarOpen, app.sidebarRect)
	}
	if app.focus == FocusSidebar {
		t.Fatal("expected focus to leave sidebar when hidden by drag")
	}

	// Release mouse button -> drag ends; toggling back open restores sidebar cleanly.
	app.HandleEvent(tcell.NewEventMouse(3, divY, tcell.ButtonNone, tcell.ModNone))
	if app.dragSidebar {
		t.Fatal("expected mouse release to end sidebar drag")
	}
	app.toggleSidebar()
	app.Draw()
	if !app.sidebarOpen || app.sidebarRect.W < sidebarMinWidth || app.sidebarRect.W > wantMax {
		t.Fatalf("expected re-opened sidebar width in [%d, %d], got open=%v w=%d",
			sidebarMinWidth, wantMax, app.sidebarOpen, app.sidebarRect.W)
	}
}

func TestSidebarShowsAndControlsWorkspaceTabs(t *testing.T) {
	app, scr, _, _ := newTestApp(t, 140, 40)
	ws1 := app.mgr.ActiveWorkspace()
	app.mgr.RenameWorkspaceTab("Alpha")
	app.newWorkspaceTab()
	app.mgr.RenameWorkspaceTab("Beta")
	app.Draw()

	// Both tabs should render as tree children in the left sidebar.
	lines := strings.Split(screenText(scr), "\n")
	sidebarSlice := func(y int) string {
		if y < 0 || y >= len(lines) {
			return ""
		}
		var b strings.Builder
		for x := app.sidebarRect.X; x < app.sidebarRect.X+app.sidebarRect.W; x++ {
			cell, _, _ := scr.Get(x, y)
			if cell == "" {
				b.WriteByte(' ')
			} else {
				b.WriteString(cell)
			}
		}
		return b.String()
	}
	var sb strings.Builder
	for y := app.sidebarRect.Y; y < app.sidebarRect.Y+app.sidebarRect.H; y++ {
		sb.WriteString(sidebarSlice(y))
		sb.WriteByte('\n')
	}
	if !strings.Contains(sb.String(), "├─ 1 Alpha") || !strings.Contains(sb.String(), "└─ 2 Beta") {
		t.Fatalf("expected both tabs listed as tree items in sidebar:\n%s", sb.String())
	}

	// Create a second workspace so we can verify cross-workspace direct tab click.
	ws2, _ := app.mgr.CreateSharedWorkspace("Second", core.PaneAgent)
	app.Draw()
	if app.mgr.ActiveWorkspace().ID != ws2.ID {
		t.Fatal("expected ws2 active")
	}

	// Find rows inside the sidebar containing "1 Alpha" and "2 Beta".
	alphaRow, betaRow := -1, -1
	for y := app.sidebarRect.Y; y < app.sidebarRect.Y+app.sidebarRect.H; y++ {
		part := sidebarSlice(y)
		if strings.Contains(part, "1 Alpha") {
			alphaRow = y
		}
		if strings.Contains(part, "2 Beta") {
			betaRow = y
		}
	}
	if alphaRow < 0 || betaRow < 0 {
		t.Fatalf("expected Alpha and Beta tab rows visible in sidebar")
	}
	app.HandleEvent(tcell.NewEventMouse(6, alphaRow, tcell.Button1, tcell.ModNone))
	app.HandleEvent(tcell.NewEventMouse(6, alphaRow, tcell.ButtonNone, tcell.ModNone))
	app.Draw()
	if app.mgr.ActiveWorkspace().ID != ws1.ID {
		t.Fatalf("expected clicking Alpha tab to activate ws1, got ws %d", app.mgr.ActiveWorkspace().ID)
	}
	_, tabs := app.mgr.WorkspaceTabs()
	if len(tabs) != 2 || !tabs[0].Active || tabs[0].Title != "Alpha" {
		t.Fatalf("expected Alpha tab active after sidebar click, got %+v", tabs)
	}

	// Click the close button (×) on the Beta tab row in the sidebar -> closes Beta tab.
	betaRow = -1
	closeX := -1
	for y := app.sidebarRect.Y; y < app.sidebarRect.Y+app.sidebarRect.H; y++ {
		part := sidebarSlice(y)
		if strings.Contains(part, "2 Beta") {
			betaRow = y
			if pos := strings.LastIndex(part, "×"); pos >= 0 {
				closeX = displayWidth(part[:pos])
			}
			break
		}
	}
	if betaRow < 0 || closeX < 0 {
		t.Fatalf("expected clickable × on Beta sidebar tab row, row=%d x=%d", betaRow, closeX)
	}
	app.HandleEvent(tcell.NewEventMouse(closeX, betaRow, tcell.Button1, tcell.ModNone))
	app.HandleEvent(tcell.NewEventMouse(closeX, betaRow, tcell.ButtonNone, tcell.ModNone))
	app.Draw()
	_, tabs = app.mgr.WorkspaceTabs()
	if len(tabs) != 1 || tabs[0].Title != "Alpha" {
		t.Fatalf("expected Beta tab closed via sidebar ×, remaining tabs=%+v", tabs)
	}

	// Keyboard navigation in FocusSidebar: press 't' to add a tab, move with j/k and switch via Enter.
	app.focus = FocusSidebar
	app.sidebarIdx = 0 // ws1
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "t", tcell.ModNone))
	app.Draw()
	_, tabs = app.mgr.WorkspaceTabs()
	if len(tabs) != 2 || !tabs[1].Active {
		t.Fatalf("expected 't' in sidebar to create and activate 2nd tab, got %+v", tabs)
	}
	app.focus = FocusSidebar
	app.sidebarIdx = 1 // child tab 1 (Alpha)
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	app.Draw()
	_, tabs = app.mgr.WorkspaceTabs()
	if !tabs[0].Active {
		t.Fatalf("expected Enter on sidebar tab entry 1 to activate Alpha, got %+v", tabs)
	}
}

func TestExternalAgentHookBadgeAndJumpToPermission(t *testing.T) {
	app, scr, _, _ := newTestApp(t, 140, 40)
	tp := app.mgr.FocusKind(core.PaneTerminal)
	if tp == nil {
		t.Fatal("expected terminal pane")
	}

	// Running external agent renders spinner badge on terminal header and top bar active pill.
	tp.SetExternalAgent(&core.ExternalAgentStatus{
		Agent: "claude",
		State: "running",
		Tool:  "Bash",
	})
	app.Draw()
	txt := screenText(scr)
	if !strings.Contains(txt, "claude · Bash") || !strings.Contains(txt, "1 active") {
		t.Fatalf("expected external agent running badge on terminal & top bar:\n%s", txt)
	}

	// Permission request renders warning badge and Alt+P jumps focus to the Terminal pane.
	tp.SetExternalAgent(&core.ExternalAgentStatus{
		Agent:   "claude",
		State:   "permission",
		Tool:    "Bash",
		Message: "Approve command",
	})
	app.mgr.FocusKind(core.PaneAgent)
	app.SyncFocusWithActivePane()
	app.Draw()
	txt = screenText(scr)
	if !strings.Contains(txt, "⚠ claude perm") || !strings.Contains(txt, "⚠ 1 perm") {
		t.Fatalf("expected external agent permission badge on terminal & top bar:\n%s", txt)
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "p", tcell.ModAlt))
	if app.focus != FocusTerminal {
		t.Fatalf("expected Alt+P to jump focus to FocusTerminal for external agent permission, got %v", app.focus)
	}
}

func TestInboxToastTopBadgeModalAndJumpToPane(t *testing.T) {
	app, scr, _, _ := newTestApp(t, 140, 40)
	tp := app.mgr.FocusKind(core.PaneTerminal)
	if tp == nil {
		t.Fatal("expected terminal pane")
	}
	// Focus back on Agent pane so we can verify jumping back to Terminal pane from Inbox.
	app.mgr.FocusKind(core.PaneAgent)
	app.SyncFocusWithActivePane()
	app.Draw()

	// 1. Deliver an external hook message into the shared inbox -> triggers toast + top-bar ✉ 1 badge.
	ws := app.mgr.ActiveWorkspace()
	app.mgr.PostInbox(inbox.Message{
		WorkspaceID: ws.ID,
		PaneID:      tp.ID,
		From:        "claude",
		To:          "*",
		Kind:        "done",
		Event:       "Stop",
		Title:       "Done: Auth tests passed",
	})
	app.Draw()
	txt := screenText(scr)
	if !strings.Contains(app.toast, "[claude]") || !strings.Contains(app.toast, "Auth tests passed") {
		t.Fatalf("expected automatic hook toast in bottom bar, got %q", app.toast)
	}
	topRow := strings.Split(txt, "\n")[0]
	if !strings.Contains(topRow, "✉ 1") {
		t.Fatalf("expected unread inbox badge ✉ 1 in top bar: %s", topRow)
	}

	// 2. Press Alt+I -> opens Agent Inbox modal with the unread message.
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "i", tcell.ModAlt))
	app.Draw()
	if app.modal == nil || !strings.Contains(app.modal.Title, "Agent Inbox (1 unread)") {
		t.Fatalf("expected Agent Inbox modal with 1 unread, got %+v", app.modal)
	}

	// Activate the message item -> marks read (badge gone) and jumps focus to source Terminal pane.
	msgIdx := -1
	for i, it := range app.modal.Visible {
		if strings.Contains(it.Label, "Auth tests passed") {
			msgIdx = i
			break
		}
	}
	if msgIdx < 0 {
		t.Fatalf("missing inbox message item in modal: %+v", app.modal.Visible)
	}
	app.activateModalItem(msgIdx)
	app.Draw()
	if app.focus != FocusTerminal || ws.ActivePaneID != tp.ID {
		t.Fatalf("expected activating inbox item to focus source terminal pane %d, got focus=%v active=%d", tp.ID, app.focus, ws.ActivePaneID)
	}
	if app.mgr.UnreadInboxCount("human", 0) != 0 {
		t.Fatalf("expected unread count 0 after opening message, got %d", app.mgr.UnreadInboxCount("human", 0))
	}

	// 3. Slash command `/inbox @codex please review` posts a direct message from human to codex.
	app.mgr.FocusKind(core.PaneAgent)
	app.SyncFocusWithActivePane()
	ap := ws.ActivePane()
	av := app.agentView(ap.ID)
	av.input = []rune("/inbox @codex please review")
	av.cursor = len(av.input)
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	direct := app.mgr.ListInbox(inbox.Filter{DirectTo: "codex"})
	if len(direct) != 1 || direct[0].From != "human" || direct[0].Body != "please review" {
		t.Fatalf("expected direct message to codex via /inbox slash command, got %+v", direct)
	}
}
