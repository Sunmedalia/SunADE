package core

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"dodo/internal/acp"
	"dodo/internal/agent/harness"
	"dodo/internal/agent/llm"
	"dodo/internal/config"
	"dodo/internal/workspace"
)

// ItemKind identifies a single transcript entry in the Agent conversation stream.
type ItemKind uint8

const (
	ItemUser ItemKind = iota
	ItemAssistant
	ItemThinking
	ItemToolCall
	ItemSystem
	ItemError
)

// TranscriptItem represents one rendered block in the Agent conversation log.
type TranscriptItem struct {
	Args       string
	Manual     bool
	Finished   bool
	ID         string
	Kind       ItemKind
	Text       string
	Title      string
	ToolName   string
	ToolStatus string // "running" | "done" | "failed"
	Detail     string
	DurationMs int64
	Collapsed  bool
	CreatedAt  time.Time
}

// PendingPermission is an interactive approval request waiting on the user.
type PendingPermission struct {
	ID        string
	AgentName string
	ToolName  string
	Title     string
	Detail    string
	Risk      string
	Options   []acp.PermissionOption
	CreatedAt time.Time

	respCh chan acp.RequestPermissionResult
	once   sync.Once
}

func (p *PendingPermission) CanAlways() bool {
	for _, o := range p.Options {
		if o.Kind == acp.PermissionAllowAlways {
			return true
		}
	}
	return false
}

// Resolve delivers a user decision to the blocked agent tool call.
func (p *PendingPermission) Resolve(res acp.RequestPermissionResult) {
	if p == nil {
		return
	}
	p.once.Do(func() {
		p.respCh <- res
		close(p.respCh)
	})
}

// AgentSnapshot is a thread-safe, read-only copy of an AgentController's state for rendering or RPC.
type AgentSnapshot struct {
	Queued                    []string
	Pending                   int
	Draft                     string
	LastPrompt, ContextWindow int
	CostUSD                   float64
	Verification              string
	AgentID                   string
	AgentName                 string
	IsNative                  bool
	ProviderID                string
	Model                     string
	Mode                      string
	State                     string
	TurnActive                bool
	Items                     []TranscriptItem
	Plan                      []acp.PlanEntry
	Permissions               []*PendingPermission
	InputTokens               int
	OutputTokens              int
	LastError                 string
}

type agentRunner interface {
	Send(ctx context.Context, prompt string, focusPaths []string) error
	Cancel()
	SetMode(mode string) error
	Rewind(ctx context.Context) (string, error)
	Compact(ctx context.Context) (string, error)
	Close()
}

// AgentController provides one unified conversation & tool-execution state machine
// backed by either Dodo's built-in agent (dodo) or an external ACP v1 Agent.
type AgentController struct {
	mu      sync.RWMutex
	root    string
	cfg     config.Config
	backend workspace.Backend
	review  *ReviewController
	notify  func()

	agentID      string
	agentName    string
	isNative     bool
	providerID   string
	model        string
	mode         string
	state        string
	turnActive   bool
	items        []TranscriptItem
	plan         []acp.PlanEntry
	permissions  []*PendingPermission
	inputTokens  int
	outputTokens int
	lastError    string
	seq          int

	steering, followUps       []string
	sessionSeq                int
	draft                     string
	lastPrompt, contextWindow int
	costUSD                   float64
	verification              string
	closed                    bool
	cancel                    context.CancelFunc
	runner                    agentRunner
	providerFactory           func(id string, cfg config.LLMProviderConfig, apiKey, proxyURL string) (llm.Provider, error)
}

func NewAgentController(root string, cfg config.Config, backend workspace.Backend, rev *ReviewController, notify func()) *AgentController {
	ac := &AgentController{
		root:            root,
		cfg:             cfg,
		backend:         backend,
		review:          rev,
		notify:          notify,
		agentID:         config.NativeAgentID,
		agentName:       config.NativeAgentID,
		isNative:        true,
		mode:            cfg.NativeAgent.EffectiveMode(),
		state:           "ready",
		providerFactory: llm.NewProvider,
	}
	if id := strings.TrimSpace(cfg.DefaultAgent); id != "" && !config.SelectsNativeAgent(cfg.Agents, id) {
		if ag, ok := cfg.Agents[id]; ok && !ag.Disabled {
			ac.agentID = id
			ac.agentName = ag.Name
			if ac.agentName == "" {
				ac.agentName = id
			}
			ac.isNative = false
		}
	}
	if ac.isNative {
		pid, _, mod := config.ResolveActiveNativeProvider(cfg.NativeAgent, cfg.AgentSecrets)
		ac.providerID = pid
		ac.model = mod
		if ac.mode == "" {
			ac.mode = "auto"
		}
	}
	return ac
}

