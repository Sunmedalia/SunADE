// Package eval provides a deterministic trajectory-replay and benchmark harness
// to measure Dodo Native Agent reliability, edit accuracy, KV cache hit rate,
// compaction recovery, and guardrail behavior as measurable engineering artifacts.
package eval

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"dodo/internal/acp"
	"dodo/internal/agent"
	"dodo/internal/agent/harness"
	"dodo/internal/agent/llm"
	"dodo/internal/agent/tools"
	"dodo/internal/config"
)

// Scenario defines one self-contained coding benchmark task.
type Scenario struct {
	ExpectedStop      string
	ExpectToolFailure bool // Negative fixtures exercise rejection, not recovery.
	EditTargets       []string
	Interactive       bool
	Registry          *tools.Registry
	PromptVersion     string
	Name              string
	InitialFiles      map[string]string
	Mode              string
	Prompt            string
	ConfigOverride    func(*config.NativeAgentConfig)
	Provider          llm.Provider
	SubagentProvider  llm.Provider
	SubagentModel     string
	Model             string
	HostWrapper       func(base *agent.LocalHostEnv) agent.HostEnv
	Verify            func(root string, sess *harness.Session, events []harness.Event) error
}

// ScenarioResult records quantitative telemetry for one evaluated scenario.
type ScenarioResult struct {
	FirstEdits         int                    `json:"firstEdits"`
	Verification       string                 `json:"verification,omitempty"`
	TimeToFirstTokenMs *int64                 `json:"timeToFirstTokenMs,omitempty"`
	ErrorKinds         map[string]int         `json:"errorKinds,omitempty"`
	PromptVersion      string                 `json:"promptVersion"`
	Name               string                 `json:"name"`
	Passed             bool                   `json:"passed"`
	Error              string                 `json:"error,omitempty"`
	StopReason         string                 `json:"stopReason"`
	ToolCalls          int                    `json:"toolCalls"`
	ToolErrors         int                    `json:"toolErrors"`
	EditCalls          int                    `json:"editCalls"`
	EditSuccesses      int                    `json:"editSuccesses"`
	Compactions        int                    `json:"compactions"`
	Checkpoints        int                    `json:"checkpoints"`
	Subagents          int                    `json:"subagents"`
	InputTokens        int                    `json:"inputTokens"`
	CacheReadTokens    int                    `json:"cacheReadTokens"`
	CacheWriteTokens   int                    `json:"cacheWriteTokens"`
	OutputTokens       int                    `json:"outputTokens"`
	CacheHitRatio      float64                `json:"cacheHitRatio"`
	EstimatedCostUSD   float64                `json:"estimatedCostUSD"`
	DurationMs         int64                  `json:"durationMs"`
	RequestMetrics     harness.RequestMetrics `json:"requestMetrics"`
}

// SuiteReport aggregates metrics across all scenarios in an evaluation run.
type SuiteReport struct {
	VerificationRate  float64          `json:"verificationRate"`
	RecoveryRate      float64          `json:"recoveryRate"`
	ToolErrorRate     float64          `json:"toolErrorRate"`
	TokensPerSuccess  float64          `json:"tokensPerSuccess"`
	P50DurationMs     int64            `json:"p50DurationMs"`
	P95DurationMs     int64            `json:"p95DurationMs"`
	Total             int              `json:"total"`
	Passed            int              `json:"passed"`
	PassRate          float64          `json:"passRate"`
	EditFirstPassRate float64          `json:"editFirstPassRate"`
	MeanCacheHitRatio float64          `json:"meanCacheHitRatio"`
	TotalEstimatedUSD float64          `json:"totalEstimatedUSD"`
	Results           []ScenarioResult `json:"results"`
}

func (r SuiteReport) JSON() string {
	b, _ := json.MarshalIndent(r, "", "  ")
	return string(b)
}

