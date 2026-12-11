package ui

import (
	"path/filepath"
	"strings"

	"github.com/rivo/uniseg"
	"sunade/internal/config"
	"sunade/internal/terminal"
	"sunade/internal/text"
)

type terminalInspectSnapshot struct {
	id     int
	active bool
	exited bool
	meta   terminal.MetadataSnapshot
}

func (a *App) snapshotTerminalsForInspect() []terminalInspectSnapshot {
	if len(a.terminals) == 0 {
		return nil
	}
	snaps := make([]terminalInspectSnapshot, 0, len(a.terminals))
	shell := a.effectiveShell()
	shellName := filepath.Base(shell)
	for _, tab := range a.terminals {
		if tab == nil || tab.closed {
			continue
		}
		snap := terminalInspectSnapshot{
			id:     tab.id,
			active: tab == a.terminalActive,
			exited: tab.exited,
			meta:   terminal.MetadataSnapshot{Shell: shellName},
		}
		if !tab.exited && tab.session != nil {
			snap.meta = tab.session.SnapshotMetadata(shell)
		}
		snaps = append(snaps, snap)
	}
	return snaps
}

func inspectTerminals(snaps []terminalInspectSnapshot) map[int]terminal.Inspection {
	inspections := make(map[int]terminal.Inspection, len(snaps))
	for _, s := range snaps {
		if !s.exited {
			inspections[s.id] = terminal.InspectSnapshot(s.meta)
		}
	}
	return inspections
}

func (a *App) bumpWorkspaceGeneration() {
	a.workspaceGen++
}

func (a *App) drawStoreActionButton(r rect, label string, primary, active, disabled bool) {
	st := a.base.Background(a.colors.raised)
	if primary {
		st = st.Background(a.accent.GetForeground()).Foreground(a.colors.onAccent).Bold(true)
		if a.usesTerminalPalette() {
			st = a.accent.Reverse(true).Bold(true)
		}
	} else if active {
		st = a.selected.Foreground(a.accent.GetForeground()).Bold(true)
	}
	if disabled {
		st = a.chrome.Foreground(a.colors.disabled)
	}
	a.fill(r, st)
	a.put(r.X+1, r.Y, max(0, r.W-2), label, st.Bold(!disabled))
	if !disabled && r.W >= 3 {
		a.put(r.X, r.Y, 1, "▏", st.Foreground(mix(st.GetBackground(), a.base.GetForeground(), 26)))
		a.put(r.X+r.W-1, r.Y, 1, "▕", st.Foreground(a.colors.shadow))
	}
}

func shortSHA256(digest string) string {
	if len(digest) <= 20 {
		return digest
	}
	return digest[:12] + "…" + digest[len(digest)-8:]
}

func shortRepoLabel(repo string) string {
	repo = strings.TrimPrefix(repo, "https://")
	repo = strings.TrimPrefix(repo, "http://")
	return repo
}

// wrapText wraps s into lines that each fit within maxWidth display cells,
// preserving grapheme clusters and breaking cleanly on spaces or wide glyphs.
func wrapText(s string, maxWidth int) []string {
	if maxWidth <= 0 {
		return nil
	}
	if s == "" {
		return []string{""}
	}
	var lines []string
	for _, para := range strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n") {
		if para == "" {
			lines = append(lines, "")
			continue
		}
		var cur strings.Builder
		curW := 0
		lastSpaceIdx := -1
		lastSpaceW := 0
		g := uniseg.NewGraphemes(para)
		for g.Next() {
			ch := g.Str()
			if ch == "\t" {
				ch = " "
			}
			w := max(1, g.Width())
			if curW+w > maxWidth && curW > 0 {
				textSoFar := cur.String()
				if lastSpaceIdx > 0 && curW-lastSpaceW < maxWidth/2+4 {
					lines = append(lines, strings.TrimRight(textSoFar[:lastSpaceIdx], " "))
					rem := strings.TrimLeft(textSoFar[lastSpaceIdx:], " ")
					cur.Reset()
					cur.WriteString(rem)
					curW = text.Width(rem, 4)
				} else {
					lines = append(lines, strings.TrimRight(textSoFar, " "))
					cur.Reset()
					curW = 0
				}
				lastSpaceIdx = -1
				lastSpaceW = 0
				if ch == " " && curW == 0 {
					continue
				}
			}
			if ch == " " {
				lastSpaceIdx = cur.Len()
				lastSpaceW = curW
			}
			cur.WriteString(ch)
			curW += w
		}
		if cur.Len() > 0 || len(lines) == 0 {
			lines = append(lines, strings.TrimRight(cur.String(), " "))
		}
	}
	return lines
}

func (a *App) toggleAutoTriggerCompletion() {
	next := !a.cfg.AutoTriggerCompletion()
	a.cfg.CompletionAutoTrigger = config.BoolPtr(next)
	if !next {
		a.dismissCompletion()
	}
	state := "off"
	if next {
		state = "on"
	}
	if a.cfg.FilePath != "" {
		if err := config.SaveCompletionAutoTrigger(a.cfg.FilePath, next); err != nil {
			a.notify("Auto Completion " + state + " (could not save: " + err.Error() + ")")
			return
		}
	}
	a.notify("Auto Completion: " + state)
}

func (a *App) toggleLocalCompletionFallback() {
	next := !a.cfg.LocalCompletionFallback()
	a.cfg.CompletionLocalFallback = config.BoolPtr(next)
	state := "off"
	if next {
		state = "on"
	}
	if a.cfg.FilePath != "" {
		if err := config.SaveCompletionLocalFallback(a.cfg.FilePath, next); err != nil {
			a.notify("Local Completion Fallback " + state + " (could not save: " + err.Error() + ")")
			return
		}
	}
	a.notify("Local Completion Fallback: " + state)
}
