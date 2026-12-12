package tui

import (
	"context"
	"errors"
	"fmt"
	"strconv"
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
	a.openBranchPicker(nil)
}

func (a *App) openBranchDropdown(anchor core.Rect) {
	a.openBranchPicker(&anchor)
}

func (a *App) openBranchPicker(anchor *core.Rect) {
	ws := a.mgr.ActiveWorkspace()
	if ws == nil {
		return
	}
	root, wsID := ws.Root, ws.ID
	backend := a.mgr.Backend()
	var anchorCopy *core.Rect
	if anchor != nil {
		c := *anchor
		anchorCopy = &c
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		branches, err := backend.GitBranches(ctx, root)
		a.Post(func() {
			if err != nil {
				a.Toast("Branches: " + err.Error())
				return
			}
			a.showBranchPicker(wsID, root, branches, anchorCopy)
		})
	}()
}

func (a *App) showBranchModal(wsID int, root string, branches []gitservice.Branch) {
	a.showBranchPicker(wsID, root, branches, nil)
}

func (a *App) showBranchPicker(wsID int, root string, branches []gitservice.Branch, anchor *core.Rect) {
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
		Dropdown:    anchor != nil,
		Anchor:      anchor,
		mouseSelect: true,
	})
}

// branchSwitchMessage describes the outcome of a branch switch. A switch can
// fail in git, leave the resulting branch unconfirmed, and fail to rebuild the
// Diff review independently, so each combination is reported as it is.
func branchSwitchMessage(target, branch string, issues int, err error) string {
	const retry = " (g in Diff retries)"
	incomplete := errors.Is(err, core.ErrSwitchIncomplete)
	unconfirmed := errors.Is(err, core.ErrCheckoutUnconfirmed)
	rebuildFailed := errors.Is(err, core.ErrReviewRebuild)
	switch {
	case incomplete && unconfirmed && rebuildFailed:
		return "Switch to " + target + " reported an error and the current branch could not be confirmed; old Diff baselines were cleared, rebuild failed" + retry + ": " + err.Error()
	case incomplete && unconfirmed:
		return "Switch to " + target + " reported an error and the current branch could not be confirmed; Diff baselines were rebuilt from the current HEAD: " + err.Error()
	case incomplete && rebuildFailed:
		return "Checkout changed to " + branch + ", but git reported an error (hook?) and the Diff review rebuild failed" + retry + ": " + err.Error()
	case incomplete:
		return "Checkout changed to " + branch + ", but git reported an error (hook?); Diff baselines were rebuilt: " + err.Error()
	case rebuildFailed:
		return "Switched to " + branch + ", but the Diff review rebuild failed" + retry + ": " + err.Error()
	case err != nil:
		return "Switch failed: " + err.Error()
	}
	msg := "Switched to " + branch
	if issues > 0 {
		msg += fmt.Sprintf(" · %d changed file(s) not reviewable, see Diff", issues)
	}
	return msg
}

// checkoutBranch returns the branch recorded for a task on root, or def.
func (a *App) checkoutBranch(root, def string) string {
	for _, ws := range a.mgr.Workspaces() {
		if ws.Root == root {
			return fallback(a.mgr.WorkspaceBranch(ws), def)
		}
	}
	return def
}

// reviewIssueCount counts files left out of the Diff review of the active task on root.
func (a *App) reviewIssueCount(root string) int {
	if ws := a.mgr.ActiveWorkspace(); ws != nil && ws.Root == root {
		return len(ws.Review.Issues())
	}
	return 0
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
		// Freeze every task's review on this checkout before HEAD moves.
		finish, err := a.mgr.BeginBranchSwitch(root)
		if err != nil {
			a.Toast(err.Error())
			return
		}
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			err := finish(ctx, name)
			a.Post(func() {
				a.invalidatePRDetails(root)
				a.Toast(branchSwitchMessage(name, a.checkoutBranch(root, name), a.reviewIssueCount(root), err))
			})
		}()
	})
}

