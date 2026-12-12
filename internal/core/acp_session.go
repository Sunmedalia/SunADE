package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"dodo/internal/acp"
	"dodo/internal/agent"
	"dodo/internal/agent/harness"
	"dodo/internal/config"
	"dodo/internal/workspace"
)

type acpRunner struct {
	ctrl      *AgentController
	client    *acp.Client
	sessionID string
	pathGuard acp.PathGuard

	termMu    sync.Mutex
	terminals map[string]*acpTermProc
	termSeq   int
}

type acpTermProc struct {
	output   string
	exitCode int
	done     chan struct{}
	cancel   context.CancelFunc
}

func (a *AgentController) initACPRunner() (agentRunner, error) {
	a.mu.RLock()
	cfg := a.cfg
	agentID := a.agentID
	root := a.root
	backend := a.backend
	muxEnv := append([]string(nil), a.muxEnv...)
	a.mu.RUnlock()

	agCfg, ok := cfg.Agents[agentID]
	if !ok {
		return nil, fmt.Errorf("external agent %q not configured", agentID)
	}
	ctx := context.Background()
	launch := acp.ResolveAgentLaunch(ctx, agentID, agCfg, backend.LookPath)
	if !launch.Available {
		return nil, fmt.Errorf("agent %q binary %q not found on PATH", agentID, agCfg.Command)
	}

	r := &acpRunner{
		ctrl:      a,
		terminals: map[string]*acpTermProc{},
		pathGuard: acp.PathGuard{
			Root: root,
			EvalSymlinks: func(_ context.Context, p string) (string, error) {
				return filepath.EvalSymlinks(p)
			},
		},
	}

	envMap := make(map[string]string, len(agCfg.Env)+len(muxEnv))
	for _, kv := range muxEnv {
		if k, v, ok := strings.Cut(kv, "="); ok && k != "" {
			envMap[k] = v
		}
	}
	for k, v := range agCfg.Env {
		envMap[k] = v
	}

	opts := acp.StartOptions{
		AgentID:       agentID,
		Name:          agCfg.Name,
		Command:       launch.Command,
		Args:          launch.Args,
		Env:           envMap,
		Root:          root,
		ClientVersion: "0.2.0",
		Capabilities:  acp.CapabilitiesFromConfig(agCfg),
	}
	client, err := backend.StartACP(ctx, opts, r)
	if err != nil {
		return nil, fmt.Errorf("start ACP agent %s: %w", agentID, err)
	}
	newRes, err := client.NewSession(ctx, root, nil)
	if err != nil {
		client.Close()
		return nil, fmt.Errorf("ACP new session: %w", err)
	}
	r.client = client
	r.sessionID = newRes.SessionID
	if newRes.Modes != nil && newRes.Modes.CurrentModeID != "" {
		a.mu.Lock()
		a.mode = newRes.Modes.CurrentModeID
		a.mu.Unlock()
	}
	return r, nil
}

func (r *acpRunner) currentHooks() (*harness.HookRunner, string) {
	if r == nil || r.ctrl == nil {
		return nil, ""
	}
	r.ctrl.mu.RLock()
	cfg := r.ctrl.cfg
	agentID := r.ctrl.agentID
	root := r.ctrl.root
	r.ctrl.mu.RUnlock()

	agCfg, ok := cfg.Agents[agentID]
	if !ok {
		return nil, agentID
	}
	var hooks []config.AgentHookConfig
	if agCfg.InheritHooks && len(cfg.NativeAgent.Hooks) > 0 {
		hooks = append(hooks, cfg.NativeAgent.Hooks...)
	}
	if len(agCfg.Hooks) > 0 {
		hooks = append(hooks, agCfg.Hooks...)
	}
	if len(hooks) == 0 {
		return nil, agentID
	}
	return harness.NewHookRunner(root, false, false, hooks), agentID
}