// SetProviderFactory overrides LLM provider construction (primarily for deterministic unit tests).
func (a *AgentController) SetProviderFactory(fn func(id string, cfg config.LLMProviderConfig, apiKey, proxyURL string) (llm.Provider, error)) {
	a.mu.Lock()
	a.providerFactory = fn
	a.mu.Unlock()
}

func (a *AgentController) emitNotify() {
	if a.notify != nil {
		a.notify()
	}
}

func (a *AgentController) UpdateConfig(cfg config.Config) {
	a.mu.Lock()
	a.cfg = cfg
	if a.isNative && a.runner == nil {
		pid, _, mod := config.ResolveActiveNativeProvider(cfg.NativeAgent, cfg.AgentSecrets)
		a.providerID = pid
		a.model = mod
	}
	a.mu.Unlock()
	a.emitNotify()
}

func (a *AgentController) RunningNative() bool {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.turnActive && a.isNative
}

func (a *AgentController) summary() AgentSnapshot {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return AgentSnapshot{TurnActive: a.turnActive, State: a.state, Permissions: append([]*PendingPermission(nil), a.permissions...)}
}

func (a *AgentController) Snapshot() AgentSnapshot {
	a.mu.RLock()
	defer a.mu.RUnlock()
	items := make([]TranscriptItem, len(a.items))
	copy(items, a.items)
	plan := make([]acp.PlanEntry, len(a.plan))
	copy(plan, a.plan)
	perms := make([]*PendingPermission, len(a.permissions))
	copy(perms, a.permissions)
	queued := append(append([]string(nil), a.steering...), a.followUps...)
	return AgentSnapshot{
		Pending:       len(queued),
		Queued:        queued,
		Draft:         a.draft,
		LastPrompt:    a.lastPrompt,
		ContextWindow: a.contextWindow,
		CostUSD:       a.costUSD,
		Verification:  a.verification,
		AgentID:       a.agentID,
		AgentName:     a.agentName,
		IsNative:      a.isNative,
		ProviderID:    a.providerID,
		Model:         a.model,
		Mode:          a.mode,
		State:         a.state,
		TurnActive:    a.turnActive,
		Items:         items,
		Plan:          plan,
		Permissions:   perms,
		InputTokens:   a.inputTokens,
		OutputTokens:  a.outputTokens,
		LastError:     a.lastError,
	}
}

// SwitchAgent changes the active agent for this workspace ("dodo" or an ACP agent ID).
func (a *AgentController) SwitchAgent(agentID string) error {
	agentID = strings.TrimSpace(agentID)
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return fmt.Errorf("agent controller is closed")
	}
	if a.turnActive {
		a.mu.Unlock()
		return fmt.Errorf("wait for the current turn before switching agents")
	}
	if agentID != "" && !config.SelectsNativeAgent(a.cfg.Agents, agentID) {
		if ag, ok := a.cfg.Agents[agentID]; !ok || ag.Disabled {
			a.mu.Unlock()
			return fmt.Errorf("unavailable agent %q", agentID)
		}
	}
	a.resetUsageLocked()
	old := a.runner
	a.runner = nil
	a.turnActive = false
	a.draft = ""
	a.lastError = ""
	a.cancelAllPermissionsLocked()

	if agentID == "" || config.SelectsNativeAgent(a.cfg.Agents, agentID) {
		if !a.isNative {
			a.mode = a.cfg.NativeAgent.EffectiveMode()
		}
		a.agentID = config.NativeAgentID
		a.agentName = config.NativeAgentID
		a.isNative = true
		pid, _, mod := config.ResolveActiveNativeProvider(a.cfg.NativeAgent, a.cfg.AgentSecrets)
		a.providerID = pid
		a.model = mod
		if a.mode == "" {
			a.mode = "auto"
		}
		a.state = "ready"
		a.appendSystemLocked("Switched to dodo (" + a.modelLabelLocked() + ")")
		a.mu.Unlock()
		if old != nil {
			old.Close()
		}
		a.emitNotify()
		return nil
	}

	ag := a.cfg.Agents[agentID]
	a.agentID = agentID
	a.agentName = ag.Name
	if a.agentName == "" {
		a.agentName = agentID
	}
	a.isNative = false
	a.providerID = ""
	a.model = ""
	a.state = "ready"
	a.appendSystemLocked("Switched to external ACP Agent: " + a.agentName)
	a.mu.Unlock()
	if old != nil {
		old.Close()
	}
	a.emitNotify()
	return nil
}

