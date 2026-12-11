package ui

import (
	"fmt"
	"time"

	"sunade/internal/text"
)

func (a *App) buttonEnabled(id string) bool {
	if a.comparing() && comparisonReadOnlyCommand(id) {
		return false
	}
	if a.activeEditorShowsSettings() && settingsBlockedDocumentCommand(id) {
		return false
	}
	if a.readOnly && readOnlyBlockedCommand(id) {
		return false
	}
	if a.isPreviewCommandBlocked(id) {
		return false
	}
	switch id {
	case "explorer.delete":
		return a.treeSelected >= 0 && a.treeSelected < len(a.tree)
	case "file.delete":
		return a.view().Doc.Path != ""
	case "edit.undo":
		return a.view().Doc.Buffer.CanUndo()
	case "edit.redo":
		return a.view().Doc.Buffer.CanRedo()
	case "search.stop":
		return a.search.running || !a.search.due.IsZero()
	case "search.run", "search.clear":
		return a.search.query != ""
	case "git.stage", "git.unstage", "git.selectedDiff", "git.open":
		entry, ok := a.selectedGitEntry()
		if !ok || a.gitBusy {
			return false
		}
		f := a.git.Files[entry.File]
		if id == "git.open" && (f.Worktree == "D" || f.Index == "D" && f.Worktree == " ") {
			return false
		}
		return id != "git.stage" && id != "git.unstage" || (id == "git.unstage") == entry.Staged
	case "git.commit":
		staged, _, conflicts := a.gitCounts()
		return !a.gitBusy && staged > 0 && conflicts == 0
	case "git.stageAll":
		_, changed, _ := a.gitCounts()
		return !a.gitBusy && changed > 0
	case "git.unstageAll":
		staged, _, _ := a.gitCounts()
		return !a.gitBusy && staged > 0
	case "git.stageCHANGES", "git.stageUNTRACKED", "git.stageCONFLICTS":
		if a.gitBusy {
			return false
		}
		for _, f := range a.git.Files {
			if f.Changed() && "git.stage"+gitGroup(f, false) == id {
				return true
			}
		}
		return false
	case "git.branches":
		return a.git.Root != "" && !a.gitBusy
	case "git.more":
		return a.git.Root != ""
	case "git.refresh":
		return !a.gitBusy
	}
	return true
}

func (a *App) drawButton(x, y int, label, id, hint string, active bool) int {
	return a.drawButtonForMode(a.effectiveActivityIcons(), x, y, label, id, hint, active, true)
}

func (a *App) drawPaneButton(paneID, x, y int, label, id, hint string, active bool) int {
	n := len(a.buttons)
	hbBefore := len(a.hitboxes.boxes)
	w := a.drawButton(x, y, label, id, hint, active)
	if len(a.buttons) > n {
		a.buttons[len(a.buttons)-1].PaneID = paneID
	}
	if len(a.hitboxes.boxes) > hbBefore {
		a.hitboxes.SetButtonPaneID(len(a.hitboxes.boxes)-1, paneID)
	}
	return w
}

func (a *App) drawButtonForMode(mode string, x, y int, label, id, hint string, active, interactive bool) int {
	icon, rest, hasIcon := a.splitButtonIcon(mode, id, label)
	return a.drawButtonParts(x, y, label, icon, rest, hasIcon, id, hint, active, interactive)
}

func (a *App) drawPluginButton(x, y int, glyph, textLabel, id, hint string, active bool) int {
	label := textLabel
	icon, rest, hasIcon := "", textLabel, false
	if glyph != "" {
		if textLabel == "" {
			label = glyph
			icon, rest, hasIcon = glyph, "", true
		} else {
			gap := iconGap(glyph)
			label = glyph + gap + textLabel
			icon, rest, hasIcon = glyph, gap+textLabel, true
		}
	}
	return a.drawButtonParts(x, y, label, icon, rest, hasIcon, id, hint, active, true)
}

