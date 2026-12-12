package tui

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"dodo/internal/core"
	"github.com/gdamore/tcell/v3"
)

type slashCmd struct {
	name string
	desc string
}

var builtinSlashCmds = []slashCmd{
	{"/mode", "Select or set mode: auto | plan | ask | review | bypass"},
	{"/bypass", "Switch to Bypass mode (skip confirmation prompts in workspace)"},
	{"/effort", "Set reasoning effort (off / low / medium / high / max)"},
	{"/thinking", "Set thinking display (stream_collapse / expanded / collapsed / hidden)"},
	{"/config", "Open Settings pane (Esc steps back one level)"},
	{"/hooks", "Detect installed harnesses & install/uninstall Agent hooks"},
	{"/inbox", "Open shared Agent Inbox (or /inbox [@agent] <msg> to send)"},
	{"/agent", "Switch agent (dodo / Claude Code / Codex / Gemini)"},
	{"/model", "Select LLM provider & model"},
	{"/apikey", "Configure LLM provider API key (0600 secrets)"},
	{"/sessions", "Browse and resume saved Native Agent sessions"},
	{"/worktree", "Create an isolated Git Worktree workspace"},
	{"/theme", "Switch color theme (dodo / dodo-paper / community)"},
	{"/rewind", "Roll back last (or specified) dodo checkpoint"},
	{"/compact", "Compact conversation context (/compact [focus])"},
	{"/clear", "Clear conversation and start fresh session"},
	{"/help", "Show unified keyboard shortcuts"},
}

type agentPaneView struct {
	cache           map[string]cachedBlock
	cacheWidth      int
	cachePalette    Palette
	cacheASCII      bool
	cacheTimestamps bool
	cacheThinking   string
	selected        string
	blocks          []string
	expanded        map[string]bool
	lastTotal       int
	jump            bool
	input           []rune
	cursor          int
	history         []string
	histIdx         int
	scrollLines     int // lines scrolled up from bottom (0 = pinned to bottom)

	// Autocomplete popup state (for '/' slash commands or '@' workspace files)
	acMode  string // "" | "/" | "@"
	acStart int    // rune index of trigger char
	acItems []string
	acIdx   int

	// Cached anchor hitboxes for composer footer dropdown triggers
	modeRect   core.Rect
	effortRect core.Rect
	modelRect  core.Rect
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
	if snap.Draft != "" {
		if d := p.Agent.TakeDraft(); d != "" {
			if len(v.input) > 0 {
				d += "\n"
			}
			v.input = append([]rune(d), v.input...)
			v.cursor += len([]rune(d))
			v.acMode = ""
			a.Toast("Unsent messages restored")
		}
	}

	title := "◆ " + snap.AgentName
	if a.ascii {
		title = "* " + snap.AgentName
	}
	if snap.Model != "" {
		title += "  /  " + snap.Model
	}
	if snap.Mode != "" {
		title += "   " + snap.Mode
	}

	badge, badgeSt := "", a.styles.Muted
	switch {
	case len(snap.Permissions) > 0:
		badge = fmt.Sprintf("⚠ perm(%d)", len(snap.Permissions))
		badgeSt = a.styles.WarningPill
	case snap.TurnActive:
		phase := snap.State
		if phase == "thinking" {
			for i := len(snap.Items) - 1; i >= 0; i-- {
				it := snap.Items[i]
				if it.Kind == core.ItemUser {
					break
				}
				if it.ToolStatus == "running" {
					phase = "running"
					break
				}
			}
		}
		badge = spinnerGlyph(a.animFrame, a.ascii) + " " + phase
		badgeSt = a.styles.Accent.Bold(true)
	case snap.State == "paused" || snap.State == "cancelled":
		badge = snap.State
		badgeSt = a.styles.Warning
	case snap.State == "completed":
		badge = "done"
		badgeSt = a.styles.Success
		if snap.Verification == "failed" || snap.Verification == "unverified" {
			badge = snap.Verification
			badgeSt = a.styles.Warning
		}
	case snap.State == "error":
		badge = "error"
		badgeSt = a.styles.Danger.Bold(true)
	}

	closable := ws != nil && len(ws.Layout.LeafIDs()) > 1
	inner := a.drawWorkbenchPaneFrame(r, title, badge, badgeSt, focused, closable, p.ID)
	if inner.W < 6 || inner.H < 4 {
		return
	}

	permH := 0
	if len(snap.Permissions) > 0 {
		detailLines := 1
		if d := strings.TrimSpace(snap.Permissions[0].Detail); d != "" {
			detailLines = min(3, max(1, len(wrapText(d, max(1, inner.W-3)))))
		}
		permH = min(3+detailLines, inner.H-3)
	}
	footerH := a.composerFooterHeight(inner.W, inner.H-permH, snap)
	extra := 0
	if (snap.Pending > 0 || len(mentions(string(v.input))) > 0) && inner.H-permH-footerH >= 6 {
		extra = 1
	}
	inputLines, _, _ := wrapComposerLines(v.input, v.cursor, max(1, inner.W-4))
	inputH := min(6, max(1, len(inputLines)), max(1, inner.H-permH-extra-footerH-2))
	composerH := inputH + 1 + footerH + extra
	planH := 0
	if len(snap.Plan) > 0 && inner.H-permH-composerH >= 6 {
		allDone := true
		for _, pe := range snap.Plan {
			if pe.Status != "completed" {
				allDone = false
				break
			}
		}
		if allDone {
			planH = 1
		} else {
			planH = min(4, len(snap.Plan)+1, inner.H-permH-composerH-4)
		}
	}
	transcriptH := max(0, inner.H-composerH-permH-planH)
	y := inner.Y
	if transcriptH > 0 {
		a.drawAgentTranscript(core.Rect{X: inner.X, Y: y, W: inner.W, H: transcriptH}, snap, v, p.Agent)
	}
	y += transcriptH
	if planH > 0 {
		a.drawPlanStrip(core.Rect{X: inner.X, Y: y, W: inner.W, H: planH}, snap)
		y += planH
	}
	// 3. Optional Inline Permission Approval Card
	if permH > 0 {
		a.drawInlinePermission(core.Rect{X: inner.X, Y: y, W: inner.W, H: permH}, p.Agent, snap.Permissions[0], len(snap.Permissions))
		y += permH
	}

	// 4. Multi-line Composer at bottom
	compRect := core.Rect{X: inner.X, Y: y, W: inner.W, H: composerH}
	a.drawAgentComposer(compRect, p.ID, p.Agent, snap, v, focused && a.focus == FocusAgentInput, extra, footerH)

	// 5. Optional Slash / @File Autocomplete Popup hovering just above Composer
	if focused && a.focus == FocusAgentInput && v.acMode != "" && len(v.acItems) > 0 {
		a.drawAgentAutocomplete(compRect, v)
	}
}

