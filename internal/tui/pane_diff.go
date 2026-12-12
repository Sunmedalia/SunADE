package tui

import (
	"context"
	"fmt"

	"dodo/internal/core"
	"dodo/internal/review"
	"github.com/gdamore/tcell/v3"
)

type diffPaneView struct {
	fileIdx    int
	hunkIdx    int
	scroll     int
	sideBySide bool
	focusFiles bool // true = left file list focused, false = right diff content focused

	showPR   bool // show the pull request view instead of the change list
	prScroll int
	prNumber int // 0 = PR of the workspace's current branch
}

func (a *App) drawDiffPane(ws *core.Workspace, p *core.Pane, r core.Rect, focused bool) {
	if ws == nil || p == nil || ws.Review == nil {
		return
	}
	v := a.diffView(p.ID)
	files := ws.Review.Files()
	sum := ws.Review.Summary()

	title := "Δ Diff"
	if a.ascii {
		title = "D Diff"
	}
	badge := "clean"
	badgeSt := a.styles.Muted
	if sum.PendingFiles > 0 {
		title = fmt.Sprintf("Δ Diff (%d)", sum.PendingFiles)
		badge = fmt.Sprintf("+%d -%d", sum.Added, sum.Removed)
		badgeSt = a.styles.Success
	}

	closable := len(ws.Layout.LeafIDs()) > 1
	inner := a.drawWorkbenchPaneFrame(r, title, badge, badgeSt, focused, closable, p.ID)
	if inner.W < 8 || inner.H < 4 {
		return
	}
	a.drawDiffTabs(ws, core.Rect{X: inner.X, Y: inner.Y, W: inner.W, H: 1}, v, len(files))
	inner = core.Rect{X: inner.X, Y: inner.Y + 1, W: inner.W, H: inner.H - 1}
	if v.showPR {
		a.drawPRView(ws, inner, v, focused)
		return
	}
	if ws.Review.Reloading() {
		a.put(inner.X+2, inner.Y+1, max(0, inner.W-4), "Branch switch in progress: reloading the review baseline…", a.styles.Muted)
		a.put(inner.X+2, inner.Y+2, max(0, inner.W-4), "Accept / Reject are disabled until it finishes.", a.styles.Muted)
		return
	}
	if issues := ws.Review.Issues(); len(issues) > 0 {
		inner = a.drawReviewIssues(inner, issues)
	}
	if len(files) == 0 {
		a.put(inner.X+2, inner.Y+1, max(0, inner.W-4), "No pending changes to review.", a.styles.Muted)
		a.put(inner.X+2, inner.Y+2, max(0, inner.W-4), "Press g to refresh from git, or ask the Agent to edit code.", a.styles.Muted)
		a.put(inner.X+2, inner.Y+3, max(0, inner.W-4), "Press p to view this branch's pull request.", a.styles.Muted)
		return
	}
	if v.fileIdx >= len(files) {
		v.fileIdx = len(files) - 1
	}
	if v.fileIdx < 0 {
		v.fileIdx = 0
	}
	curFile := files[v.fileIdx]
	if v.hunkIdx >= len(curFile.Hunks) {
		v.hunkIdx = max(0, len(curFile.Hunks)-1)
	}

	// Narrow pane: switch cleanly between changed file list and diff content.
	narrow := inner.W < 48
	if narrow {
		if v.focusFiles {
			a.drawDiffFileList(inner, files, v, focused)
			return
		}
		a.drawDiffContent(inner, curFile, len(files), v, focused, true)
		return
	}

	listW := min(26, inner.W/3)
	listR := core.Rect{X: inner.X, Y: inner.Y, W: listW, H: inner.H}
	a.drawDiffFileList(listR, files, v, focused && v.focusFiles)
	g := a.glyphs()
	for y := inner.Y; y < inner.Y+inner.H; y++ {
		a.put(inner.X+listW, y, 1, g.v, a.styles.Border)
	}
	diffR := core.Rect{X: inner.X + listW + 1, Y: inner.Y, W: inner.W - listW - 1, H: inner.H}
	a.drawDiffContent(diffR, curFile, len(files), v, focused && !v.focusFiles, false)
}

