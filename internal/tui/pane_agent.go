package tui

import (
	"context"
	"fmt"
	"strings"

	"dodo/internal/core"
	"github.com/gdamore/tcell/v3"
)

type renderedLine struct {
	text  string
	style tcell.Style
}

type slashCmd struct {
	name string
	desc string
}

var builtinSlashCmds = []slashCmd{
	{"/mode", "Cycle or set mode: auto | plan | ask | review"},
	{"/agent", "Switch agent (dodo-native / Claude Code / Codex / Gemini)"},
	{"/model", "Select LLM provider & model"},
	{"/apikey", "Configure LLM provider API key (0600 secrets)"},
	{"/worktree", "Create an isolated Git Worktree task"},
	{"/theme", "Switch color theme (dodo / dodo-paper / community)"},
	{"/rewind", "Roll back last Native Agent checkpoint"},
	{"/compact", "Compact conversation context"},
	{"/clear", "Clear conversation and start fresh session"},
	{"/help", "Show unified keyboard shortcuts"},
}

type agentPaneView struct {
	input       []rune
	cursor      int
	history     []string
	histIdx     int
	scrollLines int // lines scrolled up from bottom (0 = pinned to bottom)

	// Autocomplete popup state (for '/' slash commands or '@' workspace files)
	acMode  string // "" | "/" | "@"
	acStart int    // rune index of trigger char
	acItems []string
	acIdx   int
}

func newAgentPaneView() *agentPaneView {
	return &agentPaneView{histIdx: -1}
}

func (v *agentPaneView) scrollBy(delta int) {
	v.scrollLines += delta
	if v.scrollLines < 0 {
		v.scrollLines = 0
	}
}

func (v *agentPaneView) insertText(s string) {
	ins := []rune(s)
	out := make([]rune, 0, len(v.input)+len(ins))
	out = append(out, v.input[:v.cursor]...)
	out = append(out, ins...)
	out = append(out, v.input[v.cursor:]...)
	v.input = out
	v.cursor += len(ins)
}

func (a *App) drawAgentPane(ws *core.Workspace, p *core.Pane, r core.Rect, focused bool) {
	if p == nil || p.Agent == nil {
		return
	}
	v := a.agentView(p.ID)
	snap := p.Agent.Snapshot()

	title := "◆ " + snap.AgentName
	if a.ascii {
		title = "* " + snap.AgentName
	}
	if snap.Model != "" {
		title += " · " + snap.Model
	}
	if snap.Mode != "" {
		title += " [" + snap.Mode + "]"
	}

	badge, badgeSt := "", a.styles.Muted
	switch {
	case len(snap.Permissions) > 0:
		badge = fmt.Sprintf("⚠ perm(%d)", len(snap.Permissions))
		badgeSt = a.styles.WarningPill
	case snap.TurnActive:
		badge = spinnerGlyph(a.animFrame, a.ascii) + " thinking"
		badgeSt = a.styles.Accent.Bold(true)
	case snap.State == "error":
		badge = "error"
		badgeSt = a.styles.Danger.Bold(true)
	}

	closable := ws != nil && len(ws.Layout.LeafIDs()) > 1
	inner := a.drawWorkbenchPaneFrame(r, title, badge, badgeSt, focused, closable, p.ID)
	if inner.W < 6 || inner.H < 4 {
		return
	}

	// Reserve bottom area for Composer (3~6 rows) + optional Inline Permission Card (4 rows)
	composerLines := wrapText(string(v.input), max(1, inner.W-4))
	inputH := min(6, max(1, len(composerLines)))
	composerH := inputH + 2 // top divider + input rows + meta footer

	permH := 0
	if len(snap.Permissions) > 0 {
		permH = 4
	}
	planH := 0
	if len(snap.Plan) > 0 {
		planH = min(4, len(snap.Plan)+1)
	}

	transcriptH := max(1, inner.H-composerH-permH-planH)
	y := inner.Y

	// 1. Optional Plan progress strip at top of pane
	if planH > 0 {
		a.drawPlanStrip(core.Rect{X: inner.X, Y: y, W: inner.W, H: planH}, snap)
		y += planH
	}

	// 2. Conversation transcript
	transRect := core.Rect{X: inner.X, Y: y, W: inner.W, H: transcriptH}
	a.drawAgentTranscript(transRect, snap, v)
	y += transcriptH

	// 3. Optional Inline Permission Approval Card
	if permH > 0 {
		a.drawInlinePermission(core.Rect{X: inner.X, Y: y, W: inner.W, H: permH}, p.Agent, snap.Permissions[0])
		y += permH
	}

	// 4. Multi-line Composer at bottom
	compRect := core.Rect{X: inner.X, Y: y, W: inner.W, H: composerH}
	a.drawAgentComposer(compRect, snap, v, focused && a.focus == FocusAgentInput)

	// 5. Optional Slash / @File Autocomplete Popup hovering just above Composer
	if focused && a.focus == FocusAgentInput && v.acMode != "" && len(v.acItems) > 0 {
		a.drawAgentAutocomplete(compRect, v)
	}
}

