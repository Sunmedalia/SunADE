package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"dodo/internal/core"
	gitservice "dodo/internal/git"
	"github.com/gdamore/tcell/v3"
)

const ghTimeout = 20 * time.Second

// ---------------------------------------------------------------------------
// Local branch picker (opened by clicking the branch name)
// ---------------------------------------------------------------------------

// openBranchModal lists the local branches of the active task's repository.
// Selecting another branch asks before switching the task's checkout to it.
func (a *App) openBranchModal() {
	ws := a.mgr.ActiveWorkspace()
	if ws == nil {
		return
	}
	root, wsID := ws.Root, ws.ID
	backend := a.mgr.Backend()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		branches, err := backend.GitBranches(ctx, root)
		a.Post(func() {
			if err != nil {
				a.Toast("Branches: " + err.Error())
				return
			}
			a.showBranchModal(wsID, root, branches)
		})
	}()
}

func (a *App) showBranchModal(wsID int, root string, branches []gitservice.Branch) {
	var items []ModalItem
	current := ""
	for _, b := range branches {
		if b.Remote {
			continue
		}
		b := b
		if b.Current {
			current = b.Name
		}
		detail := b.Hash
		if b.Subject != "" {
			detail += "  " + b.Subject
		}
		badge := ""
		switch {
		case b.Current:
			badge = "current"
		case b.Worktree != "":
			badge = "worktree"
		case b.Upstream != "":
			badge = b.Upstream
		}
		items = append(items, ModalItem{Label: b.Name, Detail: detail, Badge: badge, Action: func() {
			a.confirmSwitchBranch(wsID, root, b)
		}})
	}
	if len(items) == 0 {
		a.Toast("No local branches")
		return
	}
	// Keep the checked-out branch on top so the list opens on it.
	for i, it := range items {
		if it.Badge == "current" && i > 0 {
			copy(items[1:i+1], items[0:i])
			items[0] = it
			break
		}
	}
	title := fmt.Sprintf("Local Branches (%d)", len(items))
	a.openModal(&Modal{
		Title:       title,
		Placeholder: "Filter branches…",
		Hint:        "On " + fallback(current, "detached HEAD") + " · Enter switches · Esc closes",
		Filterable:  true,
		Items:       items,
		mouseSelect: true,
	})
}

func fallback(s, def string) string {
	if strings.TrimSpace(s) == "" {
		return def
	}
	return s
}

func (a *App) confirmSwitchBranch(wsID int, root string, b gitservice.Branch) {
	if b.Current {
		a.Toast("Already on " + b.Name)
		return
	}
	if b.Worktree != "" {
		a.Toast(b.Name + " is checked out in " + b.Worktree)
		return
	}
	name := b.Name
	a.openConfirmModal("Switch Branch", "git switch "+name+" in "+root, "Switch to "+name, func() {
		backend := a.mgr.Backend()
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			err := backend.GitSwitchBranch(ctx, root, name)
			a.Post(func() {
				if err != nil {
					a.Toast("Switch failed: " + err.Error())
					return
				}
				a.mgr.SetWorkspaceBranch(wsID, name)
				for _, ws := range a.mgr.Workspaces() {
					if ws.ID == wsID && ws.Review != nil {
						_ = ws.Review.RefreshFromGit(context.Background())
					}
				}
				delete(a.prStates, root)
				a.Toast("Switched to " + name)
			})
		}()
	})
}

// ---------------------------------------------------------------------------
// Pull request view inside the Diff pane
// ---------------------------------------------------------------------------

// prState caches gh results per repository root; it is touched only on the UI loop.
type prState struct {
	loading   bool
	seq       int
	fetched   bool
	branch    string // branch the current-branch detail was fetched for
	detailNum int    // 0 = PR of the current branch
	detail    *gitservice.PullRequest
	err       error
	list      []gitservice.PRSummary
	listErr   error
}

func (a *App) prStateFor(root string) *prState {
	if a.prStates == nil {
		a.prStates = map[string]*prState{}
	}
	st := a.prStates[root]
	if st == nil {
		st = &prState{}
		a.prStates[root] = st
	}
	return st
}

