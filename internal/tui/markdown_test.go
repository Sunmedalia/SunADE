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
)

func TestMarkdownInlineSyntaxAndWrapPreservation(t *testing.T) {
	app, _, _, _ := newTestApp(t, 100, 30)

	// 1. All inline styles parse cleanly, preserving snake_case identifiers and escapes.
	line := "Check **bold**, *italic*, ***both***, _under_, keep snake_case_name, ~~old~~, ``tick ` code``, [`doc`](https://example.com), ![logo](img.png), \\*lit\\*"
	runs := app.parseInlineMarkdownRuns(line, app.styles.Base)
	var plain strings.Builder
	hasBold, hasItalic, hasBoth, hasStrike, hasCode, hasLink, hasImg := false, false, false, false, false, false, false
	for _, r := range runs {
		plain.WriteString(r.text)
		switch r.text {
		case "bold":
			hasBold = r.style.HasBold() && !r.style.HasItalic()
		case "italic", "under":
			if r.style.HasItalic() && !r.style.HasBold() {
				hasItalic = true
			}
		case "both":
			hasBoth = r.style.HasBold() && r.style.HasItalic()
		case "old":
			hasStrike = r.style.HasStrikeThrough()
		case "tick ` code":
			hasCode = r.style.GetBackground() == app.palette.InlineCodeBG
		case "doc":
			hasLink = r.style.GetBackground() == app.palette.InlineCodeBG
		case "[img: logo]":
			hasImg = r.style.HasItalic()
		}
	}
	got := plain.String()
	if !strings.Contains(got, "snake_case_name") || !strings.Contains(got, "*lit*") {
		t.Fatalf("expected snake_case_name and escaped *lit* preserved, got %q", got)
	}
	if !hasBold || !hasItalic || !hasBoth || !hasStrike || !hasCode || !hasLink || !hasImg {
		t.Fatalf("missing expected inline style flags: bold=%v italic=%v both=%v strike=%v code=%v link=%v img=%v runs=%+v",
			hasBold, hasItalic, hasBoth, hasStrike, hasCode, hasLink, hasImg, runs)
	}

	// 2. Wrapping a long bold / code span across lines must NOT leak raw ** or ` markers.
	wrappedRows := app.renderMarkdown("Intro **this is a very long bold phrase spanning multiple terminal lines** end", 24, mdRenderOpts{})
	if len(wrappedRows) < 3 {
		t.Fatalf("expected wrapped markdown paragraph (>=3 rows), got %d: %+v", len(wrappedRows), wrappedRows)
	}
	for _, row := range wrappedRows {
		if strings.Contains(row.text, "**") {
			t.Fatalf("raw ** leaked across line wrap: %q", row.text)
		}
		if displayWidth(row.text) > 24 {
			t.Fatalf("wrapped line exceeded width 24 (%d): %q", displayWidth(row.text), row.text)
		}
	}
	// Verify second line retains bold styling on continuation words.
	foundContBold := false
	for _, r := range wrappedRows[1].runs {
		if strings.TrimSpace(r.text) != "" && r.style.HasBold() {
			foundContBold = true
		}
	}
	if !foundContBold {
		t.Fatalf("expected continuation line to keep bold style: %+v", wrappedRows[1].runs)
	}
}

func TestWordWrapLatinAndCJK(t *testing.T) {
	lines := wrapWordText("hello world implementation details", 18)
	if len(lines) < 2 {
		t.Fatalf("expected wrapped lines, got %v", lines)
	}
	if lines[0] != "hello world" && lines[0] != "hello world " {
		t.Fatalf("expected word boundary wrap without splitting 'implementation', got %q", lines)
	}

	cjk := wrapWordText("这是中英文mixed混排测试内容验证换行宽度", 12)
	for _, ln := range cjk {
		if displayWidth(ln) > 12 {
			t.Fatalf("CJK wrapped line exceeded width 12 (%d): %q", displayWidth(ln), ln)
		}
	}
}

