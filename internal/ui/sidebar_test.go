package ui

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gdamore/tcell/v3"
	gitservice "sunade/internal/git"
)

func TestActivityBarSwitchesPersistentSidebars(t *testing.T) {
	a, _ := testApp(t)
	a.treeQuery = "remember"
	a.treeQueryCursor = len(a.treeQuery)
	a.execute("activity.search")
	if a.sidebarView != "Search" || a.focus != "searchInput" || a.modal != nil || a.panelVisible {
		t.Fatal("Search is not an independent drawer view")
	}
	a.setSearchQuery("needle")
	a.stopWorkspaceSearch()
	a.search.top = 2
	a.execute("activity.git")
	if a.sidebarView != "Git" || a.panelVisible {
		t.Fatal("Git opened bottom panel")
	}
	a.execute("activity.explorer")
	if a.treeQuery != "remember" {
		t.Fatal("Explorer state lost")
	}
	a.execute("activity.search")
	if a.search.query != "needle" || a.search.top != 2 {
		t.Fatal("Search state lost")
	}
	a.execute("activity.search")
	if a.sidebar || (a.focus != "acpInput" && a.focus != "editor") {
		t.Fatal("toggling active drawer view did not hide drawer")
	}
	a.draw()
	if a.activityRect.W != 0 || a.sideRect.W != 0 {
		t.Fatal("minimalist TUI must have no legacy activity bar and hidden drawer")
	}
	a.execute("activity.search")
	if !a.sidebar || a.search.query != "needle" {
		t.Fatal("reopening drawer did not restore Search state")
	}
}
func TestSearchSidebarRunsAndJumpsWithUnicode(t *testing.T) {
	if _, e := exec.LookPath("rg"); e != nil {
		t.Skip("ripgrep not installed")
	}
	a, _ := testApp(t)
	dir := filepath.Join(a.root, "deep")
	os.Mkdir(dir, 0755)
	path := filepath.Join(dir, "result.txt")
	source := "中 needle needle\nsecond\n"
	os.WriteFile(path, []byte(source), 0644)
	a.workspaceSearch()
	a.paste("needle")
	a.key(tcell.NewEventKey(tcell.KeyEnter, "", 0))
	waitUpdates(t, a, func() bool { return !a.search.running })
	if len(a.search.results) != 2 || a.search.results[0].Column != len("中 ") || a.modal != nil {
		t.Fatal("search results", a.search.results)
	}
	a.search.selected = 1
	a.draw()
	for _, hit := range a.sideHits {
		if hit.Index == 1 {
			click(a, hit.X+1, hit.Y)
			break
		}
	}
	if a.focus != "editor" || a.view().Doc.Buffer.String() != source || a.view().Head() != len("中 needle ") {
		t.Fatal("search result did not navigate by UTF-8 byte column", a.view().Head())
	}
	a.showSidebar("Explorer")
	a.showSidebar("Search")
	if len(a.search.results) != 2 || a.search.query != "needle" {
		t.Fatal("results disappeared after switching")
	}
	a.search.options.Regex = true
	a.setSearchQuery("[")
	a.startWorkspaceSearch()
	waitUpdates(t, a, func() bool { return !a.search.running })
	if a.search.errMsg == "" {
		t.Fatal("invalid regex did not report error")
	}
	a.setSearchQuery("needle")
	a.startWorkspaceSearch()
	a.clearWorkspaceSearch()
	for len(a.updates) > 0 {
		(<-a.updates)()
	}
	if a.search.query != "" || len(a.search.results) != 0 || a.search.running {
		t.Fatal("stale search overwrote clear")
	}
}
func TestSearchSidebarKeyboardInputAndFocus(t *testing.T) {
	a, _ := testApp(t)
	a.workspaceSearch()
	a.paste("中👩‍💻é")
	a.key(tcell.NewEventKey(tcell.KeyBackspace, "", 0))
	if a.search.query != "中👩‍💻" {
		t.Fatal("search split grapheme")
	}
	a.stopWorkspaceSearch()
	a.cycleFocus()
	if a.focus != "acpInput" && a.focus != "editor" {
		t.Fatalf("F6 from Search expected workspace canvas focus, got %q", a.focus)
	}
	seenSearch := false
	for range 4 {
		a.cycleFocus()
		if a.focus == "searchInput" {
			seenSearch = true
			break
		}
	}
	if !seenSearch {
		t.Fatalf("F6 did not cycle back to active Search, got %q", a.focus)
	}
	a.key(tcell.NewEventKey(tcell.KeyCtrlB, "", 0))
	if a.sidebar || (a.focus != "acpInput" && a.focus != "editor") {
		t.Fatal("Ctrl+B failed in input")
	}
	a.key(tcell.NewEventKeyEx(tcell.KeyRune, "E", tcell.ModCtrl|tcell.ModShift, true, tcell.KeyE, 1))
	if a.sidebarView != "Explorer" || a.focus != "tree" {
		t.Fatal("Explorer shortcut")
	}
	a.key(tcell.NewEventKeyEx(tcell.KeyRune, "F", tcell.ModCtrl|tcell.ModShift, true, tcell.KeyF, 1))
	if a.sidebarView != "Search" || a.search.query != "中👩‍💻" {
		t.Fatal("Search shortcut lost state")
	}
}
func TestGitSidebarGroupsAndTargetsCorrectVersion(t *testing.T) {
	a, _ := testApp(t)
	ctx := context.Background()
	for _, args := range [][]string{{"init", "-q"}, {"config", "user.name", "SunBook Test"}, {"config", "user.email", "test@example.invalid"}, {"config", "commit.gpgsign", "false"}, {"config", "core.hooksPath", "/dev/null"}} {
		if _, e := gitservice.Run(ctx, a.root, args...); e != nil {
			t.Fatal(e)
		}
	}
	path := filepath.Join(a.root, "tracked.txt")
	os.WriteFile(path, []byte("base\n"), 0644)
	gitservice.Stage(ctx, a.root, "tracked.txt")
	if e := gitservice.Commit(ctx, a.root, "fixture"); e != nil {
		t.Fatal(e)
	}
	os.WriteFile(path, []byte("staged\n"), 0644)
	gitservice.Stage(ctx, a.root, "tracked.txt")
	os.WriteFile(path, []byte("unstaged\n"), 0644)
	os.WriteFile(filepath.Join(a.root, "fresh.txt"), []byte("new\n"), 0644)
	a.showSidebar("Git")
	waitUpdates(t, a, func() bool { return !a.gitBusy && !a.gitReading })
	if a.gitError != "" || len(a.gitEntries()) != 3 || a.panelVisible {
		t.Fatal("Git sidebar", a.gitError, a.gitEntries())
	}
	var staged, work int
	for i, e := range a.gitEntries() {
		if a.git.Files[e.File].Path == "tracked.txt" {
			if e.Staged {
				staged = i
			} else {
				work = i
			}
		}
	}
	a.gitSelected = staged
	a.selectedGitDiff()
	waitUpdates(t, a, func() bool { return a.comparison != nil })
	body := a.comparison.Pair.Patch
	if !strings.Contains(body, "+staged") || strings.Contains(body, "+unstaged") {
		t.Fatal("staged row opened worktree diff", body)
	}
	a.closeComparison()
	a.gitSelected = work
	a.selectedGitDiff()
	waitUpdates(t, a, func() bool { return a.comparison != nil })
	body = a.comparison.Pair.Patch
	if !strings.Contains(body, "+unstaged") {
		t.Fatal("worktree row opened staged diff", body)
	}
	a.closeComparison()
	a.gitSelected = work
	a.refreshGit() // A background status read must not swallow Stage.
	if !a.gitReading {
		t.Fatal("fixture did not start background refresh")
	}
	a.gitAction(true)
	waitUpdates(t, a, func() bool { return !a.gitBusy && !a.gitReading })
	if len(a.gitEntries()) != 2 {
		t.Fatal("stage did not merge the two versions", a.gitEntries())
	}
	for i, e := range a.gitEntries() {
		if a.git.Files[e.File].Path == "tracked.txt" && e.Staged {
			a.gitSelected = i
		}
	}
	a.gitAction(false)
	waitUpdates(t, a, func() bool { return !a.gitBusy && !a.gitReading })
	for _, e := range a.gitEntries() {
		if e.Staged {
			t.Fatal("unstage did not update sidebar")
		}
	}
	a.draw()
	found := false
	for _, b := range a.buttons {
		if b.Command == "git.commit" {
			found = true
		}
	}
	if !found {
		t.Fatal("Git controls not clickable")
	}
}