// fetchPR loads the selected PR (number 0 = current branch) and the open PR list in the background.
func (a *App) fetchPR(ws *core.Workspace, number int) {
	if ws == nil {
		return
	}
	root := ws.Root
	branch := a.mgr.WorkspaceBranch(ws)
	st := a.prStateFor(root)
	st.loading = true
	st.seq++
	st.detailNum = number
	seq := st.seq
	backend := a.mgr.Backend()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), ghTimeout)
		defer cancel()
		detail, err := backend.GitViewPullRequest(ctx, root, number)
		var list []gitservice.PRSummary
		var listErr error
		if !errors.Is(err, gitservice.ErrGHUnavailable) {
			list, listErr = backend.GitListPullRequests(ctx, root, 30)
		}
		a.Post(func() {
			cur := a.prStateFor(root)
			if cur.seq != seq {
				return // superseded by a newer request
			}
			cur.loading, cur.fetched = false, true
			cur.branch = branch
			cur.detail, cur.err = detail, err
			cur.list, cur.listErr = list, listErr
		})
	}()
}

func (a *App) togglePRView(ws *core.Workspace, v *diffPaneView) {
	v.showPR = !v.showPR
	v.prScroll = 0
	if v.showPR {
		st := a.prStateFor(ws.Root)
		if !st.fetched && !st.loading {
			a.fetchPR(ws, v.prNumber)
		}
	}
}

// openPRView focuses the Diff pane and switches it to the pull request view.
func (a *App) openPRView() {
	p := a.mgr.FocusKind(core.PaneDiff)
	ws := a.mgr.ActiveWorkspace()
	if p == nil || ws == nil {
		return
	}
	a.SyncFocusWithActivePane()
	if v := a.diffView(p.ID); !v.showPR {
		a.togglePRView(ws, v)
	}
}

// drawDiffTabs draws the "Changes | Pull Request" switch on the first inner row.
func (a *App) drawDiffTabs(ws *core.Workspace, r core.Rect, v *diffPaneView, changes int) {
	a.fill(core.Rect{X: r.X, Y: r.Y, W: r.W, H: 1}, a.styles.Surface)
	x := r.X
	tab := func(label string, active bool, onClick func()) {
		st := a.styles.Surface.Foreground(a.palette.Muted)
		if active {
			st = a.styles.AccentPill
		}
		if x+displayWidth(label) > r.X+r.W {
			return
		}
		w := a.drawPill(x, r.Y, label, st)
		a.registerClick(core.Rect{X: x, Y: r.Y, W: w, H: 1}, onClick)
		x += w + 1
	}
	changesLbl := " Changes "
	if changes > 0 {
		changesLbl = fmt.Sprintf(" Changes %d ", changes)
	}
	tab(changesLbl, !v.showPR, func() {
		if v.showPR {
			a.togglePRView(ws, v)
		}
	})
	prLbl := " Pull Request "
	if st := a.prStates[ws.Root]; st != nil && st.detail != nil {
		prLbl = fmt.Sprintf(" PR #%d ", st.detail.Number)
	}
	tab(prLbl, v.showPR, func() {
		if !v.showPR {
			a.togglePRView(ws, v)
		}
	})
	if rest := r.X + r.W - x; rest > 4 {
		hint := "p toggles"
		a.put(r.X+r.W-min(rest, displayWidth(hint))-1, r.Y, min(rest, displayWidth(hint)), hint, a.styles.Surface.Foreground(a.palette.Disabled))
	}
}

type prRow struct {
	text  string
	style tcell.Style
	click func()
}