func TestMarkdownCodeBlockWrapPreservesHighlightDiffAndStreaming(t *testing.T) {
	app, _, _, _ := newTestApp(t, 100, 30)

	// 1. Long Go line wrapped across narrow width must keep syntax highlighting on continuation lines.
	md := "```go\nfunc veryLongFunctionName(firstArg string, secondArg int) error { return nil }\n```"
	rows := app.renderMarkdown(md, 34, mdRenderOpts{ShowCodeLineNums: true})
	// Find code body rows (between top and bottom border).
	if len(rows) < 4 {
		t.Fatalf("expected framed wrapped code block (>=4 rows), got %d", len(rows))
	}
	// Check that the continuation row containing "return" still has a keyword-colored run.
	foundReturnKeyword := false
	for _, row := range rows {
		if strings.Contains(row.text, "return") {
			for _, r := range row.runs {
				if strings.Contains(r.text, "return") && r.style.HasBold() && r.style.GetForeground() == app.palette.Accent {
					foundReturnKeyword = true
				}
			}
		}
	}
	if !foundReturnKeyword {
		t.Fatalf("expected wrapped continuation line to retain syntax highlight on 'return': %+v", rows)
	}

	// 2. Diff code block uses DiffAdd and DiffDel styles.
	diffMD := "```diff\n@@ -1,2 +1,2 @@\n-oldLine()\n+newLine()\n```"
	diffRows := app.renderMarkdown(diffMD, 60, mdRenderOpts{})
	hasAdd, hasDel, hasHunk := false, false, false
	for _, row := range diffRows {
		if strings.Contains(row.text, "+newLine()") && row.style.GetBackground() == app.palette.DiffAddBG {
			hasAdd = true
		}
		if strings.Contains(row.text, "-oldLine()") && row.style.GetBackground() == app.palette.DiffDelBG {
			hasDel = true
		}
		if strings.Contains(row.text, "@@ -1,2 +1,2 @@") {
			hasHunk = true
		}
	}
	if !hasAdd || !hasDel || !hasHunk {
		t.Fatalf("expected diff block styles add=%v del=%v hunk=%v", hasAdd, hasDel, hasHunk)
	}

	// 3. Unclosed streaming fence displays streaming indicator gracefully.
	streamRows := app.renderMarkdown("```python\ndef partial():\n    pass", 50, mdRenderOpts{Streaming: true})
	if len(streamRows) == 0 || !strings.Contains(streamRows[0].text, "streaming") {
		t.Fatalf("expected streaming indicator on unclosed code fence: %+v", streamRows)
	}
}

func TestMarkdownTableProportionalWidthsInlineAndNarrowFallback(t *testing.T) {
	app, _, _, _ := newTestApp(t, 100, 30)

	tblMD := strings.Join([]string{
		"| ID | Status | Description |",
		"|---:|:---:|:---|",
		"| 1 | **OK** | Runs `go test` with escaped \\| pipe and long wrapping details |",
		"| 2 | `WARN` | Short note |",
	}, "\n")

	rows := app.renderMarkdown(tblMD, 56, mdRenderOpts{})
	if len(rows) < 6 {
		t.Fatalf("expected framed multi-line table, got %d rows", len(rows))
	}
	// Verify every row respects max width and inline markdown is parsed (no raw ** or `).
	fullText := ""
	for _, r := range rows {
		fullText += r.text + "\n"
		if displayWidth(r.text) > 56 {
			t.Fatalf("table row exceeded width 56 (%d): %q", displayWidth(r.text), r.text)
		}
		if strings.Contains(r.text, "**") || strings.Contains(r.text, "`") {
			t.Fatalf("expected inline markdown parsed inside table cells: %q", r.text)
		}
	}
	if !strings.Contains(fullText, "┌") || !strings.Contains(fullText, "└") || !strings.Contains(fullText, "go test") {
		t.Fatalf("expected box-drawn table with parsed inline code:\n%s", fullText)
	}

	// Narrow width falls back cleanly to vertical key-value cards.
	narrowRows := app.renderMarkdown(tblMD, 16, mdRenderOpts{})
	narrowText := ""
	for _, r := range narrowRows {
		narrowText += r.text + "\n"
	}
	if !strings.Contains(narrowText, "ID:") || !strings.Contains(narrowText, "Description:") {
		t.Fatalf("expected vertical card fallback on narrow width:\n%s", narrowText)
	}
}

