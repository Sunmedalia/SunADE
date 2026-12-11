package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v3"
	"github.com/gdamore/tcell/v3/vt"
	"sunade/internal/config"
	gitservice "sunade/internal/git"
	"sunade/internal/text"
)

func dragMouse(a *App, x1, y1, x2, y2 int) {
	a.mouse(tcell.NewEventMouse(x1, y1, tcell.Button1, tcell.ModNone))
	a.mouse(tcell.NewEventMouse(x2, y2, tcell.Button1, tcell.ModNone))
	a.mouse(tcell.NewEventMouse(x2, y2, tcell.ButtonNone, tcell.ModNone))
}

func rightClickMouse(a *App, x, y int) {
	a.mouse(tcell.NewEventMouse(x, y, tcell.ButtonSecondary, tcell.ModNone))
	a.mouse(tcell.NewEventMouse(x, y, tcell.ButtonNone, tcell.ModNone))
}

func waitClipboard(t *testing.T, a *App, want string) {
	t.Helper()
	waitUpdates(t, a, func() bool {
		return len(a.clipboardJobs) == 0 && strings.Contains(a.message, "Copied")
	})
	if a.clipboard.Text != want {
		t.Fatalf("clipboard = %q, want %q", a.clipboard.Text, want)
	}
}

func TestCopyModeToggleKeepsMouseEnabledPerWindowAndTUIClickable(t *testing.T) {
	a, _ := testApp(t)
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(cfgPath, []byte(`{"mouseCapture": true}`), 0600); err != nil {
		t.Fatal(err)
	}
	a.cfg.FilePath = cfgPath
	rec := &mouseRecordingScreen{Screen: a.screen}
	a.screen = rec

	// Create a file in Explorer so we can click TUI elements while Copy Mode is active.
	otherPath := filepath.Join(a.root, "second.txt")
	if err := os.WriteFile(otherPath, []byte("second file content\n"), 0600); err != nil {
		t.Fatal(err)
	}
	a.scanTree()
	if !a.sidebar {
		a.toggleSidebar()
	}
	a.draw()

	// Alt+M enters per-window Copy Mode without disabling terminal mouse capture or writing config.json.
	a.key(altM())
	if !a.copyMode {
		t.Fatal("Alt+M did not enable Content Copy Mode")
	}
	if !a.cfg.MouseCapture || rec.disabled != 0 {
		t.Fatalf("Alt+M unexpectedly disabled terminal mouse capture: capture=%v disabled=%d", a.cfg.MouseCapture, rec.disabled)
	}
	cfg, err := config.Load(cfgPath)
	if err != nil || !cfg.MouseCapture {
		t.Fatalf("Alt+M altered persisted mouseCapture: capture=%v err=%v", cfg.MouseCapture, err)
	}
	a.draw()
	if !strings.Contains(statusBarRowText(a), "COPY MODE") {
		t.Fatalf("status bar missing COPY MODE badge: %q", statusBarRowText(a))
	}

	// Other TUI elements remain clickable: activity bar Explorer toggle, divider drag, and status bar COPY MODE badge.
	prevSidebar := a.sidebar
	clickCommand(t, a, "activity.explorer")
	if a.sidebar == prevSidebar {
		t.Fatal("activity bar Explorer button was not clickable in Copy Mode")
	}
	clickCommand(t, a, "activity.explorer")
	a.draw()

	// Drag sidebar divider to verify split/layout dividers remain interactive.
	dividerX := a.sideRect.X + a.sideRect.W
	origSideW := a.sidebarWidth
	dragMouse(a, dividerX, a.sideRect.Y+2, dividerX+4, a.sideRect.Y+2)
	if a.sidebarWidth == origSideW {
		t.Fatalf("sidebar divider was not draggable in Copy Mode (width stayed %d)", origSideW)
	}
	a.draw()

	// Clicking the COPY MODE badge on the status bar exits Copy Mode.
	clickCommand(t, a, "view.copyMode")
	if a.copyMode {
		t.Fatal("clicking COPY MODE status bar badge did not exit Copy Mode")
	}

	// When global Mouse Capture is off, Alt+M does not enable Copy Mode or overwrite config.json.
	a.toggleMouseCapture()
	if a.cfg.MouseCapture {
		t.Fatal("expected MouseCapture to be off")
	}
	a.key(altM())
	if a.copyMode || a.cfg.MouseCapture {
		t.Fatalf("Alt+M with MouseCapture off changed state unexpectedly: copyMode=%v capture=%v", a.copyMode, a.cfg.MouseCapture)
	}
	if !strings.Contains(a.message, "alt+shift+m") {
		t.Fatalf("expected hint for re-enabling mouse capture, got %q", a.message)
	}
}