func (a *App) drawPRView(ws *core.Workspace, r core.Rect, v *diffPaneView, focused bool) {
	a.fill(r, a.styles.Base)
	st := a.prStateFor(ws.Root)
	branch := a.mgr.WorkspaceBranch(ws)
	if st.fetched && !st.loading && v.prNumber == 0 && st.branch != branch {
		a.fetchPR(ws, 0) // branch switched since last fetch
	}

	w := max(4, r.W-3)
	var rows []prRow
	add := func(text string, style tcell.Style, click func()) {
		rows = append(rows, prRow{text: text, style: style, click: click})
	}
	addWrapped := func(text string, style tcell.Style) {
		for _, ln := range wrapText(text, w) {
			add(ln, style, nil)
		}
	}
	muted := a.styles.Base.Foreground(a.palette.Muted)
	header := a.styles.Base.Foreground(a.palette.Muted).Bold(true)
	if focused {
		header = a.styles.Base.Foreground(a.palette.Accent).Bold(true)
	}

	if st.loading {
		add(spinnerGlyph(int(time.Now().UnixMilli()/100), a.ascii)+" Loading pull requests via gh…", muted, nil)
	}
	if v.prNumber != 0 {
		add("← Back to current branch PR  (c)", a.styles.Base.Foreground(a.palette.Accent), func() {
			v.prNumber, v.prScroll = 0, 0
			a.fetchPR(ws, 0)
		})
	}

	switch {
	case st.err != nil:
		addWrapped("⚠ "+st.err.Error(), a.styles.Warning)
		add("Requires the GitHub CLI: install gh and run `gh auth login`.", muted, nil)
	case st.fetched && st.detail == nil && st.detailNum == 0:
		add("No pull request for branch "+fallback(st.branch, "(detached)")+".", muted, nil)
		add("Push the branch and run `gh pr create` to open one.", muted, nil)
	case st.detail != nil:
		a.appendPRDetail(&rows, st.detail, w, header, addWrapped)
	}

	// Open PR list
	if st.fetched {
		add("", a.styles.Base, nil)
		switch {
		case st.listErr != nil:
			add("OPEN PULL REQUESTS", header, nil)
			addWrapped("⚠ "+st.listErr.Error(), a.styles.Warning)
		default:
			add(fmt.Sprintf("OPEN PULL REQUESTS (%d)", len(st.list)), header, nil)
			if len(st.list) == 0 {
				add("  none", muted, nil)
			}
			for _, s := range st.list {
				s := s
				mark := "  "
				style := a.styles.Base
				if st.detail != nil && st.detail.Number == s.Number {
					mark = "▸ "
					style = a.styles.Selection.Bold(true)
				}
				line := fmt.Sprintf("%s#%-4d %s", mark, s.Number, s.Title)
				meta := "  " + s.HeadRef + " · @" + s.Author
				if s.IsDraft {
					meta += " · draft"
				}
				if s.HeadRef == branch {
					meta += " · this branch"
				}
				add(line+meta, style, func() {
					v.prNumber, v.prScroll = s.Number, 0
					a.fetchPR(ws, s.Number)
				})
			}
		}
	}

	hint := "g refresh · w browser · n/N next/prev PR · c current · p changes"
	total := len(rows)
	bodyH := r.H - 1
	if v.prScroll > max(0, total-bodyH) {
		v.prScroll = max(0, total-bodyH)
	}
	for i := 0; i < min(bodyH, total-v.prScroll); i++ {
		row := rows[v.prScroll+i]
		y := r.Y + i
		lineR := core.Rect{X: r.X, Y: y, W: max(0, r.W-1), H: 1}
		a.put(r.X+1, y, w, fitLabel(row.text, w), row.style)
		if row.click != nil {
			a.registerClick(lineR, row.click)
		}
	}
	a.drawScrollbar(r.X+r.W-1, r.Y, bodyH, total, v.prScroll, bodyH)
	hintR := core.Rect{X: r.X, Y: r.Y + r.H - 1, W: r.W, H: 1}
	a.fill(hintR, a.styles.Raised)
	a.put(r.X+1, hintR.Y, max(0, r.W-2), fitLabel(hint, max(0, r.W-2)), a.styles.Raised.Foreground(a.palette.Muted))
}

