package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dodo/internal/config"
	"dodo/internal/core"
	"github.com/gdamore/tcell/v3"
)

func TestThinkingStreamingWindowCapFoldedSummaryHiddenAndToggle(t *testing.T) {
	app, scr, _, _ := newTestApp(t, 100, 30)
	ws := app.mgr.ActiveWorkspace()
	p := ws.ActivePane()
	v := app.agentView(p.ID)
	r := core.Rect{X: 0, Y: 0, W: 100, H: 24}

	// 1. Live streaming thinking with >6 lines must clamp to 6 lines + earlier count in stream_collapse mode.
	var sb strings.Builder
	for i := 1; i <= 12; i++ {
		sb.WriteString("reasoning line number ")
		sb.WriteString(strings.Repeat("x", 5))
		sb.WriteByte('\n')
	}
	liveSnap := core.AgentSnapshot{
		ThinkingDisplay: config.ThinkingDisplayStreamCollapse,
		Items: []core.TranscriptItem{
			{ID: "t1", Kind: core.ItemThinking, Text: sb.String(), Finished: false, Collapsed: false, CreatedAt: time.Now().Add(-2 * time.Second)},
		},
	}
	app.drawAgentTranscript(r, liveSnap, v, p.Agent)
	txt := screenText(scr)
	if !strings.Contains(txt, "+6 earlier lines") {
		t.Fatalf("expected compact 6-line live preview window with earlier count:\n%s", txt)
	}

	// 2. Finished collapsed thinking shows first-line summary.
	doneSnap := core.AgentSnapshot{
		ThinkingDisplay: config.ThinkingDisplayStreamCollapse,
		Items: []core.TranscriptItem{
			{ID: "t1", Kind: core.ItemThinking, Text: "# First insight about config\nMore details", Finished: true, Collapsed: true, DurationMs: 2400},
		},
	}
	scr.Clear()
	app.drawAgentTranscript(r, doneSnap, v, p.Agent)
	txt = screenText(scr)
	if !strings.Contains(txt, "First insight about config") || !strings.Contains(txt, "2.4s") {
		t.Fatalf("expected folded thinking header with summary and duration:\n%s", txt)
	}

	// 3. Hidden mode omits thinking items from rendered blocks.
	hiddenSnap := doneSnap
	hiddenSnap.ThinkingDisplay = config.ThinkingDisplayHidden
	scr.Clear()
	app.drawAgentTranscript(r, hiddenSnap, v, p.Agent)
	if len(v.blocks) != 0 {
		t.Fatalf("expected 0 blocks in hidden thinking mode, got %v", v.blocks)
	}

	// 4. Exploration group bridges over finished collapsed thinking blocks and includes ListDir/Outline.
	groupSnap := core.AgentSnapshot{
		ThinkingDisplay: config.ThinkingDisplayStreamCollapse,
		Items: []core.TranscriptItem{
			{ID: "r1", Kind: core.ItemToolCall, ToolName: "Read", ToolStatus: "done", Title: "Read a.go"},
			{ID: "th1", Kind: core.ItemThinking, Text: "checking next file", Finished: true, Collapsed: true, DurationMs: 100},
			{ID: "o1", Kind: core.ItemToolCall, ToolName: "Outline", ToolStatus: "done", Title: "Outline b.go"},
		},
	}
	v.expanded = nil
	scr.Clear()
	app.drawAgentTranscript(r, groupSnap, v, p.Agent)
	if len(v.blocks) != 1 || v.blocks[0] != "group:r1" || !strings.Contains(screenText(scr), "Explored") {
		t.Fatalf("expected exploration group to bridge collapsed thinking, blocks=%v\n%s", v.blocks, screenText(scr))
	}
}

func TestClickBlockTitleDoesNotJumpViewport(t *testing.T) {
	app, _, _, _ := newTestApp(t, 100, 24)
	ws := app.mgr.ActiveWorkspace()
	p := ws.ActivePane()
	v := app.agentView(p.ID)
	v.scrollLines = 5
	v.toggleWithJump(p.Agent, "group:1", false)
	if v.jump {
		t.Fatal("expected click toggle not to set jump flag")
	}
	if v.scrollLines != 5 {
		t.Fatalf("expected scrollLines unchanged, got %d", v.scrollLines)
	}
}

func TestMarkdownInlineCodePreservesHeadingStyleAndCodeAliases(t *testing.T) {
	app, _, _, _ := newTestApp(t, 100, 30)
	rows := app.renderSimpleMarkdown("## Title with `code`\n```python\n# comment\ndef foo():\n    return 1\n```", 80)
	if len(rows) < 4 {
		t.Fatalf("expected rendered heading and code rows, got %d", len(rows))
	}
	if !rows[0].style.HasBold() || len(rows[0].spans) == 0 || strings.Contains(rows[0].text, "`") {
		t.Fatalf("expected bold heading with inline code span stripped of backticks: %+v", rows[0])
	}
	if ext := markdownCodeLangExt("typescript"); ext != "ts" {
		t.Fatalf("expected typescript alias -> ts, got %q", ext)
	}
	if ext := markdownCodeLangExt("python"); ext != "py" {
		t.Fatalf("expected python alias -> py, got %q", ext)
	}
}