// RunSuite executes all scenarios in isolated temporary workspaces and returns
// a structured SuiteReport.
func RunSuite(ctx context.Context, scenarios []Scenario) SuiteReport {
	report := SuiteReport{
		Total:   len(scenarios),
		Results: make([]ScenarioResult, 0, len(scenarios)),
	}
	var totalEdits, editSuccesses, edits, verified, recovered, attempts, tokens, failures, calls int
	var durations []int64
	var sumCacheRatio float64
	var cacheCount int

	for _, sc := range scenarios {
		res := runScenario(ctx, sc)
		report.Results = append(report.Results, res)
		if res.Passed {
			report.Passed++
		}
		totalEdits += len(sc.EditTargets)
		editSuccesses += res.FirstEdits
		if res.Verification != "" {
			edits++
			if res.Verification == "passed" {
				verified++
			}
		}
		m := res.RequestMetrics
		if !sc.ExpectToolFailure && m.StreamRetries+m.EmptyRetries+m.OverflowRetries+res.ErrorKinds["arguments"]+res.ErrorKinds["execution"] > 0 {
			attempts++
			if res.Passed && res.StopReason == acp.StopReasonEndTurn {
				recovered++
			}
		}
		calls += res.ToolCalls
		failures += res.ToolErrors
		tokens += res.InputTokens + res.OutputTokens + res.CacheReadTokens + res.CacheWriteTokens
		durations = append(durations, res.DurationMs)
		if res.InputTokens+res.CacheReadTokens+res.CacheWriteTokens > 0 {
			sumCacheRatio += res.CacheHitRatio
			cacheCount++
		}
		report.TotalEstimatedUSD += res.EstimatedCostUSD
	}
	report.RecoveryRate = float64(recovered) / float64(max(1, attempts))
	report.VerificationRate = float64(verified) / float64(max(1, edits))
	report.ToolErrorRate = float64(failures) / float64(max(1, calls))
	if report.Passed > 0 {
		report.TokensPerSuccess = float64(tokens) / float64(report.Passed)
	}
	if report.Total > 0 {
		slices.Sort(durations)
		report.P50DurationMs = durations[(report.Total-1)/2]
		report.P95DurationMs = durations[(95*report.Total-1)/100]
		report.PassRate = float64(report.Passed) / float64(report.Total)
	}
	if totalEdits > 0 {
		report.EditFirstPassRate = float64(editSuccesses) / float64(totalEdits)
	}
	if cacheCount > 0 {
		report.MeanCacheHitRatio = sumCacheRatio / float64(cacheCount)
	}
	return report
}