func (a *App) drawDiffFileList(r core.Rect, files []*review.File, v *diffPaneView, focused bool) {
	a.fill(r, a.styles.Surface)
	hdrSt := a.styles.Surface.Foreground(a.palette.Muted).Bold(true)
	if focused {
		hdrSt = a.styles.Surface.Foreground(a.palette.Accent).Bold(true)
	}
	a.put(r.X+1, r.Y, r.W-2, fmt.Sprintf("FILES (%d)", len(files)), hdrSt)

	for i, f := range files {
		y := r.Y + 1 + i
		if y >= r.Y+r.H {
			break
		}
		rowR := core.Rect{X: r.X, Y: y, W: r.W, H: 1}
		st := a.styles.Surface.Foreground(a.palette.Muted)
		if i == v.fileIdx {
			st = a.styles.Selection.Bold(true)
			a.fill(rowR, st)
		}
		stat := fmt.Sprintf("+%d/-%d", f.Added, f.Removed)
		sw := displayWidth(stat)
		avail := max(2, r.W-sw-3)
		a.put(r.X+1, y, avail, fitLabel(f.RelPath, avail), st)
		a.put(r.X+r.W-sw-1, y, sw, stat, st.Foreground(a.palette.Info))

		idx := i
		a.registerClick(rowR, func() {
			v.fileIdx = idx
			v.hunkIdx = 0
			v.scroll = 0
			v.focusFiles = false
		})
	}
}

func (a *App) drawDiffContent(r core.Rect, f *review.File, fileCount int, v *diffPaneView, focused bool, narrow bool) {
	if r.W < 6 || r.H < 3 {
		return
	}
	// Header line with clickable [← Files] pill, file path, and view mode
	hdrR := core.Rect{X: r.X, Y: r.Y, W: r.W, H: 1}
	a.fill(hdrR, a.styles.Raised)
	x := r.X
	if narrow || fileCount > 1 {
		backLbl := fmt.Sprintf(" ← Files(%d) ", fileCount)
		if a.ascii {
			backLbl = fmt.Sprintf(" <- Files(%d) ", fileCount)
		}
		bw := a.drawPill(x, r.Y, backLbl, a.styles.Surface.Foreground(a.palette.Accent).Bold(true))
		a.registerClick(core.Rect{X: x, Y: r.Y, W: bw, H: 1}, func() {
			v.focusFiles = true
		})
		x += bw + 1
	}
	modeLbl := "Unified"
	if v.sideBySide {
		modeLbl = "Split"
	}
	hdr := fmt.Sprintf("%s (%d hunks · %s)", f.RelPath, len(f.Hunks), modeLbl)
	if avail := r.X + r.W - x; avail > 2 {
		a.put(x, r.Y, avail, fitLabel(hdr, avail), a.styles.Raised.Bold(true))
	}

	bodyR := core.Rect{X: r.X, Y: r.Y + 1, W: r.W, H: r.H - 1}
	if bodyR.H <= 0 {
		return
	}

	if v.sideBySide && bodyR.W >= 40 {
		a.drawDiffSideBySide(bodyR, f, v)
		return
	}
	a.drawDiffUnified(bodyR, f, v)
}

type unifiedRow struct {
	text  string
	style tcell.Style
	hunk  int
}

func (a *App) drawDiffUnified(r core.Rect, f *review.File, v *diffPaneView) {
	var rows []unifiedRow
	for hi, h := range f.Hunks {
		marker := "  "
		hSt := a.styles.Surface.Foreground(a.palette.Info)
		if hi == v.hunkIdx {
			marker = "▸ "
			hSt = a.styles.Selection.Foreground(a.palette.Accent).Bold(true)
		}
		header := fmt.Sprintf("%s@@ Hunk %d/%d  -%d +%d  [a:Accept r:Reject] @@",
			marker, hi+1, len(f.Hunks), h.BaseStartLine+1, h.CurrStartLine+1)
		rows = append(rows, unifiedRow{text: header, style: hSt, hunk: hi})

		for _, dr := range h.Rows {
			switch {
			case dr.Removed && dr.Added:
				rows = append(rows, unifiedRow{
					text:  fmt.Sprintf("%4d      - %s", dr.OldNum, dr.OldLine),
					style: a.styles.DiffDel,
					hunk:  hi,
				})
				rows = append(rows, unifiedRow{
					text:  fmt.Sprintf("     %4d + %s", dr.NewNum, dr.NewLine),
					style: a.styles.DiffAdd,
					hunk:  hi,
				})
			case dr.Removed:
				rows = append(rows, unifiedRow{
					text:  fmt.Sprintf("%4d      - %s", dr.OldNum, dr.OldLine),
					style: a.styles.DiffDel,
					hunk:  hi,
				})
			case dr.Added:
				rows = append(rows, unifiedRow{
					text:  fmt.Sprintf("     %4d + %s", dr.NewNum, dr.NewLine),
					style: a.styles.DiffAdd,
					hunk:  hi,
				})
			default:
				rows = append(rows, unifiedRow{
					text:  fmt.Sprintf("%4d %4d   %s", dr.OldNum, dr.NewNum, dr.NewLine),
					style: a.styles.Base,
					hunk:  hi,
				})
			}
		}
	}

	total := len(rows)
	if v.scroll > max(0, total-r.H) {
		v.scroll = max(0, total-r.H)
	}
	for row := 0; row < min(r.H, total-v.scroll); row++ {
		ur := rows[v.scroll+row]
		lineR := core.Rect{X: r.X, Y: r.Y + row, W: max(0, r.W-1), H: 1}
		a.fill(lineR, ur.style)
		a.put(r.X, r.Y+row, max(0, r.W-1), ur.text, ur.style)
	}
	a.drawScrollbar(r.X+r.W-1, r.Y, r.H, total, v.scroll, r.H)
}

