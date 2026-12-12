package core

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"dodo/internal/acp"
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
	AgentID      string
	AgentName    string
	IsNative     bool
	ProviderID   string
	Model        string
	Mode         string
	State        string // "ready" | "thinking" | "error" | "disconnected"
	TurnActive   bool
	Items        []TranscriptItem
	Plan         []acp.PlanEntry
	Permissions  []*PendingPermission
	InputTokens  int
	OutputTokens int
	LastError    string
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
// backed by either Dodo's built-in Native Agent or an external ACP v1 Agent.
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

	runner          agentRunner
	providerFactory func(id string, cfg config.LLMProviderConfig, apiKey, proxyURL string) (llm.Provider, error)
}

func NewAgentController(root string, cfg config.Config, backend workspace.Backend, rev *ReviewController, notify func()) *AgentController {
	ac := &AgentController{
		root:            root,
		cfg:             cfg,
		backend:         backend,
		review:          rev,
		notify:          notify,
		agentID:         "dodo-native",
		agentName:       "dodo-native",
		isNative:        true,
		mode:            cfg.NativeAgent.EffectiveMode(),
		state:           "ready",
		providerFactory: llm.NewProvider,
	}
	if id := strings.TrimSpace(cfg.DefaultAgent); id != "" && id != "dodo-native" && id != "native" {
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

func (a *AgentController) Snapshot() AgentSnapshot {
	a.mu.RLock()
	defer a.mu.RUnlock()
	items := make([]TranscriptItem, len(a.items))
	copy(items, a.items)
	plan := make([]acp.PlanEntry, len(a.plan))
	copy(plan, a.plan)
	perms := make([]*PendingPermission, len(a.permissions))
	copy(perms, a.permissions)
	return AgentSnapshot{
		AgentID:      a.agentID,
		AgentName:    a.agentName,
		IsNative:     a.isNative,
		ProviderID:   a.providerID,
		Model:        a.model,
		Mode:         a.mode,
		State:        a.state,
		TurnActive:   a.turnActive,
		Items:        items,
		Plan:         plan,
		Permissions:  perms,
		InputTokens:  a.inputTokens,
		OutputTokens: a.outputTokens,
		LastError:    a.lastError,
	}
}

// SwitchAgent changes the active agent for this workspace ("dodo-native" or an ACP agent ID).
func (a *AgentController) SwitchAgent(agentID string) error {
	agentID = strings.TrimSpace(agentID)
	a.mu.Lock()
	old := a.runner
	a.runner = nil
	a.turnActive = false
	a.lastError = ""
	a.cancelAllPermissionsLocked()

	if agentID == "" || agentID == "dodo-native" || agentID == "native" {
		a.agentID = "dodo-native"
		a.agentName = "dodo-native"
		a.isNative = true
		pid, _, mod := config.ResolveActiveNativeProvider(a.cfg.NativeAgent, a.cfg.AgentSecrets)
		a.providerID = pid
		a.model = mod
		if a.mode == "" {
			a.mode = "auto"
		}
		a.state = "ready"
		a.appendSystemLocked("Switched to built-in Native Agent (" + a.modelLabelLocked() + ")")
		a.mu.Unlock()
		if old != nil {
			old.Close()
		}
		a.emitNotify()
		return nil
	}

	ag, ok := a.cfg.Agents[agentID]
	if !ok {
		a.mu.Unlock()
		return fmt.Errorf("unknown agent %q", agentID)
	}
	if ag.Disabled {
		a.mu.Unlock()
		return fmt.Errorf("agent %q is disabled in config", agentID)
	}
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

// SetNativeProviderModel updates the active Native Agent provider & model and resets the runner.
func (a *AgentController) SetNativeProviderModel(providerID, model string) {
	a.mu.Lock()
	old := a.runner
	a.runner = nil
	a.isNative = true
	a.agentID = "dodo-native"
	a.agentName = "dodo-native"
	a.providerID = strings.TrimSpace(providerID)
	a.model = strings.TrimSpace(model)
	a.cfg.NativeAgent.DefaultProvider = a.providerID
	a.cfg.NativeAgent.DefaultModel = a.model
	a.state = "ready"
	a.lastError = ""
	a.appendSystemLocked(fmt.Sprintf("Model set to %s / %s", a.providerID, a.model))
	a.mu.Unlock()
	if old != nil {
		old.Close()
	}
	a.emitNotify()
}

// CycleMode cycles Native Agent modes: auto -> plan -> ask -> review -> auto.
func (a *AgentController) CycleMode() string {
	modes := []string{"auto", "plan", "ask", "review"}
	a.mu.Lock()
	cur := strings.ToLower(strings.TrimSpace(a.mode))
	next := modes[0]
	for i, m := range modes {
		if m == cur {
			next = modes[(i+1)%len(modes)]
			break
		}
	}
	a.mode = next
	r := a.runner
	a.mu.Unlock()
	if r != nil {
		_ = r.SetMode(next)
	}
	a.emitNotify()
	return next
}

func (a *AgentController) SetMode(mode string) error {
	mode = strings.ToLower(strings.TrimSpace(mode))
	if mode == "" {
		return nil
	}
	a.mu.Lock()
	a.mode = mode
	r := a.runner
	a.mu.Unlock()
	var err error
	if r != nil {
		err = r.SetMode(mode)
	}
	a.emitNotify()
	return err
}

// Clear resets the visual transcript and closes the underlying runner so the next prompt starts fresh.
func (a *AgentController) Clear() {
	a.mu.Lock()
	old := a.runner
	a.runner = nil
	a.turnActive = false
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
}

// Send submits a user prompt asynchronously to the active runner.
func (a *AgentController) Send(prompt string, focusPaths []string) error {
	prompt = strings.TrimSpace(prompt)
	if prompt == "" {
		return nil
	}
	a.mu.Lock()
	if a.turnActive {
		a.mu.Unlock()
		return fmt.Errorf("agent is currently busy; press Ctrl+C to cancel first")
	}
	a.appendItemLocked(TranscriptItem{
		Kind:      ItemUser,
		Text:      prompt,
		CreatedAt: time.Now(),
	})
	a.turnActive = true
	a.state = "thinking"
	a.lastError = ""
	isNative := a.isNative
	runner := a.runner
	a.mu.Unlock()
	a.emitNotify()

	go func() {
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
			a.runner = runner
			a.mu.Unlock()
		}
		if err = runner.Send(context.Background(), prompt, focusPaths); err != nil {
			a.finishTurnError(err)
			return
		}
		a.mu.Lock()
		a.turnActive = false
		if a.state == "thinking" {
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
			detail = detail[:240] + "…"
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
func (a *AgentController) ToggleLatestCollapse() {
	a.mu.Lock()
	for i := len(a.items) - 1; i >= 0; i-- {
		if a.items[i].Kind == ItemThinking || a.items[i].Kind == ItemToolCall {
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
	if n := len(a.items); n > 0 && a.items[n-1].Kind == kind {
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

func (a *AgentController) upsertToolCallLocked(id, name, title, status, detail string, durMs int64) {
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
			return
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
	r := a.runner
	a.runner = nil
	a.cancelAllPermissionsLocked()
	a.mu.Unlock()
	if r != nil {
		r.Close()
	}
}