func (a *App) drawPlanStrip(r core.Rect, snap core.AgentSnapshot) {
	a.fill(r, a.styles.Surface)
	a.put(r.X+1, r.Y, r.W-2, "PLAN", a.styles.Surface.Foreground(a.palette.Accent).Bold(true))
	row := r.Y + 1
	for _, pe := range snap.Plan {
		if row >= r.Y+r.H {
			break
		}
		mark := "○"
		st := a.styles.Surface.Foreground(a.palette.Muted)
		switch pe.Status {
		case "completed":
			mark = "✓"
			st = a.styles.Surface.Foreground(a.palette.Success)
		case "in_progress":
			mark = "▸"
			st = a.styles.Surface.Foreground(a.palette.Accent).Bold(true)
		}
		line := fmt.Sprintf(" %s %s", mark, pe.Content)
		a.put(r.X, row, r.W-1, fitLabel(line, r.W-1), st)
		row++
	}
}

func (a *App) drawAgentTranscript(r core.Rect, snap core.AgentSnapshot, v *agentPaneView) {
	if len(snap.Items) == 0 {
		a.drawAgentWelcome(r, snap)
		return
	}
	contentW := max(4, r.W-3)
	var lines []renderedLine

	for _, it := range snap.Items {
		switch it.Kind {
		case core.ItemUser:
			lines = append(lines, renderedLine{text: "", style: a.styles.Base})
			for i, wl := range wrapText(it.Text, contentW-2) {
				prefix := "› "
				if i > 0 {
					prefix = "  "
				}
				lines = append(lines, renderedLine{
					text:  prefix + wl,
					style: a.styles.Raised.Foreground(a.palette.FG).Bold(true),
				})
			}
		case core.ItemThinking:
			if it.Collapsed {
				summary := fmt.Sprintf("▸ Thinking (%d chars · press Esc then Space to expand)", len(it.Text))
				lines = append(lines, renderedLine{text: summary, style: a.styles.Muted.Italic(true)})
			} else {
				lines = append(lines, renderedLine{text: "▾ Thinking", style: a.styles.Muted.Bold(true)})
				for _, wl := range wrapText(it.Text, contentW-2) {
					lines = append(lines, renderedLine{text: "  " + wl, style: a.styles.Muted.Italic(true)})
				}
			}
		case core.ItemToolCall:
			icon := "✓"
			st := a.styles.Success
			if it.ToolStatus == "running" {
				icon = spinnerGlyph(a.animFrame, a.ascii)
				st = a.styles.Accent
			} else if it.ToolStatus == "failed" {
				icon = "✕"
				st = a.styles.Danger
			}
			lbl := it.Title
			if lbl == "" {
				lbl = it.ToolName
			}
			dur := ""
			if it.DurationMs > 0 {
				dur = fmt.Sprintf(" (%dms)", it.DurationMs)
			}
			lines = append(lines, renderedLine{
				text:  fmt.Sprintf("  %s %s%s", icon, lbl, dur),
				style: st,
			})
			if !it.Collapsed && strings.TrimSpace(it.Detail) != "" {
				for _, wl := range wrapText(it.Detail, contentW-4) {
					lines = append(lines, renderedLine{text: "    " + wl, style: a.styles.Muted})
				}
			}
		case core.ItemAssistant:
			lines = append(lines, renderedLine{text: "", style: a.styles.Base})
			lines = append(lines, a.renderSimpleMarkdown(it.Text, contentW)...)
		case core.ItemSystem:
			for _, wl := range wrapText("· "+it.Text, contentW) {
				lines = append(lines, renderedLine{text: wl, style: a.styles.Info})
			}
		case core.ItemError:
			for _, wl := range wrapText("✕ "+it.Text, contentW) {
				lines = append(lines, renderedLine{text: wl, style: a.styles.Danger.Bold(true)})
			}
		}
	}

	total := len(lines)
	maxScroll := max(0, total-r.H)
	if v.scrollLines > maxScroll {
		v.scrollLines = maxScroll
	}
	start := max(0, total-r.H-v.scrollLines)
	end := min(total, start+r.H)

	for row := 0; row < end-start; row++ {
		rl := lines[start+row]
		if rl.style.GetBackground() == a.palette.Raised {
			a.fill(core.Rect{X: r.X, Y: r.Y + row, W: r.W - 1, H: 1}, rl.style)
		}
		a.put(r.X+1, r.Y+row, contentW, rl.text, rl.style)
	}
	a.drawScrollbar(r.X+r.W-1, r.Y, r.H, total, start, r.H)
}