func (a *AgentController) resetUsageLocked() {
	a.inputTokens, a.outputTokens, a.lastPrompt, a.contextWindow, a.costUSD = 0, 0, 0, 0, 0
	a.verification = ""
	a.plan = nil
}

// Validate the provider before changing selection. Preserve native session history.
func (a *AgentController) SetNativeProviderModel(providerID, model string) error {
	providerID, model = strings.TrimSpace(providerID), strings.TrimSpace(model)
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return fmt.Errorf("agent controller is closed")
	}
	if a.turnActive {
		a.mu.Unlock()
		return fmt.Errorf("wait for the current turn before changing models")
	}
	providers := a.cfg.NativeAgent.Providers
	if len(providers) == 0 {
		providers = config.DefaultNativeAgentProviders()
	}
	pc, ok := providers[providerID]
	if !ok || pc.Disabled || model == "" || a.providerFactory == nil {
		a.mu.Unlock()
		return fmt.Errorf("unavailable model or provider")
	}
	key, _ := config.ResolveProviderAPIKey(providerID, pc, a.cfg.AgentSecrets)
	prov, err := a.providerFactory(providerID, pc, key, "")
	if err != nil {
		a.mu.Unlock()
		return err
	}
	old := a.runner
	native, _ := old.(*nativeRunner)
	if native == nil {
		if !a.isNative {
			a.mode = a.cfg.NativeAgent.EffectiveMode()
		}
		a.runner = nil
		a.resetUsageLocked()
	}
	a.isNative = true
	a.agentID, a.agentName = config.NativeAgentID, config.NativeAgentID
	a.providerID, a.model = providerID, model
	a.cfg.NativeAgent.DefaultProvider, a.cfg.NativeAgent.DefaultModel = providerID, model
	a.state, a.lastError = "ready", ""
	a.appendSystemLocked("Model set to " + providerID + " / " + model)
	a.mu.Unlock()
	if native != nil {
		native.sess.SetProviderModel(providerID, pc, prov, model)
	} else if old != nil {
		old.Close()
	}
	a.emitNotify()
	return nil
}

func (a *AgentController) CycleMode() (string, error) {
	a.mu.RLock()
	cur := a.mode
	a.mu.RUnlock()
	next := map[string]string{"auto": "plan", "plan": "ask", "ask": "review"}[cur]
	if next == "" {
		next = "auto"
	}
	return next, a.SetMode(next)
}

func (a *AgentController) SetMode(mode string) error {
	a.mu.RLock()
	native, r, busy := a.isNative, a.runner, a.turnActive
	a.mu.RUnlock()
	if native {
		if busy {
			return fmt.Errorf("wait for the current turn before changing modes")
		}
		m, ok := config.NormalizeAgentMode(mode)
		if !ok || m == "" {
			return fmt.Errorf("unknown mode %q", mode)
		}
		mode = m
	}
	if r != nil {
		if err := r.SetMode(mode); err != nil {
			return err
		}
	}
	a.mu.Lock()
	a.mode = mode
	a.mu.Unlock()
	a.emitNotify()
	return nil
}

// Clear resets the visual transcript and closes the underlying runner so the next prompt starts fresh.
func (a *AgentController) Clear() error {
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return fmt.Errorf("agent controller is closed")
	}
	if a.turnActive {
		a.mu.Unlock()
		return fmt.Errorf("cancel the active turn before clearing")
	}
	a.resetUsageLocked()
	old := a.runner
	a.runner = nil
	a.turnActive = false
	a.draft = ""
	a.items = nil
	a.plan = nil
	a.lastError = ""
	a.state = "ready"
	a.cancelAllPermissionsLocked()
	a.mu.Unlock()
	if old != nil {
		old.Close()
	}
	a.emitNotify()
	return nil
}

// TakeDraft transfers undelivered text once, without overwriting current typing.
func (a *AgentController) TakeDraft() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	d := a.draft
	a.draft = ""
	return d
}