func (a *App) drawPlanStrip(r core.Rect, snap core.AgentSnapshot) {
	a.fill(r, a.styles.Surface)
	done, current := 0, 0
	for i, pe := range snap.Plan {
		if pe.Status == "completed" {
			done++
		}
		if pe.Status == "in_progress" {
			current = i
		}
	}
	if done == len(snap.Plan) {
		mark := "✓"
		if a.ascii {
			mark = "x"
		}
		a.put(r.X+1, r.Y, r.W-2, fmt.Sprintf("%s Progress  %d/%d completed", mark, done, len(snap.Plan)), a.styles.Surface.Foreground(a.palette.Success).Bold(true))
		return
	}
	a.put(r.X+1, r.Y, r.W-2, fmt.Sprintf("Progress   %d/%d", done, len(snap.Plan)), a.styles.Surface.Foreground(a.palette.Accent).Bold(true))
	row := r.Y + 1
	for _, pe := range snap.Plan[max(0, current-r.H+2):] {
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
		if a.ascii {
			mark = map[string]string{"✓": "x", "○": "-", "▸": ">"}[mark]
		}
		line := fmt.Sprintf(" %s %s", mark, pe.Content)
		a.put(r.X, row, r.W-1, fitLabel(line, r.W-1), st)
		row++
	}
}

func (a *App) drawAgentWelcome(r core.Rect, snap core.AgentSnapshot) {
	if a.modal != nil {
		return
	}
	x := r.X + max(1, (r.W-56)/2)
	y := r.Y + max(0, (r.H-8)/2)
	mark := "◆"
	if a.ascii {
		mark = "*"
	}
	a.put(x, y, r.X+r.W-x, mark+"  dodo", a.styles.Accent.Bold(true))
	if y+1 < r.Y+r.H {
		a.put(x, y+1, r.X+r.W-x, "Start a conversation in this workspace", a.styles.Base.Bold(true))
	}
	for i, row := range [][2]string{
		{"@file", "Attach a file or line range"},
		{"/model", "Choose a provider and model"},
		{"Tab", "Change mode · " + snap.Mode},
		{"Esc / y", "Scroll transcript & copy reply"},
		{"Ctrl+O", "Toggle latest thinking block"},
		{"Ctrl+K", "Browse commands"},
	} {
		yy := y + 3 + i
		if yy >= r.Y+r.H {
			break
		}
		a.put(x, yy, min(10, r.X+r.W-x), row[0], a.styles.Info)
		a.put(x+11, yy, r.X+r.W-x-12, row[1], a.styles.Muted)
	}
}