func (a *App) renderSimpleMarkdown(md string, width int) []renderedLine {
	var out []renderedLine
	inCode := false
	for _, raw := range strings.Split(strings.ReplaceAll(md, "\r\n", "\n"), "\n") {
		trim := strings.TrimSpace(raw)
		if strings.HasPrefix(trim, "```") {
			inCode = !inCode
			lang := strings.TrimPrefix(trim, "```")
			if inCode && lang != "" {
				out = append(out, renderedLine{text: "  ── " + lang + " ──", style: a.styles.Muted})
			}
			continue
		}
		if inCode {
			for _, wl := range wrapText(raw, max(4, width-2)) {
				out = append(out, renderedLine{text: "  " + wl, style: a.styles.Surface.Foreground(a.palette.Info)})
			}
			continue
		}
		st := a.styles.Base
		line := raw
		switch {
		case strings.HasPrefix(trim, "### "):
			st = a.styles.Accent.Bold(true)
			line = strings.TrimPrefix(trim, "### ")
		case strings.HasPrefix(trim, "## "):
			st = a.styles.Accent.Bold(true)
			line = strings.TrimPrefix(trim, "## ")
		case strings.HasPrefix(trim, "# "):
			st = a.styles.Accent.Bold(true)
			line = strings.TrimPrefix(trim, "# ")
		case strings.HasPrefix(trim, "> "):
			st = a.styles.Muted.Italic(true)
		}
		for _, wl := range wrapText(line, width) {
			out = append(out, renderedLine{text: wl, style: st})
		}
	}
	return out
}

func (a *App) drawAgentWelcome(r core.Rect, snap core.AgentSnapshot) {
	cy := r.Y + max(1, (r.H-7)/2)
	lines := []struct {
		text string
		st   tcell.Style
	}{
		{"◆ dodo AI Workbench", a.styles.Accent.Bold(true)},
		{fmt.Sprintf("Agent: %s  ·  Mode: %s", snap.AgentName, snap.Mode), a.styles.Base},
		{"", a.styles.Base},
		{"Alt+T  Terminal    Alt+D  Diff Review    Alt+F  Files    (press again to hide)", a.styles.Muted},
		{"Alt+N  New Task    Alt+Shift+N  New Tab    Alt+, / Alt+.  Switch Tab    Ctrl+K  Commands", a.styles.Muted},
		{"Type below to start, or use /model, /agent, /apikey, @file", a.styles.Info},
	}
	for i, l := range lines {
		if cy+i >= r.Y+r.H {
			break
		}
		a.put(r.X+2, cy+i, max(0, r.W-4), fitLabel(l.text, max(0, r.W-4)), l.st)
	}
}