func (r *acpRunner) checkPreToolHook(ctx context.Context, toolName, summary string, payload map[string]any) error {
	hooks, agentID := r.currentHooks()
	if hooks == nil {
		return nil
	}
	if payload == nil {
		payload = map[string]any{}
	}
	payload["agentId"] = agentID
	dec := hooks.RunEvent(ctx, "PreToolUse", toolName, payload)
	switch dec.Decision {
	case "deny":
		reason := strings.TrimSpace(dec.Reason)
		if reason == "" {
			reason = "blocked by PreToolUse hook"
		}
		return fmt.Errorf("blocked by PreToolUse hook: %s", reason)
	case "ask":
		rawIn, _ := json.Marshal(map[string]any{
			"hook":    "PreToolUse",
			"agentId": agentID,
			"tool":    toolName,
			"reason":  dec.Reason,
			"summary": summary,
			"payload": payload,
		})
		title := fmt.Sprintf("Hook requests approval for %s", toolName)
		if strings.TrimSpace(dec.Reason) != "" {
			title += ": " + strings.TrimSpace(dec.Reason)
		} else if strings.TrimSpace(summary) != "" {
			title += ": " + strings.TrimSpace(summary)
		}
		res, err := r.ctrl.requestPermission(ctx, acp.RequestPermissionParams{
			ToolCall: acp.ToolCallSummary{
				Title:    title,
				Kind:     toolName,
				RawInput: rawIn,
			},
			Options: []acp.PermissionOption{
				{OptionID: "allow_once", Name: "Allow once", Kind: acp.PermissionAllowOnce},
				{OptionID: "reject_once", Name: "Reject", Kind: acp.PermissionRejectOnce},
			},
		})
		if err != nil || res.Outcome.Outcome != acp.OutcomeSelected || res.Outcome.OptionID != "allow_once" {
			return fmt.Errorf("denied by user (PreToolUse hook: %s)", toolName)
		}
	}
	return nil
}

func (r *acpRunner) runLifecycleHook(ctx context.Context, event, toolName string, payload map[string]any) {
	hooks, agentID := r.currentHooks()
	if hooks == nil {
		return
	}
	if payload == nil {
		payload = map[string]any{}
	}
	payload["agentId"] = agentID
	dec := hooks.RunEvent(ctx, event, toolName, payload)
	if fb := strings.TrimSpace(dec.Feedback); fb != "" && r.ctrl != nil {
		r.ctrl.AppendSystem(fmt.Sprintf("[%s Hook] %s", event, fb))
	}
}

func (r *acpRunner) Send(ctx context.Context, prompt string, _ []string) error {
	blocks := []acp.ContentBlock{{Type: "text", Text: prompt}}
	_, err := r.client.Prompt(ctx, r.sessionID, blocks)
	stopPayload := map[string]any{"ok": err == nil}
	if err != nil {
		stopPayload["error"] = err.Error()
	}
	r.runLifecycleHook(ctx, "Stop", "", stopPayload)
	return err
}

func (r *acpRunner) Cancel() {
	if r.client != nil && r.sessionID != "" {
		_ = r.client.Cancel(context.Background(), r.sessionID)
	}
}

func (r *acpRunner) SetMode(mode string) error {
	if r.client == nil || r.sessionID == "" {
		return nil
	}
	return r.client.SetMode(context.Background(), r.sessionID, mode)
}

func (r *acpRunner) Rewind(_ context.Context, _ string) (string, error) {
	return "", errors.New("rewind is only supported by the built-in dodo agent")
}

func (r *acpRunner) Compact(_ context.Context, _ string) (string, error) {
	return "", errors.New("compact is only supported by the built-in dodo agent")
}

func (r *acpRunner) Close() {
	r.termMu.Lock()
	for _, tp := range r.terminals {
		if tp.cancel != nil {
			tp.cancel()
		}
	}
	r.terminals = map[string]*acpTermProc{}
	r.termMu.Unlock()
	if r.client != nil {
		r.client.Close()
	}
}

// --- acp.HostHandler implementation ---

