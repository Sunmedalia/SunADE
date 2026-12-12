package core

import (
	"context"
	"dodo/internal/agent/llm"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"dodo/internal/acp"
	"dodo/internal/agent"
	"dodo/internal/agent/harness"
	"dodo/internal/config"
)

type nativeHostBridge struct {
	*agent.LocalHostEnv
	ctrl *AgentController
}

func (h *nativeHostBridge) WriteWorkspaceText(ctx context.Context, absPath, content, agentName string, cond agent.WriteCondition) (agent.WriteOutcome, error) {
	out, err := h.LocalHostEnv.WriteWorkspaceText(ctx, absPath, content, agentName, cond)
	if err == nil && h.ctrl.review != nil {
		h.ctrl.review.RecordAgentWrite(out.AbsPath, out.OldText, out.OldExists, out.NewText, agentName)
	}
	return out, err
}

func (h *nativeHostBridge) RequestPermission(ctx context.Context, req acp.RequestPermissionParams) (acp.RequestPermissionResult, error) {
	return h.ctrl.requestPermission(ctx, req)
}

type nativeRunner struct {
	sess *harness.Session
	ctrl *AgentController
}

type nativeRunnerInit struct {
	runner     *nativeRunner
	cfgVersion uint64
	providerID string
	model      string
	mode       string
	effort     string
}

func (a *AgentController) initNativeRunner() (nativeRunnerInit, error) {
	return a.initNativeRunnerWithSession("")
}

func (a *AgentController) initNativeRunnerWithSession(sessionID string) (nativeRunnerInit, error) {
	a.mu.RLock()
	initVer := a.cfgVersion
	cfg := a.cfg
	root := a.root
	mode := a.mode
	modelOverridden := a.modelOverridden
	overrideProvID := a.providerID
	overrideModel := a.model
	factory := a.providerFactory
	muxEnv := append([]string(nil), a.muxEnv...)
	inboxHandler := a.inboxHandler
	a.mu.RUnlock()

	na := cfg.NativeAgent
	if len(na.Providers) == 0 {
		na.Providers = config.DefaultNativeAgentProviders()
	}
	if mode != "" {
		na.DefaultMode = mode
	}
	provID, provCfg, model := config.ResolveActiveNativeProvider(na, cfg.AgentSecrets)
	if modelOverridden && overrideProvID != "" && overrideModel != "" {
		if pc, ok := na.Providers[overrideProvID]; ok && !pc.Disabled {
			provID, provCfg, model = overrideProvID, pc, overrideModel
		}
	}
	if provID == "" || model == "" {
		return nativeRunnerInit{}, errors.New("no LLM provider/model configured — open Command Palette (Ctrl+K) → Configure Model / API Key, or set ANTHROPIC_API_KEY / OPENAI_API_KEY / GEMINI_API_KEY")
	}
	apiKey, _ := config.ResolveProviderAPIKey(provID, provCfg, cfg.AgentSecrets)
	if factory == nil {
		return nativeRunnerInit{}, errors.New("LLM provider factory is not set")
	}
	prov, err := factory(provID, provCfg, apiKey, "")
	if err != nil {
		return nativeRunnerInit{}, fmt.Errorf("init %s provider: %w", provID, err)
	}

	var subProv llm.Provider
	subModel := strings.TrimSpace(na.SubagentModel)
	subProvID := strings.TrimSpace(na.SubagentProvider)
	if subProvID != "" {
		if spCfg, ok := na.Providers[subProvID]; ok && !spCfg.Disabled {
			spKey, _ := config.ResolveProviderAPIKey(subProvID, spCfg, cfg.AgentSecrets)
			if sp, spErr := factory(subProvID, spCfg, spKey, ""); spErr == nil {
				subProv = sp
				if subModel == "" {
					subModel = spCfg.DefaultModel
				}
			}
		}
	}

	localHost := agent.NewLocalHostEnv(root, false, false)
	localHost.SecretEnv = agent.ProviderSecretEnvNames(na)
	localHost.ExtraEnv = muxEnv
	bridge := &nativeHostBridge{LocalHostEnv: localHost, ctrl: a}

	configDir := ""
	if cfg.FilePath != "" {
		configDir = filepath.Dir(cfg.FilePath)
	}
	sess, err := harness.NewSession(harness.Options{
		Interactive:         true,
		AgentName:           config.NativeAgentID,
		WorkspaceKey:        root,
		SessionID:           sessionID,
		ConfigDir:           configDir,
		Config:              na,
		MCPSecrets:          cfg.AgentMCPSecrets,
		WorkspaceMCPTrusted: config.IsLocalFolderTrusted(cfg.TrustedFolders, root),
		ProviderID:          provID,
		ProviderCfg:         provCfg,
		Provider:            prov,
		Model:               model,
		SubagentProvider:    subProv,
		SubagentModel:       subModel,
		Host:                bridge,
		InboxHandler:        inboxHandler,
		OnEvent:             a.handleHarnessEvent,
	})
	if err != nil {
		return nativeRunnerInit{}, err
	}

	// Connect configured MCP servers asynchronously without blocking first prompt.
	go func() {
		mcpCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		_ = sess.ConnectMCPServers(mcpCtx)
	}()

	return nativeRunnerInit{
		runner:     &nativeRunner{sess: sess, ctrl: a},
		cfgVersion: initVer,
		providerID: provID,
		model:      model,
		mode:       sess.Mode(),
		effort:     na.ReasoningEffort,
	}, nil
}