func (a *App) appendPRDetail(rows *[]prRow, pr *gitservice.PullRequest, w int, header tcell.Style, addWrapped func(string, tcell.Style)) {
	add := func(text string, style tcell.Style, click func()) {
		*rows = append(*rows, prRow{text: text, style: style, click: click})
	}
	base := a.styles.Base
	muted := base.Foreground(a.palette.Muted)

	addWrapped(fmt.Sprintf("#%d  %s", pr.Number, pr.Title), base.Foreground(a.palette.Accent).Bold(true))

	state := strings.ToUpper(pr.State)
	stateSt := a.styles.Success
	switch {
	case pr.IsDraft && state == "OPEN":
		state, stateSt = "DRAFT", muted
	case state == "MERGED":
		stateSt = base.Foreground(a.palette.Info)
	case state == "CLOSED":
		stateSt = a.styles.Danger
	}
	meta := state + "  @" + pr.Author
	if t, err := time.Parse(time.RFC3339, pr.UpdatedAt); err == nil {
		meta += " · updated " + t.Local().Format("2006-01-02 15:04")
	}
	add(meta, stateSt.Bold(true), nil)
	add(pr.HeadRef+" → "+pr.BaseRef, base, nil)
	add(fmt.Sprintf("+%d -%d · %d files · %d comments", pr.Additions, pr.Deletions, pr.ChangedFiles, pr.Comments), base.Foreground(a.palette.Info), nil)

	review := humanEnum(pr.ReviewDecision, "no decision")
	reviewSt := muted
	switch pr.ReviewDecision {
	case "APPROVED":
		reviewSt = a.styles.Success
	case "CHANGES_REQUESTED":
		reviewSt = a.styles.Danger
	case "REVIEW_REQUIRED":
		reviewSt = a.styles.Warning
	}
	add("Review: "+review+"   Merge: "+humanEnum(pr.Mergeable, "unknown"), reviewSt, nil)

	// Checks
	if len(pr.Checks) > 0 {
		pass, fail, pend := 0, 0, 0
		for _, c := range pr.Checks {
			switch c.State() {
			case "pass":
				pass++
			case "fail":
				fail++
			case "pending":
				pend++
			}
		}
		add("", base, nil)
		add(fmt.Sprintf("CHECKS  ✓%d  ✗%d  ●%d", pass, fail, pend), header, nil)
		for _, c := range pr.Checks {
			glyph, st := "●", a.styles.Warning
			switch c.State() {
			case "pass":
				glyph, st = "✓", a.styles.Success
			case "fail":
				glyph, st = "✗", a.styles.Danger
			case "skip":
				glyph, st = "–", muted
			}
			if a.ascii {
				glyph = map[string]string{"✓": "+", "✗": "x", "●": "*", "–": "-"}[glyph]
			}
			add("  "+glyph+" "+c.Name, st, nil)
		}
	}

	// Reviews: latest state per reviewer.
	if len(pr.Reviews) > 0 {
		latest := map[string]string{}
		var order []string
		for _, rv := range pr.Reviews {
			if _, ok := latest[rv.Author]; !ok {
				order = append(order, rv.Author)
			}
			if rv.State != "COMMENTED" || latest[rv.Author] == "" {
				latest[rv.Author] = rv.State
			}
		}
		add("", base, nil)
		add(fmt.Sprintf("REVIEWERS (%d)", len(order)), header, nil)
		for _, who := range order {
			st := muted
			switch latest[who] {
			case "APPROVED":
				st = a.styles.Success
			case "CHANGES_REQUESTED":
				st = a.styles.Danger
			}
			add("  @"+who+"  "+humanEnum(latest[who], ""), st, nil)
		}
	}

	// Description
	add("", base, nil)
	add("DESCRIPTION", header, nil)
	body := strings.TrimSpace(pr.Body)
	if body == "" {
		add("  (no description)", muted, nil)
	} else {
		lines := wrapText(body, max(4, w-2))
		const maxBody = 60
		for i, ln := range lines {
			if i == maxBody {
				add(fmt.Sprintf("  … %d more lines (w opens in browser)", len(lines)-maxBody), muted, nil)
				break
			}
			add("  "+ln, base, nil)
		}
	}
	if pr.URL != "" {
		add("", base, nil)
		add(pr.URL, base.Foreground(a.palette.Info).Underline(true), nil)
	}
}

// humanEnum turns GitHub enum values like CHANGES_REQUESTED into "changes requested".
func humanEnum(s, def string) string {
	if s == "" {
		return def
	}
	return strings.ToLower(strings.ReplaceAll(s, "_", " "))
}

// handlePRKey handles keys while the Diff pane shows the pull request view.
func (a *App) handlePRKey(ws *core.Workspace, v *diffPaneView, e *tcell.EventKey, name string) {
	st := a.prStateFor(ws.Root)
	switch name {
	case "escape", "p":
		a.togglePRView(ws, v)
	case "g":
		a.fetchPR(ws, v.prNumber)
		a.Toast("Refreshing pull request…")
	case "j", "down":
		v.prScroll++
	case "k", "up":
		v.prScroll = max(0, v.prScroll-1)
	case "pagedown", "ctrl+d":
		v.prScroll += 12
	case "pageup", "ctrl+u":
		v.prScroll = max(0, v.prScroll-12)
	case "c":
		if v.prNumber != 0 {
			v.prNumber, v.prScroll = 0, 0
			a.fetchPR(ws, 0)
		}
	case "w":
		number := v.prNumber
		if st.detail != nil {
			number = st.detail.Number
		}
		root := ws.Root
		backend := a.mgr.Backend()
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), ghTimeout)
			defer cancel()
			err := backend.GitOpenPullRequest(ctx, root, number)
			a.Post(func() {
				if err != nil {
					a.Toast("Open PR failed: " + err.Error())
				}
			})
		}()
	case "n", "shift+n":
		if len(st.list) == 0 {
			return
		}
		step := 1
		if name == "shift+n" || e.Str() == "N" {
			step = -1
		}
		idx := -1
		if st.detail != nil {
			for i, s := range st.list {
				if s.Number == st.detail.Number {
					idx = i
				}
			}
		}
		next := (idx + step + len(st.list)) % len(st.list)
		if idx < 0 && step < 0 {
			next = len(st.list) - 1
		}
		v.prNumber, v.prScroll = st.list[next].Number, 0
		a.fetchPR(ws, v.prNumber)
	}
}