func (r *acpRunner) OnSessionUpdate(_ string, up acp.ParsedUpdate) {
	a := r.ctrl
	a.mu.Lock()
	ui := a.cfg.NativeAgent.UI
	switch up.Kind {
	case acp.UpdateAgentMessageChunk:
		if up.Content != nil && up.Content.Text != "" {
			a.finishOpenThinkingLocked(ui)
			a.appendDeltaLocked(ItemAssistant, up.Content.Text, "")
		}
	case acp.UpdateAgentThoughtChunk:
		if up.Content != nil && up.Content.Text != "" {
			a.appendDeltaLocked(ItemThinking, up.Content.Text, "")
			if n := len(a.items); n > 0 && a.items[n-1].Kind == ItemThinking && !a.items[n-1].Manual {
				a.items[n-1].Collapsed = ui.EffectiveThinkingDisplay() == config.ThinkingDisplayCollapsed
			}
		}
	case acp.UpdatePlan:
		a.plan = append([]acp.PlanEntry(nil), up.Plan...)
	case acp.UpdateToolCall, acp.UpdateToolCallUpdate:
		a.finishOpenThinkingLocked(ui)
		if up.ToolCall != nil {
			st := "running"
			if up.ToolCall.Status != nil {
				switch *up.ToolCall.Status {
				case "completed":
					st = "done"
				case "failed":
					st = "failed"
				}
			}
			kindStr := ""
			if up.ToolCall.Kind != nil {
				kindStr = *up.ToolCall.Kind
			}
			titleStr := ""
			if up.ToolCall.Title != nil {
				titleStr = *up.ToolCall.Title
			}
			a.upsertToolCallLocked(up.ToolCall.ToolCallID, kindStr, titleStr, st, string(up.ToolCall.RawInput), 0)
		}
	case acp.UpdateCurrentModeUpdate:
		if up.CurrentModeID != "" {
			a.mode = up.CurrentModeID
		}
	}
	a.mu.Unlock()
	a.emitNotify()
}

func (r *acpRunner) RequestPermission(ctx context.Context, req acp.RequestPermissionParams) (acp.RequestPermissionResult, error) {
	return r.ctrl.requestPermission(ctx, req)
}

func (r *acpRunner) ReadTextFile(ctx context.Context, req acp.ReadTextFileParams) (string, error) {
	resolved, err := r.pathGuard.ResolveRead(ctx, r.ctrl.root, req.Path)
	if err != nil {
		return "", err
	}
	lineVal := 0
	if req.Line != nil {
		lineVal = *req.Line
	}
	limitVal := 0
	if req.Limit != nil {
		limitVal = *req.Limit
	}
	if err := r.checkPreToolHook(ctx, "Read", req.Path, map[string]any{
		"path":  resolved,
		"line":  lineVal,
		"limit": limitVal,
	}); err != nil {
		return "", err
	}
	_, data, exists, _, err := r.ctrl.backend.FileStore().OpenData(resolved)
	if err != nil {
		return "", err
	}
	if !exists {
		return "", os.ErrNotExist
	}
	decoded, _, _ := workspace.DecodeText(data)
	if lineVal > 0 || limitVal > 0 {
		lines := strings.Split(decoded, "\n")
		start := 0
		if lineVal > 1 {
			start = min(lineVal-1, len(lines))
		}
		end := len(lines)
		if limitVal > 0 && start+limitVal < end {
			end = start + limitVal
		}
		decoded = strings.Join(lines[start:end], "\n")
	}
	r.runLifecycleHook(ctx, "PostToolUse", "Read", map[string]any{
		"path": resolved,
		"ok":   true,
	})
	return decoded, nil
}

func (r *acpRunner) WriteTextFile(ctx context.Context, req acp.WriteTextFileParams) error {
	resolved, err := r.pathGuard.ResolveWrite(ctx, r.ctrl.root, req.Path)
	if err != nil {
		return err
	}
	if err := r.checkPreToolHook(ctx, "Write", req.Path, map[string]any{
		"path":  resolved,
		"bytes": len(req.Content),
	}); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(resolved), 0755); err != nil {
		return err
	}
	_, data, exists, st, err := r.ctrl.backend.FileStore().OpenData(resolved)
	if err != nil {
		return err
	}
	var oldText string
	var bom, crlf bool
	if exists {
		oldText, bom, crlf = workspace.DecodeText(data)
	}
	norm := strings.ReplaceAll(req.Content, "\r\n", "\n")
	encoded := agent.EncodeTextLike(norm, bom, crlf)
	if _, err := r.ctrl.backend.FileStore().SaveData(resolved, encoded, st.Hash, exists, true); err != nil {
		return err
	}
	if r.ctrl.review != nil {
		r.ctrl.review.RecordAgentWrite(resolved, oldText, exists, norm, r.ctrl.agentName)
	}
	r.runLifecycleHook(ctx, "PostEdit", "Write", map[string]any{
		"path":    resolved,
		"existed": exists,
		"bytes":   len(norm),
	})
	r.runLifecycleHook(ctx, "PostToolUse", "Write", map[string]any{
		"path": resolved,
		"ok":   true,
	})
	return nil
}

