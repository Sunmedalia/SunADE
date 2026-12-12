package git

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"

	"dodo/internal/toolpath"
)

// ErrGHUnavailable reports that the GitHub CLI is not installed or not on PATH.
var ErrGHUnavailable = errors.New("GitHub CLI (gh) not found; install it and run `gh auth login`")

// PRCheck is one CI check or commit status attached to a pull request head.
type PRCheck struct {
	Name, Status, Conclusion string
}

// State collapses CheckRun status/conclusion and StatusContext state into
// pass, fail, pending or skip.
func (c PRCheck) State() string {
	switch strings.ToUpper(c.Conclusion) {
	case "SUCCESS":
		return "pass"
	case "FAILURE", "ERROR", "TIMED_OUT", "CANCELLED", "ACTION_REQUIRED", "STARTUP_FAILURE":
		return "fail"
	case "SKIPPED", "NEUTRAL", "STALE":
		return "skip"
	}
	return "pending"
}

type PRReview struct {
	Author, State string
}

// PullRequest is the subset of `gh pr view --json` the workbench shows.
type PullRequest struct {
	Number                             int
	Title, State, URL, Author          string
	BaseRef, HeadRef                   string
	ReviewDecision, Mergeable, Body    string
	UpdatedAt                          string
	IsDraft                            bool
	Additions, Deletions, ChangedFiles int
	Comments                           int
	Checks                             []PRCheck
	Reviews                            []PRReview
}

// PRSummary is one row of `gh pr list`.
type PRSummary struct {
	Number                                 int
	Title, HeadRef, Author, ReviewDecision string
	IsDraft                                bool
}

const prViewFields = "number,title,state,url,author,baseRefName,headRefName,isDraft,reviewDecision,mergeable,additions,deletions,changedFiles,body,statusCheckRollup,reviews,comments,updatedAt"

func ghCommand(ctx context.Context, dir string, args ...string) (*exec.Cmd, error) {
	resolver := toolpath.FromContext(ctx)
	bin, envPATH := "", ""
	if res, err := resolver.Resolve(toolpath.ResolveRequest{
		ToolID:            "gh",
		Primary:           toolpath.Candidate{Command: "gh"},
		AllowProjectLocal: false,
		DisallowBatch:     true,
	}); err == nil {
		bin, envPATH = res.Path, res.EnvPATH
	} else {
		return nil, ErrGHUnavailable
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = dir
	cmd.Env = toolpath.ApplyEnv(os.Environ(), envPATH, resolver.ClientEnv(), nil)
	cmd.Env = append(cmd.Env, "GH_PROMPT_DISABLED=1", "GH_NO_UPDATE_NOTIFIER=1", "NO_COLOR=1", "GH_PAGER=", "PAGER=cat")
	return cmd, nil
}

func runGH(ctx context.Context, dir string, args ...string) ([]byte, error) {
	cmd, err := ghCommand(ctx, dir, args...)
	if err != nil {
		return nil, err
	}
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return nil, fmt.Errorf("gh: %s", msg)
	}
	return out, nil
}

// isNoPR matches gh's message for a branch without an associated pull request.
func isNoPR(err error) bool {
	if err == nil {
		return false
	}
	s := strings.ToLower(err.Error())
	return strings.Contains(s, "no pull requests found") || strings.Contains(s, "no open pull requests")
}