func (a *App) drawInlinePermission(r core.Rect, ag *core.AgentController, perm *core.PendingPermission, totalPerms int) {
	a.fill(r, a.styles.Raised)
	if r.H < 4 {
		a.put(r.X, r.Y, r.W, fitLabel(perm.Title, r.W), a.styles.Warning)
		return
	}
	g := a.glyphs()
	a.put(r.X, r.Y, r.W, strings.Repeat(g.h, r.W), a.styles.Warning)
	countSuffix := ""
	if totalPerms > 1 {
		countSuffix = fmt.Sprintf(" (1/%d)", totalPerms)
	}
	hdr := " ⚠ Permission Required" + countSuffix + ": " + perm.Title
	a.put(r.X+1, r.Y+1, max(0, r.W-2), fitLabel(hdr, max(0, r.W-2)), a.styles.Raised.Foreground(a.palette.Warning).Bold(true))
	detailRows := max(1, r.H-3)
	if perm.Detail != "" {
		wrapped := wrapText(strings.TrimSpace(perm.Detail), max(1, r.W-3))
		for i := 0; i < min(detailRows, len(wrapped)); i++ {
			line := wrapped[i]
			if i == detailRows-1 && len(wrapped) > detailRows {
				line = fitLabel(line+"…", max(1, r.W-3))
			}
			a.put(r.X+2, r.Y+2+i, max(0, r.W-3), line, a.styles.Raised.Foreground(a.palette.Muted))
		}
	}

	// Clickable action buttons on last row of permission card
	bx := r.X + 2
	by := r.Y + r.H - 1
	for _, btn := range []struct {
		label    string
		decision string
		st       tcell.Style
	}{
		{" [a] Allow Once ", "allow_once", a.styles.AccentPill},
		{" [A] Always ", "allow_always", a.styles.Raised.Foreground(a.palette.Success).Bold(true)},
		{" [r] Reject ", "reject", a.styles.Raised.Foreground(a.palette.Danger).Bold(true)},
	} {
		if btn.decision == "allow_always" && !perm.CanAlways() {
			continue
		}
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

func anchorPtr(r core.Rect) *core.Rect {
	if r.W <= 0 || r.H <= 0 {
		return nil
	}
	c := r
	return &c
}

func (a *App) drawAgentComposer(r core.Rect, paneID int, ag *core.AgentController, snap core.AgentSnapshot, v *agentPaneView, focused bool, extra, footerH int) {
	if footerH < 1 {
		footerH = 1
	}
	v.modeRect = core.Rect{}
	v.effortRect = core.Rect{}
	v.modelRect = core.Rect{}
	g := a.glyphs()
	divSt := a.styles.Border
	if focused {
		divSt = a.styles.BorderFocus
	}
	a.put(r.X, r.Y, r.W, strings.Repeat(g.h, r.W), divSt)

	if extra > 0 {
		x := r.X + 1
		if snap.Pending > 0 {
			x += a.drawPill(x, r.Y+1, fitLabel(fmt.Sprintf(" %d queued ", snap.Pending), r.W-2), a.styles.AccentPill) + 1
		}
		if len(snap.Queued) > 0 && x < r.X+r.W-8 {
			width := max(1, r.X+r.W-x-2)
			if len(mentions(string(v.input))) > 0 {
				width /= 2
			}
			x += a.put(x, r.Y+1, width, fitLabel(strings.Join(snap.Queued, "   /   "), width), a.styles.Muted) + 1
		}
		for _, m := range mentions(string(v.input)) {
			if r.X+r.W-x < 6 {
				break
			}
			label := fitLabel(" @"+m+" × ", r.X+r.W-x-1)
			w := a.drawPill(x, r.Y+1, label, a.styles.Selection)
			a.registerClick(core.Rect{X: x, Y: r.Y + 1, W: w, H: 1}, func() { v.removeMention(m) })
			x += w + 1
		}
		r.Y++
		r.H--
	}
	inputAreaH := max(1, r.H-1-footerH)
	a.fill(core.Rect{X: r.X, Y: r.Y + 1, W: r.W, H: inputAreaH}, a.styles.Surface)
	inputW := max(1, r.W-4)
	promptGlyph := "› "
	if a.ascii {
		promptGlyph = "> "
	}
	a.put(r.X+1, r.Y+1, 2, promptGlyph, a.styles.Accent.Bold(true))

	raw := string(v.input)
	if raw == "" {
		ph := "Ask dodo anything…   @ file   / commands"
		if snap.IsNative && snap.TurnActive {
			ph = "Enter to steer   Ctrl+G to queue   Ctrl+C to stop"
		}
		if len(snap.Permissions) > 0 {
			if snap.Permissions[0].CanAlways() {
				ph = "a  Allow once    A  Always    r  Reject    Esc  Cancel"
			} else {
				ph = "a  Allow once    r  Reject    Esc  Cancel"
			}
		}
		a.put(r.X+3, r.Y+1, inputW, fitLabel(ph, inputW), a.styles.Muted)
		if focused && a.screen != nil && a.modal == nil {
			a.screen.ShowCursor(r.X+3, r.Y+1)
		}
	} else {
		wrapped, curLineIdx, curCol := wrapComposerLines(v.input, v.cursor, inputW)
		startRow := max(0, len(wrapped)-inputAreaH)
		if curLineIdx < startRow {
			startRow = curLineIdx
		} else if curLineIdx >= startRow+inputAreaH {
			startRow = curLineIdx - inputAreaH + 1
		}
		for i := 0; i < min(inputAreaH, len(wrapped)-startRow); i++ {
			a.put(r.X+3, r.Y+1+i, inputW, wrapped[startRow+i], a.styles.Surface)
		}
		if focused && a.screen != nil && a.modal == nil {
			curRow := max(0, min(inputAreaH-1, curLineIdx-startRow))
			a.screen.ShowCursor(r.X+3+min(inputW, curCol), r.Y+1+curRow)
		}
	}

	// Interactive footer: single line by default (Mode · Effort · CTX · CACHE · Tokens · Cost · Model).
	// Only splits into 2 lines (footerH >= 2) when horizontal space is too narrow to fit full bars inline.
	showMeters := hasUsageMeters(snap)
	metaY := r.Y + r.H - footerH
	fx := r.X + 2
	maxFX := r.X + r.W - 2
	availW := max(0, maxFX-fx)
	caret := " ▾"
	if a.ascii {
		caret = " v"
	}
	focusThisPane := func() {
		if paneID > 0 && a.mgr.FocusPane(paneID) {
			a.SyncFocusWithActivePane()
		}
	}
	putSeg := func(text string, st tcell.Style, onClick func(core.Rect)) core.Rect {
		if text == "" || fx >= maxFX {
			return core.Rect{}
		}
		avail := maxFX - fx
		drawn := fitLabel(text, avail)
		dw := displayWidth(drawn)
		if dw <= 0 {
			return core.Rect{}
		}
		segRect := core.Rect{X: fx, Y: metaY, W: dw, H: 1}
		a.put(fx, metaY, dw, drawn, st)
		if onClick != nil {
			a.registerClick(segRect, func() { onClick(segRect) })
		}
		fx += dw
		return segRect
	}
	wideSep, compactSep := "  ·  ", " · "
	if a.ascii {
		wideSep, compactSep = "  |  ", " | "
	}
	sepStr := wideSep
	inlineBarW := 10
	if footerH == 1 && showMeters {
		if a.composerSingleLineWidth(snap, wideSep, 10) <= availW {
			sepStr = wideSep
			inlineBarW = 10
		} else if a.composerSingleLineWidth(snap, compactSep, 10) <= availW {
			sepStr = compactSep
			inlineBarW = 10
		} else {
			sepStr = compactSep
			inlineBarW = 0
			for _, bw := range []int{6, 4} {
				if a.composerSingleLineWidth(snap, compactSep, bw) <= availW {
					inlineBarW = bw
					break
				}
			}
		}
	}
	putSep := func() {
		if fx > r.X+2 && fx+displayWidth(sepStr) < maxFX {
			putSeg(sepStr, a.styles.Muted, nil)
		}
	}
	if snap.Mode != "" {
		modeSt := a.styles.Muted
		if snap.Mode == "bypass" {
			modeSt = a.styles.Warning.Bold(true)
		}
		v.modeRect = putSeg(snap.Mode+caret, modeSt, func(rect core.Rect) {
			focusThisPane()
			target := ag
			if target == nil {
				target = a.activeAgent()
			}
			a.openModeDropdown(target, &rect)
		})
	}
	if snap.IsNative {
		effortLbl := snap.ReasoningEffort
		if effortLbl == "" {
			effortLbl = "effort:default"
		} else {
			effortLbl = "effort:" + effortLbl
		}
		putSep()
		st := a.styles.Muted
		if snap.ReasoningEffort != "" && snap.ReasoningEffort != "off" {
			st = a.styles.Info
		}
		v.effortRect = putSeg(effortLbl+caret, st, func(rect core.Rect) {
			focusThisPane()
			a.openEffortDropdown(rect)
		})
	}
	if footerH == 1 && showMeters {
		for _, m := range a.buildUsageMeters(snap) {
			putSep()
			if fx >= maxFX {
				break
			}
			fx = a.drawUsageMeter(fx, metaY, maxFX, inlineBarW, m)
		}
	}
	if n := snap.InputTokens + snap.OutputTokens; n > 0 {
		putSep()
		putSeg(formatCompactTokens(n)+" tok", a.styles.Muted, nil)
	}
	if snap.HasPricing && snap.CostUSD > 0 {
		putSep()
		if snap.CostUSD < 0.0001 {
			putSeg("<$0.0001", a.styles.Muted, nil)
		} else {
			putSeg(fmt.Sprintf("~$%.4f", snap.CostUSD), a.styles.Muted, nil)
		}
	}
	if snap.Model != "" {
		putSep()
		v.modelRect = putSeg(snap.Model+caret, a.styles.Muted, func(rect core.Rect) {
			focusThisPane()
			a.openModelDropdown(rect)
		})
	}
	if footerH >= 2 && showMeters {
		a.drawUsageMetersRow(r.X+2, r.Y+r.H-1, maxFX, snap)
	}
}

// composerFooterHeight keeps CTX/CACHE inline with effort on one row whenever
// full 10-cell gauges fit horizontally, wrapping to 2 rows only when narrow.
func (a *App) composerFooterHeight(innerW, availH int, snap core.AgentSnapshot) int {
	if !hasUsageMeters(snap) || availH < 6 {
		return 1
	}
	availW := max(0, innerW-4)
	compactSep := " · "
	if a.ascii {
		compactSep = " | "
	}
	if a.composerSingleLineWidth(snap, compactSep, 10) <= availW {
		return 1
	}
	return 2
}

func (a *App) composerSingleLineWidth(snap core.AgentSnapshot, sep string, barW int) int {
	caret := " ▾"
	if a.ascii {
		caret = " v"
	}
	sepW := displayWidth(sep)
	w := 0
	add := func(segW int) {
		if segW <= 0 {
			return
		}
		if w > 0 {
			w += sepW
		}
		w += segW
	}
	if snap.Mode != "" {
		add(displayWidth(snap.Mode + caret))
	}
	if snap.IsNative {
		effortLbl := "effort:default"
		if snap.ReasoningEffort != "" {
			effortLbl = "effort:" + snap.ReasoningEffort
		}
		add(displayWidth(effortLbl + caret))
	}
	for _, m := range a.buildUsageMeters(snap) {
		add(m.displayWidth(barW))
	}
	if n := snap.InputTokens + snap.OutputTokens; n > 0 {
		add(displayWidth(formatCompactTokens(n) + " tok"))
	}
	if snap.HasPricing && snap.CostUSD > 0 {
		if snap.CostUSD < 0.0001 {
			add(displayWidth("<$0.0001"))
		} else {
			add(displayWidth(fmt.Sprintf("~$%.4f", snap.CostUSD)))
		}
	}
	if snap.Model != "" {
		add(displayWidth(snap.Model + caret))
	}
	return w
}

type usageMeter struct {
	label   string
	used    int
	total   int
	hasBar  bool
	labelSt tcell.Style
	fillSt  tcell.Style
	trackSt tcell.Style
	pctSt   tcell.Style
	fracSt  tcell.Style
}

func hasUsageMeters(snap core.AgentSnapshot) bool {
	return snap.ContextWindow > 0 || snap.LastPrompt > 0 || snap.LastCacheRead > 0
}

func formatCompactTokens(n int) string {
	if n <= 0 {
		return "0"
	}
	if n >= 999_500 {
		s := fmt.Sprintf("%.1f", float64(n)/1_000_000)
		return strings.TrimSuffix(s, ".0") + "M"
	}
	if n >= 100_000 {
		return fmt.Sprintf("%dk", (n+500)/1000)
	}
	if n >= 1000 {
		s := fmt.Sprintf("%.1f", float64(n)/1000)
		return strings.TrimSuffix(s, ".0") + "k"
	}
	return fmt.Sprintf("%d", n)
}

func usageGaugePercentAndFill(used, total, barW int) (pct, filled int) {
	if used <= 0 || total <= 0 {
		return 0, 0
	}
	pct = (used*100 + total/2) / total
	if used < total && pct >= 100 {
		pct = 99
	} else if pct > 100 {
		pct = 100
	}
	if barW <= 0 {
		return pct, 0
	}
	filled = (used*barW + total/2) / total
	if used < total && filled >= barW {
		filled = barW - 1
	} else if used >= total {
		filled = barW
	}
	return pct, filled
}

func (m usageMeter) displayWidth(barW int) int {
	if !m.hasBar {
		return len(m.label) + 1 + len(formatCompactTokens(m.used))
	}
	pct, _ := usageGaugePercentAndFill(m.used, m.total, barW)
	w := len(m.label) + 1
	if barW > 0 {
		w += barW + 1
	}
	w += len(fmt.Sprintf("%d%%", pct)) + 1 + len(formatCompactTokens(m.used)) + 1 + len(formatCompactTokens(m.total))
	return w
}

func (a *App) buildUsageMeters(snap core.AgentSnapshot) []usageMeter {
	var meters []usageMeter

	// Context window occupancy gauge (CTX ░░░░░░░░░░ 0% 0/1M).
	if snap.ContextWindow > 0 || snap.LastPrompt > 0 {
		ctxMeter := usageMeter{
			label:   "CTX",
			used:    snap.LastPrompt,
			total:   snap.ContextWindow,
			hasBar:  snap.ContextWindow > 0,
			labelSt: a.styles.Muted,
			fillSt:  a.styles.Accent,
			trackSt: a.styles.Muted,
			pctSt:   a.styles.Muted,
			fracSt:  a.styles.Muted,
		}
		if ctxMeter.hasBar && ctxMeter.used > 0 {
			pct, _ := usageGaugePercentAndFill(ctxMeter.used, ctxMeter.total, 10)
			switch {
			case pct >= 90:
				ctxMeter.labelSt = a.styles.Danger.Bold(true)
				ctxMeter.fillSt = a.styles.Danger
				ctxMeter.pctSt = a.styles.Danger.Bold(true)
				ctxMeter.fracSt = a.styles.Danger
			case pct >= 75:
				ctxMeter.labelSt = a.styles.Warning
				ctxMeter.fillSt = a.styles.Warning
				ctxMeter.pctSt = a.styles.Warning
				ctxMeter.fracSt = a.styles.Warning
			default:
				ctxMeter.pctSt = a.styles.Base
			}
		}
		meters = append(meters, ctxMeter)
	}

	// KV prompt cache gauge (CACHE █████████░ 93% 78k/84k).
	cacheMeter := usageMeter{
		label:   "CACHE",
		used:    snap.LastCacheRead,
		total:   snap.LastPrompt,
		hasBar:  true,
		labelSt: a.styles.Muted,
		fillSt:  a.styles.Muted,
		trackSt: a.styles.Muted,
		pctSt:   a.styles.Muted,
		fracSt:  a.styles.Muted,
	}
	if cacheMeter.total > 0 && cacheMeter.used > 0 {
		pct, _ := usageGaugePercentAndFill(cacheMeter.used, cacheMeter.total, 10)
		if pct >= 50 {
			cacheMeter.fillSt = a.styles.Success
			cacheMeter.pctSt = a.styles.Success
		} else {
			cacheMeter.fillSt = a.styles.Info
			cacheMeter.pctSt = a.styles.Info
		}
	}
	meters = append(meters, cacheMeter)

	return meters
}

func (a *App) drawUsageMetersRow(startX, y, maxX int, snap core.AgentSnapshot) {
	avail := maxX - startX
	if avail <= 0 {
		return
	}
	meters := a.buildUsageMeters(snap)
	if len(meters) == 0 {
		return
	}

	wideSep := "  ·  "
	if a.ascii {
		wideSep = "  |  "
	}
	tightSep := "  "

	totalWidth := func(barW int, sep string) int {
		w := 0
		for i, m := range meters {
			if i > 0 {
				w += displayWidth(sep)
			}
			w += m.displayWidth(barW)
		}
		return w
	}

	barW, sep := 0, tightSep
	for _, cand := range []struct {
		barW int
		sep  string
	}{
		{10, wideSep},
		{10, tightSep},
		{6, tightSep},
		{4, tightSep},
		{0, tightSep},
	} {
		if totalWidth(cand.barW, cand.sep) <= avail {
			barW, sep = cand.barW, cand.sep
			break
		}
	}

	x := startX
	for i, m := range meters {
		if i > 0 {
			if x >= maxX {
				break
			}
			x += a.put(x, y, maxX-x, sep, a.styles.Muted)
		}
		x = a.drawUsageMeter(x, y, maxX, barW, m)
	}
}

func (a *App) drawUsageMeter(x, y, maxX, barW int, m usageMeter) int {
	put := func(s string, st tcell.Style) {
		if x >= maxX || s == "" {
			return
		}
		x += a.put(x, y, maxX-x, s, st)
	}
	put(m.label, m.labelSt)
	if !m.hasBar {
		put(" "+formatCompactTokens(m.used), m.fracSt)
		return x
	}
	pct, filled := usageGaugePercentAndFill(m.used, m.total, barW)
	if barW > 0 {
		fillGlyph, emptyGlyph := "█", "░"
		if a.ascii {
			fillGlyph, emptyGlyph = "#", "-"
		}
		put(" ", m.trackSt)
		if filled > 0 {
			put(strings.Repeat(fillGlyph, filled), m.fillSt)
		}
		if rem := barW - filled; rem > 0 {
			put(strings.Repeat(emptyGlyph, rem), m.trackSt)
		}
	}
	put(fmt.Sprintf(" %d%%", pct), m.pctSt)
	put(" "+formatCompactTokens(m.used)+"/"+formatCompactTokens(m.total), m.fracSt)
	return x
}

func (a *App) drawAgentAutocomplete(compRect core.Rect, v *agentPaneView) {
	count := min(6, len(v.acItems), compRect.Y-3)
	if count <= 0 {
		return
	}
	popW := min(compRect.W-2, 54)
	popH := count + 2
	popY := max(1, compRect.Y-popH)
	popR := core.Rect{X: compRect.X + 1, Y: popY, W: popW, H: popH}
	a.fill(popR, a.styles.Raised)
	inner := a.drawPaneFrame(popR, "Complete ("+v.acMode+")", "", a.styles.Muted, true, 0)
	start := max(0, v.acIdx-count+1)
	for i := 0; i < count; i++ {
		st := a.styles.Raised
		if i+start == v.acIdx {
			st = a.styles.Selection.Bold(true)
			a.fill(core.Rect{X: inner.X, Y: inner.Y + i, W: inner.W, H: 1}, st)
		}
		a.put(inner.X+1, inner.Y+i, max(0, inner.W-2), fitLabel(v.acItems[start+i], max(0, inner.W-2)), st)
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
				v.selected = ""
				return
			}
			v.scrollLines = 999999
		case "shift+g":
			v.scrollLines = 0
			v.selected = ""
		case "space":
			if (v.selected == "" || !v.hasBlock(v.selected)) && len(v.blocks) > 0 {
				v.selected = v.blocks[len(v.blocks)-1]
			}
			v.toggle(p.Agent, v.selected)
		case "[", "]":
			v.selectBlock(name)
		case "y":
			a.yankAgentSelection(snap, v, e.Str() == "Y")
		case "shift+y":
			a.yankAgentSelection(snap, v, true)
		case "ctrl+o":
			if !p.Agent.ToggleLatestThinking() {
				a.Toast("No thinking or tool blocks to toggle")
			}
		case "t":
			expanded, count := p.Agent.ToggleAllThinking()
			if count == 0 {
				a.Toast("No thinking blocks in this conversation")
			} else if expanded {
				a.Toast(fmt.Sprintf("Expanded %d thinking block(s)", count))
			} else {
				a.Toast(fmt.Sprintf("Collapsed %d thinking block(s)", count))
			}
		case "ctrl+c":
			p.Agent.Cancel()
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
			if !p.Agent.ResolvePermission(snap.Permissions[0].ID, "allow_always") {
				a.Toast("Only one-time approval is available")
				return
			}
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
		a.focus = FocusAgentLog
	case "ctrl+o":
		if !p.Agent.ToggleLatestThinking() {
			a.Toast("No thinking or tool blocks to toggle")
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
		a.changeMode(p.Agent, "")
	case "pageup":
		v.scrollBy(8)
	case "pagedown":
		v.scrollBy(-8)
	case "alt+enter", "shift+enter", "ctrl+j":
		v.insertText("\n")
		v.acMode = ""
	case "ctrl+g":
		if snap.TurnActive && snap.IsNative {
			a.submitAgentInput(ws, p, v, true)
		}
	case "enter":
		a.submitAgentInput(ws, p, v, false)
	case "backspace":
		if v.cursor > 0 {
			prev := prevGraphemeBoundary(v.input, v.cursor)
			v.input = append(v.input[:prev], v.input[v.cursor:]...)
			v.cursor = prev
			a.refreshAgentAutocomplete(ws, v)
		}
	case "delete":
		if v.cursor < len(v.input) {
			next := nextGraphemeBoundary(v.input, v.cursor)
			v.input = append(v.input[:v.cursor], v.input[next:]...)
			a.refreshAgentAutocomplete(ws, v)
		}
	case "left":
		if v.cursor > 0 {
			v.cursor = prevGraphemeBoundary(v.input, v.cursor)
		}
	case "right":
		if v.cursor < len(v.input) {
			v.cursor = nextGraphemeBoundary(v.input, v.cursor)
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
		if moveComposerCursorLine(v, -1) {
			return
		}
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
		if moveComposerCursorLine(v, 1) {
			return
		}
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
	// Slash command completion at start of input (TUI + Harness + Skills + MCP Prompts)
	if strings.HasPrefix(before, "/") && !strings.ContainsAny(before, " \t\n") {
		q := strings.ToLower(before)
		seen := map[string]bool{}
		all := make([]slashCmd, 0, len(builtinSlashCmds)+16)
		for _, c := range builtinSlashCmds {
			seen[strings.ToLower(c.name)] = true
			all = append(all, c)
		}
		if p := ws.ActivePane(); p != nil && p.Agent != nil {
			for _, hc := range p.Agent.AvailableSlashCommands() {
				key := strings.ToLower(hc.Name)
				if seen[key] {
					continue
				}
				seen[key] = true
				all = append(all, slashCmd{name: hc.Name, desc: hc.Description})
			}
		}
		for _, c := range all {
			if strings.ToLower(c.name) == q {
				return
			}
			if strings.HasPrefix(strings.ToLower(c.name), q) {
				v.acItems = append(v.acItems, fmt.Sprintf("%-13s %s", c.name, c.desc))
				if len(v.acItems) >= 24 {
					break
				}
			}
		}
		if len(v.acItems) > 0 {
			v.acMode = "/"
			v.acStart = 0
		}
		return
	}
	// @file completion anywhere in input
	if idx := strings.LastIndex(before, "@"); idx == 0 || (idx > 0 && strings.ContainsAny(before[idx-1:idx], " \t\n")) {
		token := before[idx+1:]
		if !strings.ContainsAny(token, " \t\n") {
			q := strings.ToLower(token)
			for _, f := range ws.Files.AllFiles() {
				if token == f {
					v.acItems = nil
					return
				}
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
		replacement = mentionPath(chosen) + " "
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

func (a *App) submitAgentInput(ws *core.Workspace, p *core.Pane, v *agentPaneView, follow bool) {
	raw := strings.TrimSpace(string(v.input))
	if raw == "" {
		return
	}
	accepted := true
	defer func() {
		if !accepted {
			return
		}
		v.history = append(v.history, raw)
		v.histIdx = -1
		v.input = nil
		v.cursor = 0
		v.acMode = ""
		v.scrollLines = 0
	}()
	snap := p.Agent.Snapshot()
	if snap.TurnActive && strings.HasPrefix(raw, "/") {
		a.Toast("Wait for this turn before running a command")
		accepted = false
		return
	}
	// Handle built-in slash commands locally
	if strings.HasPrefix(raw, "/") {
		fields := strings.Fields(raw)
		cmd := strings.ToLower(fields[0])
		arg := strings.TrimSpace(strings.TrimPrefix(raw, fields[0]))
		switch cmd {
		case "/clear":
			if err := p.Agent.Clear(); err != nil {
				accepted = false
				a.Toast(err.Error())
				return
			}
			a.Toast("Conversation cleared")
			return
		case "/mode":
			if arg == "" {
				a.openModeDropdown(p.Agent, anchorPtr(v.modeRect))
			} else {
				accepted = a.changeMode(p.Agent, arg)
			}
			return
		case "/bypass":
			accepted = a.changeMode(p.Agent, "bypass")
			return
		case "/effort":
			if arg != "" {
				a.applyEffortPreference(p.Agent, arg)
			} else {
				a.openEffortPicker(anchorPtr(v.effortRect))
			}
			return
		case "/thinking":
			if arg != "" {
				a.applyThinkingDisplayPreference(p.Agent, arg)
			} else {
				a.openThinkingDisplayModal()
			}
			return
		case "/config", "/settings":
			a.openConfigPane()
			return
		case "/hooks", "/hook":
			a.openHooksConfigPane()
			return
		case "/inbox":
			if strings.TrimSpace(arg) != "" {
				a.postHumanInboxText(arg)
			} else {
				a.openInboxModal()
			}
			return
		case "/sessions", "/resume":
			if arg != "" {
				if err := p.Agent.ResumeSession(arg); err != nil {
					accepted = false
					a.Toast(err.Error())
				} else {
					a.Toast("Resumed session " + arg)
				}
			} else {
				a.openSessionsModal()
			}
			return
		case "/agent":
			if arg != "" {
				if err := p.Agent.SwitchAgent(arg); err != nil {
					accepted = false
					a.Toast(err.Error())
				}
			} else {
				a.openAgentPickerModal()
			}
			return
		case "/model":
			a.openModelPickerWithRemote("", nil, anchorPtr(v.modelRect))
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
			targetID := arg
			go func() {
				msg, err := p.Agent.RewindTo(context.Background(), targetID)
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
			focusArg := arg
			go func() {
				msg, err := p.Agent.CompactWithFocus(context.Background(), focusArg)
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
			p.Agent.AppendSystem("Shortcuts: Alt+T Terminal | Alt+D Diff | Alt+F Files (again = hide, kept alive) | Alt+A Agent | Alt+W Close Pane | Alt+N New Workspace | Alt+1..9 Switch Workspace | Alt+Shift+N New Tab | Alt+,/Alt+. Switch Tab | Alt+Shift+W Close Tab | Alt+Z Zoom | Alt+P Permissions | Ctrl+K Command Palette | Ctrl+P Quick Open | Ctrl+Space tmux prefix")
			return
		}
	}

	refs := mentions(raw)
	var err error
	if snap.TurnActive && snap.IsNative {
		err = p.Agent.Queue(raw, refs, follow)
	} else {
		err = p.Agent.Send(raw, refs)
	}
	if err != nil {
		accepted = false
		a.Toast(err.Error())
	}
}

func (a *App) changeMode(ag *core.AgentController, mode string) bool {
	var err error
	if mode == "" {
		mode, err = ag.CycleMode()
	} else {
		err = ag.SetMode(mode)
	}
	if err != nil {
		a.Toast(err.Error())
		return false
	}
	a.Toast("Mode: " + mode)
	return true
}

var refToken = regexp.MustCompile(`(?:^|\s)@(?:"([^"]+)"([^\s]*)|([^\s"]+))`)

func mentionPath(path string) string {
	if strings.ContainsAny(path, " \t") {
		return "@\"" + path + "\""
	}
	return "@" + path
}

func mentions(text string) []string {
	var out []string
	for _, m := range refToken.FindAllStringSubmatch(text, -1) {
		out = append(out, m[1]+m[2]+m[3])
	}
	return out
}
func (v *agentPaneView) removeMention(ref string) {
	text := string(v.input)
	for _, m := range refToken.FindAllStringIndex(text, -1) {
		token := text[m[0]:m[1]]
		if mentions(token)[0] == ref {
			v.input = []rune(text[:m[0]] + text[m[1]:])
			v.cursor = len(v.input)
			v.acMode = ""
			return
		}
	}
}

// moveComposerCursorLine moves the cursor up (delta=-1) or down (delta=+1) within
// a multi-line draft. Returns false when already on the boundary line so Up/Down
// can fall through to command history navigation.
func moveComposerCursorLine(v *agentPaneView, delta int) bool {
	if len(v.input) == 0 {
		return false
	}
	// Compute line start rune offsets.
	starts := []int{0}
	for i, r := range v.input {
		if r == '\n' {
			starts = append(starts, i+1)
		}
	}
	if len(starts) <= 1 {
		return false
	}
	lineIdx := 0
	for i, st := range starts {
		if st <= v.cursor {
			lineIdx = i
		} else {
			break
		}
	}
	target := lineIdx + delta
	if target < 0 || target >= len(starts) {
		return false
	}
	col := v.cursor - starts[lineIdx]
	nextStart := starts[target]
	nextEnd := len(v.input)
	if target+1 < len(starts) {
		nextEnd = starts[target+1] - 1 // exclude '\n'
	}
	v.cursor = snapGraphemeBoundary(v.input, min(nextEnd, nextStart+col))
	return true
}

func (a *App) copyToClipboard(text, label string) {
	if text == "" {
		return
	}
	_ = a.clip.Write(text)
	lines := strings.Count(text, "\n") + 1
	if lines > 1 {
		a.Toast(fmt.Sprintf("Copied %s (%d lines)", label, lines))
	} else {
		a.Toast(fmt.Sprintf("Copied %s (%d chars)", label, len([]rune(text))))
	}
}

func (a *App) yankAgentSelection(snap core.AgentSnapshot, v *agentPaneView, codeOnly bool) {
	if codeOnly {
		for i := len(snap.Items) - 1; i >= 0; i-- {
			it := snap.Items[i]
			if it.Kind != core.ItemAssistant {
				continue
			}
			if lang, code, ok := extractLastCodeBlock(it.Text); ok && code != "" {
				lbl := "code block"
				if lang != "" {
					lbl = lang + " code block"
				}
				a.copyToClipboard(code, lbl)
				return
			}
		}
		a.Toast("No code block found to copy")
		return
	}

	if v.selected != "" {
		if strings.HasPrefix(v.selected, "group:") {
			firstID := strings.TrimPrefix(v.selected, "group:")
			thinkMode := a.effectiveThinkingDisplay(snap)
			var lines []string
			for i, it := range snap.Items {
				if it.ID != firstID {
					continue
				}
				end, explores, _, _ := explorationGroupRange(snap.Items, i, thinkMode)
				if explores >= 2 {
					for _, member := range snap.Items[i:end] {
						if !exploration(member) {
							continue
						}
						title := member.Title
						if title == "" {
							title = member.ToolName
						}
						lines = append(lines, title)
					}
				}
				break
			}
			if len(lines) > 0 {
				a.copyToClipboard(strings.Join(lines, "\n"), "explored summary")
				return
			}
		} else {
			for _, it := range snap.Items {
				if it.ID != v.selected {
					continue
				}
				switch it.Kind {
				case core.ItemThinking:
					if strings.TrimSpace(it.Text) != "" {
						a.copyToClipboard(strings.TrimSpace(it.Text), "thinking block")
						return
					}
				case core.ItemToolCall:
					var parts []string
					if it.Title != "" {
						parts = append(parts, it.Title)
					}
					if strings.TrimSpace(it.Args) != "" {
						parts = append(parts, strings.TrimSpace(it.Args))
					}
					if strings.TrimSpace(it.Detail) != "" {
						parts = append(parts, strings.TrimSpace(it.Detail))
					}
					if len(parts) > 0 {
						a.copyToClipboard(strings.Join(parts, "\n"), "tool output")
						return
					}
				}
			}
		}
	}

	for i := len(snap.Items) - 1; i >= 0; i-- {
		it := snap.Items[i]
		if it.Kind == core.ItemAssistant && strings.TrimSpace(it.Text) != "" {
			a.copyToClipboard(strings.TrimSpace(it.Text), "assistant reply")
			return
		}
	}
	a.Toast("Nothing to copy yet")
}