func (r *acpRunner) CreateTerminal(ctx context.Context, req acp.TerminalCreateParams) (string, error) {
	cwd := r.ctrl.root
	if req.CWD != "" {
		if resolved, err := r.pathGuard.ResolveDir(ctx, req.CWD); err == nil {
			cwd = resolved
		}
	}
	cmdStr := req.Command
	if len(req.Args) > 0 {
		cmdStr += " " + strings.Join(req.Args, " ")
	}
	if err := r.checkPreToolHook(ctx, "Command", cmdStr, map[string]any{
		"command": cmdStr,
		"cwd":     cwd,
	}); err != nil {
		return "", err
	}
	runCtx, cancel := context.WithCancel(context.Background())
	tp := &acpTermProc{done: make(chan struct{}), cancel: cancel}

	r.termMu.Lock()
	r.termSeq++
	tid := fmt.Sprintf("acp-term-%d", r.termSeq)
	r.terminals[tid] = tp
	r.termMu.Unlock()

	go func() {
		defer close(tp.done)
		host := agent.NewLocalHostEnv(r.ctrl.root, false, true)
		res, _ := host.RunHostCommand(runCtx, agent.CommandRequest{
			Command: cmdStr,
			CWD:     cwd,
			Timeout: 120 * time.Second,
		}, nil)
		r.termMu.Lock()
		tp.output = res.Output
		tp.exitCode = res.ExitCode
		r.termMu.Unlock()
		r.runLifecycleHook(context.Background(), "PostToolUse", "Command", map[string]any{
			"command":  cmdStr,
			"cwd":      cwd,
			"exitCode": res.ExitCode,
			"ok":       res.ExitCode == 0,
		})
	}()
	return tid, nil
}

func (r *acpRunner) TerminalOutput(_ context.Context, _, terminalID string) (acp.TerminalOutputResult, error) {
	r.termMu.Lock()
	tp := r.terminals[terminalID]
	if tp == nil {
		r.termMu.Unlock()
		return acp.TerminalOutputResult{}, fmt.Errorf("terminal %s not found", terminalID)
	}
	out := tp.output
	code := tp.exitCode
	r.termMu.Unlock()
	res := acp.TerminalOutputResult{Output: out}
	select {
	case <-tp.done:
		res.ExitStatus = &acp.TerminalExitStatus{ExitCode: &code}
	default:
	}
	return res, nil
}

func (r *acpRunner) TerminalWaitForExit(ctx context.Context, _, terminalID string) (acp.TerminalWaitForExitResult, error) {
	r.termMu.Lock()
	tp := r.terminals[terminalID]
	r.termMu.Unlock()
	if tp == nil {
		return acp.TerminalWaitForExitResult{}, fmt.Errorf("terminal %s not found", terminalID)
	}
	select {
	case <-tp.done:
		r.termMu.Lock()
		code := tp.exitCode
		r.termMu.Unlock()
		return acp.TerminalWaitForExitResult{ExitCode: &code}, nil
	case <-ctx.Done():
		return acp.TerminalWaitForExitResult{}, ctx.Err()
	}
}

func (r *acpRunner) TerminalKill(_ context.Context, _, terminalID string) error {
	r.termMu.Lock()
	tp := r.terminals[terminalID]
	r.termMu.Unlock()
	if tp != nil && tp.cancel != nil {
		tp.cancel()
	}
	return nil
}

func (r *acpRunner) TerminalRelease(_ context.Context, _, terminalID string) error {
	r.termMu.Lock()
	tp := r.terminals[terminalID]
	delete(r.terminals, terminalID)
	r.termMu.Unlock()
	if tp != nil && tp.cancel != nil {
		tp.cancel()
	}
	return nil
}

func (r *acpRunner) OnProcessExit(err error, stderrTail string) {
	if err != nil {
		msg := "ACP agent exited: " + err.Error()
		if strings.TrimSpace(stderrTail) != "" {
			msg += "\n" + strings.TrimSpace(stderrTail)
		}
		r.ctrl.finishTurnError(errors.New(msg))
	}
}