func TestCopyModeEditorSelectionClampsToContentBoxAndExcludesGutter(t *testing.T) {
	a, mt := testApp(t)
	mt.SetSize(vt.Coord{X: 160, Y: 32})
	a.screen.Sync()
	a.cfg.FilePath = ""
	leftPath := filepath.Join(a.root, "left.go")
	rightPath := filepath.Join(a.root, "right.go")
	if err := os.WriteFile(leftPath, []byte("alpha beta gamma\nsecond line here\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(rightPath, []byte("RIGHT_PANE_SHOULD_NOT_BE_COPIED\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := a.open(leftPath); err != nil {
		t.Fatal(err)
	}
	a.splitEditorAxis(splitHorizontal)
	if err := a.open(rightPath); err != nil {
		t.Fatal(err)
	}
	a.draw()

	eds := a.editorPanes()
	if len(eds) != 2 {
		t.Fatalf("expected 2 editor panes, got %d", len(eds))
	}
	leftPane, rightPane := eds[0], eds[1]
	a.setActivePane(leftPane)
	a.draw()

	a.key(altM())
	if !a.copyMode {
		t.Fatal("Copy Mode did not activate")
	}

	// 1. Clicking inside the line-number gutter must NOT start selection or copy.
	a.clipboard.SetInternal("")
	a.message = ""
	a.clickTime = time.Time{}
	gutterX := leftPane.BodyRect.X
	dragMouse(a, gutterX, leftPane.BodyRect.Y, gutterX+2, leftPane.BodyRect.Y)
	if a.clipboard.Text != "" || editorHasNonEmptySelection(leftPane.activeView()) {
		t.Fatalf("gutter drag created selection or copied: clip=%q hasSel=%v", a.clipboard.Text, editorHasNonEmptySelection(leftPane.activeView()))
	}

	// 1b. A plain single-click without dragging inside the code box must NOT auto-copy the whole line.
	cr := a.editorContentRect(leftPane)
	a.clipboard.SetInternal("")
	a.message = ""
	a.clickTime = time.Time{}
	click(a, cr.X+2, cr.Y)
	if a.clipboard.Text != "" || editorHasNonEmptySelection(leftPane.activeView()) {
		t.Fatalf("plain single-click auto-copied or created non-empty selection: clip=%q", a.clipboard.Text)
	}

	// 2. Dragging from inside left content box all the way across the split divider into the right pane
	//    strictly clamps to left pane's content box and auto-copies on release while preserving highlight.
	a.clickTime = time.Time{}
	dragMouse(a, cr.X, cr.Y, rightPane.BodyRect.X+15, cr.Y)
	waitClipboard(t, a, "alpha beta gamma")
	if leftPane.activeView().SelectedText() != "alpha beta gamma" {
		t.Fatalf("selection highlight was not preserved after release: got %q", leftPane.activeView().SelectedText())
	}
	if strings.Contains(a.clipboard.Text, "RIGHT_PANE") {
		t.Fatalf("selection spilled into right pane: %q", a.clipboard.Text)
	}

	// Verify gutter and right pane cells do NOT receive selection background.
	a.draw()
	_, gutterSt, _ := a.screen.Get(leftPane.BodyRect.X, cr.Y)
	if gutterSt.GetBackground() == a.colors.selection {
		t.Fatal("editor gutter cell was highlighted as selected")
	}
	_, rightSt, _ := a.screen.Get(rightPane.BodyRect.X+a.gutter(rightPane.activeView()), rightPane.BodyRect.Y)
	if rightSt.GetBackground() == a.colors.selection {
		t.Fatal("right split pane was highlighted as selected")
	}

	// 3. Pressing Enter and Right-click re-copies without mutating the editor buffer.
	origContent := leftPane.activeView().Doc.Buffer.String()
	a.clipboard.SetInternal("")
	a.message = ""
	a.key(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	waitClipboard(t, a, "alpha beta gamma")
	if leftPane.activeView().Doc.Buffer.String() != origContent {
		t.Fatal("Enter in Copy Mode mutated the editor buffer")
	}

	a.clipboard.SetInternal("")
	a.message = ""
	rightClickMouse(a, cr.X+2, cr.Y)
	waitClipboard(t, a, "alpha beta gamma")

	// 4. Double-click word auto-copies on release and keeps highlight.
	a.clipboard.SetInternal("")
	a.message = ""
	a.clickTime = time.Time{}
	click(a, cr.X+7, cr.Y) // "beta"
	click(a, cr.X+7, cr.Y)
	waitClipboard(t, a, "beta")
	if leftPane.activeView().SelectedText() != "beta" {
		t.Fatalf("double-click highlight = %q, want %q", leftPane.activeView().SelectedText(), "beta")
	}

	// 5. Esc exits Copy Mode cleanly.
	a.key(tcell.NewEventKey(tcell.KeyEsc, "", tcell.ModNone))
	if a.copyMode {
		t.Fatal("Esc did not exit Copy Mode")
	}
}

func TestCopyModeTerminalOverridesAppMouseClampsAndKeepsHighlight(t *testing.T) {
	a, _ := testApp(t)
	a.cfg.FilePath = ""
	a.cfg.Shell = testShell()
	a.showTerminal()
	a.draw()

	rec := attachRecordingBackend(t, a, a.terminalActive)
	a.feedTerminalTab(a.terminalActive, []byte(
		"\x1b[?1049h\x1b[?1000h\x1b[?1002h\x1b[?1003h\x1b[?1006h\x1b[2J\x1b[H"+
			"agent_token_123 中文测试\r\n"+
			"second_term_line\r\n",
	))
	a.draw()

	// Alt+M from terminal focus enters Copy Mode even while child reports mouse.
	a.focus = "terminal"
	a.key(altM())
	if !a.copyMode {
		t.Fatal("Alt+M from terminal focus did not enter Copy Mode")
	}

	// Drag inside terminal and pull mouse far outside into editor area above:
	// must clamp to terminal BodyRect, NOT forward mouse to child app, auto-copy on release, and keep highlight.
	r := a.panelRect
	a.clipboard.SetInternal("")
	a.message = ""
	a.clickTime = time.Time{}
	dragMouse(a, r.X, r.Y, r.X+14, max(0, r.Y-4))
	waitClipboard(t, a, "agent_token_123")
	if !a.terminalActive.selection.Active {
		t.Fatal("terminal selection highlight was cleared on release in Copy Mode")
	}
	if strings.Contains(rec.flushVT(t, a.terminalActive.session), "\x1b[<") {
		t.Fatalf("Copy Mode leaked mouse reports to child app: %q", rec.String())
	}

	// Right-click re-copies while keeping highlight; Ctrl+C & Enter re-copy without sending ^C / CR to shell.
	beforeWrite := rec.String()
	a.clipboard.SetInternal("")
	a.message = ""
	rightClickMouse(a, r.X+2, r.Y)
	waitClipboard(t, a, "agent_token_123")
	if !a.terminalActive.selection.Active {
		t.Fatal("right-click in Copy Mode cleared terminal selection highlight")
	}

	a.clipboard.SetInternal("")
	a.message = ""
	a.key(tcell.NewEventKey(tcell.KeyCtrlC, "", tcell.ModCtrl))
	waitClipboard(t, a, "agent_token_123")
	a.clipboard.SetInternal("")
	a.message = ""
	a.key(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	waitClipboard(t, a, "agent_token_123")
	if rec.String() != beforeWrite {
		t.Fatalf("Ctrl+C or Enter in Copy Mode leaked bytes to child app: %q -> %q", beforeWrite, rec.String())
	}

	// Right-click with no selection must NOT paste into shell during Copy Mode.
	a.clearTerminalSelection(a.terminalActive)
	rightClickMouse(a, r.X+2, r.Y)
	if rec.String() != beforeWrite {
		t.Fatalf("right-click without selection pasted into terminal in Copy Mode: %q", rec.String())
	}

	// Terminal header buttons remain clickable (e.g. Find button).
	clickCommand(t, a, "terminal.find")
	if a.termFind == nil {
		t.Fatal("terminal header Find button was not clickable in Copy Mode")
	}
	// Esc closes Terminal Find first, keeping Copy Mode active; second Esc exits Copy Mode.
	a.key(tcell.NewEventKey(tcell.KeyEsc, "", tcell.ModNone))
	if a.termFind != nil || !a.copyMode {
		t.Fatalf("first Esc should close Find and keep Copy Mode: find=%v copyMode=%v", a.termFind != nil, a.copyMode)
	}
	a.key(tcell.NewEventKey(tcell.KeyEsc, "", tcell.ModNone))
	if a.copyMode {
		t.Fatal("second Esc did not exit Copy Mode")
	}
}

func TestCopyModeTerminalAltScreenBlocksWheelForwardingAndPreservesSelection(t *testing.T) {
	a, _ := testApp(t)
	a.cfg.FilePath = ""
	a.cfg.Shell = testShell()
	a.showTerminal()
	a.draw()

	rec := attachRecordingBackend(t, a, a.terminalActive)
	a.feedTerminalTab(a.terminalActive, []byte(
		"\x1b[?1049h\x1b[?1000h\x1b[?1002h\x1b[?1003h\x1b[?1006h\x1b[?1007h\x1b[2J\x1b[H"+
			"agent_token_123\r\n"+
			"second_term_line\r\n",
	))
	a.draw()

	a.focus = "terminal"
	a.key(altM())
	if !a.copyMode {
		t.Fatal("Alt+M did not enter Copy Mode")
	}

	// Create a selection in AltScreen Copy Mode.
	r := a.panelRect
	a.clipboard.SetInternal("")
	a.message = ""
	a.clickTime = time.Time{}
	dragMouse(a, r.X, r.Y, r.X+14, r.Y)
	waitClipboard(t, a, "agent_token_123")

	// 1. Wheel with SGR mouse reporting active must NOT forward wheel reports or clear selection.
	beforeWheel := rec.flushVT(t, a.terminalActive.session)
	a.mouse(tcell.NewEventMouse(r.X+1, r.Y, tcell.WheelUp, tcell.ModNone))
	a.mouse(tcell.NewEventMouse(r.X+1, r.Y, tcell.WheelDown, tcell.ModNone))
	afterWheel := rec.flushVT(t, a.terminalActive.session)
	if afterWheel != beforeWheel {
		t.Fatalf("AltScreen wheel in Copy Mode forwarded mouse bytes to child: before=%q after=%q", beforeWheel, afterWheel)
	}
	if !a.terminalActive.selection.Active || extractTerminalSelection(a.terminalActive) != "agent_token_123" {
		t.Fatalf("AltScreen wheel in Copy Mode cleared or altered selection: active=%v text=%q", a.terminalActive.selection.Active, extractTerminalSelection(a.terminalActive))
	}

	// 2. Wheel with only AltScroll (?1007h) active must NOT synthesize Up/Down arrow keys or clear selection.
	a.feedTerminalTab(a.terminalActive, []byte("\x1b[?1000l\x1b[?1002l\x1b[?1003l\x1b[?1006l"))
	beforeAltScroll := rec.flushVT(t, a.terminalActive.session)
	a.mouse(tcell.NewEventMouse(r.X+1, r.Y, tcell.WheelUp, tcell.ModNone))
	a.mouse(tcell.NewEventMouse(r.X+1, r.Y, tcell.WheelDown, tcell.ModNone))
	afterAltScroll := rec.flushVT(t, a.terminalActive.session)
	if afterAltScroll != beforeAltScroll {
		t.Fatalf("AltScreen AltScroll in Copy Mode leaked arrow keys to child: before=%q after=%q", beforeAltScroll, afterAltScroll)
	}
	if !a.terminalActive.selection.Active || extractTerminalSelection(a.terminalActive) != "agent_token_123" {
		t.Fatalf("AltScreen AltScroll in Copy Mode cleared selection: active=%v text=%q", a.terminalActive.selection.Active, extractTerminalSelection(a.terminalActive))
	}
}

func TestCopyModeSamePaneTabSwitchClearsPreviousDocAndTerminalSelection(t *testing.T) {
	t.Run("EditorTabsInSamePane", func(t *testing.T) {
		a, _ := testApp(t)
		a.cfg.FilePath = ""
		doc1Path := filepath.Join(a.root, "first.txt")
		doc2Path := filepath.Join(a.root, "second.txt")
		if err := os.WriteFile(doc1Path, []byte("KEEP_THIS\n"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(doc2Path, []byte("OTHER_TEXT\n"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := a.open(doc1Path); err != nil {
			t.Fatal(err)
		}
		doc1 := a.view().Doc
		if err := a.open(doc2Path); err != nil {
			t.Fatal(err)
		}
		doc2 := a.view().Doc
		p := a.activeEditorPane()
		a.activateDocInPane(p, doc1)
		a.draw()

		a.key(altM())
		cr := a.editorContentRect(p)

		// Select "KEEP" in first tab.
		a.clipboard.SetInternal("")
		a.message = ""
		a.clickTime = time.Time{}
		dragMouse(a, cr.X, cr.Y, cr.X+4, cr.Y)
		waitClipboard(t, a, "KEEP")

		// Switch to second tab in the SAME pane and select there.
		a.activateDocInPane(p, doc2)
		a.draw()
		a.clipboard.SetInternal("")
		a.message = ""
		a.clickTime = time.Time{}
		dragMouse(a, cr.X, cr.Y, cr.X+5, cr.Y)
		waitClipboard(t, a, "OTHER")

		// First tab's copy selection must already have been cleared when ownership moved to doc2.
		if editorHasNonEmptySelection(p.ViewCache[doc1]) {
			t.Fatalf("first tab retained stale selection after copying in second tab: %q", p.ViewCache[doc1].SelectedText())
		}

		// Exit Copy Mode, return to first tab, and type "X": must insert without replacing "KEEP".
		a.key(tcell.NewEventKey(tcell.KeyEsc, "", tcell.ModNone))
		if a.copyMode {
			t.Fatal("Esc did not exit Copy Mode")
		}
		a.activateDocInPane(p, doc1)
		a.key(tcell.NewEventKey(tcell.KeyRune, "X", tcell.ModNone))
		if got := doc1.Buffer.String(); got != "KEEPX_THIS\n" {
			t.Fatalf("typing X in first tab = %q, want %q", got, "KEEPX_THIS\n")
		}
	})

	t.Run("TerminalTabsInSamePane", func(t *testing.T) {
		a, _ := testApp(t)
		a.cfg.FilePath = ""
		a.cfg.Shell = testShell()
		a.showTerminal()
		tab1 := a.terminalActive
		_ = attachRecordingBackend(t, a, tab1)
		a.feedTerminalTab(tab1, []byte("first_tab_token\r\n"))
		a.newTerminal()
		tab2 := a.terminalActive
		_ = attachRecordingBackend(t, a, tab2)
		a.feedTerminalTab(tab2, []byte("second_tab_token\r\n"))

		termPane := a.paneForTerminalTab(tab1)
		a.selectTerminalInPane(termPane, tab1)
		a.draw()

		a.key(altM())
		r := termPane.BodyRect
		a.clipboard.SetInternal("")
		a.message = ""
		a.clickTime = time.Time{}
		click(a, r.X+2, r.Y)
		click(a, r.X+2, r.Y)
		waitClipboard(t, a, "first_tab_token")

		a.selectTerminalInPane(termPane, tab2)
		a.draw()
		a.clipboard.SetInternal("")
		a.message = ""
		a.clickTime = time.Time{}
		click(a, r.X+2, r.Y)
		click(a, r.X+2, r.Y)
		waitClipboard(t, a, "second_tab_token")

		if tab1.selection.Active {
			t.Fatal("first terminal tab retained stale Copy Mode selection after selecting in second tab")
		}
	})
}

func TestCopyModeConsumesEnterWithoutSelectionInTerminalAndEditor(t *testing.T) {
	a, _ := testApp(t)
	a.cfg.FilePath = ""
	a.cfg.Shell = testShell()
	a.showTerminal()
	a.draw()

	rec := attachRecordingBackend(t, a, a.terminalActive)
	a.focus = "terminal"
	a.key(altM())
	if !a.copyMode {
		t.Fatal("Alt+M did not enter Copy Mode")
	}

	// Pressing Enter in terminal with NO active selection must NOT send CR (\r) to child backend.
	before := rec.flushVT(t, a.terminalActive.session)
	a.key(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	after := rec.flushVT(t, a.terminalActive.session)
	if after != before {
		t.Fatalf("Enter without selection in Copy Mode sent bytes to terminal: before=%q after=%q", before, after)
	}

	// Pressing Enter in editor with NO active selection must NOT insert a newline.
	a.focus = "editor"
	ed := a.activeEditorPane()
	doc := ed.activeView().Doc
	doc.Buffer.Apply([]text.Edit{{Start: 0, End: doc.Buffer.Len(), Text: "unchanged line"}}, nil, nil)
	ed.activeView().Set(0, false)
	orig := doc.Buffer.String()
	a.key(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	if doc.Buffer.String() != orig {
		t.Fatalf("Enter without selection in Copy Mode mutated editor: got %q, want %q", doc.Buffer.String(), orig)
	}
}

func TestCopyModeDiffSkipsPlaceholderHighlightButKeepsRealBlankLineHighlight(t *testing.T) {
	a, _ := testApp(t)
	a.cfg.FilePath = ""
	pair := gitservice.Comparison{
		Path:     "blank.go",
		OldLabel: "HEAD",
		NewLabel: "Working",
		Old:      "first_line\n\nlast_line\n",
		New:      "first_line\n\nadded_one\nadded_two\nlast_line\n",
		Patch:    "@@ -1,3 +1,5 @@\n first_line\n \n+added_one\n+added_two\n last_line\n",
	}
	a.comparison = newGitComparison(pair)
	a.focus = "diff"
	a.draw()

	// Locate real blank row (OldNumber == 2) and synthetic placeholder row (OldNumber == 0).
	realBlankRow, placeholderRow := -1, -1
	for i, r := range a.comparison.Rows {
		if r.OldNumber == 2 && r.Old == "" {
			realBlankRow = i
		}
		if r.OldNumber == 0 && r.Added {
			placeholderRow = i
		}
	}
	if realBlankRow < 0 || placeholderRow < 0 {
		t.Fatalf("expected both real blank row and placeholder row, got rows=%+v", a.comparison.Rows)
	}

	a.key(altM())
	oldCR := a.diffContentRect(a.comparison, 0)
	a.clipboard.SetInternal("")
	a.message = ""
	a.clickTime = time.Time{}
	dragMouse(a, oldCR.X, oldCR.Y, oldCR.X+10, oldCR.Y+len(a.comparison.Rows)-1)
	waitClipboard(t, a, "first_line\n\nlast_line")

	a.draw()
	// Real blank line on Old side MUST be highlighted with selection background.
	_, realBlankSt, _ := a.screen.Get(oldCR.X, oldCR.Y+realBlankRow-a.comparison.Top)
	if realBlankSt.GetBackground() != a.colors.selection {
		t.Fatalf("real blank line row %d was not highlighted: bg=%v want=%v", realBlankRow, realBlankSt.GetBackground(), a.colors.selection)
	}
	// Synthetic alignment placeholder row on Old side MUST NOT be highlighted with selection background.
	_, placeholderSt, _ := a.screen.Get(oldCR.X, oldCR.Y+placeholderRow-a.comparison.Top)
	if placeholderSt.GetBackground() == a.colors.selection {
		t.Fatalf("synthetic placeholder row %d should not be highlighted with selection background", placeholderRow)
	}
}

func TestCopyModeTerminalAltScreenRedrawInvalidatesSelection(t *testing.T) {
	a, _ := testApp(t)
	a.cfg.FilePath = ""
	a.cfg.Shell = testShell()
	a.showTerminal()
	a.draw()

	tab := a.terminalActive
	_ = attachRecordingBackend(t, a, tab)
	a.feedTerminalTab(tab, []byte("\x1b[?1049h\x1b[2J\x1b[Hold_token\r\nother_line\r\n"))
	a.draw()

	a.focus = "terminal"
	a.key(altM())
	r := a.panelRect

	// Select old_token on row 0.
	a.clipboard.SetInternal("")
	a.message = ""
	a.clickTime = time.Time{}
	dragMouse(a, r.X, r.Y, r.X+8, r.Y)
	waitClipboard(t, a, "old_token")
	if !tab.selection.Active {
		t.Fatal("expected terminal selection to stay active")
	}

	// 1. Redrawing an unrelated line (row 2) must keep the selection on row 1 intact.
	a.feedTerminalTab(tab, []byte("\x1b[2;1Hupdated_other"))
	if !tab.selection.Active || extractTerminalSelection(tab) != "old_token" {
		t.Fatalf("unrelated line redraw cleared valid selection: active=%v text=%q", tab.selection.Active, extractTerminalSelection(tab))
	}

	// 2. Overwriting old_token in place via feedTerminalTab must invalidate the selection.
	a.feedTerminalTab(tab, []byte("\x1b[1;1Hnew_token"))
	if tab.selection.Active {
		t.Fatal("in-place AltScreen redraw did not invalidate overwritten selection")
	}
	a.draw()
	_, st, _ := a.screen.Get(r.X, r.Y)
	if st.GetBackground() == a.colors.selection {
		t.Fatal("stale highlight remained after AltScreen in-place redraw")
	}
	a.clipboard.SetInternal("")
	a.message = ""
	rightClickMouse(a, r.X+2, r.Y)
	a.key(tcell.NewEventKey(tcell.KeyCtrlC, "", tcell.ModCtrl))
	if a.clipboard.Text != "" {
		t.Fatalf("re-copy after AltScreen redraw copied new text %q", a.clipboard.Text)
	}

	// 3. Re-select new_token and overwrite directly via session.Feed (defense-in-depth snapshot check).
	a.clickTime = time.Time{}
	dragMouse(a, r.X, r.Y, r.X+8, r.Y)
	waitClipboard(t, a, "new_token")
	tab.session.Feed([]byte("\x1b[1;1Hfin_token"))
	a.clipboard.SetInternal("")
	a.message = ""
	rightClickMouse(a, r.X+2, r.Y)
	if tab.selection.Active || a.clipboard.Text != "" {
		t.Fatalf("direct session.Feed overwrite was not invalidated: active=%v clip=%q", tab.selection.Active, a.clipboard.Text)
	}
}

func TestCopyModeCtrlCDoesNotCopyFromHiddenTerminalTab(t *testing.T) {
	a, _ := testApp(t)
	a.cfg.FilePath = ""
	a.cfg.Shell = testShell()
	a.showTerminal()
	tabA := a.terminalActive
	_ = attachRecordingBackend(t, a, tabA)
	a.feedTerminalTab(tabA, []byte("hidden_tab_a_token\r\n"))
	a.draw()

	a.focus = "terminal"
	a.key(altM())
	r := a.panelRect

	// Select text in Terminal A.
	a.clipboard.SetInternal("")
	a.message = ""
	a.clickTime = time.Time{}
	click(a, r.X+2, r.Y)
	click(a, r.X+2, r.Y)
	waitClipboard(t, a, "hidden_tab_a_token")

	// Open a new Terminal B in the same pane (hiding Terminal A) without selecting anything in B.
	a.newTerminal()
	a.draw()
	if a.terminalActive == tabA {
		t.Fatal("newTerminal did not switch active tab to Terminal B")
	}

	// Pressing Ctrl+C or Enter in Terminal B must NOT fall back to copying hidden Terminal A.
	a.clipboard.SetInternal("")
	a.message = ""
	a.key(tcell.NewEventKey(tcell.KeyCtrlC, "", tcell.ModCtrl))
	a.key(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	if a.clipboard.Text != "" {
		t.Fatalf("Ctrl+C/Enter in Terminal B copied from hidden Terminal A: %q", a.clipboard.Text)
	}
}

func TestCopyModeEditorMultiCursorIgnoresEmptyCursors(t *testing.T) {
	a, _ := testApp(t)
	a.cfg.FilePath = ""
	doc := a.view().Doc
	doc.Buffer.Apply([]text.Edit{{Start: 0, End: doc.Buffer.Len(), Text: "KEEP_THIS\nunselected_line\n"}}, nil, nil)
	a.draw()

	p := a.activeEditorPane()
	cr := a.editorContentRect(p)
	a.key(altM())

	// Select "KEEP" on line 1.
	a.clipboard.SetInternal("")
	a.message = ""
	a.clickTime = time.Time{}
	dragMouse(a, cr.X, cr.Y, cr.X+4, cr.Y)
	waitClipboard(t, a, "KEEP")

	// Add an empty cursor on line 2 via Ctrl+Alt+Down (edit.addCursorBelow).
	a.key(tcell.NewEventKey(tcell.KeyDown, "", tcell.ModCtrl|tcell.ModAlt))
	v := p.activeView()
	if len(v.Selections) != 2 || !v.Selections[1].Empty() {
		t.Fatalf("expected second empty cursor on line 2, got selections=%+v", v.Selections)
	}

	// Ctrl+C, Enter, and right-click in Copy Mode must copy ONLY "KEEP", never expanding the empty cursor to unselected_line.
	a.clipboard.SetInternal("")
	a.message = ""
	a.key(tcell.NewEventKey(tcell.KeyCtrlC, "", tcell.ModCtrl))
	waitClipboard(t, a, "KEEP")

	a.clipboard.SetInternal("")
	a.message = ""
	a.key(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	waitClipboard(t, a, "KEEP")

	a.clipboard.SetInternal("")
	a.message = ""
	rightClickMouse(a, cr.X+1, cr.Y)
	waitClipboard(t, a, "KEEP")

	// Outside Copy Mode, normal Ctrl+C on a single empty cursor still copies the full line.
	a.key(tcell.NewEventKey(tcell.KeyEsc, "", tcell.ModNone))
	v.Set(doc.Buffer.LineStart(1), false)
	a.clipboard.SetInternal("")
	a.message = ""
	a.key(tcell.NewEventKey(tcell.KeyCtrlC, "", tcell.ModCtrl))
	waitClipboard(t, a, "unselected_line\n")
}

func TestCopyModeTerminalRedrawDuringDragCancelsDrag(t *testing.T) {
	a, _ := testApp(t)
	a.cfg.FilePath = ""
	a.cfg.Shell = testShell()
	a.showTerminal()
	a.draw()

	tab := a.terminalActive
	_ = attachRecordingBackend(t, a, tab)
	a.feedTerminalTab(tab, []byte("\x1b[?1049h\x1b[2J\x1b[HFIRST_ROW_NEVER_COPY\r\nsecond_row_abcdef\r\n"))
	a.draw()

	a.focus = "terminal"
	a.key(altM())
	r := a.panelRect

	// Start dragging on row 2 (r.Y+1).
	a.clipboard.SetInternal("")
	a.message = ""
	a.clickTime = time.Time{}
	a.mouse(tcell.NewEventMouse(r.X+2, r.Y+1, tcell.Button1, tcell.ModNone))
	a.mouse(tcell.NewEventMouse(r.X+6, r.Y+1, tcell.Button1, tcell.ModNone))
	if a.drag != "termSelect" || !tab.selection.Active {
		t.Fatalf("expected active termSelect drag before overwrite: drag=%q active=%v", a.drag, tab.selection.Active)
	}

	// Child overwrites one character inside the active drag on row 2.
	a.feedTerminalTab(tab, []byte("\x1b[2;4HX"))
	if tab.selection.Active || a.drag == "termSelect" {
		t.Fatalf("in-place overwrite during drag did not clear selection and cancel drag: active=%v drag=%q", tab.selection.Active, a.drag)
	}

	// Continuing to move the mouse while still held and releasing must NOT re-anchor at (0,0) or copy row 1.
	a.mouse(tcell.NewEventMouse(r.X+9, r.Y+1, tcell.Button1, tcell.ModNone))
	a.mouse(tcell.NewEventMouse(r.X+9, r.Y+1, tcell.ButtonNone, tcell.ModNone))
	if tab.selection.Active || a.clipboard.Text != "" {
		t.Fatalf("continued drag after cancel recreated selection or copied: active=%v clip=%q", tab.selection.Active, a.clipboard.Text)
	}

	// A fresh next drag works normally again.
	a.clickTime = time.Time{}
	dragMouse(a, r.X, r.Y+1, r.X+5, r.Y+1)
	waitClipboard(t, a, "secXnd")
}

func setup10kScrollbackSelectedTab(tb testing.TB) (*App, *terminalTab) {
	tb.Helper()
	a, _ := testApp(tb)
	a.cfg.FilePath = ""
	a.cfg.Shell = testShell()
	a.showTerminal()
	a.draw()

	tab := a.terminalActive
	_ = attachRecordingBackend(tb, a, tab)
	var sb strings.Builder
	sb.Grow(10050 * 48)
	for i := 0; i < 10050; i++ {
		fmt.Fprintf(&sb, "scrollback_line_%05d_payload_content_value\r\n", i)
	}
	a.feedTerminalTab(tab, []byte(sb.String()))
	sbLen := terminalScrollbackLen(tab.session)
	if sbLen < 9000 {
		tb.Fatalf("expected large scrollback, got %d", sbLen)
	}
	// Select the entire scrollback history (strictly above live screen).
	tab.selection = termSelection{
		Active: true,
		Anchor: termPos{Row: 0, Col: 0},
		Head:   termPos{Row: sbLen - 1, Col: max(0, tab.session.Width-1)},
		Mode:   2,
	}
	a.copyMode = true
	a.copyOwner = copyOwner{Kind: copyBoxTerminal, PaneID: a.activePanelPane().ID, TermTab: tab}
	a.recordTerminalSelectionValidation(tab)
	return a, tab
}

func TestFeedTerminalTab10kScrollbackSelectionZeroAllocAndFastValidate(t *testing.T) {
	a, tab := setup10kScrollbackSelectedTab(t)
	// Rewrite a single cell on the unselected live screen without wrapping into scrollback.
	payload := []byte("\x1b[1;1Hx")
	a.feedTerminalTab(tab, payload)

	allocs := testing.AllocsPerRun(200, func() {
		a.feedTerminalTab(tab, payload)
		if !a.validateCopyTerminalSelection(tab) {
			t.Fatal("valid 10k scrollback selection was invalidated by unselected live output")
		}
	})
	if !tab.selection.Active {
		t.Fatal("10k scrollback selection cleared unexpectedly during live screen updates")
	}
	if allocs > 0 {
		t.Fatalf("feedTerminalTab + validateCopyTerminalSelection with 10k scrollback selection allocated %.1f allocs/op, want 0", allocs)
	}

	// Direct s.Feed() bypassing feedTerminalTab that evicts scrollback at full capacity
	// must still invalidate the selection in O(1) without scanning scrollback.
	tab.session.Feed([]byte("\x1b[999;1H\r\n\r\n"))
	if a.validateCopyTerminalSelection(tab) || tab.selection.Active {
		t.Fatal("direct s.Feed() scrollback eviction at capacity was not invalidated")
	}
}

func BenchmarkFeedTerminalTab10kScrollbackSelection(b *testing.B) {
	a, tab := setup10kScrollbackSelectedTab(b)
	// Keep cursor anchored on the unselected live screen so all b.N iterations run
	// with the full 10k-line scrollback selection actively retained.
	payload := []byte("\x1b[1;1Hx")
	a.feedTerminalTab(tab, payload)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		a.feedTerminalTab(tab, payload)
		_ = a.validateCopyTerminalSelection(tab)
	}
	b.StopTimer()
	if !tab.selection.Active {
		b.Fatal("10k scrollback selection was unexpectedly cleared during benchmark")
	}
}

func TestCopyModeScrollbackCapacityReloadInvalidatesOrShiftsSelection(t *testing.T) {
	a, _ := testApp(t)
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(cfgPath, []byte(`{"terminalScrollback":1000}`), 0o600); err != nil {
		t.Fatalf("write initial config: %v", err)
	}
	a.cfg.FilePath = cfgPath
	a.cfg.Shell = testShell()
	a.reloadConfigFromDisk(true, false)
	a.showTerminal()
	a.draw()

	tab := a.terminalActive
	_ = attachRecordingBackend(t, a, tab)
	var sb strings.Builder
	for i := 0; i < 700; i++ {
		fmt.Fprintf(&sb, "record_%03d\r\n", i)
	}
	a.feedTerminalTab(tab, []byte(sb.String()))
	sbBefore := terminalScrollbackLen(tab.session)
	if sbBefore <= 500 {
		t.Fatalf("expected scrollback > 500 before reload, got %d", sbBefore)
	}

	// 1. Select the oldest row (record_000) in Copy Mode, then shrink terminalScrollback to 500.
	a.scrollTerminalToTop()
	a.draw()
	a.key(altM())
	cr := a.terminalContentRect(a.activePanelPane())

	a.clipboard.SetInternal("")
	a.message = ""
	a.clickTime = time.Time{}
	// Triple-click oldest line record_000 and release.
	for range 3 {
		a.mouse(tcell.NewEventMouse(cr.X+1, cr.Y, tcell.Button1, tcell.ModNone))
		a.mouse(tcell.NewEventMouse(cr.X+1, cr.Y, tcell.ButtonNone, tcell.ModNone))
	}
	waitClipboard(t, a, "record_000")

	// Hot-reload scrollback capacity down to 500 (evicting record_000..).
	a.clipboard.SetInternal("")
	a.message = ""
	if err := os.WriteFile(cfgPath, []byte(`{"terminalScrollback":500}`), 0o600); err != nil {
		t.Fatalf("write shrunk config: %v", err)
	}
	if !a.reloadConfigFromDisk(true, false) {
		t.Fatal("expected reloadConfigFromDisk to apply terminalScrollback=500")
	}
	if got := terminalScrollbackLen(tab.session); got != 500 {
		t.Fatalf("scrollback len after reload = %d, want 500", got)
	}
	if tab.selection.Active || a.copyOwner.Kind != copyBoxNone {
		t.Fatalf("evicted selection was not cleared on scrollback shrink: active=%v owner=%+v", tab.selection.Active, a.copyOwner)
	}
	// Ctrl+C must not copy the shifted replacement line (e.g. record_139).
	a.key(tcell.NewEventKey(tcell.KeyCtrlC, "", tcell.ModCtrl))
	a.draw()
	waitUpdates(t, a, func() bool { return len(a.clipboardJobs) == 0 })
	if a.clipboard.Text != "" {
		t.Fatalf("Ctrl+C after scrollback eviction copied %q, want empty", a.clipboard.Text)
	}

	// 2. Surviving selection shifts cleanly and still copies the exact original line.
	if err := os.WriteFile(cfgPath, []byte(`{"terminalScrollback":1000}`), 0o600); err != nil {
		t.Fatalf("write expanded config: %v", err)
	}
	a.reloadConfigFromDisk(true, false)
	sb.Reset()
	for i := 700; i < 900; i++ {
		fmt.Fprintf(&sb, "record_%03d\r\n", i)
	}
	a.feedTerminalTab(tab, []byte(sb.String()))
	sbLen := terminalScrollbackLen(tab.session)
	if sbLen <= 600 {
		t.Fatalf("expected scrollback > 600, got %d", sbLen)
	}
	survivingRow := sbLen - 200
	wantLine := string(extractTerminalLineText(tab.session, survivingRow, nil))
	a.termOffset = sbLen - survivingRow
	tab.offset = a.termOffset
	a.draw()

	a.clipboard.SetInternal("")
	a.message = ""
	a.clickTime = time.Time{}
	for range 3 {
		a.mouse(tcell.NewEventMouse(cr.X+1, cr.Y, tcell.Button1, tcell.ModNone))
		a.mouse(tcell.NewEventMouse(cr.X+1, cr.Y, tcell.ButtonNone, tcell.ModNone))
	}
	waitClipboard(t, a, wantLine)

	a.clipboard.SetInternal("")
	a.message = ""
	if err := os.WriteFile(cfgPath, []byte(`{"terminalScrollback":500}`), 0o600); err != nil {
		t.Fatalf("write shrunk config 2: %v", err)
	}
	a.reloadConfigFromDisk(true, false)
	if !tab.selection.Active {
		t.Fatal("surviving selection was unexpectedly cleared on scrollback shrink")
	}
	a.key(tcell.NewEventKey(tcell.KeyCtrlC, "", tcell.ModCtrl))
	waitClipboard(t, a, wantLine)

	// 3. Active drag on an evicted row is cancelled when scrollback shrinks.
	if err := os.WriteFile(cfgPath, []byte(`{"terminalScrollback":1000}`), 0o600); err != nil {
		t.Fatalf("write expanded config 2: %v", err)
	}
	a.reloadConfigFromDisk(true, false)
	sb.Reset()
	for i := 900; i < 1100; i++ {
		fmt.Fprintf(&sb, "record_%03d\r\n", i)
	}
	a.feedTerminalTab(tab, []byte(sb.String()))
	a.scrollTerminalToTop()
	a.draw()
	a.clickTime = time.Time{}
	a.mouse(tcell.NewEventMouse(cr.X, cr.Y, tcell.Button1, tcell.ModNone))
	a.mouse(tcell.NewEventMouse(cr.X+5, cr.Y, tcell.Button1, tcell.ModNone))
	if a.drag != "termSelect" || !tab.selection.Active {
		t.Fatalf("expected active termSelect drag before shrink: drag=%q active=%v", a.drag, tab.selection.Active)
	}
	if err := os.WriteFile(cfgPath, []byte(`{"terminalScrollback":500}`), 0o600); err != nil {
		t.Fatalf("write shrunk config 3: %v", err)
	}
	a.reloadConfigFromDisk(true, false)
	if tab.selection.Active || a.drag == "termSelect" {
		t.Fatalf("scrollback shrink did not cancel drag on evicted row: active=%v drag=%q", tab.selection.Active, a.drag)
	}

	// 4. Direct VT.SetScrollbackSize bypassing config reload still invalidates via validateCopyTerminalSelection.
	a.scrollTerminalToTop()
	a.draw()
	a.clickTime = time.Time{}
	for range 3 {
		a.mouse(tcell.NewEventMouse(cr.X+1, cr.Y, tcell.Button1, tcell.ModNone))
		a.mouse(tcell.NewEventMouse(cr.X+1, cr.Y, tcell.ButtonNone, tcell.ModNone))
	}
	if !tab.selection.Active {
		t.Fatal("expected active selection before direct VT.SetScrollbackSize")
	}
	tab.session.VT.SetScrollbackSize(100)
	if a.validateCopyTerminalSelection(tab) || tab.selection.Active {
		t.Fatal("direct VT.SetScrollbackSize shrink was not detected by validateCopyTerminalSelection")
	}
}

func TestCopyModeAndTerminalSelectModeMutualExclusionAndAltScreenWheel(t *testing.T) {
	a, _ := testApp(t)
	a.cfg.FilePath = ""
	a.cfg.Shell = testShell()
	a.showTerminal()
	a.draw()

	tab := a.terminalActive
	rec := attachRecordingBackend(t, a, tab)
	a.feedTerminalTab(tab, []byte("\x1b[?1049h\x1b[?1000h\x1b[?1002h\x1b[?1006h\x1b[2J\x1b[Hselect_and_copy\r\n"))
	a.draw()
	cr := a.terminalContentRect(a.activePanelPane())

	// Order 1: Enable terminal Select Mode first, then press Alt+M to enter Copy Mode.
	clickCommand(t, a, "terminal.selectMode")
	if !tab.selectMode || a.copyMode {
		t.Fatalf("expected only Select Mode active: selectMode=%v copyMode=%v", tab.selectMode, a.copyMode)
	}
	a.key(altM())
	if !a.copyMode || tab.selectMode {
		t.Fatalf("Alt+M must disable terminal Select Mode and enable Copy Mode: copyMode=%v selectMode=%v", a.copyMode, tab.selectMode)
	}

	// Double-click word in Copy Mode and scroll wheel in AltScreen: must preserve selection
	// and never leak wheel reports to child.
	a.clipboard.SetInternal("")
	a.message = ""
	a.clickTime = time.Time{}
	for range 2 {
		a.mouse(tcell.NewEventMouse(cr.X+2, cr.Y, tcell.Button1, tcell.ModNone))
		a.mouse(tcell.NewEventMouse(cr.X+2, cr.Y, tcell.ButtonNone, tcell.ModNone))
	}
	waitClipboard(t, a, "select_and_copy")
	a.mouse(tcell.NewEventMouse(cr.X+1, cr.Y, tcell.WheelUp, tcell.ModNone))
	if !tab.selection.Active {
		t.Fatal("AltScreen wheel in Copy Mode cleared selection after Select->Copy switch")
	}
	if got := rec.flushVT(t, a.term); got != "" {
		t.Fatalf("AltScreen wheel leaked to child after Select->Copy switch: %q", got)
	}

	// Order 2: While in Copy Mode, click terminal Select button: must exit Copy Mode
	// cleanly and enable Select Mode only.
	a.draw()
	clickCommand(t, a, "terminal.selectMode")
	if a.copyMode || !tab.selectMode {
		t.Fatalf("clicking Select in Copy Mode must exit Copy Mode and enable Select Mode: copyMode=%v selectMode=%v", a.copyMode, tab.selectMode)
	}
	// In pure Select Mode (Copy Mode off), AltScreen wheel continues forwarding to child.
	a.mouse(tcell.NewEventMouse(cr.X+1, cr.Y, tcell.WheelUp, tcell.ModNone))
	if got := rec.flushVT(t, a.term); got != "\x1b[<64;2;1M" {
		t.Fatalf("AltScreen wheel in pure Select Mode = %q, want %q", got, "\x1b[<64;2;1M")
	}

	// Order 3 (defense in depth): even if both flags were somehow active, Copy Mode
	// still blocks AltScreen wheel forwarding to the child (no additional bytes beyond Order 2).
	a.key(altM())
	if !a.copyMode {
		t.Fatal("expected Copy Mode active before Order 3 check")
	}
	tab.selectMode = true
	a.mouse(tcell.NewEventMouse(cr.X+1, cr.Y, tcell.WheelUp, tcell.ModNone))
	if got := rec.flushVT(t, a.term); got != "\x1b[<64;2;1M" {
		t.Fatalf("Copy Mode failed to block AltScreen wheel when selectMode flag also set: got %q, want unchanged %q", got, "\x1b[<64;2;1M")
	}
}

func TestCopyModePendingTerminalDragAnchorTrackedOnOutputEviction(t *testing.T) {
	a, _ := testApp(t)
	a.cfg.FilePath = ""
	a.cfg.Shell = testShell()
	a.showTerminal()
	a.draw()

	tab := a.terminalActive
	_ = attachRecordingBackend(t, a, tab)
	a.setTerminalTabScrollbackSize(tab, 20)

	var sb strings.Builder
	for i := 0; i < 60; i++ {
		fmt.Fprintf(&sb, "line_%03d\r\n", i)
	}
	a.feedTerminalTab(tab, []byte(sb.String()))
	sbLen := terminalScrollbackLen(tab.session)
	if sbLen != 20 {
		t.Fatalf("expected full scrollback of 20 lines, got %d", sbLen)
	}

	a.key(altM())
	a.draw()
	cr := a.terminalContentRect(a.activePanelPane())

	// 1. Press on top live-screen row without moving yet, then let output scroll it into
	// full scrollback (evicting oldest row). Anchor must migrate with the original row.
	wantTop := string(extractTerminalLineText(tab.session, sbLen, nil))
	wantNext := string(extractTerminalLineText(tab.session, sbLen+1, nil))
	if wantTop == "" || wantNext == "" || wantTop == wantNext {
		t.Fatalf("unexpected live top rows: top=%q next=%q", wantTop, wantNext)
	}

	a.clipboard.SetInternal("")
	a.message = ""
	a.clickTime = time.Time{}
	a.mouse(tcell.NewEventMouse(cr.X, cr.Y, tcell.Button1, tcell.ModNone))
	if a.drag != "termSelect" || tab.selection.Active || tab.selection.Anchor.Row != sbLen {
		t.Fatalf("expected pending drag anchor at row %d: drag=%q active=%v anchor=%+v", sbLen, a.drag, tab.selection.Active, tab.selection.Anchor)
	}

	a.feedTerminalTab(tab, []byte("line_999\r\n"))
	if a.drag != "termSelect" || tab.selection.Anchor.Row != sbLen-1 {
		t.Fatalf("pending drag anchor did not migrate on eviction: drag=%q anchor=%+v wantRow=%d", a.drag, tab.selection.Anchor, sbLen-1)
	}

	// Drag horizontally from the original screen row and release: selection must start
	// from the migrated original line (wantTop), not silently become only wantNext.
	a.mouse(tcell.NewEventMouse(cr.X+len(wantNext)-1, cr.Y, tcell.Button1, tcell.ModNone))
	a.mouse(tcell.NewEventMouse(cr.X+len(wantNext)-1, cr.Y, tcell.ButtonNone, tcell.ModNone))
	waitClipboard(t, a, wantTop+"\n"+wantNext)

	// 2. Press on oldest scrollback row (row 0) without moving yet; output eviction drops
	// row 0 and must cancel the pending drag so subsequent drag/release copies nothing.
	a.scrollTerminalToTop()
	a.draw()
	a.clipboard.SetInternal("")
	a.message = ""
	a.clickTime = time.Time{}
	a.mouse(tcell.NewEventMouse(cr.X, cr.Y, tcell.Button1, tcell.ModNone))
	if a.drag != "termSelect" || tab.selection.Active || tab.selection.Anchor.Row != 0 {
		t.Fatalf("expected pending drag anchor at row 0: drag=%q active=%v anchor=%+v", a.drag, tab.selection.Active, tab.selection.Anchor)
	}
	a.feedTerminalTab(tab, []byte("evict_oldest\r\n"))
	if a.drag == "termSelect" || tab.selection.Active {
		t.Fatalf("evicting pending drag anchor row did not cancel drag: drag=%q active=%v", a.drag, tab.selection.Active)
	}
	a.mouse(tcell.NewEventMouse(cr.X+6, cr.Y, tcell.Button1, tcell.ModNone))
	a.mouse(tcell.NewEventMouse(cr.X+6, cr.Y, tcell.ButtonNone, tcell.ModNone))
	waitUpdates(t, a, func() bool { return len(a.clipboardJobs) == 0 })
	if tab.selection.Active || a.clipboard.Text != "" {
		t.Fatalf("continued drag after evicted pending anchor selected/copied: active=%v clip=%q", tab.selection.Active, a.clipboard.Text)
	}

	// 3. Pending drag anchor overwritten in place in AltScreen must also cancel drag.
	a.feedTerminalTab(tab, []byte("\x1b[?1049h\x1b[2J\x1b[Hold_token\r\n"))
	a.draw()
	a.clipboard.SetInternal("")
	a.message = ""
	a.clickTime = time.Time{}
	a.mouse(tcell.NewEventMouse(cr.X, cr.Y, tcell.Button1, tcell.ModNone))
	if a.drag != "termSelect" || tab.selection.Active {
		t.Fatalf("expected pending AltScreen drag: drag=%q active=%v", a.drag, tab.selection.Active)
	}
	a.feedTerminalTab(tab, []byte("\x1b[1;1Hnew_value"))
	if a.drag == "termSelect" || tab.selection.Active {
		t.Fatalf("in-place overwrite of pending drag anchor did not cancel drag: drag=%q active=%v", a.drag, tab.selection.Active)
	}
	a.mouse(tcell.NewEventMouse(cr.X+8, cr.Y, tcell.Button1, tcell.ModNone))
	a.mouse(tcell.NewEventMouse(cr.X+8, cr.Y, tcell.ButtonNone, tcell.ModNone))
	waitUpdates(t, a, func() bool { return len(a.clipboardJobs) == 0 })
	if tab.selection.Active || a.clipboard.Text != "" {
		t.Fatalf("continued drag after AltScreen pending anchor overwrite selected/copied: active=%v clip=%q", tab.selection.Active, a.clipboard.Text)
	}
}

func TestCopyModeEditorEdgeScrollUsesNewViewportRows(t *testing.T) {
	t.Run("PlainText", func(t *testing.T) {
		a, _ := testApp(t)
		a.cfg.FilePath = ""
		a.cfg.WordWrap = "off"
		var sb strings.Builder
		for i := 0; i < 60; i++ {
			fmt.Fprintf(&sb, "row_%02d\n", i)
		}
		a.view().Doc.Buffer = text.New(sb.String())
		a.view().Set(0, false)
		a.draw()
		a.key(altM())

		p := a.activeEditorPane()
		cr := a.editorContentRect(p)
		if len(p.EditorRows) < 3 {
			t.Fatalf("expected at least 3 visible editor rows, got %d", len(p.EditorRows))
		}
		lastVisible := p.EditorRows[len(p.EditorRows)-1].LogicalRow
		startRow := lastVisible - 1

		// Start drag near bottom, move past bottom edge to scroll by 1 row, and release in place.
		a.clipboard.SetInternal("")
		a.message = ""
		a.clickTime = time.Time{}
		a.mouse(tcell.NewEventMouse(cr.X, cr.Y+cr.H-2, tcell.Button1, tcell.ModNone))
		a.mouse(tcell.NewEventMouse(cr.X+10, cr.Y+cr.H, tcell.Button1, tcell.ModNone))
		a.mouse(tcell.NewEventMouse(cr.X+10, cr.Y+cr.H, tcell.ButtonNone, tcell.ModNone))

		want := fmt.Sprintf("row_%02d\nrow_%02d\nrow_%02d", startRow, lastVisible, lastVisible+1)
		waitClipboard(t, a, want)

		// Also verify upward edge-scroll past top border uses newly revealed top row.
		v := p.activeView()
		v.Top, v.TopSubRow = 5, 0
		a.draw()
		a.clipboard.SetInternal("")
		a.message = ""
		a.clickTime = time.Time{}
		a.mouse(tcell.NewEventMouse(cr.X+6, cr.Y, tcell.Button1, tcell.ModNone))
		a.mouse(tcell.NewEventMouse(cr.X, cr.Y-1, tcell.Button1, tcell.ModNone))
		a.mouse(tcell.NewEventMouse(cr.X, cr.Y-1, tcell.ButtonNone, tcell.ModNone))
		waitClipboard(t, a, "row_04\nrow_05")
	})

	t.Run("SoftWordWrap", func(t *testing.T) {
		a, _ := testApp(t)
		a.cfg.FilePath = ""
		a.cfg.WordWrap = "on"
		a.draw()
		p := a.activeEditorPane()
		cr := a.editorContentRect(p)
		if cr.W < 12 || cr.H < 4 {
			t.Fatalf("editor content rect too small for wrap test: %+v", cr)
		}

		// Build lines that each wrap across exactly 2 display sub-rows with distinct tail markers.
		pad := strings.Repeat("x", cr.W-6)
		var sb strings.Builder
		for i := 0; i < 40; i++ {
			fmt.Fprintf(&sb, "L%02d_%s_TAIL%02d\n", i, pad, i)
		}
		a.view().Doc.Buffer = text.New(sb.String())
		a.view().Set(0, false)
		a.view().Top, a.view().TopSubRow = 0, 0
		a.draw()
		a.key(altM())
		cr = a.editorContentRect(p)

		if len(p.EditorRows) < 3 {
			t.Fatalf("expected >= 3 wrapped display rows, got %d", len(p.EditorRows))
		}
		beforeBottom := p.EditorRows[len(p.EditorRows)-1]

		a.clipboard.SetInternal("")
		a.message = ""
		a.clickTime = time.Time{}
		a.mouse(tcell.NewEventMouse(cr.X, cr.Y+cr.H-2, tcell.Button1, tcell.ModNone))
		a.mouse(tcell.NewEventMouse(cr.X+cr.W, cr.Y+cr.H, tcell.Button1, tcell.ModNone))
		a.mouse(tcell.NewEventMouse(cr.X+cr.W, cr.Y+cr.H, tcell.ButtonNone, tcell.ModNone))

		afterBottom := p.EditorRows[len(p.EditorRows)-1]
		if afterBottom.LogicalRow == beforeBottom.LogicalRow && afterBottom.SubRow == beforeBottom.SubRow {
			t.Fatalf("expected wrapped viewport bottom row to advance after edge scroll: before=%+v after=%+v", beforeBottom, afterBottom)
		}
		// The clipboard must contain text from the newly revealed bottom display row.
		b := a.view().Doc.Buffer
		revealedText := b.Line(afterBottom.LogicalRow)[afterBottom.StartByte:afterBottom.EndByte]
		if revealedText == "" {
			t.Fatalf("unexpected empty revealed wrapped segment: %+v", afterBottom)
		}
		waitUpdates(t, a, func() bool { return len(a.clipboardJobs) == 0 && strings.Contains(a.message, "Copied") })
		if !strings.HasSuffix(a.clipboard.Text, revealedText) {
			t.Fatalf("wrapped edge-scroll copy = %q, want suffix %q (newly revealed row %+v)", a.clipboard.Text, revealedText, afterBottom)
		}
	})
}

func TestCopyModeTerminalBidirectionalWordDragPreservesAnchorWord(t *testing.T) {
	a, _ := testApp(t)
	a.cfg.FilePath = ""
	a.cfg.Shell = testShell()
	a.showTerminal()
	a.draw()

	tab := a.terminalActive
	_ = attachRecordingBackend(t, a, tab)
	a.feedTerminalTab(tab, []byte("\x1b[2J\x1b[Halpha beta gamma delta\r\nsecond_line_word\r\n"))
	a.draw()
	a.key(altM())
	cr := a.terminalContentRect(a.activePanelPane())

	startWordDrag := func(x, y int) {
		a.clipboard.SetInternal("")
		a.message = ""
		a.clickTime = time.Time{}
		a.mouse(tcell.NewEventMouse(x, y, tcell.Button1, tcell.ModNone))
		a.mouse(tcell.NewEventMouse(x, y, tcell.ButtonNone, tcell.ModNone))
		a.mouse(tcell.NewEventMouse(x, y, tcell.Button1, tcell.ModNone))
	}

	// 1. Double-click "gamma" (cols 11..15) and drag LEFT onto "beta" (cols 6..9):
	// must keep all of "gamma" and copy "beta gamma" (not "beta g").
	startWordDrag(cr.X+12, cr.Y)
	if got := extractTerminalSelection(tab); got != "gamma" {
		t.Fatalf("double-click selection = %q, want %q", got, "gamma")
	}
	a.mouse(tcell.NewEventMouse(cr.X+7, cr.Y, tcell.Button1, tcell.ModNone))
	a.mouse(tcell.NewEventMouse(cr.X+7, cr.Y, tcell.ButtonNone, tcell.ModNone))
	waitClipboard(t, a, "beta gamma")

	// 2. Direction reversals during a single word drag:
	// gamma -> left to alpha -> right back to gamma -> right to delta -> left back to beta.
	startWordDrag(cr.X+12, cr.Y)
	a.mouse(tcell.NewEventMouse(cr.X+2, cr.Y, tcell.Button1, tcell.ModNone))
	if got := extractTerminalSelection(tab); got != "alpha beta gamma" {
		t.Fatalf("drag left to alpha = %q, want %q", got, "alpha beta gamma")
	}
	a.mouse(tcell.NewEventMouse(cr.X+12, cr.Y, tcell.Button1, tcell.ModNone))
	if got := extractTerminalSelection(tab); got != "gamma" {
		t.Fatalf("reverse back to gamma = %q, want %q", got, "gamma")
	}
	a.mouse(tcell.NewEventMouse(cr.X+18, cr.Y, tcell.Button1, tcell.ModNone))
	if got := extractTerminalSelection(tab); got != "gamma delta" {
		t.Fatalf("reverse right to delta = %q, want %q", got, "gamma delta")
	}
	a.mouse(tcell.NewEventMouse(cr.X+7, cr.Y, tcell.Button1, tcell.ModNone))
	a.mouse(tcell.NewEventMouse(cr.X+7, cr.Y, tcell.ButtonNone, tcell.ModNone))
	waitClipboard(t, a, "beta gamma")

	// 3. Cross-line upward word drag preserves the entire anchor word on the lower row.
	startWordDrag(cr.X+3, cr.Y+1)
	if got := extractTerminalSelection(tab); got != "second_line_word" {
		t.Fatalf("row 1 double-click = %q, want %q", got, "second_line_word")
	}
	a.mouse(tcell.NewEventMouse(cr.X+12, cr.Y, tcell.Button1, tcell.ModNone))
	a.mouse(tcell.NewEventMouse(cr.X+12, cr.Y, tcell.ButtonNone, tcell.ModNone))
	waitClipboard(t, a, "gamma delta\nsecond_line_word")
}

func TestCopyModeEditorDoubleClickClippedOrOffscreenSkipsHiddenText(t *testing.T) {
	a, _ := testApp(t)
	a.cfg.FilePath = ""
	a.cfg.WordWrap = "off"
	a.draw()

	p := a.activeEditorPane()
	cr := a.editorContentRect(p)
	// Make line 0 length cr.W+7 so pressing End scrolls horizontally by exactly 8 columns.
	longLine := strings.Repeat("a", cr.W+7)
	a.view().Doc.Buffer = text.New(longLine + "\n1234567中\n1234567中ab\n")
	a.view().Set(0, false)
	a.draw()

	a.key(tcell.NewEventKey(tcell.KeyEnd, "", tcell.ModNone))
	a.draw()
	v := a.view()
	if v.Left != 8 {
		t.Fatalf("expected horizontal scroll v.Left == 8 after End on long line, got %d", v.Left)
	}
	cr = a.editorContentRect(p)
	if c0, _, _ := a.screen.Get(cr.X, cr.Y+1); c0 != " " {
		t.Fatalf("expected blank cell at row 1 dx=0 when wide char is clipped, got %q", c0)
	}
	r2c0, _, _ := a.screen.Get(cr.X, cr.Y+2)
	r2c1, _, _ := a.screen.Get(cr.X+1, cr.Y+2)
	r2c2, _, _ := a.screen.Get(cr.X+2, cr.Y+2)
	if r2c0 != " " || r2c1 != "a" || r2c2 != "b" {
		t.Fatalf("expected row 2 visible cells [\" \", \"a\", \"b\"], got [%q, %q, %q]", r2c0, r2c1, r2c2)
	}

	a.key(altM())
	clickN := func(n, x, y int) {
		a.clipboard.SetInternal("")
		a.message = ""
		a.clickTime = time.Time{}
		for range n {
			a.mouse(tcell.NewEventMouse(x, y, tcell.Button1, tcell.ModNone))
			a.mouse(tcell.NewEventMouse(x, y, tcell.ButtonNone, tcell.ModNone))
		}
		waitUpdates(t, a, func() bool { return len(a.clipboardJobs) == 0 })
	}

	// 1. Double-click clipped wide-char blank cell on row 1: must NOT copy "1234567中".
	clickN(2, cr.X, cr.Y+1)
	if editorHasNonEmptySelection(v) || a.clipboard.Text != "" {
		t.Fatalf("editor double-click on clipped blank cell selected/copied: hasSel=%v clip=%q", editorHasNonEmptySelection(v), a.clipboard.Text)
	}

	// 2. Double-click past end of row 1: must NOT select or copy.
	clickN(2, cr.X+3, cr.Y+1)
	if editorHasNonEmptySelection(v) || a.clipboard.Text != "" {
		t.Fatalf("editor double-click past line end selected/copied: hasSel=%v clip=%q", editorHasNonEmptySelection(v), a.clipboard.Text)
	}

	// 3. Triple-click completely clipped/offscreen row 1: must NOT copy off-screen text.
	clickN(3, cr.X, cr.Y+1)
	if editorHasNonEmptySelection(v) || a.clipboard.Text != "" {
		t.Fatalf("editor triple-click on fully offscreen row selected/copied: hasSel=%v clip=%q", editorHasNonEmptySelection(v), a.clipboard.Text)
	}

	// 4. Double-click clipped blank slot on row 2 (dx=0 before "ab"): must NOT copy.
	clickN(2, cr.X, cr.Y+2)
	if editorHasNonEmptySelection(v) || a.clipboard.Text != "" {
		t.Fatalf("editor double-click on row 2 clipped slot selected/copied: hasSel=%v clip=%q", editorHasNonEmptySelection(v), a.clipboard.Text)
	}

	// 5. Double-click visible 'a' on row 2 (dx=1): copies visible "ab" matching highlight.
	a.clipboard.SetInternal("")
	a.message = ""
	a.clickTime = time.Time{}
	for range 2 {
		a.mouse(tcell.NewEventMouse(cr.X+1, cr.Y+2, tcell.Button1, tcell.ModNone))
		a.mouse(tcell.NewEventMouse(cr.X+1, cr.Y+2, tcell.ButtonNone, tcell.ModNone))
	}
	waitClipboard(t, a, "ab")

	// 6. Double-click blank area below EOF: must NOT select or copy last word.
	clickN(2, cr.X, cr.Y+5)
	if editorHasNonEmptySelection(v) || a.clipboard.Text != "" {
		t.Fatalf("editor double-click below EOF selected/copied: hasSel=%v clip=%q", editorHasNonEmptySelection(v), a.clipboard.Text)
	}
}

func TestCopyModeEditorDragUsesVisibleGraphemeBounds(t *testing.T) {
	t.Run("WordDragLeftOntoWideCharTrailingCell", func(t *testing.T) {
		a, _ := testApp(t)
		a.cfg.FilePath = ""
		a.cfg.WordWrap = "off"
		a.view().Doc.Buffer = text.New("中+alpha\n")
		a.view().Set(0, false)
		a.draw()
		a.key(altM())

		p := a.activeEditorPane()
		cr := a.editorContentRect(p)
		v := a.view()

		// Double-click and hold "alpha" (cols 3..7), then drag LEFT onto the 2nd screen
		// cell of '中' (col 1): must copy "中+alpha" (not "+alpha").
		a.clipboard.SetInternal("")
		a.message = ""
		a.clickTime = time.Time{}
		a.mouse(tcell.NewEventMouse(cr.X+4, cr.Y, tcell.Button1, tcell.ModNone))
		a.mouse(tcell.NewEventMouse(cr.X+4, cr.Y, tcell.ButtonNone, tcell.ModNone))
		a.mouse(tcell.NewEventMouse(cr.X+4, cr.Y, tcell.Button1, tcell.ModNone))
		if got := editorNonEmptySelectedText(v); got != "alpha" {
			t.Fatalf("double-click selection = %q, want %q", got, "alpha")
		}
		a.mouse(tcell.NewEventMouse(cr.X+1, cr.Y, tcell.Button1, tcell.ModNone))
		if got := editorNonEmptySelectedText(v); got != "中+alpha" {
			t.Fatalf("word drag to 2nd cell of '中' = %q, want %q", got, "中+alpha")
		}
		a.mouse(tcell.NewEventMouse(cr.X+1, cr.Y, tcell.ButtonNone, tcell.ModNone))
		waitClipboard(t, a, "中+alpha")

		// Also verify reversing right from '中' back to '+' and "alpha".
		a.clipboard.SetInternal("")
		a.message = ""
		a.clickTime = time.Time{}
		a.mouse(tcell.NewEventMouse(cr.X+4, cr.Y, tcell.Button1, tcell.ModNone))
		a.mouse(tcell.NewEventMouse(cr.X+4, cr.Y, tcell.ButtonNone, tcell.ModNone))
		a.mouse(tcell.NewEventMouse(cr.X+4, cr.Y, tcell.Button1, tcell.ModNone))
		a.mouse(tcell.NewEventMouse(cr.X+1, cr.Y, tcell.Button1, tcell.ModNone))
		a.mouse(tcell.NewEventMouse(cr.X+2, cr.Y, tcell.Button1, tcell.ModNone))
		if got := editorNonEmptySelectedText(v); got != "+alpha" {
			t.Fatalf("word drag reversed to '+' = %q, want %q", got, "+alpha")
		}
		a.mouse(tcell.NewEventMouse(cr.X+4, cr.Y, tcell.Button1, tcell.ModNone))
		a.mouse(tcell.NewEventMouse(cr.X+4, cr.Y, tcell.ButtonNone, tcell.ModNone))
		waitClipboard(t, a, "alpha")
	})

	t.Run("CharDragClampsBeforeRightClippedWideCharButKeepsLastVisibleChar", func(t *testing.T) {
		a, _ := testApp(t)
		a.cfg.FilePath = ""
		a.cfg.WordWrap = "off"
		a.draw()

		p := a.activeEditorPane()
		cr := a.editorContentRect(p)
		row0Visible := strings.Repeat("a", cr.W-1)
		row0 := row0Visible + "中" // '中' starts at col cr.W-1 -> clipped, not rendered
		row1 := strings.Repeat("b", cr.W)
		row2 := strings.Repeat("c", cr.W-2) + "中" // '中' occupies cols cr.W-2..cr.W-1 -> rendered
		a.view().Doc.Buffer = text.New(row0 + "\n" + row1 + "\n" + row2 + "\n")
		a.view().Set(0, false)
		a.draw()
		cr = a.editorContentRect(p)

		if cell, _, _ := a.screen.Get(cr.X+cr.W-1, cr.Y); cell != " " {
			t.Fatalf("expected row 0 right-clipped slot to be blank, got %q", cell)
		}
		if cell, _, _ := a.screen.Get(cr.X+cr.W-1, cr.Y+1); cell != "b" {
			t.Fatalf("expected row 1 last visible cell to be %q, got %q", "b", cell)
		}
		if cell, _, _ := a.screen.Get(cr.X+cr.W-2, cr.Y+2); cell != "中" {
			t.Fatalf("expected row 2 last visible wide char to be %q, got %q", "中", cell)
		}

		a.key(altM())

		// Row 0: dragging past the right border must NOT copy the unrendered right-clipped '中'.
		a.clipboard.SetInternal("")
		a.message = ""
		a.clickTime = time.Time{}
		dragMouse(a, cr.X, cr.Y, cr.X+cr.W+5, cr.Y)
		waitClipboard(t, a, row0Visible)

		// Row 1: dragging past the right border must still copy the last visible ASCII char 'b'.
		a.clipboard.SetInternal("")
		a.message = ""
		a.clickTime = time.Time{}
		dragMouse(a, cr.X, cr.Y+1, cr.X+cr.W+5, cr.Y+1)
		waitClipboard(t, a, row1)

		// Row 2: dragging past the right border must still copy the last visible wide char '中'.
		a.clipboard.SetInternal("")
		a.message = ""
		a.clickTime = time.Time{}
		dragMouse(a, cr.X, cr.Y+2, cr.X+cr.W+5, cr.Y+2)
		waitClipboard(t, a, row2)
	})

	t.Run("CharDragSkipsLeftClippedWideCharAndOffscreenRow", func(t *testing.T) {
		a, _ := testApp(t)
		a.cfg.FilePath = ""
		a.cfg.WordWrap = "off"
		a.draw()
		p := a.activeEditorPane()
		cr := a.editorContentRect(p)
		a.view().Doc.Buffer = text.New(strings.Repeat("x", cr.W+7) + "\n1234567中ab\n1234567中\n")
		a.view().Set(0, false)
		a.draw()
		a.key(tcell.NewEventKey(tcell.KeyEnd, "", tcell.ModNone))
		a.draw()
		if a.view().Left != 8 {
			t.Fatalf("expected v.Left == 8, got %d", a.view().Left)
		}
		cr = a.editorContentRect(p)
		a.key(altM())

		// Dragging from left-clipped blank slot dx=0 across "ab" must copy only "ab".
		a.clipboard.SetInternal("")
		a.message = ""
		a.clickTime = time.Time{}
		dragMouse(a, cr.X, cr.Y+1, cr.X+4, cr.Y+1)
		waitClipboard(t, a, "ab")

		// Dragging across completely offscreen/clipped row 2 must copy nothing.
		a.clipboard.SetInternal("")
		a.message = ""
		a.clickTime = time.Time{}
		dragMouse(a, cr.X, cr.Y+2, cr.X+4, cr.Y+2)
		waitUpdates(t, a, func() bool { return len(a.clipboardJobs) == 0 })
		if editorHasNonEmptySelection(a.view()) || a.clipboard.Text != "" {
			t.Fatalf("drag on completely offscreen row selected/copied: hasSel=%v clip=%q", editorHasNonEmptySelection(a.view()), a.clipboard.Text)
		}
	})
}