func TestMarkdownHeadingsListsBlockquotesAndFrontmatter(t *testing.T) {
	app, _, _, _ := newTestApp(t, 100, 30)
	doc := strings.Join([]string{
		"---",
		"name: dodo-guide",
		"description: Harness TUI reference",
		"---",
		"# Main Title",
		"## Section Two",
		"### Subsection Three",
		"- [x] Done task",
		"- [ ] Todo task",
		"  - Nested bullet",
		"1. First ordered item with a long explanation that should hang cleanly",
		">> Nested quote line",
	}, "\n")
	rows := app.renderMarkdown(doc, 48, mdRenderOpts{AllowFrontmatter: true})
	joined := ""
	for _, r := range rows {
		joined += r.text + "\n"
	}
	for _, want := range []string{"dodo-guide", "Harness TUI reference", "═══", "▌ Section Two", "☑ Done task", "☐ Todo task", "◦ Nested bullet", "1. First ordered", "│ │ Nested quote"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("expected %q in rendered markdown:\n%s", want, joined)
		}
	}
}

func TestTranscriptToolCardsJumpBannerAndYankShortcuts(t *testing.T) {
	app, scr, _, _ := newTestApp(t, 100, 24)
	ws := app.mgr.ActiveWorkspace()
	p := ws.ActivePane()
	v := app.agentView(p.ID)
	r := core.Rect{X: 0, Y: 0, W: 96, H: 16}

	// Build a long tool detail (>24 lines) with JSON args and diff stat title.
	var longDetail strings.Builder
	for i := 1; i <= 35; i++ {
		longDetail.WriteString("output line\n")
	}
	snap := core.AgentSnapshot{
		TurnActive: true,
		Items: []core.TranscriptItem{
			{ID: "u1", Kind: core.ItemUser, Text: "Please inspect and fix"},
			{
				ID:         "tc1",
				Kind:       core.ItemToolCall,
				ToolName:   "Edit",
				ToolStatus: "done",
				Title:      "Edit main.go  +12 −3",
				Args:       `{"path":"main.go","replace":"ok"}`,
				Detail:     longDetail.String(),
				Collapsed:  false,
			},
			{
				ID:   "a1",
				Kind: core.ItemAssistant,
				Text: "Here is the fix:\n```go\nfunc fixed() int { return 42 }\n```\nDone.",
			},
		},
	}

	app.drawAgentTranscript(r, snap, v, p.Agent)
	txt := screenText(scr)
	if !strings.Contains(txt, "more lines") {
		t.Fatalf("expected long tool detail to be preview-capped with omission notice:\n%s", txt)
	}

	// Scroll up and verify the floating streaming jump-to-bottom pill appears.
	v.scrollBy(5)
	scr.Clear()
	app.drawAgentTranscript(r, snap, v, p.Agent)
	txt = screenText(scr)
	if !strings.Contains(txt, "Streaming · G") {
		t.Fatalf("expected floating streaming jump-to-bottom indicator when scrolled up:\n%s", txt)
	}

	// Verify y copies latest assistant reply when nothing selected, and Y copies latest code block.
	v.selected = ""
	app.yankAgentSelection(snap, v, false)
	if got := app.clip.Internal(); !strings.Contains(got, "func fixed() int") || !strings.Contains(got, "Here is the fix:") {
		t.Fatalf("expected y to copy full assistant reply, got %q", got)
	}
	app.yankAgentSelection(snap, v, true)
	if got := app.clip.Internal(); got != "func fixed() int { return 42 }" {
		t.Fatalf("expected Y to copy latest code block only, got %q", got)
	}

	// Select tool block and press y -> copies full tool output (untruncated).
	v.selected = "tc1"
	app.yankAgentSelection(snap, v, false)
	if got := app.clip.Internal(); strings.Count(got, "output line") != 35 {
		t.Fatalf("expected y on selected tool block to copy full 35-line detail, got count=%d", strings.Count(got, "output line"))
	}
}

