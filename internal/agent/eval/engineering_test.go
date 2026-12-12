package eval

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dodo/internal/acp"
	"dodo/internal/agent/harness"
	"dodo/internal/agent/llm"
	"dodo/internal/agent/tools"
	"dodo/internal/config"
)

func replayCall(id, name, args string) replayStep {
	return replayStep{toolCalls: []llm.ContentPart{{Type: "tool_use", ToolCallID: id, ToolName: name, Input: json.RawMessage(args)}}}
}

func engineeringScenarios() []Scenario {
	var cases []Scenario
	for _, tc := range []struct {
		name, mode, tool, args string
		fails                  bool
	}{
		{"read-range", "ask", "Read", `{"file_path":"main.go","offset":1,"limit":1}`, false},
		{"missing-file", "auto", "Read", `{"file_path":"none"}`, true},
		{"invalid-read", "auto", "Read", `{}`, true},
		{"unknown-tool", "auto", "unknown", `{}`, true},
		{"ask-denial", "ask", "Write", `{"file_path":"main.go","content":"x"}`, true},
		{"review-denial", "review", "Edit", `{"file_path":"main.go","old_string":"main","new_string":"x"}`, true},
		{"invalid-plan", "plan", "update_plan", `{"entries":"wrong type"}`, true},
		{"missing-match", "auto", "Edit", `{"file_path":"main.go","old_string":"none","new_string":"x"}`, true},
		{"ambiguous-edit", "auto", "Edit", `{"file_path":"main.go","old_string":"main","new_string":"x"}`, true},
		{"invalid-batch", "auto", "MultiEdit", `{"file_path":"main.go","edits":[{"old_string":"package","new_string":"x"},{"old_string":"none","new_string":"y"}]}`, true},
		{"verify-delegation-policy", "plan", "spawn_subagent", `{"role":"verify","prompt":"test"}`, true},
		{"search", "ask", "Grep", `{"pattern":"main"}`, false},
		{"file-discovery", "ask", "Glob", `{"pattern":"*.go"}`, false},
	} {
		const src = "package main\nfunc main(){}\n"
		cases = append(cases, Scenario{Name: tc.name, ExpectToolFailure: tc.fails, Mode: tc.mode, InitialFiles: map[string]string{"main.go": src}, Prompt: "Inspect main.go using " + tc.tool, Provider: &replayProvider{id: "offline", steps: []replayStep{replayCall("a", tc.tool, tc.args), {text: "done"}}}, Verify: func(root string, s *harness.Session, events []harness.Event) error {
			data, err := os.ReadFile(filepath.Join(root, "main.go"))
			if err != nil || string(data) != src || len(s.Checkpoints()) != 0 {
				return fmt.Errorf("unexpected workspace change")
			}
			for _, e := range events {
				if e.Kind == harness.EventToolDone && e.ToolName == tc.tool && e.IsError == tc.fails {
					return nil
				}
			}
			return fmt.Errorf("expected %s error=%t", tc.tool, tc.fails)
		}})
	}
	for _, name := range []string{"cancel", "cost-cap", "step-cap"} {
		sc := Scenario{Name: name, Prompt: "Inspect this project", ExpectedStop: acp.StopReasonMaxTurnRequests}
		step := replayCall("r", "Read", `{"file_path":"go.mod"}`)
		switch name {
		case "cancel":
			step = replayStep{err: context.Canceled}
			sc.ExpectedStop = acp.StopReasonCancelled
		case "step-cap":
			sc.ConfigOverride = func(c *config.NativeAgentConfig) { c.MaxStepsPerTurn = 1 }
		case "cost-cap":
			step.usage.EstimatedCostNano = 2000000
			sc.ConfigOverride = func(c *config.NativeAgentConfig) { c.MaxCostUSDPerTurn = 0.001 }
		}
		sc.Provider = &replayProvider{id: "offline", steps: []replayStep{step}}
		cases = append(cases, sc)
	}
	const initial = "package calc\nfunc Twice(x int) int {return x}\n"
	cases = append(cases, Scenario{Name: "compile-test-rewind", Prompt: "Fix Twice and add a test", EditTargets: []string{"calc.go", "calc_test.go"}, InitialFiles: map[string]string{"go.mod": "module example.com/calc\ngo 1.21\n", "calc.go": initial}, Provider: &replayProvider{id: "offline", steps: []replayStep{
		replayCall("r", "Read", `{"file_path":"calc.go"}`),
		replayCall("e", "Edit", `{"file_path":"calc.go","old_string":"return x","new_string":"return 2*x"}`),
		replayCall("w", "Write", `{"file_path":"calc_test.go","content":"package calc\nimport \"testing\"\nfunc TestTwice(t *testing.T){if Twice(3)!=6{t.Fatal(\"incorrect\")}}\n"}`),
		replayCall("check", "Bash", `{"command":"go test ./..."}`),
		{text: "fixed"},
	}}, Verify: func(root string, s *harness.Session, events []harness.Event) error {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		passed := false
		for _, ev := range events {
			if ev.Kind == harness.EventVerification && ev.Status == "passed" && ev.EditVersion == 2 {
				passed = true
			}
			if ev.Kind == harness.EventToolDone && ev.ToolName == "Bash" && ev.IsError {
				return fmt.Errorf("go test failed: %s", ev.Text)
			}
		}
		if !passed {
			return fmt.Errorf("missing successful check after second edit")
		}
		if _, err := s.Rewind(ctx, ""); err != nil {
			return err
		}
		data, err := os.ReadFile(filepath.Join(root, "calc.go"))
		if err != nil || string(data) != initial {
			return fmt.Errorf("baseline not restored")
		}
		if _, err := os.Stat(filepath.Join(root, "calc_test.go")); !os.IsNotExist(err) {
			return fmt.Errorf("test file still exists")
		}
		return nil
	}})
	return cases
}

