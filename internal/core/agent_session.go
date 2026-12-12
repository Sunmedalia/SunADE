package core

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"dodo/internal/acp"
	"dodo/internal/agent/harness"
	"dodo/internal/agent/llm"
	"dodo/internal/agent/tools"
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
	StepID     string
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

	ruleKey string
	respCh  chan acp.RequestPermissionResult
	once    sync.Once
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
	LastCacheRead             int
	CacheReadTokens           int
	CacheWriteTokens          int
	CostUSD                   float64
	HasPricing                bool
	Verification              string
	AgentID                   string
	AgentName                 string
	IsNative                  bool
	ProviderID                string
	Model                     string
	Mode                      string
	ReasoningEffort           string
	ThinkingDisplay           string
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
	Rewind(ctx context.Context, checkpointID string) (string, error)
	Compact(ctx context.Context, focus string) (string, error)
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

	agentID         string
	agentName       string
	isNative        bool
	providerID      string
	model           string
	mode            string
	reasoningEffort string
	state           string
	turnActive      bool
	allowedRules    map[string]bool
	items           []TranscriptItem
	plan            []acp.PlanEntry
	permissions     []*PendingPermission
	inputTokens     int
	outputTokens    int
	lastError       string
	seq             int

	steering, followUps       []string
	sessionSeq                int
	draft                     string
	lastPrompt, contextWindow int
	lastCacheRead             int
	cacheReadTokens           int
	cacheWriteTokens          int
	costUSD                   float64
	verification              string
	closed                    bool
	modeOverridden            bool
	modelOverridden           bool
	pendingProviderRebuild    bool
	cfgVersion                uint64
	appliedCfgVersion         uint64
	rebuildMu                 sync.Mutex
	cancel                    context.CancelFunc
	runner                    agentRunner
	providerFactory           func(id string, cfg config.LLMProviderConfig, apiKey, proxyURL string) (llm.Provider, error)
	muxEnv                    []string
	onMuxEvent                func(eventType, detail string)
	inboxHandler              func(ctx context.Context, req tools.InboxRequest) (string, error)
	rev                       atomic.Uint64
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
		reasoningEffort: cfg.NativeAgent.ReasoningEffort,
		state:           "ready",
		allowedRules:    map[string]bool{},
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
	} else if !cfg.NativeAgent.IsEnabled() {
		for _, id := range config.SortedAgentIDs(cfg.Agents) {
			if ag := cfg.Agents[id]; !ag.Disabled {
				ac.agentID = id
				ac.agentName = ag.Name
				if ac.agentName == "" {
					ac.agentName = id
				}
				ac.isNative = false
				break
			}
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

// SetMuxHooks injects daemon/pane environment variables for child commands and
// installs an event callback for mux wait/subscribe consumers.
func (a *AgentController) SetMuxHooks(env []string, onEvent func(eventType, detail string)) {
	a.mu.Lock()
	a.muxEnv = append([]string(nil), env...)
	a.onMuxEvent = onEvent
	a.mu.Unlock()
}

// SetInboxHandler binds the shared workbench inbox to this agent's native Inbox tool.
func (a *AgentController) SetInboxHandler(fn func(ctx context.Context, req tools.InboxRequest) (string, error)) {
	a.mu.Lock()
	a.inboxHandler = fn
	a.mu.Unlock()
}

// Revision returns a monotonically increasing state revision counter.
func (a *AgentController) Revision() uint64 {
	if a == nil {
		return 0
	}
	return a.rev.Load()
}

func (a *AgentController) emitMuxEvent(eventType, detail string) {
	a.mu.RLock()
	fn := a.onMuxEvent
	a.mu.RUnlock()
	if fn != nil {
		fn(eventType, detail)
	}
}

func (a *AgentController) emitNotify() {
	a.rev.Add(1)
	if a.notify != nil {
		a.notify()
	}
}

func (a *AgentController) UpdateConfig(cfg config.Config) {
	a.mu.Lock()
	a.cfg = cfg
	a.cfgVersion++
	na := cfg.NativeAgent
	a.reasoningEffort = na.ReasoningEffort
	thinkMode := na.UI.EffectiveThinkingDisplay()
	for i := range a.items {
		it := &a.items[i]
		if it.Kind != ItemThinking || it.Manual {
			continue
		}
		if it.Finished {
			it.Collapsed = thinkMode != config.ThinkingDisplayExpanded
		} else {
			it.Collapsed = thinkMode == config.ThinkingDisplayCollapsed
		}
	}
	if !a.isNative {
		a.mu.Unlock()
		a.emitNotify()
		return
	}
	if a.runner == nil {
		if !a.modeOverridden {
			if m := na.EffectiveMode(); m != "" {
				a.mode = m
			}
		}
		if !a.modelOverridden {
			pid, _, mod := config.ResolveActiveNativeProvider(na, cfg.AgentSecrets)
			a.providerID = pid
			a.model = mod
		}
		if a.turnActive {
			a.pendingProviderRebuild = true
		}
		a.mu.Unlock()
		a.emitNotify()
		return
	}
	native, _ := a.runner.(*nativeRunner)
	if a.turnActive {
		a.pendingProviderRebuild = true
		providers := na.Providers
		if len(providers) == 0 {
			providers = config.DefaultNativeAgentProviders()
		}
		provCfg := providers[a.providerID]
		a.mu.Unlock()
		if native != nil {
			native.sess.UpdateRuntimeConfig(na, provCfg)
		}
		a.emitNotify()
		return
	}
	a.mu.Unlock()

	if native != nil {
		a.syncNativeRunnerConfig(native)
	}
	a.emitNotify()
}

type nativeConfigApplyResult struct {
	providerID string
	model      string
	mode       string
	effort     string
}

func (a *AgentController) applyNativeConfigToRunner(
	nr *nativeRunner,
	cfg config.Config,
	curProvID, curModel, curMode string,
	modelOverridden, modeOverridden bool,
	overrideProvID, overrideModel string,
	factory func(id string, cfg config.LLMProviderConfig, apiKey, proxyURL string) (llm.Provider, error),
) nativeConfigApplyResult {
	res := nativeConfigApplyResult{
		providerID: curProvID,
		model:      curModel,
		mode:       curMode,
		effort:     cfg.NativeAgent.ReasoningEffort,
	}
	if nr == nil {
		return res
	}
	na := cfg.NativeAgent
	providers := na.Providers
	if len(providers) == 0 {
		providers = config.DefaultNativeAgentProviders()
	}
	targetProvID := curProvID
	targetModel := curModel
	if modelOverridden && overrideProvID != "" && overrideModel != "" {
		targetProvID = overrideProvID
		targetModel = overrideModel
	}
	targetPCfg := providers[targetProvID]
	if !modelOverridden {
		if newPID, newPCfg, newModel := config.ResolveActiveNativeProvider(na, cfg.AgentSecrets); newPID != "" && newModel != "" {
			targetProvID = newPID
			targetPCfg = newPCfg
			targetModel = newModel
		}
	}
	nr.sess.UpdateRuntimeConfig(na, targetPCfg)
	if !modeOverridden {
		if m := na.EffectiveMode(); m != "" && m != nr.sess.Mode() {
			if err := nr.SetMode(m); err == nil {
				res.mode = m
			}
		}
	}
	if factory != nil && targetProvID != "" && targetModel != "" {
		apiKey, _ := config.ResolveProviderAPIKey(targetProvID, targetPCfg, cfg.AgentSecrets)
		if prov, err := factory(targetProvID, targetPCfg, apiKey, ""); err == nil {
			nr.sess.SetProviderModel(targetProvID, targetPCfg, prov, targetModel)
			res.providerID = targetProvID
			res.model = targetModel
		}
	}
	var subProv llm.Provider
	subModel := strings.TrimSpace(na.SubagentModel)
	if spID := strings.TrimSpace(na.SubagentProvider); spID != "" && factory != nil {
		if spCfg, ok := providers[spID]; ok && !spCfg.Disabled {
			spKey, _ := config.ResolveProviderAPIKey(spID, spCfg, cfg.AgentSecrets)
			if sp, err := factory(spID, spCfg, spKey, ""); err == nil {
				subProv = sp
				if subModel == "" {
					subModel = spCfg.DefaultModel
				}
			}
		}
	}
	nr.sess.SetSubagentProviderModel(subProv, subModel)
	return res
}

// installNativeRunner reconciles any config updates that arrived while initNativeRunner was running
// before publishing nr as a.runner, preventing stale initialization snapshots from clobbering hot reloads.
func (a *AgentController) installNativeRunner(ctx context.Context, init nativeRunnerInit, postInstallLocked func(nr *nativeRunner)) bool {
	nr := init.runner
	appliedVer := init.cfgVersion
	curProvID := init.providerID
	curModel := init.model
	curMode := init.mode
	curEffort := init.effort

	a.rebuildMu.Lock()
	defer a.rebuildMu.Unlock()

	for {
		a.mu.Lock()
		if a.closed || (ctx != nil && ctx.Err() != nil) {
			a.mu.Unlock()
			nr.Close()
			return false
		}
		targetVer := a.cfgVersion
		if targetVer == appliedVer {
			a.runner = nr
			a.sessionSeq++
			a.providerID = curProvID
			a.model = curModel
			a.mode = curMode
			a.reasoningEffort = curEffort
			a.appliedCfgVersion = appliedVer
			a.pendingProviderRebuild = false
			if postInstallLocked != nil {
				postInstallLocked(nr)
			}
			a.mu.Unlock()
			return true
		}
		cfg := a.cfg
		overridden := a.modelOverridden
		modeOverridden := a.modeOverridden
		overrideProvID := a.providerID
		overrideModel := a.model
		factory := a.providerFactory
		a.mu.Unlock()

		res := a.applyNativeConfigToRunner(nr, cfg, curProvID, curModel, curMode, overridden, modeOverridden, overrideProvID, overrideModel, factory)
		curProvID = res.providerID
		curModel = res.model
		curMode = res.mode
		curEffort = res.effort
		appliedVer = targetVer
	}
}

func (a *AgentController) syncNativeRunnerConfig(nr *nativeRunner) {
	if nr == nil {
		return
	}
	a.rebuildMu.Lock()
	defer a.rebuildMu.Unlock()

	for {
		a.mu.Lock()
		if a.closed || a.runner != nr || a.turnActive {
			a.mu.Unlock()
			return
		}
		targetVer := a.cfgVersion
		if a.appliedCfgVersion == targetVer && !a.pendingProviderRebuild {
			a.mu.Unlock()
			return
		}
		cfg := a.cfg
		curProvID := a.providerID
		curModel := a.model
		curMode := a.mode
		overridden := a.modelOverridden
		modeOverridden := a.modeOverridden
		factory := a.providerFactory
		a.mu.Unlock()

		res := a.applyNativeConfigToRunner(nr, cfg, curProvID, curModel, curMode, overridden, modeOverridden, curProvID, curModel, factory)

		a.mu.Lock()
		if a.closed || a.runner != nr {
			a.mu.Unlock()
			return
		}
		a.providerID = res.providerID
		a.model = res.model
		if !a.modeOverridden {
			a.mode = res.mode
		}
		if a.cfgVersion == targetVer {
			a.appliedCfgVersion = targetVer
			a.pendingProviderRebuild = false
			a.mu.Unlock()
			return
		}
		a.mu.Unlock()
	}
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
	providers := a.cfg.NativeAgent.Providers
	if len(providers) == 0 {
		providers = config.DefaultNativeAgentProviders()
	}
	provCfg := providers[a.providerID]
	ctxWin := a.contextWindow
	if ctxWin <= 0 && a.isNative && a.model != "" {
		ctxWin = llm.KnownContextWindow(a.model, provCfg, a.cfg.NativeAgent.ContextWindow)
	}
	hasPricing := a.isNative && llm.ResolveModelInfoWithOverrides(a.model, provCfg, a.cfg.NativeAgent.ContextWindow, a.cfg.NativeAgent.MaxOutputTokens).HasPricing()
	return AgentSnapshot{
		Pending:          len(queued),
		Queued:           queued,
		Draft:            a.draft,
		LastPrompt:       a.lastPrompt,
		ContextWindow:    ctxWin,
		LastCacheRead:    a.lastCacheRead,
		CacheReadTokens:  a.cacheReadTokens,
		CacheWriteTokens: a.cacheWriteTokens,
		CostUSD:          a.costUSD,
		HasPricing:       hasPricing,
		Verification:     a.verification,
		AgentID:          a.agentID,
		AgentName:        a.agentName,
		IsNative:         a.isNative,
		ProviderID:       a.providerID,
		Model:            a.model,
		Mode:             a.mode,
		ReasoningEffort:  a.reasoningEffort,
		ThinkingDisplay:  a.cfg.NativeAgent.UI.EffectiveThinkingDisplay(),
		State:            a.state,
		TurnActive:       a.turnActive,
		Items:            items,
		Plan:             plan,
		Permissions:      perms,
		InputTokens:      a.inputTokens,
		OutputTokens:     a.outputTokens,
		LastError:        a.lastError,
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
	a.pendingProviderRebuild = false
	a.appliedCfgVersion = 0
	a.turnActive = false
	a.draft = ""
	a.allowedRules = map[string]bool{}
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
	a.inputTokens, a.outputTokens, a.lastPrompt, a.lastCacheRead, a.cacheReadTokens, a.cacheWriteTokens, a.contextWindow, a.costUSD = 0, 0, 0, 0, 0, 0, 0, 0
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
	a.modelOverridden = true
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
	next := map[string]string{
		"auto":   "plan",
		"plan":   "ask",
		"ask":    "review",
		"review": "bypass",
		"bypass": "auto",
	}[cur]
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
	a.modeOverridden = true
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
	a.pendingProviderRebuild = false
	a.appliedCfgVersion = 0
	a.turnActive = false
	a.draft = ""
	a.allowedRules = map[string]bool{}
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
	a.emitMuxEvent("agent.turn_start", "")

	go func() {
		defer cancel()
		var err error
		if runner == nil {
			if isNative {
				var init nativeRunnerInit
				init, err = a.initNativeRunner()
				if err != nil {
					a.finishTurnError(err)
					return
				}
				if !a.installNativeRunner(ctx, init, nil) {
					a.mu.Lock()
					a.turnActive = false
					a.cancel = nil
					if ctx.Err() != nil {
						a.state = "cancelled"
					}
					a.mu.Unlock()
					a.emitNotify()
					return
				}
				runner = init.runner
				a.emitNotify()
			} else {
				runner, err = a.initACPRunner()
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
		a.finishOpenThinkingLocked(a.cfg.NativeAgent.UI)
		a.turnActive = false
		a.cancel = nil
		rebuildNative, _ := a.runner.(*nativeRunner)
		needSync := rebuildNative != nil && (a.pendingProviderRebuild || a.appliedCfgVersion != a.cfgVersion)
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
		if needSync {
			a.syncNativeRunnerConfig(rebuildNative)
		}
		a.emitNotify()
		if err != nil && ctx.Err() == nil {
			a.emitMuxEvent("agent.error", err.Error())
		}
		a.emitMuxEvent("agent.turn_end", "")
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
	a.emitMuxEvent("agent.error", err.Error())
	a.emitMuxEvent("agent.turn_end", "")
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
	return a.RewindTo(ctx, "")
}

// RewindTo rolls back the workspace and conversation to checkpointID (or latest if empty).
func (a *AgentController) RewindTo(ctx context.Context, checkpointID string) (string, error) {
	a.mu.Lock()
	if a.turnActive {
		a.mu.Unlock()
		return "", fmt.Errorf("wait for the active turn before rewinding")
	}
	r := a.runner
	if r == nil {
		a.mu.Unlock()
		return "", fmt.Errorf("no active session to rewind")
	}
	a.turnActive = true
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		a.turnActive = false
		nr, _ := a.runner.(*nativeRunner)
		needSync := nr != nil && (a.pendingProviderRebuild || a.appliedCfgVersion != a.cfgVersion)
		a.mu.Unlock()
		if needSync {
			a.syncNativeRunnerConfig(nr)
		}
		a.emitNotify()
	}()
	msg, err := r.Rewind(ctx, checkpointID)
	if err != nil {
		return "", err
	}
	if _, isNative := r.(*nativeRunner); !isNative {
		a.AppendSystem(msg)
	}
	if a.review != nil {
		_ = a.review.RefreshFromGit(ctx)
	}
	return msg, nil
}

// Compact summarizes conversation history to free context window.
func (a *AgentController) Compact(ctx context.Context) (string, error) {
	return a.CompactWithFocus(ctx, "")
}

// CompactWithFocus summarizes conversation history with optional focus instructions.
func (a *AgentController) CompactWithFocus(ctx context.Context, focus string) (string, error) {
	a.mu.Lock()
	if a.turnActive {
		a.mu.Unlock()
		return "", fmt.Errorf("wait for the active turn before compacting")
	}
	r := a.runner
	if r == nil {
		a.mu.Unlock()
		return "", fmt.Errorf("no active session to compact")
	}
	a.turnActive = true
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		a.turnActive = false
		nr, _ := a.runner.(*nativeRunner)
		needSync := nr != nil && (a.pendingProviderRebuild || a.appliedCfgVersion != a.cfgVersion)
		a.mu.Unlock()
		if needSync {
			a.syncNativeRunnerConfig(nr)
		}
		a.emitNotify()
	}()
	msg, err := r.Compact(ctx, focus)
	if err != nil {
		return "", err
	}
	if _, isNative := r.(*nativeRunner); !isNative {
		a.AppendSystem(msg)
	}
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
	if decision == "allow_always" && perm.ruleKey != "" {
		if a.allowedRules == nil {
			a.allowedRules = map[string]bool{}
		}
		a.allowedRules[perm.ruleKey] = true
	}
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
	a.emitMuxEvent("agent.permission_resolved", decision)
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
	ruleKey := permissionRuleKey(toolName, title, string(req.ToolCall.RawInput))
	a.mu.Lock()
	if ruleKey != "" && a.allowedRules[ruleKey] {
		if res := pickPermissionResult(req.Options, acp.PermissionAllowAlways, acp.PermissionAllowOnce); res.Outcome.Outcome == "selected" {
			a.mu.Unlock()
			return res, nil
		}
	}
	timeoutSec := a.cfg.NativeAgent.EffectivePermissionTimeoutSec()
	a.seq++
	perm := &PendingPermission{
		ID:        fmt.Sprintf("perm-%d", a.seq),
		AgentName: a.agentName,
		ToolName:  toolName,
		Title:     title,
		Detail:    detail,
		Options:   append([]acp.PermissionOption(nil), req.Options...),
		CreatedAt: time.Now(),
		ruleKey:   ruleKey,
		respCh:    make(chan acp.RequestPermissionResult, 1),
	}
	a.permissions = append(a.permissions, perm)
	a.mu.Unlock()
	a.emitNotify()
	a.emitMuxEvent("agent.permission", title)

	waitCtx := ctx
	var cancelTimeout context.CancelFunc
	if timeoutSec > 0 {
		waitCtx, cancelTimeout = context.WithTimeout(ctx, time.Duration(timeoutSec)*time.Second)
		defer cancelTimeout()
	}

	select {
	case res := <-perm.respCh:
		return res, nil
	case <-waitCtx.Done():
		a.mu.Lock()
		for i, p := range a.permissions {
			if p == perm {
				a.permissions = append(a.permissions[:i], a.permissions[i+1:]...)
				break
			}
		}
		a.mu.Unlock()
		if errors.Is(waitCtx.Err(), context.DeadlineExceeded) {
			a.AppendSystem(fmt.Sprintf("Permission timed out after %ds: %s", timeoutSec, title))
		}
		a.emitNotify()
		return acp.CancelledPermissionResult(), waitCtx.Err()
	}
}

func permissionRuleKey(toolName, title, rawInput string) string {
	key := strings.TrimSpace(toolName) + "|" + strings.TrimSpace(title) + "|" + strings.TrimSpace(rawInput)
	if key == "||" {
		return ""
	}
	return key
}

func (a *AgentController) cancelAllPermissionsLocked() {
	for _, p := range a.permissions {
		p.Resolve(acp.CancelledPermissionResult())
	}
	a.permissions = nil
}

// SetReasoningEffort updates reasoning effort for the native session.
func (a *AgentController) SetReasoningEffort(effort string) error {
	norm, ok := config.NormalizeReasoningEffort(effort)
	if !ok {
		return fmt.Errorf("invalid reasoning effort %q (expected off|low|medium|high|max)", effort)
	}
	a.mu.Lock()
	a.reasoningEffort = norm
	a.cfg.NativeAgent.ReasoningEffort = norm
	prevVer := a.cfgVersion
	a.cfgVersion++
	native, _ := a.runner.(*nativeRunner)
	if native != nil && a.appliedCfgVersion == prevVer {
		a.appliedCfgVersion = a.cfgVersion
	}
	a.mu.Unlock()
	if native != nil {
		native.sess.SetReasoningEffort(norm)
	}
	a.emitNotify()
	return nil
}

// SetThinkingDisplay updates thinking display policy and refreshes non-manual items.
func (a *AgentController) SetThinkingDisplay(mode string) error {
	mode = strings.ToLower(strings.TrimSpace(mode))
	if !config.ValidThinkingDisplay(mode) {
		return fmt.Errorf("invalid thinking display %q (expected stream_collapse|expanded|collapsed|hidden)", mode)
	}
	if mode == "" {
		mode = config.ThinkingDisplayStreamCollapse
	}
	a.mu.Lock()
	a.cfg.NativeAgent.UI.ThinkingDisplay = mode
	for i := range a.items {
		it := &a.items[i]
		if it.Kind != ItemThinking || it.Manual {
			continue
		}
		if it.Finished {
			it.Collapsed = mode != config.ThinkingDisplayExpanded
		} else {
			it.Collapsed = mode == config.ThinkingDisplayCollapsed
		}
	}
	a.mu.Unlock()
	a.emitNotify()
	return nil
}

// ToggleLatestThinking toggles the most recent thinking block, falling back to the last tool item.
func (a *AgentController) ToggleLatestThinking() bool {
	a.mu.Lock()
	toggled := false
	for i := len(a.items) - 1; i >= 0; i-- {
		if a.items[i].Kind == ItemThinking {
			a.items[i].Manual = true
			a.items[i].Collapsed = !a.items[i].Collapsed
			toggled = true
			break
		}
	}
	if !toggled {
		for i := len(a.items) - 1; i >= 0; i-- {
			if a.items[i].Kind == ItemToolCall {
				a.items[i].Manual = true
				a.items[i].Collapsed = !a.items[i].Collapsed
				toggled = true
				break
			}
		}
	}
	a.mu.Unlock()
	if toggled {
		a.emitNotify()
	}
	return toggled
}

// ToggleAllThinking expands all thinking blocks if any are collapsed, otherwise collapses all.
func (a *AgentController) ToggleAllThinking() (expanded bool, count int) {
	a.mu.Lock()
	anyCollapsed := false
	for _, it := range a.items {
		if it.Kind == ItemThinking {
			count++
			if it.Collapsed {
				anyCollapsed = true
			}
		}
	}
	if count > 0 {
		expanded = anyCollapsed
		for i := range a.items {
			if a.items[i].Kind == ItemThinking {
				a.items[i].Manual = true
				a.items[i].Collapsed = !expanded
			}
		}
	}
	a.mu.Unlock()
	if count > 0 {
		a.emitNotify()
	}
	return expanded, count
}

func (a *AgentController) finishOpenThinkingLocked(ui config.AgentUIConfig) {
	for i := range a.items {
		it := &a.items[i]
		if it.Kind == ItemThinking && !it.Finished {
			it.Finished = true
			if it.DurationMs == 0 && !it.CreatedAt.IsZero() {
				it.DurationMs = time.Since(it.CreatedAt).Milliseconds()
			}
			if !it.Manual {
				it.Collapsed = ui.EffectiveThinkingDisplay() != config.ThinkingDisplayExpanded
			}
		}
	}
}

// SlashCommand describes one discoverable slash command for TUI autocomplete.
type SlashCommand struct {
	Name        string
	Description string
}

// AvailableSlashCommands returns Harness commands, discovered skills, and MCP prompts.
func (a *AgentController) AvailableSlashCommands() []SlashCommand {
	a.mu.RLock()
	isNative := a.isNative
	native, _ := a.runner.(*nativeRunner)
	a.mu.RUnlock()
	if !isNative {
		return nil
	}
	var out []SlashCommand
	for _, c := range harness.AvailableCommands() {
		out = append(out, SlashCommand{Name: "/" + c.Name, Description: c.Description})
	}
	if native != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
		defer cancel()
		for _, sk := range native.sess.Skills(ctx) {
			if sk.Disabled {
				continue
			}
			desc := sk.Description
			if desc == "" {
				desc = "Invoke skill " + sk.ID
			}
			out = append(out, SlashCommand{Name: "/" + sk.ID, Description: "[skill] " + desc})
		}
		for _, pr := range native.sess.MCPPrompts() {
			desc := pr.Description
			if desc == "" {
				desc = "MCP prompt from " + pr.ServerID
			}
			out = append(out, SlashCommand{Name: fmt.Sprintf("/mcp:%s:%s", pr.ServerID, pr.Name), Description: "[mcp] " + desc})
		}
	}
	return out
}

// ListSessions returns saved Native Agent sessions for this workspace (newest first).
func (a *AgentController) ListSessions(limit int) ([]harness.SessionSummary, error) {
	a.mu.RLock()
	root := a.root
	a.mu.RUnlock()
	return harness.ListWorkspaceSessions("", root, limit)
}

// ResumeSession switches this Native Agent controller to a previously saved session.
func (a *AgentController) ResumeSession(sessionID string) error {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return fmt.Errorf("empty session ID")
	}
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return fmt.Errorf("agent controller is closed")
	}
	if a.turnActive {
		a.mu.Unlock()
		return fmt.Errorf("wait for the active turn before switching sessions")
	}
	root := a.root
	old := a.runner
	a.runner = nil
	a.mu.Unlock()
	if old != nil {
		old.Close()
	}

	init, err := a.initNativeRunnerWithSession(sessionID)
	if err != nil {
		return err
	}
	_, preview, _ := harness.LoadSessionPreview("", root, sessionID, 40)

	installed := a.installNativeRunner(context.Background(), init, func(nr *nativeRunner) {
		a.isNative = true
		a.agentID, a.agentName = config.NativeAgentID, config.NativeAgentID
		a.resetUsageLocked()
		a.items = nil
		a.draft = ""
		a.allowedRules = map[string]bool{}
		a.state = "ready"
		a.lastError = ""
		for _, e := range preview {
			switch e.Role {
			case "user":
				a.appendItemLocked(TranscriptItem{Kind: ItemUser, Text: e.Text, CreatedAt: e.Timestamp})
			case "assistant":
				a.appendItemLocked(TranscriptItem{Kind: ItemAssistant, Text: e.Text, Finished: true, CreatedAt: e.Timestamp})
			case "thinking":
				a.appendItemLocked(TranscriptItem{Kind: ItemThinking, Text: e.Text, Finished: true, Collapsed: true, CreatedAt: e.Timestamp})
			case "tool":
				st := "done"
				if e.IsError {
					st = "failed"
				}
				a.appendItemLocked(TranscriptItem{Kind: ItemToolCall, Title: e.Title, Detail: e.Text, ToolStatus: st, Collapsed: true, CreatedAt: e.Timestamp})
			default:
				a.appendItemLocked(TranscriptItem{Kind: ItemSystem, Text: e.Text, CreatedAt: e.Timestamp})
			}
		}
		a.appendSystemLocked("Resumed session " + sessionID)
		tot, lastP, win := nr.sess.Telemetry()
		a.inputTokens = tot.TotalPromptTokens()
		a.cacheReadTokens = tot.CacheReadTokens
		a.cacheWriteTokens = tot.CacheWriteTokens
		a.outputTokens = tot.OutputTokens
		a.costUSD = tot.EstimatedCostUSD()
		a.lastPrompt = lastP
		a.lastCacheRead = nr.sess.LastCacheReadTokens()
		a.contextWindow = win
	})
	if !installed {
		return fmt.Errorf("agent controller is closed")
	}
	a.emitNotify()
	return nil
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

func (a *AgentController) appendDeltaLocked(kind ItemKind, text, stepID string) {
	if text == "" {
		return
	}
	if n := len(a.items); n > 0 && a.items[n-1].Kind == kind && a.items[n-1].StepID == stepID && !a.items[n-1].Finished {
		a.items[n-1].Text += text
		return
	}
	a.appendItemLocked(TranscriptItem{
		Kind:      kind,
		StepID:    stepID,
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