func TestComposerWrapLinesCursorTracking(t *testing.T) {
	input := []rune("hello world implementation")
	lines, row, col := wrapComposerLines(input, len(input), 14)
	if len(lines) < 2 {
		t.Fatalf("expected wrapped composer lines, got %v", lines)
	}
	if row != len(lines)-1 || col != displayWidth(lines[row]) {
		t.Fatalf("expected cursor at end of last line (%d,%d), got (%d,%d) lines=%q",
			len(lines)-1, displayWidth(lines[len(lines)-1]), row, col, lines)
	}
	// Cursor right after explicit newline must land at (row+1, 0).
	multi := []rune("abc\ndef")
	lines2, row2, col2 := wrapComposerLines(multi, 4, 20)
	if len(lines2) != 2 || row2 != 1 || col2 != 0 {
		t.Fatalf("expected cursor at (1,0) after newline, got (%d,%d) lines=%q", row2, col2, lines2)
	}
}

func TestFilesPaneMarkdownPreviewAndRawToggle(t *testing.T) {
	app, scr, _, dir := newTestApp(t, 120, 34)
	mdPath := filepath.Join(dir, "GUIDE.md")
	mdContent := strings.Join([]string{
		"---",
		"title: Guide Doc",
		"---",
		"# Welcome Guide",
		"",
		"| Key | Action |",
		"|---|---|",
		"| `m` | Toggle raw |",
		"",
		"```go",
		"func hello() {}",
		"```",
	}, "\n")
	if err := os.WriteFile(mdPath, []byte(mdContent), 0o644); err != nil {
		t.Fatal(err)
	}

	ws := app.mgr.ActiveWorkspace()
	fp := app.mgr.FocusKind(core.PaneFiles)
	if fp == nil {
		t.Fatal("expected Files pane")
	}
	fc := paneFilesCtrl(ws, fp)
	if err := fc.OpenFile(context.Background(), mdPath); err != nil {
		t.Fatal(err)
	}
	fv := app.filesView(fp.ID)
	fv.focusTree = false
	app.focus = FocusFiles

	// 1. Default view for .md is formatted Preview.
	scr.Clear()
	app.Draw()
	txt := screenText(scr)
	if !strings.Contains(txt, "Preview") || !strings.Contains(txt, "Guide Doc") || !strings.Contains(txt, "Welcome Guide") || !strings.Contains(txt, "┌") {
		t.Fatalf("expected formatted Markdown preview by default for .md file:\n%s", txt)
	}

	// 2. Pressing 'm' switches to Raw source view with line numbers and raw markdown syntax.
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "m", tcell.ModNone))
	if !fv.mdRawMode {
		t.Fatal("expected m to toggle mdRawMode on")
	}
	scr.Clear()
	app.Draw()
	txt = screenText(scr)
	if !strings.Contains(txt, "Raw") || !strings.Contains(txt, "# Welcome Guide") {
		t.Fatalf("expected raw markdown source after pressing m:\n%s", txt)
	}

	// 3. Pressing 'm' again returns to Preview, and 'y' copies full markdown content.
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "m", tcell.ModNone))
	if fv.mdRawMode {
		t.Fatal("expected second m to return to formatted preview")
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "y", tcell.ModNone))
	if got := app.clip.Internal(); !strings.Contains(got, "# Welcome Guide") {
		t.Fatalf("expected y in Files pane to copy file content, got %q", got)
	}

	// 4. Verify terminal-default and light themes render without panic.
	for _, themeName := range []string{"dodo-paper", "terminal-default"} {
		preset, ok := config.FindTheme(themeName)
		if !ok {
			continue
		}
		app.palette, app.styles = buildTheme(preset.Theme)
		app.ascii = themeName == "terminal-default"
		app.Draw()
	}
}