func (a *App) drawInlinePermission(r core.Rect, ag *core.AgentController, perm *core.PendingPermission) {
	a.fill(r, a.styles.Raised)
	g := a.glyphs()
	a.put(r.X, r.Y, r.W, strings.Repeat(g.h, r.W), a.styles.Warning)
	hdr := " ⚠ Permission Required: " + perm.Title
	a.put(r.X+1, r.Y+1, max(0, r.W-2), fitLabel(hdr, max(0, r.W-2)), a.styles.Raised.Foreground(a.palette.Warning).Bold(true))
	if perm.Detail != "" {
		a.put(r.X+2, r.Y+2, max(0, r.W-3), fitLabel(perm.Detail, max(0, r.W-3)), a.styles.Raised.Foreground(a.palette.Muted))
	}

	// Clickable action buttons on row r.Y+3
	bx := r.X + 2
	by := r.Y + 3
	for _, btn := range []struct {
		label    string
		decision string
		st       tcell.Style
	}{
		{" [a] Allow Once ", "allow_once", a.styles.AccentPill},
		{" [A] Always ", "allow_always", a.styles.Raised.Foreground(a.palette.Success).Bold(true)},
		{" [r] Reject ", "reject", a.styles.Raised.Foreground(a.palette.Danger).Bold(true)},
	} {
		w := displayWidth(btn.label)
		if bx+w < r.X+r.W {
			a.drawPill(bx, by, btn.label, btn.st)
			pid := perm.ID
			dec := btn.decision
			a.registerClick(core.Rect{X: bx, Y: by, W: w, H: 1}, func() {
				ag.ResolvePermission(pid, dec)
			})
			bx += w + 1
		}
	}
}

func (a *App) drawAgentComposer(r core.Rect, snap core.AgentSnapshot, v *agentPaneView, focused bool) {
	g := a.glyphs()
	divSt := a.styles.Border
	if focused {
		divSt = a.styles.BorderFocus
	}
	a.put(r.X, r.Y, r.W, strings.Repeat(g.h, r.W), divSt)

	inputAreaH := max(1, r.H-2)
	inputW := max(4, r.W-3)
	promptGlyph := "› "
	if a.ascii {
		promptGlyph = "> "
	}
	a.put(r.X+1, r.Y+1, 2, promptGlyph, a.styles.Accent.Bold(true))

	raw := string(v.input)
	if raw == "" {
		ph := "Ask dodo anything… (@file, /cmd, Tab mode)"
		if len(snap.Permissions) > 0 {
			ph = "Press a (Allow), A (Always), r (Reject) — or type a message"
		}
		a.put(r.X+3, r.Y+1, inputW, fitLabel(ph, inputW), a.styles.Muted)
		if focused && a.screen != nil && a.modal == nil {
			a.screen.ShowCursor(r.X+3, r.Y+1)
		}
	} else {
		wrapped := wrapText(raw, inputW)
		startRow := max(0, len(wrapped)-inputAreaH)
		for i := 0; i < min(inputAreaH, len(wrapped)-startRow); i++ {
			a.put(r.X+3, r.Y+1+i, inputW, wrapped[startRow+i], a.styles.Base)
		}
		if focused && a.screen != nil && a.modal == nil {
			before := wrapText(string(v.input[:v.cursor]), inputW)
			curRow := max(0, len(before)-1-startRow)
			if curRow >= inputAreaH {
				curRow = inputAreaH - 1
			}
			curCol := 0
			if len(before) > 0 {
				curCol = min(inputW, displayWidth(before[len(before)-1]))
			}
			a.screen.ShowCursor(r.X+3+curCol, r.Y+1+curRow)
		}
	}

	// Compact meta footer line
	footY := r.Y + r.H - 1
	meta := fmt.Sprintf("Tab:%s", snap.Mode)
	if snap.InputTokens+snap.OutputTokens > 0 {
		meta += fmt.Sprintf("  ·  %dk tok", (snap.InputTokens+snap.OutputTokens+500)/1000)
	}
	a.put(r.X+2, footY, max(0, r.W-4), fitLabel(meta, max(0, r.W-4)), a.styles.Muted)
}