// ---------------------------------------------------------------------------
// Pull request view inside the Diff pane
// ---------------------------------------------------------------------------

const prPageSize = 30

// prDetail is one cached `gh pr view` result.
type prDetail struct {
	seq     uint64
	loading bool
	pr      *gitservice.PullRequest // nil with err == nil: the branch has no PR
	err     error
}

// prState caches gh results per repository root; it is touched only on the UI
// loop. Details are keyed by what a pane asks for (see prKey) so panes that
// show different PRs of the same repository never read each other's result.
type prState struct {
	details map[string]*prDetail

	listSeq     uint64
	listLoading bool
	listFetched bool
	listLimit   int
	list        []gitservice.PRSummary
	listErr     error
}

// prKey identifies a pane's selection: an explicit PR number, or the PR of a branch.
func prKey(number int, branch string) string {
	if number > 0 {
		return fmt.Sprintf("#%d", number)
	}
	return "branch:" + branch
}

func (a *App) prStateFor(root string) *prState {
	if a.prStates == nil {
		a.prStates = map[string]*prState{}
	}
	st := a.prStates[root]
	if st == nil {
		st = &prState{details: map[string]*prDetail{}, listLimit: prPageSize}
		a.prStates[root] = st
	}
	return st
}

// nextPRSeq is monotonic for the App's lifetime, so a result from a request
// made before an invalidation can never match a newer request.
func (a *App) nextPRSeq() uint64 {
	a.prSeq++
	return a.prSeq
}

// invalidatePRDetails drops cached PR details for root (e.g. after a branch
// switch). Open PR views refetch on their next draw; in-flight results are
// discarded because their entries are gone.
func (a *App) invalidatePRDetails(root string) {
	if st := a.prStates[root]; st != nil {
		st.details = map[string]*prDetail{}
	}
}

// prSelection returns the cache key and the detail entry a pane currently shows.
func (a *App) prSelection(ws *core.Workspace, v *diffPaneView) (string, *prDetail) {
	key := prKey(v.prNumber, a.mgr.WorkspaceBranch(ws))
	return key, a.prStateFor(ws.Root).details[key]
}

// ensurePR starts the requests a PR view needs that are neither cached nor in flight.
func (a *App) ensurePR(ws *core.Workspace, v *diffPaneView) {
	st := a.prStateFor(ws.Root)
	if key, d := a.prSelection(ws, v); d == nil {
		a.fetchPRDetail(ws.Root, key, v.prNumber)
	}
	if !st.listFetched && !st.listLoading {
		a.fetchPRList(ws.Root, st.listLimit)
	}
}

func (a *App) fetchPRDetail(root, key string, number int) {
	st := a.prStateFor(root)
	d := &prDetail{seq: a.nextPRSeq(), loading: true}
	st.details[key] = d
	seq := d.seq
	backend := a.mgr.Backend()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), ghTimeout)
		defer cancel()
		pr, err := backend.GitViewPullRequest(ctx, root, number)
		a.Post(func() {
			cur := a.prStateFor(root).details[key]
			if cur == nil || cur.seq != seq {
				return // invalidated or superseded
			}
			cur.loading, cur.pr, cur.err = false, pr, err
		})
	}()
}

func (a *App) fetchPRList(root string, limit int) {
	st := a.prStateFor(root)
	st.listSeq = a.nextPRSeq()
	st.listLoading, st.listLimit = true, limit
	seq := st.listSeq
	backend := a.mgr.Backend()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), ghTimeout)
		defer cancel()
		list, err := backend.GitListPullRequests(ctx, root, limit)
		a.Post(func() {
			cur := a.prStateFor(root)
			if cur.listSeq != seq {
				return
			}
			cur.listLoading, cur.listFetched = false, true
			cur.list, cur.listErr = list, err
		})
	}()
}