func runScenario(ctx context.Context, sc Scenario) ScenarioResult {
	start := time.Now()
	res := ScenarioResult{Name: sc.Name, ErrorKinds: map[string]int{}, PromptVersion: sc.PromptVersion}
	if res.PromptVersion == "" {
		res.PromptVersion = harness.PromptVersion
	}
	pending := map[string]bool{}
	for _, path := range sc.EditTargets {
		pending[filepath.Clean(path)] = true
	}
	root, err := os.MkdirTemp("", "dodo-agent-eval-*")
	if err != nil {
		res.Error = err.Error()
		return res
	}
	defer os.RemoveAll(root)

	stateDir, err := os.MkdirTemp("", "dodo-agent-eval-state-*")
	if err != nil {
		res.Error = err.Error()
		return res
	}
	defer os.RemoveAll(stateDir)

	for rel, content := range sc.InitialFiles {
		if !filepath.IsLocal(rel) {
			res.Error = "invalid fixture path"
			return res
		}
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
			res.Error = err.Error()
			return res
		}
		if err := os.WriteFile(full, []byte(content), 0644); err != nil {
			res.Error = err.Error()
			return res
		}
	}

	cfg := config.DefaultNativeAgentConfig()
	if sc.Mode != "" {
		cfg.DefaultMode = sc.Mode
	}
	if sc.ConfigOverride != nil {
		sc.ConfigOverride(&cfg)
	}
	model := sc.Model
	if model == "" {
		model = "claude-sonnet-4-5"
	}

	baseHost := agent.NewLocalHostEnv(root, false, true)
	var host agent.HostEnv = baseHost
	if sc.HostWrapper != nil {
		host = sc.HostWrapper(baseHost)
	}

	// Harness serializes OnEvent; the mutex keeps this collector safe even if
	// that contract is relaxed (read-only tool batches run in parallel).
	var (
		evMu   sync.Mutex
		events []harness.Event
	)
	start = time.Now()
	sess, err := harness.NewSession(harness.Options{
		WorkspaceKey: root,
		HomeDir:      stateDir, ConfigDir: stateDir,
		Interactive: sc.Interactive, Registry: sc.Registry, PromptVersion: sc.PromptVersion,
		SessionDir:       filepath.Join(stateDir, "sessions"),
		CheckpointDir:    filepath.Join(stateDir, "checkpoints"),
		ScratchDir:       filepath.Join(stateDir, "scratch"),
		Config:           cfg,
		ProviderCfg:      cfg.Providers[sc.Provider.ID()],
		ProviderID:       sc.Provider.ID(),
		Provider:         sc.Provider,
		Model:            model,
		SubagentProvider: sc.SubagentProvider,
		SubagentModel:    sc.SubagentModel,
		Host:             host,
		OnEvent: func(ev harness.Event) {
			evMu.Lock()
			defer evMu.Unlock()
			events = append(events, ev)
			switch ev.Kind {
			case harness.EventTextDelta:
				if res.TimeToFirstTokenMs == nil && ev.Text != "" {
					elapsed := time.Since(start).Milliseconds()
					res.TimeToFirstTokenMs = &elapsed
				}
			case harness.EventVerification:
				res.Verification = ev.Status
			case harness.EventToolDone:
				res.ToolCalls++
				if ev.IsError {
					res.ToolErrors++
					kind := ev.ErrorKind
					if kind == "" {
						kind = "execution"
					}
					res.ErrorKinds[kind]++
				}
				if ev.ToolName == "Edit" || ev.ToolName == "MultiEdit" || ev.ToolName == "Write" {
					res.EditCalls++
					var input struct {
						Path string `json:"file_path"`
					}
					if json.Unmarshal(ev.RawInput, &input) == nil && strings.TrimSpace(input.Path) != "" {
						path := filepath.Clean(input.Path)
						if filepath.IsAbs(path) {
							path, _ = filepath.Rel(root, path)
						}
						if pending[path] && !ev.IsError && len(ev.Diffs) > 0 {
							res.FirstEdits++
						}
						delete(pending, path)
					}
					if !ev.IsError {
						res.EditSuccesses++
					}
				}
			case harness.EventCompacted:
				res.Compactions++
			case harness.EventCheckpointCreated:
				res.Checkpoints++
			case harness.EventSubagentDone:
				res.Subagents++
			}
		},
	})
	if err != nil {
		res.Error = err.Error()
		return res
	}
	defer sess.Close()

	stopReason, err := sess.Prompt(ctx, sc.Prompt, nil, nil)
	res.StopReason = stopReason
	res.DurationMs = time.Since(start).Milliseconds()

	tot, _, _ := sess.Telemetry()
	res.InputTokens = tot.InputTokens
	res.CacheReadTokens = tot.CacheReadTokens
	res.CacheWriteTokens = tot.CacheWriteTokens
	res.RequestMetrics = sess.RequestMetrics()
	res.OutputTokens = tot.OutputTokens
	res.CacheHitRatio = tot.CacheHitRatio()
	res.EstimatedCostUSD = tot.EstimatedCostUSD()

	if err != nil {
		res.Error = fmt.Sprintf("prompt failed: %v", err)
		return res
	}
	if sc.ExpectedStop == "" {
		sc.ExpectedStop = acp.StopReasonEndTurn
	}
	if stopReason != sc.ExpectedStop {
		res.Error = fmt.Sprintf("stop reason %q, expected %q", stopReason, sc.ExpectedStop)
		return res
	}
	if sc.Verify != nil {
		evMu.Lock()
		evSnapshot := append([]harness.Event(nil), events...)
		evMu.Unlock()
		if verr := sc.Verify(root, sess, evSnapshot); verr != nil {
			res.Error = verr.Error()
			return res
		}
	}
	res.Passed = true
	return res
}
