package tui

import (
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"testing"
	"time"

	"dodo/internal/core"
	gitservice "dodo/internal/git"
	"github.com/gdamore/tcell/v3"
)

func gitT(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func drainPosts(t *testing.T, app *App) {
	t.Helper()
	select {
	case fn := <-app.postCh:
		fn()
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for background result")
	}
}

func clickText(t *testing.T, app *App, scr tcell.Screen, row int, needle string) {
	t.Helper()
	line := strings.Split(screenText(scr), "\n")[row]
	pos := strings.Index(line, needle)
	if pos < 0 {
		t.Fatalf("missing %q on row %d: %s", needle, row, line)
	}
	x := displayWidth(line[:pos]) + 1
	app.HandleEvent(tcell.NewEventMouse(x, row, tcell.Button1, tcell.ModNone))
	app.HandleEvent(tcell.NewEventMouse(x, row, tcell.ButtonNone, tcell.ModNone))
}

func TestClickBranchNameListsAndSwitchesLocalBranches(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	app, scr, _, dir := newTestApp(t, 140, 40)
	gitT(t, dir, "init", "-q", "-b", "main")
	gitT(t, dir, "add", ".")
	gitT(t, dir, "commit", "-qm", "init")
	gitT(t, dir, "branch", "feature/one")
	ws := app.mgr.ActiveWorkspace()
	app.mgr.SetWorkspaceBranch(ws.ID, "main")
	app.Draw()

	clickText(t, app, scr, 39, "⎇ main")
	drainPosts(t, app)
	if app.modal == nil || !strings.HasPrefix(app.modal.Title, "Local Branches") {
		t.Fatalf("expected local branch modal, got %+v", app.modal)
	}
	var names []string
	for _, it := range app.modal.Items {
		names = append(names, it.Label)
	}
	if len(names) != 2 || names[0] != "main" || app.modal.Items[0].Badge != "current" || names[1] != "feature/one" {
		t.Fatalf("unexpected branch items %v", names)
	}
	app.Draw()
	if txt := screenText(scr); !strings.Contains(txt, "feature/one") {
		t.Fatalf("branch list not rendered:\n%s", txt)
	}

	// Selecting a branch asks, then switches the checkout and the bottom bar label.
	app.modal.Items[1].Action()
	if app.modal == nil || !app.modal.Confirm {
		t.Fatal("expected switch confirmation")
	}
	app.modal.Items[0].Action()
	drainPosts(t, app)
	if got := app.mgr.WorkspaceBranch(ws); got != "feature/one" {
		t.Fatalf("workspace branch = %q", got)
	}
	app.Draw()
	lines := strings.Split(strings.TrimSuffix(screenText(scr), "\n"), "\n")
	if bottom := lines[len(lines)-1]; !strings.Contains(bottom, "⎇ feature/one") {
		t.Fatalf("bottom bar not updated: %s", bottom)
	}
}

func TestDiffPaneShowsPullRequestDetails(t *testing.T) {
	app, scr, _, _ := newTestApp(t, 140, 40)
	ws := app.mgr.ActiveWorkspace()
	app.mgr.SetWorkspaceBranch(ws.ID, "feat/x")
	st := app.prStateFor(ws.Root)
	st.details[prKey(0, "feat/x")] = &prDetail{pr: &gitservice.PullRequest{
		Number: 42, Title: "Add PR view", State: "OPEN", Author: "alice", HeadRef: "feat/x", BaseRef: "main",
		ReviewDecision: "APPROVED", Mergeable: "MERGEABLE", Additions: 5, Deletions: 1, ChangedFiles: 2,
		Body: "Shows PR details.", URL: "https://github.com/o/r/pull/42",
		Checks:  []gitservice.PRCheck{{Name: "unit-tests", Conclusion: "SUCCESS"}, {Name: "lint", Conclusion: "FAILURE"}},
		Reviews: []gitservice.PRReview{{Author: "bob", State: "APPROVED"}},
	}}
	st.listFetched = true
	st.list = []gitservice.PRSummary{{Number: 42, Title: "Add PR view", HeadRef: "feat/x", Author: "alice"}, {Number: 41, Title: "Other", HeadRef: "y", Author: "carol"}}

	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "d", tcell.ModAlt))
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "p", tcell.ModNone))
	app.Draw()
	p := ws.FindPaneByKind(core.PaneDiff)
	if !app.diffView(p.ID).showPR {
		t.Fatal("p should switch the diff pane to the PR view")
	}
	txt := screenText(scr)
	for _, want := range []string{"PR #42", "#42  Add PR view", "feat/x → main", "Review: approved", "✓ unit-tests", "✗ lint", "@bob", "Shows PR details.", "OPEN PULL REQUESTS (2)", "#41"} {
		if !strings.Contains(txt, want) {
			t.Fatalf("missing %q in PR view:\n%s", want, txt)
		}
	}
	if d := st.details[prKey(0, "feat/x")]; d.loading || st.listLoading {
		t.Fatal("cached PR state should not trigger a gh fetch")
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "p", tcell.ModNone))
	if app.diffView(p.ID).showPR {
		t.Fatal("p should return to the change list")
	}
}