// This test sends only a synthetic fixture. The cost guard is checked between requests.
func TestLivePromptComparison(t *testing.T) {
	if os.Getenv("DODO_LIVE_EVAL") != "1" {
		t.Skip("set DODO_LIVE_EVAL=1 to enable paid requests")
	}
	id, model, key := os.Getenv("DODO_EVAL_PROVIDER"), os.Getenv("DODO_EVAL_MODEL"), os.Getenv("DODO_EVAL_API_KEY")
	cfg, ok := config.DefaultNativeAgentProviders()[id]
	if !ok || model == "" || key == "" || !llm.ResolveModelInfo(model, cfg).HasPricing() {
		t.Fatal("provide a built-in provider, priced model and API key")
	}
	provider, err := llm.NewProvider(id, cfg, key, "")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	for _, version := range []string{"v1", "v2"} {
		sc := Scenario{Name: "lookup-" + version, Mode: "ask", PromptVersion: version, Provider: provider, Model: model, Registry: tools.NewRegistry(tools.ReadTool{}), Prompt: "Explain the version constant. Read value.go and report the exact value of VersionTag.", InitialFiles: map[string]string{"value.go": "package demo\nconst VersionTag = \"mint-593\"\n"}, ConfigOverride: func(c *config.NativeAgentConfig) {
			c.MaxStepsPerTurn = 3
			c.MaxCostUSDPerTurn = .05
			c.MaxOutputTokens = 1024
		}, Verify: func(_ string, _ *harness.Session, events []harness.Event) error {
			var answer strings.Builder
			read := false
			for _, ev := range events {
				if ev.Kind == harness.EventToolDone && ev.ToolName == "Read" && !ev.IsError {
					read = true
				}
				if ev.Kind == harness.EventTextDelta {
					answer.WriteString(ev.Text)
				}
			}
			if !read || !strings.Contains(answer.String(), "mint-593") {
				return fmt.Errorf("missing read or incorrect answer")
			}
			return nil
		}}
		report := RunSuite(ctx, []Scenario{sc})
		t.Log(report.JSON())
		if report.Passed != 1 {
			t.Fail()
		}
	}
}
