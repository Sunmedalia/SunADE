package core

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"dodo/internal/acp"
	"dodo/internal/agent"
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

func (r *acpRunner) Send(ctx context.Context, prompt string, _ []string) error {
	blocks := []acp.ContentBlock{{Type: "text", Text: prompt}}
	_, err := r.client.Prompt(ctx, r.sessionID, blocks)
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
	_, data, exists, _, err := r.ctrl.backend.FileStore().OpenData(resolved)
	if err != nil {
		return "", err
	}
	if !exists {
		return "", os.ErrNotExist
	}
	decoded, _, _ := workspace.DecodeText(data)
	lineVal := 0
	if req.Line != nil {
		lineVal = *req.Line
	}
	limitVal := 0
	if req.Limit != nil {
		limitVal = *req.Limit
	}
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
	return decoded, nil
}

func (r *acpRunner) WriteTextFile(ctx context.Context, req acp.WriteTextFileParams) error {
	resolved, err := r.pathGuard.ResolveWrite(ctx, r.ctrl.root, req.Path)
	if err != nil {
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
	return nil
}

func (r *acpRunner) CreateTerminal(ctx context.Context, req acp.TerminalCreateParams) (string, error) {
	cwd := r.ctrl.root
	if req.CWD != "" {
		if resolved, err := r.pathGuard.ResolveDir(ctx, req.CWD); err == nil {
			cwd = resolved
		}
	}
	runCtx, cancel := context.WithCancel(context.Background())
	tp := &acpTermProc{done: make(chan struct{}), cancel: cancel}

	r.termMu.Lock()
	r.termSeq++
	tid := fmt.Sprintf("acp-term-%d", r.termSeq)
	r.terminals[tid] = tp
	r.termMu.Unlock()

	cmdStr := req.Command
	if len(req.Args) > 0 {
		cmdStr += " " + strings.Join(req.Args, " ")
	}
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