// Panes on the same repository keep their own PR selection.
func TestPRDetailFollowsEachPaneSelection(t *testing.T) {
	app, _, _, _ := newTestApp(t, 140, 40)
	ws := app.mgr.ActiveWorkspace()
	app.mgr.SetWorkspaceBranch(ws.ID, "feat/x")
	st := app.prStateFor(ws.Root)
	st.listFetched = true
	st.details[prKey(41, "")] = &prDetail{pr: &gitservice.PullRequest{Number: 41}}
	st.details[prKey(0, "feat/x")] = &prDetail{pr: &gitservice.PullRequest{Number: 42}}

	other := &diffPaneView{prNumber: 41}
	branchMode := &diffPaneView{}
	if _, d := app.prSelection(ws, other); d.pr.Number != 41 {
		t.Fatalf("pane showing #41 got #%d", d.pr.Number)
	}
	if _, d := app.prSelection(ws, branchMode); d.pr.Number != 42 {
		t.Fatalf("branch-mode pane got #%d", d.pr.Number)
	}

	// After a branch switch the branch-mode pane misses the cache and refetches.
	app.mgr.SetWorkspaceBranch(ws.ID, "main")
	if _, d := app.prSelection(ws, branchMode); d != nil {
		t.Fatal("a new branch must not reuse the old branch's PR")
	}
	app.ensurePR(ws, branchMode)
	d := st.details[prKey(0, "main")]
	if d == nil || !d.loading {
		t.Fatal("expected a fetch for the new branch")
	}

	// Invalidation drops in-flight entries; a stale result cannot land.
	staleSeq := d.seq
	app.invalidatePRDetails(ws.Root)
	app.ensurePR(ws, branchMode)
	if nd := st.details[prKey(0, "main")]; nd == nil || nd.seq <= staleSeq {
		t.Fatal("refetch must use a newer request id")
	}
}

func TestBranchSwitchMessageReflectsEveryOutcome(t *testing.T) {
	gitErr := errors.New("hook exited 1")
	wrap := func(errs ...error) error {
		var out []error
		for _, e := range errs {
			out = append(out, fmt.Errorf("%w: %v", e, gitErr))
		}
		return errors.Join(out...)
	}
	cases := []struct {
		name      string
		err       error
		issues    int
		want, not []string
	}{
		{"success", nil, 0, []string{"Switched to main"}, []string{"not reviewable"}},
		{"success with issues", nil, 2, []string{"Switched to main", "2 changed file(s) not reviewable"}, nil},
		{"plain failure", gitErr, 0, []string{"Switch failed"}, []string{"Checkout changed"}},
		{"hook after checkout", wrap(core.ErrSwitchIncomplete), 0, []string{"Checkout changed to main", "rebuilt"}, []string{"failed", "could not be confirmed"}},
		{"hook and rebuild failure", wrap(core.ErrSwitchIncomplete, core.ErrReviewRebuild), 0, []string{"Checkout changed to main", "rebuild failed", "g in Diff retries"}, []string{"were rebuilt"}},
		{"unconfirmed, rebuilt", wrap(core.ErrSwitchIncomplete, core.ErrCheckoutUnconfirmed), 0, []string{"could not be confirmed", "rebuilt from the current HEAD"}, []string{"Checkout changed", "rebuild failed"}},
		{"unconfirmed and rebuild failure", wrap(core.ErrSwitchIncomplete, core.ErrCheckoutUnconfirmed, core.ErrReviewRebuild), 0, []string{"could not be confirmed", "cleared", "rebuild failed", "g in Diff retries"}, []string{"Checkout changed", "were rebuilt"}},
		{"rebuild failure only", wrap(core.ErrReviewRebuild), 0, []string{"Switched to main", "rebuild failed", "g in Diff retries"}, nil},
	}
	for _, c := range cases {
		msg := branchSwitchMessage("main", "main", c.issues, c.err)
		for _, w := range c.want {
			if !strings.Contains(msg, w) {
				t.Errorf("%s: %q lacks %q", c.name, msg, w)
			}
		}
		for _, n := range c.not {
			if strings.Contains(msg, n) {
				t.Errorf("%s: %q must not claim %q", c.name, msg, n)
			}
		}
	}
}

func TestMouseWheelScrollsPRView(t *testing.T) {
	app, _, _, _ := newTestApp(t, 140, 30)
	ws := app.mgr.ActiveWorkspace()
	app.mgr.SetWorkspaceBranch(ws.ID, "feat/x")
	st := app.prStateFor(ws.Root)
	st.listFetched = true
	st.details[prKey(0, "feat/x")] = &prDetail{pr: &gitservice.PullRequest{
		Number: 1, Title: "Long", State: "OPEN", Body: strings.Repeat("line\n", 80),
	}}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "d", tcell.ModAlt))
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "p", tcell.ModNone))
	app.Draw()
	p := ws.FindPaneByKind(core.PaneDiff)
	v := app.diffView(p.ID)
	cx, cy := p.Rect.X+p.Rect.W/2, p.Rect.Y+p.Rect.H/2
	for i := 0; i < 3; i++ {
		app.HandleEvent(tcell.NewEventMouse(cx, cy, tcell.WheelDown, tcell.ModNone))
	}
	if v.prScroll == 0 || v.scroll != 0 {
		t.Fatalf("wheel should scroll the PR view: prScroll=%d scroll=%d", v.prScroll, v.scroll)
	}
	app.Draw()
	before := v.prScroll
	app.HandleEvent(tcell.NewEventMouse(cx, cy, tcell.WheelUp, tcell.ModNone))
	if v.prScroll >= before {
		t.Fatalf("wheel up should scroll back: %d -> %d", before, v.prScroll)
	}
}