type splitDiffRow struct {
	isHdr     bool
	hdrText   string
	hdrStyle  tcell.Style
	leftText  string
	leftSt    tcell.Style
	rightText string
	rightSt   tcell.Style
}

func (a *App) drawDiffSideBySide(r core.Rect, f *review.File, v *diffPaneView) {
	var rows []splitDiffRow
	for hi, h := range f.Hunks {
		hSt := a.styles.Surface.Foreground(a.palette.Info)
		marker := "  "
		if hi == v.hunkIdx {
			marker = "▸ "
			hSt = a.styles.Selection.Foreground(a.palette.Accent).Bold(true)
		}
		rows = append(rows, splitDiffRow{
			isHdr:    true,
			hdrText:  fmt.Sprintf("%s@@ Hunk %d/%d  [a:Accept r:Reject] @@", marker, hi+1, len(f.Hunks)),
			hdrStyle: hSt,
		})
		for _, dr := range h.Rows {
			lText, rText := "", ""
			lSt, rSt := a.styles.Base, a.styles.Base
			if dr.OldNum > 0 {
				lText = fmt.Sprintf("%4d %s", dr.OldNum, dr.OldLine)
				if dr.Removed {
					lSt = a.styles.DiffDel
				}
			}
			if dr.NewNum > 0 {
				rText = fmt.Sprintf("%4d %s", dr.NewNum, dr.NewLine)
				if dr.Added {
					rSt = a.styles.DiffAdd
				}
			}
			rows = append(rows, splitDiffRow{
				leftText:  lText,
				leftSt:    lSt,
				rightText: rText,
				rightSt:   rSt,
			})
		}
	}

	halfW := max(1, (r.W-2)/2)
	total := len(rows)
	if v.scroll > max(0, total-r.H) {
		v.scroll = max(0, total-r.H)
	}
	g := a.glyphs()
	for row := 0; row < min(r.H, total-v.scroll); row++ {
		sr := rows[v.scroll+row]
		y := r.Y + row
		if sr.isHdr {
			a.fill(core.Rect{X: r.X, Y: y, W: r.W - 1, H: 1}, sr.hdrStyle)
			a.put(r.X, y, r.W-1, sr.hdrText, sr.hdrStyle)
			continue
		}
		a.fill(core.Rect{X: r.X, Y: y, W: halfW, H: 1}, sr.leftSt)
		a.put(r.X, y, halfW, sr.leftText, sr.leftSt)
		a.put(r.X+halfW, y, 1, g.v, a.styles.Border)
		rightW := max(0, r.W-1-halfW-1)
		a.fill(core.Rect{X: r.X + halfW + 1, Y: y, W: rightW, H: 1}, sr.rightSt)
		a.put(r.X+halfW+1, y, rightW, sr.rightText, sr.rightSt)
	}
	a.drawScrollbar(r.X+r.W-1, r.Y, r.H, total, v.scroll, r.H)
}