func (a *App) drawAgentAutocomplete(compRect core.Rect, v *agentPaneView) {
	count := min(6, len(v.acItems))
	if count == 0 {
		return
	}
	popW := min(compRect.W-2, 54)
	popH := count + 2
	popY := max(1, compRect.Y-popH)
	popR := core.Rect{X: compRect.X + 1, Y: popY, W: popW, H: popH}
	a.fill(popR, a.styles.Raised)
	inner := a.drawPaneFrame(popR, "Complete ("+v.acMode+")", "", a.styles.Muted, true, 0)
	for i := 0; i < count; i++ {
		st := a.styles.Raised
		if i == v.acIdx {
			st = a.styles.Selection.Bold(true)
			a.fill(core.Rect{X: inner.X, Y: inner.Y + i, W: inner.W, H: 1}, st)
		}
		a.put(inner.X+1, inner.Y+i, max(0, inner.W-2), fitLabel(v.acItems[i], max(0, inner.W-2)), st)
	}
}

func (a *App) handleAgentKey(e *tcell.EventKey, name string) {
	ws := a.mgr.ActiveWorkspace()
	if ws == nil {
		return
	}
	p := ws.ActivePane()
	if p == nil || p.Agent == nil {
		return
	}
	v := a.agentView(p.ID)
	snap := p.Agent.Snapshot()

	// Scroll mode inside Agent transcript
	if a.focus == FocusAgentLog {
		switch name {
		case "escape", "i", "enter":
			a.focus = FocusAgentInput
		case "j", "down":
			v.scrollBy(-1)
		case "k", "up":
			v.scrollBy(1)
		case "pagedown", "ctrl+d":
			v.scrollBy(-10)
		case "pageup", "ctrl+u":
			v.scrollBy(10)
		case "g":
			// normalizeKey lowercases runes, so tell g (top) from G (bottom) by the raw string.
			if e.Str() == "G" {
				v.scrollLines = 0
			} else {
				v.scrollLines = 999999
			}
		case "shift+g":
			v.scrollLines = 0
		case "space":
			p.Agent.ToggleLatestCollapse()
		}
		return
	}

	// Autocomplete popup navigation when active
	if v.acMode != "" && len(v.acItems) > 0 {
		switch name {
		case "escape":
			v.acMode = ""
			v.acItems = nil
			return
		case "up":
			if v.acIdx > 0 {
				v.acIdx--
			}
			return
		case "down":
			if v.acIdx+1 < len(v.acItems) {
				v.acIdx++
			}
			return
		case "tab", "enter":
			a.acceptAgentAutocomplete(v)
			return
		}
	}

	// Inline permission single-key approval when composer is empty!
	if len(snap.Permissions) > 0 && len(v.input) == 0 {
		switch e.Str() {
		case "a":
			p.Agent.ResolvePermission(snap.Permissions[0].ID, "allow_once")
			a.Toast("Allowed once")
			return
		case "A":
			p.Agent.ResolvePermission(snap.Permissions[0].ID, "allow_always")
			a.Toast("Allowed always")
			return
		case "r":
			p.Agent.ResolvePermission(snap.Permissions[0].ID, "reject")
			a.Toast("Rejected")
			return
		}
		if name == "escape" {
			p.Agent.ResolvePermission(snap.Permissions[0].ID, "cancel")
			return
		}
	}

	switch name {
	case "escape":
		if len(v.input) > 0 {
			v.input = nil
			v.cursor = 0
		} else {
			a.focus = FocusAgentLog
		}
	case "ctrl+c":
		if snap.TurnActive {
			p.Agent.Cancel()
			a.Toast("Cancelled agent turn")
		} else {
			v.input = nil
			v.cursor = 0
		}
	case "tab":
		mode := p.Agent.CycleMode()
		a.Toast("Mode: " + mode)
	case "pageup":
		v.scrollBy(8)
	case "pagedown":
		v.scrollBy(-8)
	case "alt+enter", "shift+enter", "ctrl+j":
		v.insertText("\n")
		v.acMode = ""
	case "enter":
		a.submitAgentInput(ws, p, v)
	case "backspace":
		if v.cursor > 0 {
			v.input = append(v.input[:v.cursor-1], v.input[v.cursor:]...)
			v.cursor--
			a.refreshAgentAutocomplete(ws, v)
		}
	case "delete":
		if v.cursor < len(v.input) {
			v.input = append(v.input[:v.cursor], v.input[v.cursor+1:]...)
			a.refreshAgentAutocomplete(ws, v)
		}
	case "left":
		if v.cursor > 0 {
			v.cursor--
		}
	case "right":
		if v.cursor < len(v.input) {
			v.cursor++
		}
	case "home", "ctrl+a":
		v.cursor = 0
	case "end", "ctrl+e":
		v.cursor = len(v.input)
	case "ctrl+u":
		v.input = v.input[v.cursor:]
		v.cursor = 0
		v.acMode = ""
	case "up":
		if len(v.history) > 0 {
			if v.histIdx < 0 {
				v.histIdx = len(v.history) - 1
			} else if v.histIdx > 0 {
				v.histIdx--
			}
			v.input = []rune(v.history[v.histIdx])
			v.cursor = len(v.input)
		}
	case "down":
		if v.histIdx >= 0 {
			if v.histIdx+1 < len(v.history) {
				v.histIdx++
				v.input = []rune(v.history[v.histIdx])
			} else {
				v.histIdx = -1
				v.input = nil
			}
			v.cursor = len(v.input)
		}
	default:
		if s := e.Str(); s != "" && e.Modifiers()&(tcell.ModCtrl|tcell.ModAlt) == 0 {
			v.insertText(s)
			a.refreshAgentAutocomplete(ws, v)
		}
	}
}

