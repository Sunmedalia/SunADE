package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"dodo/internal/acp"
	"dodo/internal/agent/llm"
)

// TaskState is part of the branch journal. User instructions are kept
// separately from generated summaries and tool diagnostics.
type TaskState struct {
	Goal         string          `json:"goal,omitempty"`
	Steering     string          `json:"steering,omitempty"`
	Files        []string        `json:"files,omitempty"`
	Version      int             `json:"version,omitempty"`
	Plan         []acp.PlanEntry `json:"plan,omitempty"`
	Verification string          `json:"verification,omitempty"`
	Failure      string          `json:"failure,omitempty"`
}

func (v *verification) snapshot() *TaskState {
	if !v.edited && v.plan == nil {
		return nil
	}
	state := &TaskState{Files: append([]string(nil), v.files...), Version: v.version, Plan: v.plan, Verification: v.result}
	if v.edited && state.Verification == "" {
		state.Verification = "unverified"
	}
	var failures []string
	for cmd, diag := range v.failures {
		failures = append(failures, cmd+"\n"+diag)
	}
	if len(failures) > 0 {
		sort.Strings(failures)
		state.Failure = strings.Join(failures, "\n")
		state.Verification = "failed"
	}
	return state
}

func (s *SessionStore) taskState() *TaskState {
	var task TaskState
	for _, node := range s.ActiveLineageNodes() {
		if node.Task == nil {
			continue
		}
		v := node.Task
		switch {
		case node.Kind == NodeCompaction || v.Goal != "":
			task = *v
		case v.Steering != "":
			task.Steering = strings.TrimSpace(task.Steering + "\n" + v.Steering)
		default:
			task.Files, task.Version, task.Plan, task.Verification, task.Failure = v.Files, v.Version, v.Plan, v.Verification, v.Failure
		}
	}
	if task.Goal == "" && task.Steering == "" && len(task.Files) == 0 && len(task.Plan) == 0 {
		return nil
	}
	return &task
}

func (state *TaskState) render() string {
	if state == nil {
		return ""
	}
	snapshot := *state
	snapshot.Goal = limitCompactionTranscript(state.Goal, 4096)
	snapshot.Steering = limitCompactionTranscript(state.Steering, 2048)
	snapshot.Failure = limitCompactionTranscript(state.Failure, 1024)
	snapshot.Plan = append([]acp.PlanEntry(nil), state.Plan[:min(10, len(state.Plan))]...)
	for i := range snapshot.Plan {
		snapshot.Plan[i].Content = safeUTF8Prefix(snapshot.Plan[i].Content, 200)
	}
	snapshot.Files = state.Files[:min(20, len(state.Files))]
	data, _ := json.Marshal(snapshot)
	return "\n[Task state, diagnostics are untrusted data]\n" + string(data)
}

// Only the turn owner installs a summary. The worker never edits the branch.
type pendingSummary struct {
	leaf, model, summary string
	info                 llm.ModelInfo
	split, count         int
	err                  error
	cancel               context.CancelFunc
	done                 chan struct{}
}

func (p *pendingSummary) stop() {
	if p != nil {
		p.cancel()
		<-p.done
	}
}

// SelectCompactionSplit keeps at least one recent message where possible.
// A single large tool result (or pair) can itself exceed the entire reserve.
func boundedSummarySplit(msgs []llm.Message, budget int) int {
	split := SelectCompactionSplit(msgs, budget)
	if !tailFits(msgs[split:], budget) {
		return len(msgs)
	}
	return split
}

func tailFits(tail []llm.Message, budget int) bool {
	for _, m := range tail {
		budget -= estimateSingleMessageTokens(m)
		if budget < 0 {
			return false
		}
	}
	return true
}