// ViewPullRequest returns the pull request with the given number, or the one
// for dir's current branch when number is 0. A branch without a PR yields (nil, nil).
func ViewPullRequest(ctx context.Context, dir string, number int) (*PullRequest, error) {
	args := []string{"pr", "view"}
	if number > 0 {
		args = append(args, strconv.Itoa(number))
	}
	args = append(args, "--json", prViewFields)
	out, err := runGH(ctx, dir, args...)
	if isNoPR(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return parsePullRequest(out)
}

// ListPullRequests returns open pull requests for dir's repository, newest first.
func ListPullRequests(ctx context.Context, dir string, limit int) ([]PRSummary, error) {
	if limit <= 0 {
		limit = 30
	}
	out, err := runGH(ctx, dir, "pr", "list", "--state", "open", "--limit", strconv.Itoa(limit),
		"--json", "number,title,headRefName,author,isDraft,reviewDecision")
	if err != nil {
		return nil, err
	}
	return parsePRList(out)
}

type ghAuthor struct {
	Login string `json:"login"`
}

func parsePullRequest(data []byte) (*PullRequest, error) {
	var raw struct {
		Number         int               `json:"number"`
		Title          string            `json:"title"`
		State          string            `json:"state"`
		URL            string            `json:"url"`
		Author         ghAuthor          `json:"author"`
		BaseRefName    string            `json:"baseRefName"`
		HeadRefName    string            `json:"headRefName"`
		IsDraft        bool              `json:"isDraft"`
		ReviewDecision string            `json:"reviewDecision"`
		Mergeable      string            `json:"mergeable"`
		Additions      int               `json:"additions"`
		Deletions      int               `json:"deletions"`
		ChangedFiles   int               `json:"changedFiles"`
		Body           string            `json:"body"`
		UpdatedAt      string            `json:"updatedAt"`
		Comments       []json.RawMessage `json:"comments"`
		Reviews        []struct {
			Author ghAuthor `json:"author"`
			State  string   `json:"state"`
		} `json:"reviews"`
		StatusCheckRollup []struct {
			Name       string `json:"name"`
			Context    string `json:"context"`
			Status     string `json:"status"`
			Conclusion string `json:"conclusion"`
			State      string `json:"state"`
		} `json:"statusCheckRollup"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("gh: parse pr view: %w", err)
	}
	pr := &PullRequest{
		Number: raw.Number, Title: raw.Title, State: raw.State, URL: raw.URL, Author: raw.Author.Login,
		BaseRef: raw.BaseRefName, HeadRef: raw.HeadRefName, IsDraft: raw.IsDraft,
		ReviewDecision: raw.ReviewDecision, Mergeable: raw.Mergeable, Additions: raw.Additions,
		Deletions: raw.Deletions, ChangedFiles: raw.ChangedFiles, Body: raw.Body, UpdatedAt: raw.UpdatedAt,
		Comments: len(raw.Comments),
	}
	for _, r := range raw.Reviews {
		pr.Reviews = append(pr.Reviews, PRReview{Author: r.Author.Login, State: r.State})
	}
	for _, c := range raw.StatusCheckRollup {
		chk := PRCheck{Name: c.Name, Status: c.Status, Conclusion: c.Conclusion}
		if chk.Name == "" { // StatusContext
			chk.Name = c.Context
			switch strings.ToUpper(c.State) {
			case "SUCCESS":
				chk.Conclusion = "SUCCESS"
			case "FAILURE", "ERROR":
				chk.Conclusion = "FAILURE"
			}
			chk.Status = c.State
		}
		pr.Checks = append(pr.Checks, chk)
	}
	return pr, nil
}

func parsePRList(data []byte) ([]PRSummary, error) {
	var raw []struct {
		Number         int      `json:"number"`
		Title          string   `json:"title"`
		HeadRefName    string   `json:"headRefName"`
		Author         ghAuthor `json:"author"`
		IsDraft        bool     `json:"isDraft"`
		ReviewDecision string   `json:"reviewDecision"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("gh: parse pr list: %w", err)
	}
	out := make([]PRSummary, 0, len(raw))
	for _, r := range raw {
		out = append(out, PRSummary{Number: r.Number, Title: r.Title, HeadRef: r.HeadRefName, Author: r.Author.Login, IsDraft: r.IsDraft, ReviewDecision: r.ReviewDecision})
	}
	return out, nil
}

// OpenPullRequestInBrowser opens the PR (number, or the current branch's when 0) via `gh pr view --web`.
func OpenPullRequestInBrowser(ctx context.Context, dir string, number int) error {
	args := []string{"pr", "view"}
	if number > 0 {
		args = append(args, strconv.Itoa(number))
	}
	_, err := runGH(ctx, dir, append(args, "--web")...)
	return err
}