func boundedDetail(text string) string {
	const limit = 16 * 1024
	if len(text) <= limit {
		return strings.ToValidUTF8(text, "�")
	}
	i, j := limit/2, len(text)-limit/2
	for i > 0 && !utf8.RuneStart(text[i]) {
		i--
	}
	for j < len(text) && !utf8.RuneStart(text[j]) {
		j++
	}
	return strings.ToValidUTF8(text[:i]+"\n… truncated …\n"+text[j:], "�")
}

func (a *AgentController) handleHarnessEvent(ev harness.Event) {
	a.mu.Lock()
	ui := a.cfg.NativeAgent.UI
	id := fmt.Sprintf("%d/%s/%s", a.sessionSeq, ev.TurnID, ev.ToolCallID)
	switch ev.Kind {
	case harness.EventUserMessageInjected:
		if ev.SystemKind == "follow_up" && len(a.followUps) > 0 {
			a.followUps = a.followUps[1:]
		} else if ev.SystemKind == "steering" && len(a.steering) > 0 {
			a.steering = a.steering[1:]
		}
		if ev.SystemKind == "follow_up" {
			a.plan = nil
			a.verification = ""
			a.state = "thinking"
		} else if ev.SystemKind == "steering" && a.state == "verifying" {
			a.state = "thinking"
		}
		a.appendItemLocked(TranscriptItem{Kind: ItemUser, Text: ev.Text, CreatedAt: time.Now()})
	case harness.EventVerification:
		a.verification = ev.Status
		if ev.Status == "running" {
			a.state = "verifying"
		} else {
			kind := ItemSystem
			if ev.Status == "failed" {
				kind = ItemError
			}
			a.appendItemLocked(TranscriptItem{Kind: kind, Text: ev.Text, CreatedAt: time.Now()})
		}
	case harness.EventTurnDone:
		switch ev.StopReason {
		case acp.StopReasonCancelled:
			a.state = "cancelled"
		case acp.StopReasonEndTurn:
			a.state = "completed"
		case "error":
			a.state = "error"
		default:
			a.state = "paused"
			a.appendSystemLocked("Stopped · " + ev.StopReason)
		}
		a.finishOpenThinkingLocked(ui)
		for i := range a.items {
			it := &a.items[i]
			if it.ToolStatus == "running" {
				it.ToolStatus = "stopped"
			}
		}
	case harness.EventStepReset:
		if ev.MessageID != "" {
			kept := a.items[:0]
			for _, it := range a.items {
				if it.StepID == ev.MessageID {
					continue
				}
				kept = append(kept, it)
			}
			a.items = kept
		}
	case harness.EventEffortChanged:
		a.reasoningEffort = ev.Effort
	case harness.EventSubagentStart:
		subKey := fmt.Sprintf("%d/sub/%s", a.sessionSeq, ev.SubagentID)
		title := strings.SplitN(ev.Text, "\n", 2)[0]
		a.upsertToolCallLocked(subKey, "agent", "Agent · "+ev.SubagentRole+" · "+title, "running", boundedDetail(ev.Text), 0)
	case harness.EventSubagentDone:
		subKey := fmt.Sprintf("%d/sub/%s", a.sessionSeq, ev.SubagentID)
		status := "done"
		if ev.IsError {
			status = "failed"
		}
		label := ""
		if ev.Subagent != nil {
			switch ev.Subagent.Status {
			case "cancelled", "partial", "budget_exceeded":
				status = "stopped"
				label = strings.ReplaceAll(ev.Subagent.Status, "_", " ")
			case "failed":
				status = "failed"
			}
		}
		it := a.upsertToolCallLocked(subKey, "agent", "", status, boundedDetail(ev.Text), 0)
		if label != "" {
			it.Title = "[" + label + "] " + it.Title
		}
		it.DurationMs = time.Since(it.CreatedAt).Milliseconds()
		if ev.IsError && !it.Manual {
			it.Collapsed = false
		}
	case harness.EventThinkingStart:
		if n := len(a.items); n == 0 || a.items[n-1].Kind != ItemThinking || a.items[n-1].Finished {
			a.appendItemLocked(TranscriptItem{
				Kind:      ItemThinking,
				StepID:    ev.MessageID,
				Collapsed: ui.EffectiveThinkingDisplay() == config.ThinkingDisplayCollapsed,
				CreatedAt: time.Now(),
			})
		}
	case harness.EventThinkingDone:
		found := false
		for i := len(a.items) - 1; i >= 0; i-- {
			it := &a.items[i]
			if it.Kind == ItemThinking && !it.Finished {
				found = true
				it.Finished = true
				it.DurationMs = ev.DurationMs
				if !it.Manual {
					it.Collapsed = ui.EffectiveThinkingDisplay() != config.ThinkingDisplayExpanded
				}
				if ev.Redacted {
					if strings.TrimSpace(it.Text) == "" {
						it.Text = "[Encrypted reasoning (redacted)]"
					}
					if !it.Manual {
						it.Collapsed = true
					}
				}
				break
			}
		}
		if !found && ev.Redacted {
			a.appendItemLocked(TranscriptItem{
				Kind:       ItemThinking,
				StepID:     ev.MessageID,
				Text:       "[Encrypted reasoning (redacted)]",
				Finished:   true,
				DurationMs: ev.DurationMs,
				Collapsed:  true,
				CreatedAt:  time.Now(),
			})
		}

	case harness.EventTextDelta:
		a.appendDeltaLocked(ItemAssistant, ev.Text, ev.MessageID)
	case harness.EventThinkingDelta:
		a.appendDeltaLocked(ItemThinking, ev.Text, ev.MessageID)
		if n := len(a.items); n > 0 && a.items[n-1].Kind == ItemThinking {
			if !a.items[n-1].Manual {
				a.items[n-1].Collapsed = ui.EffectiveThinkingDisplay() == config.ThinkingDisplayCollapsed
			}
		}
	case harness.EventPlanUpdate:
		a.plan = append([]acp.PlanEntry(nil), ev.Plan...)
	case harness.EventToolStart:
		title := ev.Title
		if title == "" {
			title = ev.ToolName
		}
		a.upsertToolCallLocked(id, ev.ToolName, title, "running", "", 0).StepID = ev.MessageID
	case harness.EventToolUpdate:
		it := a.upsertToolCallLocked(id, ev.ToolName, ev.Title, "running", boundedDetail(ev.TermTail), ev.DurationMs)
		if ui.EffectiveShowToolArgs() {
			it.Args = boundedDetail(string(ev.RawInput))
		}
		if ev.TermTail != "" && !it.Manual {
			it.Collapsed = false
		}
	case harness.EventToolDone:
		st := "done"
		if ev.IsError || ev.Status == "failed" {
			st = "failed"
		}
		title := ev.Title
		if len(ev.Diffs) > 0 && !strings.Contains(title, "(+") {
			d := ev.Diffs[0]
			title += fmt.Sprintf("  +%d −%d", d.Added, d.Removed)
		}
		it := a.upsertToolCallLocked(id, ev.ToolName, title, st, boundedDetail(ev.Text), ev.DurationMs)
		if ui.EffectiveShowToolArgs() {
			it.Args = boundedDetail(string(ev.RawInput))
		}
		if !it.Manual {
			it.Collapsed = st != "failed"
		}
	case harness.EventUsageUpdate:
		if ev.TotalUsage != nil {
			a.inputTokens = ev.TotalUsage.TotalPromptTokens()
			a.cacheReadTokens = ev.TotalUsage.CacheReadTokens
			a.cacheWriteTokens = ev.TotalUsage.CacheWriteTokens
			a.costUSD = ev.TotalUsage.EstimatedCostUSD()
			a.lastPrompt = ev.LastPromptTokens
			a.lastCacheRead = ev.LastCacheReadTokens
			providers := a.cfg.NativeAgent.Providers
			if len(providers) == 0 {
				providers = config.DefaultNativeAgentProviders()
			}
			if ev.ContextWindowExplicit || llm.KnownContextWindow(a.model, providers[a.providerID], a.cfg.NativeAgent.ContextWindow) > 0 {
				a.contextWindow = ev.ContextWindow
			} else {
				a.contextWindow = 0
			}
			a.outputTokens = ev.TotalUsage.OutputTokens
		}
	case harness.EventModeChanged:
		if ev.Mode != "" {
			a.mode = ev.Mode
		}
	case harness.EventSystemNotice, harness.EventCompacted:
		if strings.TrimSpace(ev.Text) != "" {
			a.appendSystemLocked(ev.Text)
		}
	}
	a.mu.Unlock()
	a.emitNotify()
}