func (a *AgentController) Queue(prompt string, refs []string, follow bool) error {
	a.mu.Lock()
	r, ok := a.runner.(*nativeRunner)
	if !ok || !a.turnActive {
		a.mu.Unlock()
		return fmt.Errorf("agent not accepting messages yet")
	}
	in := harness.QueuedInput{Text: prompt, Labels: refs}
	var accepted bool
	if follow {
		accepted = r.sess.FollowUpInput(in)
	} else {
		accepted = r.sess.SteerInput(in)
	}
	if accepted {
		if follow {
			a.followUps = append(a.followUps, "Next · "+prompt)
		} else {
			a.steering = append(a.steering, "Steer · "+prompt)
		}
	}
	a.mu.Unlock()
	if !accepted {
		return fmt.Errorf("turn closing; press Enter again to send")
	}
	a.emitNotify()
	return nil
}

// Send submits a user prompt asynchronously to the active runner.
func (a *AgentController) Send(prompt string, focusPaths []string) error {
	prompt = strings.TrimSpace(prompt)
	if prompt == "" {
		return nil
	}
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return fmt.Errorf("agent controller is closed")
	}
	if a.turnActive {
		a.mu.Unlock()
		return fmt.Errorf("agent is currently busy; press Ctrl+C to cancel first")
	}
	a.appendItemLocked(TranscriptItem{
		Kind:      ItemUser,
		Text:      prompt,
		CreatedAt: time.Now(),
	})
	ctx, cancel := context.WithCancel(context.Background())
	a.cancel = cancel
	a.plan = nil
	a.verification = ""
	a.turnActive = true
	a.state = "thinking"
	a.lastError = ""
	isNative := a.isNative
	runner := a.runner
	a.mu.Unlock()
	a.emitNotify()

	go func() {
		defer cancel()
		var err error
		if runner == nil {
			if isNative {
				runner, err = a.initNativeRunner()
			} else {
				runner, err = a.initACPRunner()
			}
			if err != nil {
				a.finishTurnError(err)
				return
			}
			a.mu.Lock()
			if a.closed || ctx.Err() != nil {
				a.turnActive = false
				a.cancel = nil
				if ctx.Err() != nil {
					a.state = "cancelled"
				}
				a.mu.Unlock()
				runner.Close()
				a.emitNotify()
				return
			}
			a.runner = runner
			a.sessionSeq++
			a.mu.Unlock()
		}
		err = runner.Send(ctx, prompt, focusPaths)
		a.mu.Lock()
		if r, ok := runner.(*nativeRunner); ok {
			steer, follow := r.sess.ClearQueues()
			for _, m := range append(steer, follow...) {
				if a.draft != "" {
					a.draft += "\n"
				}
				a.draft += m.Text
			}
			a.steering, a.followUps = nil, nil
		}
		a.turnActive = false
		a.cancel = nil
		if ctx.Err() != nil {
			a.state = "cancelled"
		} else if err != nil {
			a.state = "error"
			a.lastError = err.Error()
			a.appendItemLocked(TranscriptItem{Kind: ItemError, Text: a.lastError, CreatedAt: time.Now()})
		} else if a.state == "thinking" || a.state == "verifying" {
			a.state = "ready"
		}
		a.mu.Unlock()
		a.emitNotify()
		if a.review != nil {
			go func() { _ = a.review.RefreshFromGit(context.Background()) }()
		}
	}()
	return nil
}

func (a *AgentController) finishTurnError(err error) {
	a.mu.Lock()
	a.turnActive = false
	a.cancel = nil
	a.state = "error"
	a.lastError = err.Error()
	a.appendItemLocked(TranscriptItem{
		Kind:      ItemError,
		Text:      err.Error(),
		CreatedAt: time.Now(),
	})
	a.mu.Unlock()
	a.emitNotify()
}

// Cancel interrupts an in-flight turn and cancels any waiting permission prompts.
func (a *AgentController) Cancel() {
	a.mu.Lock()
	if a.cancel != nil {
		a.cancel()
	}
	r := a.runner
	a.cancelAllPermissionsLocked()
	a.mu.Unlock()
	if r != nil {
		r.Cancel()
	}
	a.emitNotify()
}

// Rewind rolls back the last native-agent checkpoint.
func (a *AgentController) Rewind(ctx context.Context) (string, error) {
	a.mu.RLock()
	if a.turnActive {
		a.mu.RUnlock()
		return "", fmt.Errorf("wait for the active turn before rewinding")
	}
	r := a.runner
	a.mu.RUnlock()
	if r == nil {
		return "", fmt.Errorf("no active session to rewind")
	}
	msg, err := r.Rewind(ctx)
	if err != nil {
		return "", err
	}
	a.AppendSystem(msg)
	if a.review != nil {
		_ = a.review.RefreshFromGit(ctx)
	}
	return msg, nil
}