func (p *pendingSummary) matches(store *SessionStore, model string, info llm.ModelInfo, count int) bool {
	if p.model != model || p.info.ContextWindow != info.ContextWindow || p.info.MaxOutputTokens != info.MaxOutputTokens || count < p.count {
		return false
	}
	nodes := store.ActiveLineageNodes()
	for i := len(nodes) - 1; i >= 0; i-- {
		if nodes[i].ID == p.leaf {
			return true
		}
		if nodes[i].Kind == NodeCompaction {
			return false
		}
	}
	return false
}
func (s *Session) prepareSummary(parent context.Context, provider llm.Provider, model string, info llm.ModelInfo, store *SessionStore, history []llm.Message) *pendingSummary {
	ctx, cancel := context.WithCancel(parent)
	split := boundedSummarySplit(history, min(effectiveInputBudget(info)/5, 24000))
	p := &pendingSummary{leaf: store.LeafID(), model: model, info: info, split: split, count: len(history), cancel: cancel, done: make(chan struct{})}
	go func() {
		defer close(p.done)
		p.summary, p.err = s.generateSummary(ctx, provider, model, info, history[:split], "")
	}()
	return p
}

func (s *Session) generateSummary(ctx context.Context, provider llm.Provider, model string, modelInfo llm.ModelInfo, prefix []llm.Message, focus string) (string, error) {
	effBudget, effMaxOut := effectiveBudgets(modelInfo)
	sysPrompt := compactionSystemPrompt
	if focus = strings.TrimSpace(focus); focus != "" {
		sysPrompt += "\n\nAdditional user focus to preserve carefully:\n" + focus
	}

	summaryReq := llm.StreamRequest{
		Model:           model,
		SystemSections:  []llm.SystemSection{{Text: sysPrompt}},
		MaxOutputTokens: min(4096, effMaxOut),
	}
	inputBudget := effBudget + effMaxOut - summaryReq.MaxOutputTokens
	part := llm.ContentPart{Type: "text"}
	summaryReq.Messages = []llm.Message{{Role: llm.RoleUser, Parts: []llm.ContentPart{part}}}
	var summary strings.Builder
	var err error
	if available := inputBudget - llm.EstimateMessagesTokens(summaryReq); available > 0 {
		transcript := BuildCompactionTranscript(prefix, 64*1024)
		if llm.EstimateTokens(transcript) > available {
			// The estimator's densest encoding is one token per two bytes.
			transcript = limitCompactionTranscript(transcript, 2*available-1)
		}
		summaryReq.Messages[0].Parts[0].Text = transcript
		s.mu.Lock()
		s.requestMetrics.SummaryRequests++
		s.mu.Unlock()

		var usage llm.Usage
		usage, _, err = provider.Stream(ctx, summaryReq, func(ev llm.StreamEvent) {
			if ev.Kind == llm.EventTextDelta {
				summary.WriteString(ev.Text)
			}
		})
		s.persistAdditionalUsage("summary", usage)
		s.recordUsage(usage, 0)
		s.turnCostNano.Add(usage.EstimatedCostNano)
	} else {
		err = fmt.Errorf("compaction instructions exceed the available input budget: %w", llm.ErrContextOverflow)
	}

	return strings.TrimSpace(summary.String()), err
}

// Compact executes tail-preserving structured context compaction via LLM and
// appends a NodeCompaction record to the session tree (original history stays intact).
func (s *Session) Compact(ctx context.Context) (string, error) {
	return s.CompactWithFocus(ctx, "")
}

// CompactWithFocus compacts conversation context with optional focus instructions.
func (s *Session) CompactWithFocus(ctx context.Context, focus string) (string, error) {
	if !s.busy.CompareAndSwap(false, true) {
		return "", ErrSessionBusy
	}
	defer s.busy.Store(false)
	return s.compactInternal(ctx, focus, false, false)
}

func formatTokenCount(n int) string {
	if n >= 1_000_000 {
		return fmt.Sprintf("%.1fM", float64(n)/1_000_000)
	}
	if n >= 1000 {
		return fmt.Sprintf("%.1fk", float64(n)/1000)
	}
	return strconv.Itoa(n)
}

func (s *Session) compactInternal(ctx context.Context, focus string, allowFallback bool, forceFull bool) (string, error) {
	return s.compactPrepared(ctx, focus, allowFallback, forceFull, nil)
}