func (a *App) refreshAgentAutocomplete(ws *core.Workspace, v *agentPaneView) {
	v.acMode = ""
	v.acItems = nil
	v.acIdx = 0
	before := string(v.input[:v.cursor])
	// Slash command completion at start of input
	if strings.HasPrefix(before, "/") && !strings.ContainsAny(before, " \t\n") {
		q := strings.ToLower(before)
		for _, c := range builtinSlashCmds {
			if strings.HasPrefix(c.name, q) {
				v.acItems = append(v.acItems, fmt.Sprintf("%-11s %s", c.name, c.desc))
			}
		}
		if len(v.acItems) > 0 {
			v.acMode = "/"
			v.acStart = 0
		}
		return
	}
	// @file completion anywhere in input
	if idx := strings.LastIndex(before, "@"); idx >= 0 {
		token := before[idx+1:]
		if !strings.ContainsAny(token, " \t\n") {
			q := strings.ToLower(token)
			for _, f := range ws.Files.AllFiles() {
				if q == "" || strings.Contains(strings.ToLower(f), q) {
					v.acItems = append(v.acItems, f)
					if len(v.acItems) >= 20 {
						break
					}
				}
			}
			if len(v.acItems) > 0 {
				v.acMode = "@"
				v.acStart = len([]rune(before[:idx]))
			}
		}
	}
}