func (r *nativeRunner) Send(ctx context.Context, prompt string, focusPaths []string) error {
	_, err := r.sess.Prompt(ctx, prompt, nil, focusPaths)
	return err
}

func (r *nativeRunner) Cancel() {
	r.sess.Cancel()
}

func (r *nativeRunner) SetMode(mode string) error {
	return r.sess.SetMode(mode)
}

func (r *nativeRunner) Rewind(ctx context.Context, checkpointID string) (string, error) {
	cps := r.sess.Checkpoints()
	if len(cps) == 0 {
		return "", errors.New("no checkpoints available to rewind")
	}
	targetID := strings.TrimSpace(checkpointID)
	if targetID == "" {
		// Checkpoints() returns newest-first, so cps[0] is the latest checkpoint.
		targetID = cps[0].ID
	}
	restored, err := r.sess.Rewind(ctx, targetID)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("Rewound checkpoint %s (%d file(s) restored)", targetID, len(restored)), nil
}

func (r *nativeRunner) Compact(ctx context.Context, focus string) (string, error) {
	summary, err := r.sess.CompactWithFocus(ctx, focus)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(summary) == "" {
		return "Conversation compacted.", nil
	}
	return "Conversation compacted: " + summary, nil
}

func (r *nativeRunner) Close() {
	r.sess.Close()
}