// refreshPR refetches the pane's PR and the open PR list.
func (a *App) refreshPR(ws *core.Workspace, v *diffPaneView) {
	key, _ := a.prSelection(ws, v)
	a.fetchPRDetail(ws.Root, key, v.prNumber)
	a.fetchPRList(ws.Root, a.prStateFor(ws.Root).listLimit)
}

// selectPR points the pane at a PR number (0 = current branch) and loads it if needed.
func (a *App) selectPR(ws *core.Workspace, v *diffPaneView, number int) {
	v.prNumber, v.prScroll = number, 0
	a.ensurePR(ws, v)
}

func (a *App) togglePRView(ws *core.Workspace, v *diffPaneView) {
	v.showPR = !v.showPR
	v.prScroll = 0
	if v.showPR {
		a.ensurePR(ws, v)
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
	if _, d := a.prSelection(ws, v); d != nil && d.pr != nil {
		prLbl = fmt.Sprintf(" PR #%d ", d.pr.Number)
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
	// A branch switch or invalidation leaves no entry for this selection: load it.
	a.ensurePR(ws, v)
	_, d := a.prSelection(ws, v)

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

	if v.prNumber != 0 {
		add("← Back to current branch PR  (c)", a.styles.Base.Foreground(a.palette.Accent), func() {
			a.selectPR(ws, v, 0)
		})
	}

	switch {
	case d == nil || d.loading:
		what := "this branch's pull request"
		if v.prNumber > 0 {
			what = fmt.Sprintf("pull request #%d", v.prNumber)
		}
		add(spinnerGlyph(int(time.Now().UnixMilli()/100), a.ascii)+" Loading "+what+" via gh…", muted, nil)
	case d.err != nil:
		addWrapped("⚠ "+d.err.Error(), a.styles.Warning)
		add("Requires the GitHub CLI: install gh and run `gh auth login`.", muted, nil)
	case d.pr == nil:
		add("No pull request for branch "+fallback(branch, "(detached)")+".", muted, nil)
		add("Push the branch and run `gh pr create` to open one.", muted, nil)
	default:
		a.appendPRDetail(&rows, d.pr, w, header, addWrapped)
	}

	// Open PR list (shared by all panes on this repository)
	add("", a.styles.Base, nil)
	switch {
	case st.listErr != nil && !st.listLoading:
		add("OPEN PULL REQUESTS", header, nil)
		addWrapped("⚠ "+st.listErr.Error(), a.styles.Warning)
	case !st.listFetched:
		add("OPEN PULL REQUESTS", header, nil)
		add("  loading…", muted, nil)
	default:
		title := fmt.Sprintf("OPEN PULL REQUESTS (%d)", len(st.list))
		if len(st.list) >= st.listLimit {
			title = fmt.Sprintf("OPEN PULL REQUESTS (newest %d)", len(st.list))
		}
		add(title, header, nil)
		if len(st.list) == 0 {
			add("  none", muted, nil)
		}
		shown := 0
		if d != nil && d.pr != nil {
			shown = d.pr.Number
		}
		for _, s := range st.list {
			s := s
			mark := "  "
			style := a.styles.Base
			if s.Number == shown {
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
			add(line+meta, style, func() { a.selectPR(ws, v, s.Number) })
		}
		if st.listLoading {
			add("  loading…", muted, nil)
		} else if len(st.list) >= st.listLimit {
			add(fmt.Sprintf("  … older PRs not shown · m loads %d more · # opens a PR by number", prPageSize), a.styles.Base.Foreground(a.palette.Accent), func() {
				a.fetchPRList(ws.Root, st.listLimit+prPageSize)
			})
		}
	}

	hint := "g refresh · w browser · n/N next/prev · # open by number · m more · c current · p changes"
	total := len(rows)
	bodyH := r.H - 1
	if v.prScroll > max(0, total-bodyH) {
		v.prScroll = max(0, total-bodyH)
	}
	for i := 0; i < min(bodyH, total-v.prScroll); i++ {
		row := rows[v.prScroll+i]
		y := r.Y + i
		a.put(r.X+1, y, w, fitLabel(row.text, w), row.style)
		if row.click != nil {
			a.registerClick(core.Rect{X: r.X, Y: y, W: max(0, r.W-1), H: 1}, row.click)
		}
	}
	a.drawScrollbar(r.X+r.W-1, r.Y, bodyH, total, v.prScroll, bodyH)
	hintR := core.Rect{X: r.X, Y: r.Y + r.H - 1, W: r.W, H: 1}
	a.fill(hintR, a.styles.Raised)
	a.put(r.X+1, hintR.Y, max(0, r.W-2), fitLabel(hint, max(0, r.W-2)), a.styles.Raised.Foreground(a.palette.Muted))
}

// openPRByNumberModal asks for a PR number, reaching PRs beyond the loaded list.
func (a *App) openPRByNumberModal(ws *core.Workspace, v *diffPaneView) {
	a.openModal(&Modal{
		Title:       "Open Pull Request",
		Placeholder: "PR number (e.g. 123)…",
		Hint:        "Enter shows the PR in the Diff pane · Esc cancels",
		OnSubmit: func(input string) {
			n, err := strconv.Atoi(strings.TrimPrefix(strings.TrimSpace(input), "#"))
			if err != nil || n <= 0 {
				a.Toast("Enter a pull request number")
				return
			}
			a.selectPR(ws, v, n)
		},
	})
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
	if e.Str() == "#" {
		a.openPRByNumberModal(ws, v)
		return
	}
	switch name {
	case "escape", "p":
		a.togglePRView(ws, v)
	case "g":
		a.refreshPR(ws, v)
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
			a.selectPR(ws, v, 0)
		}
	case "m":
		if !st.listLoading && len(st.list) >= st.listLimit {
			a.fetchPRList(ws.Root, st.listLimit+prPageSize)
		}
	case "w":
		// Open exactly what this pane shows; never another pane's cached PR.
		number := v.prNumber
		if _, d := a.prSelection(ws, v); d != nil && d.pr != nil {
			number = d.pr.Number
		} else if number == 0 {
			a.Toast("No pull request loaded for this branch")
			return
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
		if _, d := a.prSelection(ws, v); d != nil && d.pr != nil {
			for i, s := range st.list {
				if s.Number == d.pr.Number {
					idx = i
				}
			}
		}
		next := (idx + step + len(st.list)) % len(st.list)
		if idx < 0 && step < 0 {
			next = len(st.list) - 1
		}
		a.selectPR(ws, v, st.list[next].Number)
	}
}

// drawReviewIssues lists changed files left out of the review (their baseline
// could not be read safely) above the diff and returns the remaining area.
func (a *App) drawReviewIssues(r core.Rect, issues []core.ReviewIssue) core.Rect {
	rows := min(len(issues), 3) + 1
	if r.H-rows < 3 {
		rows = 1
	}
	st := a.styles.Surface.Foreground(a.palette.Warning)
	a.fill(core.Rect{X: r.X, Y: r.Y, W: r.W, H: rows}, a.styles.Surface)
	head := fmt.Sprintf("⚠ %d changed file(s) not reviewable · g retries", len(issues))
	a.put(r.X+1, r.Y, max(0, r.W-2), fitLabel(head, max(0, r.W-2)), st.Bold(true))
	for i := 1; i < rows; i++ {
		is := issues[i-1]
		line := "  " + fallback(is.Path, "(repository)") + ": " + is.Reason
		if i == rows-1 && len(issues) > rows-1 {
			line = fmt.Sprintf("  … and %d more", len(issues)-(rows-2))
		}
		a.put(r.X+1, r.Y+i, max(0, r.W-2), fitLabel(line, max(0, r.W-2)), st)
	}
	return core.Rect{X: r.X, Y: r.Y + rows, W: r.W, H: r.H - rows}
}
