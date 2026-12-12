package core

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"dodo/internal/agent"
	"dodo/internal/daemon"
	"dodo/internal/terminal"
	uv "github.com/charmbracelet/ultraviolet"
)

// HandleControlRPC implements daemon.Server.SetControlHandler for all `dodo mux` actions.
func (m *WorkspaceManager) HandleControlRPC(ctx context.Context, action string, payload json.RawMessage) (json.RawMessage, error) {
	switch action {
	case daemon.ActionMuxList:
		var req daemon.MuxListRequest
		_ = decodeOptionalJSON(payload, &req)
		return marshalControl(m.muxList(req))

	case daemon.ActionMuxCapture:
		var req daemon.MuxCaptureRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.muxCapture(req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionMuxSend:
		var req daemon.MuxSendRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.muxSend(ctx, req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionMuxWait:
		var req daemon.MuxWaitRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.muxWait(ctx, req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionMuxExec:
		var req daemon.MuxExecRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.muxExec(ctx, req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionMuxSplit:
		var req daemon.MuxSplitRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.muxSplit(req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionMuxNewWorkspace:
		var req daemon.MuxNewWorkspaceRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.muxNewWorkspace(ctx, req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionMuxFocus:
		var req daemon.MuxTargetRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.muxFocus(req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionMuxZoom:
		var req daemon.MuxZoomRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.muxZoom(req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionMuxResize:
		var req daemon.MuxResizeRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.muxResize(req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionMuxLayout:
		var req daemon.MuxLayoutRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.muxLayout(req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionMuxKillPane:
		var req daemon.MuxTargetRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.muxKillPane(req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionMuxKillWorkspace:
		var req daemon.MuxTargetRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.muxKillWorkspace(req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	default:
		return nil, &daemon.ControlError{
			Code:    daemon.CodeControlUnsupported,
			Message: fmt.Sprintf("unsupported control action %q", action),
		}
	}
}

func decodeOptionalJSON(raw json.RawMessage, dst any) error {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	return json.Unmarshal(raw, dst)
}

func marshalControl(v any) (json.RawMessage, error) {
	b, err := json.Marshal(v)
	return b, err
}

func invalidControl(msg string) error {
	return &daemon.ControlError{Code: daemon.CodeControlInvalid, Message: msg}
}

func notFoundControl(msg string) error {
	return &daemon.ControlError{Code: daemon.CodeControlNotFound, Message: msg}
}

func (m *WorkspaceManager) paneInfoLocked(ws *Workspace, p *Pane) daemon.MuxPaneInfo {
	info := daemon.MuxPaneInfo{
		PaneID:         p.ID,
		WorkspaceID:    ws.ID,
		WorkspaceTitle: ws.DisplayTitle(),
		Kind:           string(p.Kind),
		Focused:        ws.ID == m.activeWSID && ws.ActivePaneID == p.ID,
		Zoomed:         p.tab.ZoomedPaneID == p.ID,
		Width:          p.Rect.W,
		Height:         p.Rect.H,
		CWD:            ws.Root,
		Branch:         ws.Branch,
		Worktree:       ws.IsWorktree,
	}
	switch p.Kind {
	case PaneAgent:
		if p.Agent != nil {
			snap := p.Agent.Snapshot()
			info.Title = snap.AgentName
			info.AgentID = snap.AgentID
			info.AgentState = snap.State
			info.AgentTurnActive = snap.TurnActive
			info.PendingPermissions = len(snap.Permissions)
			idle := !snap.TurnActive
			info.Idle = &idle
		} else {
			info.Title = "agent"
		}
	case PaneTerminal:
		if t := p.ActiveTerminal(); t != nil {
			info.Title = t.Title
			info.CWD = t.Dir
			info.Exited = t.Exited
			info.ExitCode = t.ExitCode
			if t.Session != nil {
				t.VTMu.Lock()
				cap := t.Session.CaptureScreen(terminal.CaptureOptions{})
				t.VTMu.Unlock()
				info.Width = cap.Width
				info.Height = cap.Height
				info.AltScreen = cap.AltScreen
				idle := t.Session.IsShellIdle()
				info.Idle = &idle
			}
		} else {
			info.Title = "terminal"
		}
	case PaneDiff:
		sum := ws.Review.Summary()
		info.Title = fmt.Sprintf("Diff (%d)", sum.PendingFiles)
	case PaneFiles:
		fc := p.Files
		if fc == nil {
			fc = ws.Files
		}
		snap := fc.Snapshot()
		if snap.RelPath != "" {
			info.Title = snap.RelPath
		} else {
			info.Title = "Files"
		}
	case PaneConfig:
		info.Title = "Config"
	}
	return info
}

func (m *WorkspaceManager) wsInfoLocked(ws *Workspace) daemon.MuxWorkspaceInfo {
	panes := make([]daemon.MuxPaneInfo, 0, len(ws.Panes))
	for _, tab := range ws.tabs {
		for _, id := range tab.allPaneIDs() {
			if p := ws.Panes[id]; p != nil {
				info := m.paneInfoLocked(ws, p)
				info.Collapsed = tab.hiddenIndex(id) >= 0
				panes = append(panes, info)
			}
		}
	}
	return daemon.MuxWorkspaceInfo{
		ID:           ws.ID,
		Title:        ws.DisplayTitle(),
		Active:       ws.ID == m.activeWSID,
		Worktree:     ws.IsWorktree,
		WorkRoot:     ws.Root,
		Branch:       ws.Branch,
		ActivePaneID: ws.ActivePaneID,
		ZoomedPaneID: ws.ZoomedPaneID,
		Panes:        panes,
	}
}

func (m *WorkspaceManager) resolveTargetLocked(target string) (*Workspace, *Pane, error) {
	t := strings.TrimSpace(target)
	if t == "" {
		ws := m.activeWorkspaceLocked()
		if ws == nil {
			return nil, nil, notFoundControl("no active workspace")
		}
		p := ws.ActivePane()
		if p == nil {
			return nil, nil, notFoundControl("no active pane")
		}
		return ws, p, nil
	}
	// %N targets pane ID directly.
	if strings.HasPrefix(t, "%") {
		id, err := strconv.Atoi(strings.TrimPrefix(t, "%"))
		if err != nil {
			return nil, nil, invalidControl("invalid pane id " + t)
		}
		for _, ws := range m.workspaces {
			if p := ws.Panes[id]; p != nil {
				return ws, p, nil
			}
		}
		return nil, nil, notFoundControl("pane " + t + " not found")
	}
	// Try pane kind in active workspace ("term", "terminal", "agent", "diff", "review", "files", "code").
	if kind, ok := NormalizePaneKind(strings.ToLower(t)); ok {
		ws := m.activeWorkspaceLocked()
		if ws != nil {
			if p := ws.FindPaneByKind(kind); p != nil {
				return ws, p, nil
			}
		}
		for _, ws := range m.workspaces {
			if p := ws.FindPaneByKind(kind); p != nil {
				return ws, p, nil
			}
		}
		return nil, nil, notFoundControl("no pane of kind " + string(kind))
	}
	// Try numeric workspace ID or workspace title.
	if ws := m.findWorkspaceByTargetLocked(t); ws != nil {
		return ws, ws.ActivePane(), nil
	}
	return nil, nil, notFoundControl("target " + t + " not found")
}

func (m *WorkspaceManager) findWorkspaceByTargetLocked(target string) *Workspace {
	t := strings.TrimSpace(target)
	if t == "" {
		return m.activeWorkspaceLocked()
	}
	if id, err := strconv.Atoi(t); err == nil {
		for _, ws := range m.workspaces {
			if ws.ID == id {
				return ws
			}
		}
	}
	low := strings.ToLower(t)
	for _, ws := range m.workspaces {
		if strings.ToLower(ws.DisplayTitle()) == low || strings.ToLower(ws.Branch) == low {
			return ws
		}
	}
	return nil
}

func (m *WorkspaceManager) muxList(req daemon.MuxListRequest) daemon.MuxListResponse {
	m.mu.RLock()
	defer m.mu.RUnlock()
	res := daemon.MuxListResponse{
		DaemonID:   m.daemonID,
		Root:       m.root,
		ActiveWSID: m.activeWSID,
	}
	if aws := m.activeWorkspaceLocked(); aws != nil {
		res.ActivePaneID = aws.ActivePaneID
	}
	wantKind, hasKind := NormalizePaneKind(strings.ToLower(strings.TrimSpace(req.Kind)))
	for _, ws := range m.workspaces {
		if req.Workspace != "" {
			if m.findWorkspaceByTargetLocked(req.Workspace) != ws {
				continue
			}
		}
		wi := m.wsInfoLocked(ws)
		if hasKind {
			var filtered []daemon.MuxPaneInfo
			for _, pi := range wi.Panes {
				if PaneKind(pi.Kind) == wantKind {
					filtered = append(filtered, pi)
				}
			}
			wi.Panes = filtered
		}
		for _, pi := range wi.Panes {
			res.TotalPanes++
			if pi.Kind == string(PaneTerminal) {
				res.TotalTerminals++
			}
			if pi.Kind == string(PaneAgent) {
				res.TotalAgents++
			}
		}
		res.Workspaces = append(res.Workspaces, wi)
	}
	return res
}

func (m *WorkspaceManager) muxCapture(req daemon.MuxCaptureRequest) (daemon.MuxCaptureResponse, error) {
	m.mu.RLock()
	ws, p, err := m.resolveTargetLocked(req.Target)
	if err != nil {
		m.mu.RUnlock()
		return daemon.MuxCaptureResponse{}, err
	}
	info := m.paneInfoLocked(ws, p)
	var text string
	var cursor *daemon.MuxCursorInfo
	var scrollbackLen int
	var altScreen, bracketedPaste bool
	switch p.Kind {
	case PaneTerminal:
		if t := p.ActiveTerminal(); t != nil && t.Session != nil {
			t.VTMu.Lock()
			cap := t.Session.CaptureScreen(terminal.CaptureOptions{
				ScrollbackLines: req.ScrollbackLines,
				ANSI:            req.ANSI,
				Raw:             req.Raw,
			})
			t.VTMu.Unlock()
			text = cap.Text
			cursor = &daemon.MuxCursorInfo{X: cap.CursorX, Y: cap.CursorY, Visible: cap.CursorVisible}
			scrollbackLen = cap.ScrollbackLen
			altScreen = cap.AltScreen
			bracketedPaste = cap.BracketedPaste
			info.Width = cap.Width
			info.Height = cap.Height
		}
	case PaneAgent:
		if p.Agent != nil {
			text = p.Agent.RenderPlainText()
		}
	case PaneDiff:
		files := ws.Review.Files()
		var b strings.Builder
		for _, f := range files {
			fmt.Fprintf(&b, "%s (+%d -%d)\n", f.RelPath, f.Added, f.Removed)
		}
		text = b.String()
	case PaneFiles:
		fc := p.Files
		if fc == nil {
			fc = ws.Files
		}
		snap := fc.Snapshot()
		text = strings.Join(snap.Lines, "\n")
	case PaneConfig:
		text = "Native Agent Settings"
	}
	m.mu.RUnlock()

	lines := strings.Split(text, "\n")
	if req.LastLines > 0 && len(lines) > req.LastLines {
		lines = lines[len(lines)-req.LastLines:]
		text = strings.Join(lines, "\n")
	}
	hash := terminal.HashScreenText(text)
	changed := req.SinceHash == "" || req.SinceHash != hash
	return daemon.MuxCaptureResponse{
		DaemonID:           m.daemonID,
		WorkspaceID:        ws.ID,
		WorkspaceTitle:     ws.DisplayTitle(),
		PaneID:             p.ID,
		Kind:               string(p.Kind),
		Focused:            info.Focused,
		Width:              info.Width,
		Height:             info.Height,
		Cursor:             cursor,
		AltScreen:          altScreen,
		BracketedPaste:     bracketedPaste,
		CWD:                info.CWD,
		Title:              info.Title,
		Idle:               info.Idle,
		Exited:             info.Exited,
		ScrollbackLen:      scrollbackLen,
		AgentID:            info.AgentID,
		AgentState:         info.AgentState,
		AgentTurnActive:    info.AgentTurnActive,
		PendingPermissions: info.PendingPermissions,
		Hash:               hash,
		Changed:            changed,
		Text:               text,
		Lines:              lines,
	}, nil
}

func (m *WorkspaceManager) muxSend(ctx context.Context, req daemon.MuxSendRequest) (daemon.MuxSendResponse, error) {
	m.mu.RLock()
	ws, p, err := m.resolveTargetLocked(req.Target)
	if err != nil {
		m.mu.RUnlock()
		return daemon.MuxSendResponse{}, err
	}
	kind := p.Kind
	paneID := p.ID
	wsID := ws.ID
	m.mu.RUnlock()

	sent := 0
	switch kind {
	case PaneAgent:
		prompt := strings.Join(req.Args, " ")
		if prompt != "" && p.Agent != nil {
			if err := p.Agent.Send(prompt, nil); err != nil {
				return daemon.MuxSendResponse{}, invalidControl(err.Error())
			}
			sent = 1
		}
	case PaneTerminal:
		t := p.ActiveTerminal()
		if t == nil || t.Session == nil {
			return daemon.MuxSendResponse{}, invalidControl("terminal pane has no running shell")
		}
		if req.Paste {
			payload := strings.Join(req.Args, " ")
			t.Session.Paste(payload)
			sent++
			if req.Enter {
				t.Session.Key(uv.Key{Code: uv.KeyEnter})
				sent++
			}
		} else {
			actions := terminal.ParseSendArgs(req.Args, req.Literal)
			if req.Enter {
				actions = append(actions, terminal.KeyAction{IsKey: true, Key: uv.Key{Code: uv.KeyEnter}})
			}
			delay := time.Duration(req.DelayMs) * time.Millisecond
			for i, act := range actions {
				if i > 0 && delay > 0 {
					select {
					case <-time.After(delay):
					case <-ctx.Done():
						return daemon.MuxSendResponse{}, ctx.Err()
					}
				}
				if act.IsKey {
					t.Session.Key(act.Key)
				} else if act.Text != "" {
					_ = t.Session.SendInput(act.Text, terminal.InputOptions{AllowUnbracketedMultiline: true})
				}
				sent++
			}
		}
	default:
		return daemon.MuxSendResponse{}, invalidControl("cannot send input to " + string(kind) + " pane")
	}

	res := daemon.MuxSendResponse{
		PaneID:      paneID,
		WorkspaceID: wsID,
		Kind:        string(kind),
		SentActions: sent,
	}
	if req.WaitMatch != "" || req.WaitIdle || req.StableMs > 0 || req.WaitExit {
		wres, err := m.muxWait(ctx, daemon.MuxWaitRequest{
			Target:          fmt.Sprintf("%%%d", paneID),
			Match:           req.WaitMatch,
			Idle:            req.WaitIdle,
			StableMs:        req.StableMs,
			Exit:            req.WaitExit,
			TimeoutMs:       req.TimeoutMs,
			Capture:         req.Capture,
			ScrollbackLines: req.ScrollbackLines,
			LastLines:       req.LastLines,
		})
		if err != nil {
			return res, err
		}
		res.Wait = &wres
		res.Capture = wres.Capture
		return res, nil
	}
	if req.Capture {
		cap, err := m.muxCapture(daemon.MuxCaptureRequest{
			Target:          fmt.Sprintf("%%%d", paneID),
			ScrollbackLines: req.ScrollbackLines,
			LastLines:       req.LastLines,
		})
		if err == nil {
			res.Capture = &cap
		}
	}
	return res, nil
}

func (m *WorkspaceManager) muxWait(ctx context.Context, req daemon.MuxWaitRequest) (daemon.MuxWaitResponse, error) {
	var re *regexp.Regexp
	if req.Match != "" {
		var err error
		re, err = regexp.Compile(req.Match)
		if err != nil {
			return daemon.MuxWaitResponse{}, invalidControl("invalid match regex: " + err.Error())
		}
	}
	interval := time.Duration(req.IntervalMs) * time.Millisecond
	if interval <= 0 {
		interval = 80 * time.Millisecond
	}
	timeout := time.Duration(req.TimeoutMs) * time.Millisecond
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	stableDur := time.Duration(req.StableMs) * time.Millisecond
	start := time.Now()
	deadline := start.Add(timeout)

	lastHash := ""
	stableSince := time.Now()
	for {
		cap, err := m.muxCapture(daemon.MuxCaptureRequest{
			Target:          req.Target,
			ScrollbackLines: req.ScrollbackLines,
			LastLines:       req.LastLines,
		})
		if err != nil {
			return daemon.MuxWaitResponse{}, err
		}
		matched := false
		reason := ""
		matchedLine := ""
		if re != nil {
			for _, line := range cap.Lines {
				if re.MatchString(line) {
					matched = true
					reason = "match"
					matchedLine = line
					break
				}
			}
		}
		if !matched && req.Exit && cap.Exited {
			matched = true
			reason = "exit"
		}
		if !matched && req.Idle && cap.Idle != nil && *cap.Idle {
			matched = true
			reason = "idle"
		}
		if !matched && stableDur > 0 {
			if cap.Hash != lastHash {
				lastHash = cap.Hash
				stableSince = time.Now()
			} else if time.Since(stableSince) >= stableDur {
				matched = true
				reason = "stable"
			}
		}
		if matched {
			resp := daemon.MuxWaitResponse{
				PaneID:      cap.PaneID,
				WorkspaceID: cap.WorkspaceID,
				Matched:     true,
				Reason:      reason,
				MatchedLine: matchedLine,
				ElapsedMs:   time.Since(start).Milliseconds(),
			}
			if req.Capture {
				resp.Capture = &cap
			}
			return resp, nil
		}
		if time.Now().After(deadline) {
			resp := daemon.MuxWaitResponse{
				PaneID:      cap.PaneID,
				WorkspaceID: cap.WorkspaceID,
				Matched:     false,
				Reason:      "timeout",
				ElapsedMs:   time.Since(start).Milliseconds(),
			}
			if req.Capture {
				resp.Capture = &cap
			}
			raw, _ := json.Marshal(resp)
			return resp, &daemon.ControlError{
				Code:    daemon.CodeControlTimeout,
				Message: "mux wait timed out",
				Payload: raw,
			}
		}
		select {
		case <-time.After(interval):
		case <-ctx.Done():
			return daemon.MuxWaitResponse{}, ctx.Err()
		}
	}
}

func (m *WorkspaceManager) muxExec(ctx context.Context, req daemon.MuxExecRequest) (daemon.MuxExecResponse, error) {
	if strings.TrimSpace(req.Command) == "" {
		return daemon.MuxExecResponse{}, invalidControl("command is required")
	}
	m.mu.RLock()
	ws, p, err := m.resolveTargetLocked(req.Target)
	if err != nil {
		ws = m.activeWorkspaceLocked()
		p = ws.ActivePane()
	}
	cwd := ws.Root
	wsID := ws.ID
	paneID := 0
	if p != nil {
		paneID = p.ID
	}
	m.mu.RUnlock()

	timeout := time.Duration(req.TimeoutMs) * time.Millisecond
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	start := time.Now()
	host := agent.NewLocalHostEnv(cwd, false, true)
	res, err := host.RunHostCommand(ctx, agent.CommandRequest{
		Command: req.Command,
		CWD:     cwd,
		Timeout: timeout,
	}, nil)
	if err != nil {
		return daemon.MuxExecResponse{}, invalidControl(err.Error())
	}
	return daemon.MuxExecResponse{
		PaneID:      paneID,
		WorkspaceID: wsID,
		ExitCode:    res.ExitCode,
		Output:      res.Output,
		ElapsedMs:   time.Since(start).Milliseconds(),
	}, nil
}

func (m *WorkspaceManager) muxSplit(req daemon.MuxSplitRequest) (daemon.MuxSplitResponse, error) {
	axis := SplitHorizontal
	if strings.ToLower(strings.TrimSpace(req.Axis)) == "vertical" {
		axis = SplitVertical
	}
	kind := PaneTerminal
	if req.Kind != "" {
		k, ok := NormalizePaneKind(strings.ToLower(strings.TrimSpace(req.Kind)))
		if !ok {
			return daemon.MuxSplitResponse{}, invalidControl("unknown pane kind " + req.Kind)
		}
		kind = k
	}
	m.mu.Lock()
	ws, target, err := m.resolveTargetLocked(req.Target)
	if err != nil {
		m.mu.Unlock()
		return daemon.MuxSplitResponse{}, err
	}
	tab := target.tab
	prevActive := tab.ActivePaneID
	p := m.splitPaneLocked(ws, target, axis, kind, 0.50)
	if req.Focus != nil && !*req.Focus {
		tab.ActivePaneID = prevActive
	}
	if kind == PaneTerminal && strings.TrimSpace(req.Cmd) != "" {
		if t := p.ActiveTerminal(); t != nil && t.Session != nil {
			_ = t.Session.SendInput(req.Cmd, terminal.InputOptions{Submit: true})
		}
	}
	info := m.paneInfoLocked(ws, p)
	m.mu.Unlock()
	m.emitChange()
	return daemon.MuxSplitResponse{Pane: info}, nil
}

func (m *WorkspaceManager) muxNewWorkspace(ctx context.Context, req daemon.MuxNewWorkspaceRequest) (daemon.MuxNewWorkspaceResponse, error) {
	kind := PaneAgent
	if req.Kind != "" {
		if k, ok := NormalizePaneKind(strings.ToLower(strings.TrimSpace(req.Kind))); ok {
			kind = k
		}
	}
	var ws *Workspace
	var err error
	if strings.TrimSpace(req.Worktree) != "" {
		ws, _, err = m.CreateWorktreeWorkspace(ctx, req.Worktree, "", kind)
		if err != nil {
			return daemon.MuxNewWorkspaceResponse{}, invalidControl(err.Error())
		}
	} else {
		ws, _ = m.CreateSharedWorkspace(req.Title, kind)
	}
	if req.AgentID != "" {
		if ag := ws.PrimaryAgent(); ag != nil {
			_ = ag.SwitchAgent(req.AgentID)
		}
	}
	m.mu.RLock()
	wi := m.wsInfoLocked(ws)
	m.mu.RUnlock()
	return daemon.MuxNewWorkspaceResponse{Workspace: wi}, nil
}

func (m *WorkspaceManager) muxFocus(req daemon.MuxTargetRequest) (daemon.MuxOKResponse, error) {
	m.mu.Lock()
	ws, p, err := m.resolveTargetLocked(req.Target)
	if err != nil {
		m.mu.Unlock()
		return daemon.MuxOKResponse{}, err
	}
	if p != nil {
		m.focusPaneLocked(ws, p)
	}
	paneID := ws.ActivePaneID
	wsID := ws.ID
	m.mu.Unlock()
	m.emitChange()
	return daemon.MuxOKResponse{OK: true, WorkspaceID: wsID, PaneID: paneID}, nil
}

func (m *WorkspaceManager) muxZoom(req daemon.MuxZoomRequest) (daemon.MuxZoomResponse, error) {
	m.mu.Lock()
	ws, p, err := m.resolveTargetLocked(req.Target)
	if err != nil {
		m.mu.Unlock()
		return daemon.MuxZoomResponse{}, err
	}
	m.ensureVisibleLocked(p)
	tab := p.tab
	switch strings.ToLower(strings.TrimSpace(req.Mode)) {
	case "on":
		tab.ZoomedPaneID = p.ID
	case "off":
		tab.ZoomedPaneID = 0
	default:
		if tab.ZoomedPaneID == p.ID {
			tab.ZoomedPaneID = 0
		} else {
			tab.ZoomedPaneID = p.ID
		}
	}
	resp := daemon.MuxZoomResponse{
		WorkspaceID:  ws.ID,
		PaneID:       p.ID,
		Zoomed:       tab.ZoomedPaneID != 0,
		ZoomedPaneID: tab.ZoomedPaneID,
	}
	m.mu.Unlock()
	m.emitChange()
	return resp, nil
}

func (m *WorkspaceManager) muxResize(req daemon.MuxResizeRequest) (daemon.MuxOKResponse, error) {
	var dir NavDir
	switch strings.ToLower(strings.TrimSpace(req.Dir)) {
	case "left", "l":
		dir = DirLeft
	case "right", "r":
		dir = DirRight
	case "up", "u":
		dir = DirUp
	case "down", "d":
		dir = DirDown
	default:
		return daemon.MuxOKResponse{}, invalidControl("invalid resize direction " + req.Dir)
	}
	step := req.Step
	if step <= 0 {
		step = 0.05
	}
	m.mu.Lock()
	ws, p, err := m.resolveTargetLocked(req.Target)
	if err != nil {
		m.mu.Unlock()
		return daemon.MuxOKResponse{}, err
	}
	ok := ResizePane(p.tab.Layout, p.ID, dir, step)
	wsID, paneID := ws.ID, p.ID
	m.mu.Unlock()
	if ok {
		m.emitChange()
	}
	return daemon.MuxOKResponse{OK: ok, WorkspaceID: wsID, PaneID: paneID}, nil
}

func (m *WorkspaceManager) muxLayout(req daemon.MuxLayoutRequest) (daemon.MuxOKResponse, error) {
	preset := LayoutPreset(strings.ToLower(strings.TrimSpace(req.Preset)))
	switch preset {
	case "columns":
		preset = PresetEvenH
	case "rows":
		preset = PresetEvenV
	}
	m.mu.Lock()
	ws := m.findWorkspaceByTargetLocked(req.Workspace)
	if ws == nil {
		m.mu.Unlock()
		return daemon.MuxOKResponse{}, notFoundControl("workspace not found")
	}
	node, err := BuildPresetLayout(ws.Layout.LeafIDs(), preset)
	if err != nil {
		m.mu.Unlock()
		return daemon.MuxOKResponse{}, invalidControl(err.Error())
	}
	ws.Layout = node
	ws.ZoomedPaneID = 0
	wsID := ws.ID
	m.mu.Unlock()
	m.emitChange()
	return daemon.MuxOKResponse{OK: true, WorkspaceID: wsID}, nil
}

func (m *WorkspaceManager) muxKillPane(req daemon.MuxTargetRequest) (daemon.MuxOKResponse, error) {
	m.mu.Lock()
	ws, p, err := m.resolveTargetLocked(req.Target)
	if err != nil {
		m.mu.Unlock()
		return daemon.MuxOKResponse{}, err
	}
	wsID, paneID := ws.ID, p.ID
	err = m.closePaneLocked(ws, paneID)
	m.mu.Unlock()
	if err != nil {
		return daemon.MuxOKResponse{}, invalidControl(err.Error())
	}
	m.emitChange()
	return daemon.MuxOKResponse{OK: true, WorkspaceID: wsID, PaneID: paneID}, nil
}

func (m *WorkspaceManager) muxKillWorkspace(req daemon.MuxTargetRequest) (daemon.MuxOKResponse, error) {
	m.mu.Lock()
	ws := m.findWorkspaceByTargetLocked(req.Target)
	if ws == nil {
		m.mu.Unlock()
		return daemon.MuxOKResponse{}, notFoundControl("workspace not found")
	}
	wsID := ws.ID
	m.mu.Unlock()
	if err := m.CloseWorkspace(wsID); err != nil {
		return daemon.MuxOKResponse{}, invalidControl(err.Error())
	}
	return daemon.MuxOKResponse{OK: true, WorkspaceID: wsID}, nil
}