// Compact summarizes conversation history to free context window.
func (a *AgentController) Compact(ctx context.Context) (string, error) {
	a.mu.RLock()
	if a.turnActive {
		a.mu.RUnlock()
		return "", fmt.Errorf("wait for the active turn before compacting")
	}
	r := a.runner
	a.mu.RUnlock()
	if r == nil {
		return "", fmt.Errorf("no active session to compact")
	}
	msg, err := r.Compact(ctx)
	if err != nil {
		return "", err
	}
	a.AppendSystem(msg)
	return msg, nil
}

// ResolvePermission resolves the front-most (or matching ID) pending permission request.
// decision: "allow_once" | "allow_always" | "reject" | "cancel".
func (a *AgentController) ResolvePermission(id, decision string) bool {
	a.mu.Lock()
	idx := -1
	for i, p := range a.permissions {
		if id == "" || p.ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		a.mu.Unlock()
		return false
	}
	perm := a.permissions[idx]
	if decision == "allow_always" && !perm.CanAlways() {
		a.mu.Unlock()
		return false
	}
	a.permissions = append(a.permissions[:idx], a.permissions[idx+1:]...)
	a.mu.Unlock()

	var res acp.RequestPermissionResult
	switch decision {
	case "allow_once":
		res = pickPermissionResult(perm.Options, acp.PermissionAllowOnce, acp.PermissionAllowAlways)
	case "allow_always":
		res = pickPermissionResult(perm.Options, acp.PermissionAllowAlways, acp.PermissionAllowOnce)
	case "reject":
		res = pickPermissionResult(perm.Options, acp.PermissionRejectOnce, acp.PermissionRejectAlways)
	default:
		res = acp.CancelledPermissionResult()
	}
	perm.Resolve(res)
	a.emitNotify()
	return true
}

func pickPermissionResult(opts []acp.PermissionOption, preferred ...string) acp.RequestPermissionResult {
	for _, want := range preferred {
		for _, o := range opts {
			if o.Kind == want {
				return acp.SelectedPermissionResult(o.OptionID)
			}
		}
	}
	return acp.CancelledPermissionResult()
}

func (a *AgentController) requestPermission(ctx context.Context, req acp.RequestPermissionParams) (acp.RequestPermissionResult, error) {
	title := "Permission Request"
	toolName := ""
	detail := ""
	if req.ToolCall.Title != "" {
		title = req.ToolCall.Title
	}
	if req.ToolCall.Kind != "" {
		toolName = req.ToolCall.Kind
	}
	if len(req.ToolCall.RawInput) > 0 {
		detail = string(req.ToolCall.RawInput)
		if len(detail) > 240 {
			detail = strings.ToValidUTF8(detail[:240], "") + "…"
		}
	}
	a.mu.Lock()
	a.seq++
	perm := &PendingPermission{
		ID:        fmt.Sprintf("perm-%d", a.seq),
		AgentName: a.agentName,
		ToolName:  toolName,
		Title:     title,
		Detail:    detail,
		Options:   append([]acp.PermissionOption(nil), req.Options...),
		CreatedAt: time.Now(),
		respCh:    make(chan acp.RequestPermissionResult, 1),
	}
	a.permissions = append(a.permissions, perm)
	a.mu.Unlock()
	a.emitNotify()

	select {
	case res := <-perm.respCh:
		return res, nil
	case <-ctx.Done():
		a.mu.Lock()
		for i, p := range a.permissions {
			if p == perm {
				a.permissions = append(a.permissions[:i], a.permissions[i+1:]...)
				break
			}
		}
		a.mu.Unlock()
		a.emitNotify()
		return acp.CancelledPermissionResult(), ctx.Err()
	}
}

func (a *AgentController) cancelAllPermissionsLocked() {
	for _, p := range a.permissions {
		p.Resolve(acp.CancelledPermissionResult())
	}
	a.permissions = nil
}

