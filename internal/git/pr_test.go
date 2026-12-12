package git

import (
	"errors"
	"testing"
)

func TestParsePullRequest(t *testing.T) {
	data := []byte(`{"number":7,"title":"feat: x","state":"OPEN","url":"https://github.com/o/r/pull/7",
	"author":{"login":"alice"},"baseRefName":"main","headRefName":"feat/x","isDraft":true,
	"reviewDecision":"CHANGES_REQUESTED","mergeable":"MERGEABLE","additions":10,"deletions":2,"changedFiles":3,
	"body":"hello","updatedAt":"2026-12-01T10:00:00Z","comments":[{},{}],
	"reviews":[{"author":{"login":"bob"},"state":"APPROVED"}],
	"statusCheckRollup":[
	  {"__typename":"CheckRun","name":"test","status":"COMPLETED","conclusion":"SUCCESS"},
	  {"__typename":"CheckRun","name":"lint","status":"IN_PROGRESS","conclusion":""},
	  {"__typename":"StatusContext","context":"ci/legacy","state":"FAILURE"}]}`)
	pr, err := parsePullRequest(data)
	if err != nil {
		t.Fatal(err)
	}
	if pr.Number != 7 || pr.Author != "alice" || pr.HeadRef != "feat/x" || !pr.IsDraft || pr.Comments != 2 || pr.ChangedFiles != 3 {
		t.Fatalf("unexpected PR: %+v", pr)
	}
	if len(pr.Reviews) != 1 || pr.Reviews[0].Author != "bob" {
		t.Fatalf("unexpected reviews: %+v", pr.Reviews)
	}
	want := []string{"pass", "pending", "fail"}
	if len(pr.Checks) != len(want) {
		t.Fatalf("checks: %+v", pr.Checks)
	}
	for i, c := range pr.Checks {
		if c.State() != want[i] {
			t.Fatalf("check %q state %q, want %q", c.Name, c.State(), want[i])
		}
	}
	if pr.Checks[2].Name != "ci/legacy" {
		t.Fatalf("status context name not used: %+v", pr.Checks[2])
	}
}

func TestParsePRList(t *testing.T) {
	list, err := parsePRList([]byte(`[{"number":3,"title":"a","headRefName":"b","author":{"login":"c"},"isDraft":false}]`))
	if err != nil || len(list) != 1 || list[0].Number != 3 || list[0].Author != "c" || list[0].HeadRef != "b" {
		t.Fatalf("list=%+v err=%v", list, err)
	}
	if _, err := parsePRList([]byte(`not json`)); err == nil {
		t.Fatal("expected parse error")
	}
}

func TestIsNoPR(t *testing.T) {
	if !isNoPR(errors.New(`gh: no pull requests found for branch "x"`)) {
		t.Fatal("expected no-PR match")
	}
	if isNoPR(errors.New("gh: HTTP 401")) || isNoPR(nil) {
		t.Fatal("unexpected no-PR match")
	}
}