func TestComposerMultilineCursorNavigationAndSettingsPersistence(t *testing.T) {
	app, _, _, dir := newTestApp(t, 120, 36)
	cfgPath := filepath.Join(dir, "config.json")
	app.cfg.FilePath = cfgPath
	ws := app.mgr.ActiveWorkspace()
	p := ws.ActivePane()
	v := app.agentView(p.ID)

	// Multiline cursor movement before history fallback.
	v.input = []rune("line1\nline2")
	v.cursor = len(v.input)
	if !moveComposerCursorLine(v, -1) || v.cursor != 5 {
		t.Fatalf("expected move up to end of line1 (5), got cursor=%d", v.cursor)
	}
	if moveComposerCursorLine(v, -1) {
		t.Fatal("expected move up at first line to return false for history fallback")
	}

	// /effort and /thinking persist to config.json.
	app.applyEffortPreference(p.Agent, "high")
	app.applyThinkingDisplayPreference(p.Agent, "hidden")
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("expected config.json to be written: %v", err)
	}
	if !strings.Contains(string(raw), `"reasoningEffort": "high"`) || !strings.Contains(string(raw), `"thinkingDisplay": "hidden"`) {
		t.Fatalf("expected effort and thinkingDisplay persisted:\n%s", string(raw))
	}

	// Verify /config opens Native Agent Settings modal.
	v.input = []rune("/config")
	v.cursor = len(v.input)
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	if app.modal == nil || !strings.Contains(app.modal.Title, "Native Agent Settings") {
		t.Fatalf("expected /config to open settings modal, got %+v", app.modal)
	}

	// Selecting "off" persists explicit "off" rather than collapsing to "".
	app.applyEffortPreference(p.Agent, "off")
	raw, err = os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"reasoningEffort": "off"`) || p.Agent.Snapshot().ReasoningEffort != "off" {
		t.Fatalf("expected explicit off effort persisted and active, got snap=%q file:\n%s", p.Agent.Snapshot().ReasoningEffort, string(raw))
	}
}

func TestInvalidBaseURLAndDisablingLANHTTPRejectedWithoutCorruptingConfig(t *testing.T) {
	app, _, _, dir := newTestApp(t, 120, 36)
	cfgPath := filepath.Join(dir, "config.json")
	app.cfg.FilePath = cfgPath
	origBase := app.cfg.NativeAgent.Providers["openai"].BaseURL

	// 1. Invalid BaseURL must be rejected before writing and keep in-memory config unchanged.
	err := app.persistNativeConfig(func(na *config.NativeAgentConfig) error {
		p := na.Providers["openai"]
		p.BaseURL = "not-a-url"
		na.Providers["openai"] = p
		return nil
	})
	if err == nil {
		t.Fatal("expected invalid BaseURL to fail validation")
	}
	if app.cfg.NativeAgent.Providers["openai"].BaseURL != origBase {
		t.Fatalf("expected in-memory BaseURL preserved on validation error, got %q", app.cfg.NativeAgent.Providers["openai"].BaseURL)
	}
	if _, statErr := os.Stat(cfgPath); !os.IsNotExist(statErr) {
		t.Fatalf("expected invalid edit not to write config file, statErr=%v", statErr)
	}

	// 2. Valid LAN HTTP with allowInsecureHTTP=true saves cleanly and loads cleanly.
	if err := app.persistNativeConfig(func(na *config.NativeAgentConfig) error {
		p := na.Providers["ollama"]
		p.BaseURL = "http://192.168.1.50:11434/v1"
		p.AllowInsecureHTTP = true
		na.Providers["ollama"] = p
		return nil
	}); err != nil {
		t.Fatalf("expected valid LAN HTTP config to save, got %v", err)
	}
	if _, err := config.Load(cfgPath); err != nil {
		t.Fatalf("expected saved config to load cleanly: %v", err)
	}

	// 3. Disabling allowInsecureHTTP while a remote http:// BaseURL is configured must be rejected.
	if err := app.persistNativeConfig(func(na *config.NativeAgentConfig) error {
		p := na.Providers["ollama"]
		p.AllowInsecureHTTP = false
		na.Providers["ollama"] = p
		return nil
	}); err == nil {
		t.Fatal("expected disabling allowInsecureHTTP with remote http:// BaseURL to fail")
	}
	if !app.cfg.NativeAgent.Providers["ollama"].AllowInsecureHTTP {
		t.Fatal("expected in-memory AllowInsecureHTTP preserved after rejection")
	}
	loaded, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("expected config on disk to remain loadable after rejected edit: %v", err)
	}
	if !loaded.NativeAgent.Providers["ollama"].AllowInsecureHTTP {
		t.Fatal("expected on-disk AllowInsecureHTTP to remain true after rejection")
	}
}
