package core

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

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

func (a *AgentController) initNativeRunner() (agentRunner, error) {
	a.mu.RLock()
	cfg := a.cfg
	root := a.root
	mode := a.mode
	factory := a.providerFactory
	a.mu.RUnlock()

	na := cfg.NativeAgent
	if len(na.Providers) == 0 {
		na.Providers = config.DefaultNativeAgentProviders()
	}
	if mode != "" {
		na.DefaultMode = mode
	}
	provID, provCfg, model := config.ResolveActiveNativeProvider(na, cfg.AgentSecrets)
	if provID == "" || model == "" {
		return nil, errors.New("no LLM provider/model configured — open Command Palette (Ctrl+K) → Configure Model / API Key, or set ANTHROPIC_API_KEY / OPENAI_API_KEY / GEMINI_API_KEY")
	}
	apiKey, _ := config.ResolveProviderAPIKey(provID, provCfg, cfg.AgentSecrets)
	if factory == nil {
		return nil, errors.New("LLM provider factory is not set")
	}
	prov, err := factory(provID, provCfg, apiKey, "")
	if err != nil {
		return nil, fmt.Errorf("init %s provider: %w", provID, err)
	}

	localHost := agent.NewLocalHostEnv(root, !config.IsWritableMode(na.EffectiveMode()), na.EffectiveMode() == "bypass")
	localHost.SecretEnv = agent.ProviderSecretEnvNames(na)
	bridge := &nativeHostBridge{LocalHostEnv: localHost, ctrl: a}

	configDir := ""
	if cfg.FilePath != "" {
		configDir = filepath.Dir(cfg.FilePath)
	}
	sess, err := harness.NewSession(harness.Options{
		AgentName:           "dodo-native",
		WorkspaceKey:        root,
		ConfigDir:           configDir,
		Config:              na,
		MCPSecrets:          cfg.AgentMCPSecrets,
		WorkspaceMCPTrusted: config.IsLocalFolderTrusted(cfg.TrustedFolders, root),
		ProviderID:          provID,
		ProviderCfg:         provCfg,
		Provider:            prov,
		Model:               model,
		Host:                bridge,
		OnEvent:             a.handleHarnessEvent,
	})
	if err != nil {
		return nil, err
	}
	if mode != "" {
		_ = sess.SetMode(mode)
	}

	a.mu.Lock()
	a.providerID = provID
	a.model = model
	a.mode = sess.Mode()
	a.mu.Unlock()
	a.emitNotify()

	return &nativeRunner{sess: sess, ctrl: a}, nil
}

func (a *AgentController) handleHarnessEvent(ev harness.Event) {
	a.mu.Lock()
	switch ev.Kind {
	case harness.EventTextDelta:
		a.appendDeltaLocked(ItemAssistant, ev.Text)
	case harness.EventThinkingDelta:
		a.appendDeltaLocked(ItemThinking, ev.Text)
	case harness.EventPlanUpdate:
		a.plan = append([]acp.PlanEntry(nil), ev.Plan...)
	case harness.EventToolStart:
		title := ev.Title
		if title == "" {
			title = ev.ToolName
		}
		a.upsertToolCallLocked(ev.ToolCallID, ev.ToolName, title, "running", string(ev.RawInput), 0)
	case harness.EventToolUpdate:
		a.upsertToolCallLocked(ev.ToolCallID, ev.ToolName, ev.Title, "running", ev.TermTail, ev.DurationMs)
	case harness.EventToolDone:
		st := "done"
		if ev.IsError || ev.Status == "failed" {
			st = "failed"
		}
		detail := ev.Text
		if len(detail) > 600 {
			detail = detail[:600] + "\n…"
		}
		a.upsertToolCallLocked(ev.ToolCallID, ev.ToolName, ev.Title, st, detail, ev.DurationMs)
	case harness.EventUsageUpdate:
		if ev.TotalUsage != nil {
			a.inputTokens = ev.TotalUsage.InputTokens
			a.outputTokens = ev.TotalUsage.OutputTokens
		}
	case harness.EventModeChanged:
		if ev.Mode != "" {
			a.mode = ev.Mode
		}
	case harness.EventSystemNotice:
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

func (r *nativeRunner) Rewind(ctx context.Context) (string, error) {
	cps := r.sess.Checkpoints()
	if len(cps) == 0 {
		return "", errors.New("no checkpoints available to rewind")
	}
	last := cps[len(cps)-1]
	restored, err := r.sess.Rewind(ctx, last.ID)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("Rewound checkpoint %s (%d file(s) restored)", last.ID, len(restored)), nil
}

func (r *nativeRunner) Compact(ctx context.Context) (string, error) {
	summary, err := r.sess.Compact(ctx)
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