func (a *App) handleDiffKey(e *tcell.EventKey, name string) {
	ws := a.mgr.ActiveWorkspace()
	if ws == nil || ws.Review == nil {
		return
	}
	p := ws.ActivePane()
	if p == nil {
		return
	}
	v := a.diffView(p.ID)
	files := ws.Review.Files()

	if v.showPR {
		a.handlePRKey(ws, v, e, name)
		return
	}
	if name == "p" && e.Str() == "p" {
		a.togglePRView(ws, v)
		return
	}
	if name == "g" && e.Str() == "g" {
		if err := ws.Review.RefreshFromGit(context.Background()); err != nil {
			a.Toast("Refresh failed: " + err.Error())
		} else {
			a.Toast("Refreshed diff from git")
		}
		return
	}
	if name == "escape" {
		if !v.focusFiles && len(files) > 0 {
			v.focusFiles = true
			return
		}
		a.mgr.FocusKind(core.PaneAgent)
		a.focus = FocusAgentInput
		return
	}
	if len(files) == 0 {
		return
	}

	switch name {
	case "tab":
		v.focusFiles = !v.focusFiles
	case "backspace", "h", "left":
		if !v.focusFiles {
			v.focusFiles = true
		}
	case "l", "right":
		if v.focusFiles {
			v.focusFiles = false
		}
	case "v":
		v.sideBySide = !v.sideBySide
	case "j", "down":
		if v.focusFiles {
			if v.fileIdx+1 < len(files) {
				v.fileIdx++
				v.hunkIdx = 0
				v.scroll = 0
			}
		} else {
			v.scroll++
		}
	case "k", "up":
		if v.focusFiles {
			if v.fileIdx > 0 {
				v.fileIdx--
				v.hunkIdx = 0
				v.scroll = 0
			}
		} else if v.scroll > 0 {
			v.scroll--
		}
	case "pagedown", "ctrl+d":
		v.scroll += 12
	case "pageup", "ctrl+u":
		v.scroll = max(0, v.scroll-12)
	case "enter":
		if v.focusFiles {
			v.focusFiles = false
		}
	case "n":
		if e.Str() == "N" { // normalizeKey lowercases runes; N steps back
			a.prevDiffHunk(v, files)
			return
		}
		if v.fileIdx < len(files) && v.hunkIdx+1 < len(files[v.fileIdx].Hunks) {
			v.hunkIdx++
		} else if v.fileIdx+1 < len(files) {
			v.fileIdx++
			v.hunkIdx = 0
			v.scroll = 0
		}
	case "shift+n":
		a.prevDiffHunk(v, files)
	case "o":
		if v.fileIdx >= 0 && v.fileIdx < len(files) {
			rel := files[v.fileIdx].RelPath
			fp := a.mgr.FocusKind(core.PaneFiles)
			if fp != nil {
				fc := paneFilesCtrl(ws, fp)
				_ = fc.OpenFile(context.Background(), rel)
				fv := a.filesView(fp.ID)
				fv.focusTree = false
				fv.codeLine = 0
				fv.codeScroll = 0
				fv.selAnchor = -1
				a.focus = FocusFiles
			}
		}
	default:
		switch e.Str() {
		case "a", "A", "r", "R":
			if ws.Review.Reloading() {
				a.Toast("Review baseline is reloading after a branch switch")
				return
			}
		}
		switch e.Str() {
		case "a":
			if ok, err := ws.Review.AcceptHunk(v.fileIdx, v.hunkIdx); err != nil {
				a.Toast("Accept failed: " + err.Error())
			} else if ok {
				a.Toast("Accepted hunk")
			}
		case "A":
			if ok, err := ws.Review.AcceptFile(v.fileIdx); err != nil {
				a.Toast("Accept failed: " + err.Error())
			} else if ok {
				a.Toast("Accepted file")
				v.hunkIdx = 0
				v.scroll = 0
			}
		case "r":
			if err := ws.Review.RejectHunk(v.fileIdx, v.hunkIdx); err != nil {
				a.Toast("Reject failed: " + err.Error())
			} else {
				a.Toast("Rejected hunk (restored on disk)")
			}
		case "R":
			if err := ws.Review.RejectFile(v.fileIdx); err != nil {
				a.Toast("Reject failed: " + err.Error())
			} else {
				a.Toast("Rejected file (restored on disk)")
				v.hunkIdx = 0
				v.scroll = 0
			}
		}
	}
}

func (a *App) prevDiffHunk(v *diffPaneView, files []*review.File) {
	if v.hunkIdx > 0 {
		v.hunkIdx--
	} else if v.fileIdx > 0 {
		v.fileIdx--
		v.hunkIdx = max(0, len(files[v.fileIdx].Hunks)-1)
		v.scroll = 0
	}
}