func (a *App) acceptAgentAutocomplete(v *agentPaneView) {
	if v.acIdx < 0 || v.acIdx >= len(v.acItems) {
		v.acMode = ""
		return
	}
	chosen := v.acItems[v.acIdx]
	var replacement string
	if v.acMode == "/" {
		fields := strings.Fields(chosen)
		if len(fields) > 0 {
			replacement = fields[0] + " "
		}
	} else {
		replacement = "@" + chosen + " "
	}
	repRunes := []rune(replacement)
	out := make([]rune, 0, len(v.input)+len(repRunes))
	out = append(out, v.input[:v.acStart]...)
	out = append(out, repRunes...)
	out = append(out, v.input[v.cursor:]...)
	v.input = out
	v.cursor = v.acStart + len(repRunes)
	v.acMode = ""
	v.acItems = nil
}

func (a *App) submitAgentInput(ws *core.Workspace, p *core.Pane, v *agentPaneView) {
	raw := strings.TrimSpace(string(v.input))
	if raw == "" {
		return
	}
	v.history = append(v.history, raw)
	v.histIdx = -1
	v.input = nil
	v.cursor = 0
	v.acMode = ""
	v.scrollLines = 0

	// Handle built-in slash commands locally
	if strings.HasPrefix(raw, "/") {
		fields := strings.Fields(raw)
		cmd := strings.ToLower(fields[0])
		arg := strings.TrimSpace(strings.TrimPrefix(raw, fields[0]))
		switch cmd {
		case "/clear":
			p.Agent.Clear()
			a.Toast("Conversation cleared")
			return
		case "/mode":
			if arg != "" {
				_ = p.Agent.SetMode(arg)
				a.Toast("Mode: " + arg)
			} else {
				a.Toast("Mode: " + p.Agent.CycleMode())
			}
			return
		case "/agent":
			if arg != "" {
				if err := p.Agent.SwitchAgent(arg); err != nil {
					a.Toast(err.Error())
				}
			} else {
				a.openAgentPickerModal()
			}
			return
		case "/model":
			a.openModelPickerModal()
			return
		case "/apikey":
			a.openAPIKeyModal()
			return
		case "/theme":
			a.openThemePickerModal()
			return
		case "/worktree":
			a.openNewWorkspaceModal()
			return
		case "/rewind":
			go func() {
				msg, err := p.Agent.Rewind(context.Background())
				a.Post(func() {
					if err != nil {
						a.Toast(err.Error())
					} else {
						a.Toast(msg)
					}
				})
			}()
			return
		case "/compact":
			go func() {
				msg, err := p.Agent.Compact(context.Background())
				a.Post(func() {
					if err != nil {
						a.Toast(err.Error())
					} else {
						a.Toast(msg)
					}
				})
			}()
			return
		case "/help":
			p.Agent.AppendSystem("Shortcuts: Alt+T Terminal | Alt+D Diff | Alt+F Files (again = hide, kept alive) | Alt+A Agent | Alt+W Close Pane | Alt+N New Task | Alt+1..9 Switch Task | Alt+Shift+N New Tab | Alt+,/Alt+. Switch Tab | Alt+Shift+W Close Tab | Alt+Z Zoom | Alt+P Permissions | Ctrl+K Command Palette | Ctrl+P Quick Open | Ctrl+Space tmux prefix")
			return
		}
	}

	// Extract @file mentions as focusPaths
	var focusPaths []string
	for _, tok := range strings.Fields(raw) {
		if strings.HasPrefix(tok, "@") && len(tok) > 1 {
			pathPart := strings.TrimPrefix(tok, "@")
			if colon := strings.IndexByte(pathPart, ':'); colon > 0 {
				pathPart = pathPart[:colon]
			}
			focusPaths = append(focusPaths, pathPart)
		}
	}
	if err := p.Agent.Send(raw, focusPaths); err != nil {
		a.Toast(err.Error())
	}
}