func (a *App) drawButtonParts(x, y int, label, icon, rest string, hasIcon bool, id, hint string, active, interactive bool) int {
	width := text.Width(label, 4) + 2
	enabled := !interactive || a.buttonEnabled(id)
	style := a.base.Background(a.colors.raised)
	primary := id == "file.save" || id == "git.commit" || id == "search.run"
	if primary {
		style = style.Background(a.accent.GetForeground()).Foreground(a.colors.onAccent).Bold(true)
	}
	if active {
		style = a.selected.Foreground(a.accent.GetForeground()).Bold(true)
	}
	hovered := interactive && a.hoverCommand == id && enabled
	if hovered {
		style = style.Background(a.colors.hover).Bold(true)
		if primary {
			style = style.Background(mix(a.accent.GetForeground(), a.base.GetForeground(), 20))
		}
	}
	pressed := interactive && enabled && a.pressedCommand == id && time.Now().Before(a.pressedUntil)
	if pressed {
		style = a.selected.Foreground(a.accent.GetForeground()).Bold(true)
	}
	if !enabled {
		style = a.chrome.Foreground(a.colors.disabled)
		hint += " · unavailable"
	}
	a.fill(rect{x, y, width, 1}, style)
	if hasIcon && enabled && !primary && !active && !pressed {
		iconColor := a.actionIconColor(id)
		if hovered && iconColor == a.colors.muted {
			iconColor = a.base.GetForeground()
		}
		iconW := text.Width(icon, 4)
		a.put(x+1, y, min(width-2, iconW), icon, style.Foreground(iconColor))
		if rest != "" && width-2-iconW > 0 {
			a.put(x+1+iconW, y, width-2-iconW, rest, style)
		}
	} else {
		a.put(x+1, y, width-2, label, style)
	}
	// Thin opposing edges suggest a raised face without taking another row.
	// Compact icon-only Nerd Font buttons keep their trailing cell blank so
	// proportional Nerd Font glyphs expand naturally instead of colliding with ▕.
	if enabled {
		left, right := mix(style.GetBackground(), a.base.GetForeground(), 26), a.colors.shadow
		if pressed {
			left, right = right, left
		}
		a.put(x, y, 1, "▏", style.Foreground(left))
		compactNerd := hasIcon && rest == "" && isNerdGlyph(icon)
		if !compactNerd {
			a.put(x+width-1, y, 1, "▕", style.Foreground(right))
		}
	}
	if interactive {
		a.registerButton(button{rect: rect{x, y, width, 1}, Command: id, Hint: hint, Disabled: !enabled})
	}
	return width
}

func (a *App) drawADEToolbar(x, w int) {
	helpLabel := a.actionLabel("app.help", "Help", a.cfg.CompactUI || w < 40)
	moreLabel := a.actionLabel("app.commands", "More", true)
	helpX := w - text.Width(helpLabel, 4) - 3
	moreX := helpX - text.Width(moreLabel, 4) - 3
	rightX := moreX
	a.drawButton(moreX, 0, moreLabel, "app.commands", "All commands (F1)", false)
	a.drawButton(helpX, 0, helpLabel, "app.help", "Help: keyboard shortcuts", false)

	sum := a.reviewSummary()
	revLabel := "Review"
	if sum.PendingFiles > 0 {
		revLabel = fmt.Sprintf("Review(%d)", sum.PendingFiles)
	}
	skLabel := "Skills"
	if n := a.agentEnabledSkillCount(); n > 0 {
		skLabel = fmt.Sprintf("Skills(%d)", n)
	}
	mcpConn, mcpTotal := a.agentMCPCounts()
	mcpLabel := "MCP"
	if mcpTotal > 0 {
		mcpLabel = fmt.Sprintf("MCP %d/%d", mcpConn, mcpTotal)
	}
	termActive := a.ade != nil && a.ade.stageOpen && a.ade.stageTab == adeStageTerminal
	actions := []struct {
		label, id, hint string
		active          bool
	}{
		{"+ Lane", "ade.newLane", "Create new shared Agent lane", false},
		{"Agent", "acp.chooseAgent", "Select or switch coding agent (Native / ACP)", false},
		{revLabel, "review.open", "Open multi-file Agent Diff Review (Ctrl+K 1)", sum.PendingFiles > 0},
		{"Terminal", "ade.stageTerminal", "Show Terminal stage (Ctrl+K 3 / F4)", termActive},
		{skLabel, "agent.skills", "Manage workspace & user Skills", false},
		{mcpLabel, "agent.mcp", "Manage MCP servers", mcpConn > 0},
		{"Cfg", "agent.configureNative", "Open SunADE Native Agent Control Center", false},
	}
	compact := a.cfg.CompactUI || w < 96
	for _, act := range actions {
		label := act.label
		if act.id != "ade.newLane" {
			label = a.actionLabel(act.id, act.label, compact)
		}
		bw := text.Width(label, 4) + 2
		if x+bw >= rightX {
			continue
		}
		x += a.drawButton(x, 0, label, act.id, act.hint, act.active) + 1
	}
}

func (a *App) drawToolbar() {
	w, _ := a.screen.Size()
	x := 1
	if w >= 60 {
		a.put(x, 0, 7, "SUNADE", a.accent.Bold(true))
		x = 8
	}
	a.drawADEToolbar(x, w)
}