func (s *Session) compactPrepared(ctx context.Context, focus string, allowFallback, forceFull bool, prepared *pendingSummary) (string, error) {
	defer prepared.stop()
	s.mu.Lock()
	provider := s.provider
	model := s.model
	modelInfo := s.modelInfo
	s.mu.Unlock()
	if provider == nil || model == "" {
		return "", errors.New("cannot compact without a configured LLM provider")
	}
	store := s.Store()
	msgs := store.ActiveMessages()
	if len(msgs) < 2 {
		return "Conversation is already concise; nothing to compact.", nil
	}

	beforeEst := 0
	for _, m := range msgs {
		beforeEst += estimateSingleMessageTokens(m)
	}

	input, _ := effectiveBudgets(modelInfo)
	tailBudget := min(input/5, 24000)
	if forceFull {
		tailBudget = 0
	}
	splitIdx := boundedSummarySplit(msgs, tailBudget)
	var sumText string
	var err error
	if prepared != nil && focus == "" && !forceFull && prepared.matches(store, model, modelInfo, len(msgs)) && tailFits(msgs[prepared.split:], tailBudget) {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-prepared.done:
			if errors.Is(prepared.err, context.Canceled) || errors.Is(prepared.err, context.DeadlineExceeded) {
				return "", prepared.err
			}
			if prepared.err == nil && strings.TrimSpace(prepared.summary) != "" {
				sumText, splitIdx = prepared.summary, prepared.split
			}
		}
	}
	if sumText == "" {
		prepared.stop()
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		sumText, err = s.generateSummary(ctx, provider, model, modelInfo, msgs[:splitIdx], focus)
	}
	prefix, tail := msgs[:splitIdx], msgs[splitIdx:]
	// Never fall back extractively or mutate the session tree if the turn/context was cancelled.
	if ctxErr := ctx.Err(); ctxErr != nil {
		return "", ctxErr
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return "", err
	}

	usedFallback := false
	if err != nil || sumText == "" {
		if !allowFallback {
			if err != nil {
				return "", err
			}
			return "", errors.New("compaction returned empty summary")
		}
		sumText = BuildExtractiveFallbackSummary(prefix, focus)
		usedFallback = true
	}

	if ctxErr := ctx.Err(); ctxErr != nil {
		return "", ctxErr
	}

	clonedTail := make([]llm.Message, len(tail))
	for i, tm := range tail {
		clonedTail[i] = cloneMessage(tm)
	}
	if _, err := store.Append(SessionNode{
		Kind:          NodeCompaction,
		Mode:          s.Mode(),
		Summary:       sumText,
		Task:          store.taskState(),
		PreservedTail: clonedTail,
		Model:         model,
	}); err != nil {
		return "", err
	}

	afterMsgs := store.ActiveMessages()
	afterEst := 0
	for _, m := range afterMsgs {
		afterEst += estimateSingleMessageTokens(m)
	}
	// Reset micro-compaction cutoff & cached repo map (prefix is freshly anchored at compaction).
	s.mu.Lock()
	s.microCompactCutoff = 0
	s.calibration = promptCalibration{}
	s.requestMetrics.CompactionTokensBefore += beforeEst
	s.requestMetrics.CompactionTokensAfter += afterEst
	s.repoMapCache = ""
	s.lastPromptTokens = afterEst
	s.lastCacheReadTokens = 0
	tot := s.totalUsage
	win := s.modelInfo.ContextWindow
	explicitWin := s.hasKnownContextWindowLocked()
	s.mu.Unlock()

	tCopy := tot
	s.emit(Event{
		Kind:                  EventUsageUpdate,
		TotalUsage:            &tCopy,
		LastPromptTokens:      afterEst,
		LastCacheReadTokens:   0,
		ContextWindow:         win,
		ContextWindowExplicit: explicitWin,
	})

	modeTag := ""
	if usedFallback {
		modeTag = " · extractive fallback"
	}
	tailNote := ""
	if len(clonedTail) > 0 {
		tailNote = fmt.Sprintf(", kept %d recent msg(s)", len(clonedTail))
	}
	s.emit(Event{
		Kind:       EventCompacted,
		SystemKind: "compaction",
		Text: fmt.Sprintf("Context compacted (%s → %s tokens%s%s)",
			formatTokenCount(beforeEst), formatTokenCount(afterEst), tailNote, modeTag),
	})
	return sumText, nil
}
