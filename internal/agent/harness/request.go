package harness

import (
	"bytes"
	"fmt"
	"slices"

	"dodo/internal/agent/llm"
)

// effectiveBudgets derives the effective usable input budget and the matching
// per-request MaxOutputTokens from the same clamped output cap so AutoCompact
// headroom and actual provider requests never diverge (even when MaxOutputTokens
// exceeds a quarter of the context window).
func effectiveBudgets(mi llm.ModelInfo) (inputBudget int, maxOutput int) {
	win := mi.ContextWindow
	if win <= 0 {
		win = 200000
	}
	if mi.MaxOutputTokens > 0 {
		maxOutput = mi.MaxOutputTokens
		if capOut := max(256, win/2); maxOutput > capOut {
			maxOutput = capOut
		}
	} else {
		maxOutput = 16384
		if capOut := max(256, win/4); maxOutput > capOut {
			maxOutput = capOut
		}
	}
	if maxOutput >= win {
		maxOutput = max(1, win/2)
	}
	inputBudget = max(1, win-maxOutput)
	return inputBudget, maxOutput
}

func effectiveInputBudget(mi llm.ModelInfo) int {
	inBudget, _ := effectiveBudgets(mi)
	return inBudget
}

// promptCalibration preserves a measured underestimation while the model and
// cacheable request prefix are stable. Rebuilding history resets calibration.
type promptCalibration struct {
	model, effort string
	system        []llm.SystemSection
	tools         []llm.ToolSpec
	underestimate int
}

func newPromptCalibration(req llm.StreamRequest, estimated, reported int) promptCalibration {
	if reported <= estimated {
		return promptCalibration{}
	}
	return promptCalibration{
		model: req.Model, effort: req.ReasoningEffort, system: req.SystemSections,
		tools: req.Tools, underestimate: reported - estimated,
	}
}

func (c promptCalibration) estimate(req llm.StreamRequest, estimated int) int {
	if c.underestimate == 0 || req.Model != c.model || req.ReasoningEffort != c.effort ||
		!slices.Equal(req.SystemSections, c.system) || !slices.EqualFunc(req.Tools, c.tools, sameToolSpec) {
		return estimated
	}
	return estimated + c.underestimate
}

func sameToolSpec(a, b llm.ToolSpec) bool {
	return a.Name == b.Name && a.Description == b.Description && bytes.Equal(a.InputSchema, b.InputSchema)
}

type modelRetry uint8

const (
	modelInitial modelRetry = iota
	modelStreamRetry
	modelOverflowRetry
	modelEmptyRetry
)

// RequestMetrics summarizes model requests made by the current session
// process. Estimates describe requests before provider-specific encoding.
type RequestMetrics struct {
	ModelRequests            int `json:"modelRequests"`
	StreamRetries            int `json:"streamRetries"`
	OverflowRetries          int `json:"overflowRetries"`
	EmptyRetries             int `json:"emptyRetries"`
	EstimatedInputTokens     int `json:"estimatedInputTokens"`
	LastEstimatedInputTokens int `json:"lastEstimatedInputTokens"`
	SummaryRequests          int `json:"summaryRequests"`
	CompactionTokensBefore   int `json:"compactionTokensBefore"`
	CompactionTokensAfter    int `json:"compactionTokensAfter"`
}

func (s *Session) RequestMetrics() RequestMetrics {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.requestMetrics
}

func (s *Session) recordModelRequest(estimated int, retry modelRetry) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := &s.requestMetrics
	m.ModelRequests++
	m.EstimatedInputTokens += estimated
	m.LastEstimatedInputTokens = estimated
	switch retry {
	case modelStreamRetry:
		m.StreamRetries++
	case modelOverflowRetry:
		m.OverflowRetries++
	case modelEmptyRetry:
		m.EmptyRetries++
	}
}

// pruneRequest only installs a new cutoff if it saves enough space to
// avoid a summary. Messages before the previous cutoff are already pruned.
func (s *Session) pruneRequest(turnID string, req *llm.StreamRequest, cutoff, before, threshold int) (int, bool) {
	candidate := *req
	var count int
	candidate.Messages, count = MicroCompactUpTo(req.Messages, cutoff)
	if count == 0 {
		return before, false
	}
	after := llm.EstimateMessagesTokens(candidate)
	if after > int(float64(threshold)*0.85) {
		return before, false
	}
	req.Messages = candidate.Messages
	prefix := llm.EstimateMessagesTokens(llm.StreamRequest{SystemSections: req.SystemSections, Tools: req.Tools})
	s.mu.Lock()
	s.microCompactCutoff = cutoff
	s.calibration = promptCalibration{}
	s.requestMetrics.CompactionTokensBefore += before - prefix
	s.requestMetrics.CompactionTokensAfter += after - prefix
	s.mu.Unlock()
	s.emit(Event{
		Kind: EventCompacted, TurnID: turnID, SystemKind: "compaction",
		Text: fmt.Sprintf("Pruned %d tool outputs (%s → %s tokens, ~%s saved)", count,
			formatTokenCount(before), formatTokenCount(after), formatTokenCount(before-after)),
	})
	return after, true
}