// ToggleLatestCollapse toggles collapsed state on the last thinking/tool item.
func (a *AgentController) ToggleLatestCollapse() { a.ToggleItem("") }
func (a *AgentController) ToggleItem(id string) {
	a.mu.Lock()
	for i := len(a.items) - 1; i >= 0; i-- {
		if (id == "" || a.items[i].ID == id) && (a.items[i].Kind == ItemThinking || a.items[i].Kind == ItemToolCall) {
			a.items[i].Manual = true
			a.items[i].Collapsed = !a.items[i].Collapsed
			break
		}
	}
	a.mu.Unlock()
	a.emitNotify()
}

func (a *AgentController) AppendSystem(msg string) {
	a.mu.Lock()
	a.appendSystemLocked(msg)
	a.mu.Unlock()
	a.emitNotify()
}

func (a *AgentController) appendSystemLocked(msg string) {
	a.appendItemLocked(TranscriptItem{
		Kind:      ItemSystem,
		Text:      msg,
		CreatedAt: time.Now(),
	})
}

func (a *AgentController) appendItemLocked(it TranscriptItem) {
	a.seq++
	if it.ID == "" {
		it.ID = fmt.Sprintf("msg-%d", a.seq)
	}
	a.items = append(a.items, it)
}

func (a *AgentController) appendDeltaLocked(kind ItemKind, text string) {
	if text == "" {
		return
	}
	if n := len(a.items); n > 0 && a.items[n-1].Kind == kind && !a.items[n-1].Finished {
		a.items[n-1].Text += text
		return
	}
	a.appendItemLocked(TranscriptItem{
		Kind:      kind,
		Text:      text,
		Collapsed: kind == ItemThinking,
		CreatedAt: time.Now(),
	})
}

func (a *AgentController) upsertToolCallLocked(id, name, title, status, detail string, durMs int64) *TranscriptItem {
	for i := len(a.items) - 1; i >= 0; i-- {
		if a.items[i].Kind == ItemToolCall && a.items[i].ID == id && id != "" {
			if title != "" {
				a.items[i].Title = title
			}
			if name != "" {
				a.items[i].ToolName = name
			}
			if status != "" {
				a.items[i].ToolStatus = status
			}
			if detail != "" {
				a.items[i].Detail = detail
			}
			if durMs > 0 {
				a.items[i].DurationMs = durMs
			}
			return &a.items[i]
		}
	}
	a.appendItemLocked(TranscriptItem{
		ID:         id,
		Kind:       ItemToolCall,
		ToolName:   name,
		Title:      title,
		ToolStatus: status,
		Detail:     detail,
		DurationMs: durMs,
		Collapsed:  true,
		CreatedAt:  time.Now(),
	})
	return &a.items[len(a.items)-1]
}

func (a *AgentController) modelLabelLocked() string {
	if a.model != "" {
		return a.model
	}
	if a.providerID != "" {
		return a.providerID
	}
	return "unconfigured"
}

// RenderPlainText returns a clean text transcript for `dodo mux capture` on an Agent pane.
func (a *AgentController) RenderPlainText() string {
	snap := a.Snapshot()
	var b strings.Builder
	fmt.Fprintf(&b, "Agent: %s", snap.AgentName)
	if snap.Model != "" {
		fmt.Fprintf(&b, " (%s)", snap.Model)
	}
	if snap.Mode != "" {
		fmt.Fprintf(&b, " [%s]", snap.Mode)
	}
	fmt.Fprintf(&b, " state=%s\n", snap.State)
	for _, it := range snap.Items {
		switch it.Kind {
		case ItemUser:
			fmt.Fprintf(&b, "\n> %s\n", it.Text)
		case ItemAssistant:
			fmt.Fprintf(&b, "\n%s\n", it.Text)
		case ItemToolCall:
			lbl := it.Title
			if lbl == "" {
				lbl = it.ToolName
			}
			fmt.Fprintf(&b, "[tool:%s %s]\n", lbl, it.ToolStatus)
		case ItemSystem:
			fmt.Fprintf(&b, "-- %s\n", it.Text)
		case ItemError:
			fmt.Fprintf(&b, "ERROR: %s\n", it.Text)
		}
	}
	for _, p := range snap.Permissions {
		fmt.Fprintf(&b, "\n[PENDING PERMISSION %s] %s\n", p.ID, p.Title)
	}
	return b.String()
}

func (a *AgentController) Close() {
	a.mu.Lock()
	a.closed = true
	if a.cancel != nil {
		a.cancel()
	}
	r := a.runner
	a.runner = nil
	a.cancelAllPermissionsLocked()
	a.mu.Unlock()
	if r != nil {
		r.Close()
	}
}
