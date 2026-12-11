package ui

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"dodo/internal/daemon"
	"dodo/internal/terminal"
	uv "github.com/charmbracelet/ultraviolet"
)

const (
	defaultMuxWaitTimeout  = 30 * time.Second
	defaultMuxWaitInterval = 30 * time.Millisecond
	minMuxWaitInterval     = 15 * time.Millisecond
	maxMuxWaitInterval     = 500 * time.Millisecond
	defaultMuxExecTimeout  = 60 * time.Second
	muxExecScrollbackLines = 4000
)

// HandleMuxControl dispatches a ModeControl RPC from the daemon Unix socket
// onto App's event loop safely. Long-running operations (wait/exec/process
// inspection) run outside the UI loop and only post short snapshots/mutations
// into App.updates so interactive rendering stays responsive.
func (a *App) HandleMuxControl(ctx context.Context, action string, payload json.RawMessage) (json.RawMessage, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var (
		res any
		err error
	)
	switch action {
	case daemon.ActionMuxList:
		var req daemon.MuxListRequest
		if err = decodeControlPayload(payload, &req); err != nil {
			return nil, err
		}
		res, err = a.handleMuxList(ctx, req)
	case daemon.ActionMuxCapture:
		var req daemon.MuxCaptureRequest
		if err = decodeControlPayload(payload, &req); err != nil {
			return nil, err
		}
		res, err = a.handleMuxCapture(ctx, req)
	case daemon.ActionMuxSend:
		var req daemon.MuxSendRequest
		if err = decodeControlPayload(payload, &req); err != nil {
			return nil, err
		}
		res, err = a.handleMuxSend(ctx, req)
	case daemon.ActionMuxWait:
		var req daemon.MuxWaitRequest
		if err = decodeControlPayload(payload, &req); err != nil {
			return nil, err
		}
		res, err = a.handleMuxWait(ctx, req)
	case daemon.ActionMuxExec:
		var req daemon.MuxExecRequest
		if err = decodeControlPayload(payload, &req); err != nil {
			return nil, err
		}
		res, err = a.handleMuxExec(ctx, req)
	case daemon.ActionMuxSplit:
		var req daemon.MuxSplitRequest
		if err = decodeControlPayload(payload, &req); err != nil {
			return nil, err
		}
		res, err = a.handleMuxSplit(ctx, req)
	case daemon.ActionMuxNewWorkspace:
		var req daemon.MuxNewWorkspaceRequest
		if err = decodeControlPayload(payload, &req); err != nil {
			return nil, err
		}
		res, err = a.handleMuxNewWorkspace(ctx, req)
	case daemon.ActionMuxFocus:
		var req daemon.MuxTargetRequest
		if err = decodeControlPayload(payload, &req); err != nil {
			return nil, err
		}
		res, err = a.handleMuxFocus(ctx, req)
	case daemon.ActionMuxZoom:
		var req daemon.MuxZoomRequest
		if err = decodeControlPayload(payload, &req); err != nil {
			return nil, err
		}
		res, err = a.handleMuxZoom(ctx, req)
	case daemon.ActionMuxResize:
		var req daemon.MuxResizeRequest
		if err = decodeControlPayload(payload, &req); err != nil {
			return nil, err
		}
		res, err = a.handleMuxResize(ctx, req)
	case daemon.ActionMuxLayout:
		var req daemon.MuxLayoutRequest
		if err = decodeControlPayload(payload, &req); err != nil {
			return nil, err
		}
		res, err = a.handleMuxLayout(ctx, req)
	case daemon.ActionMuxKillPane:
		var req daemon.MuxTargetRequest
		if err = decodeControlPayload(payload, &req); err != nil {
			return nil, err
		}
		res, err = a.handleMuxKillPane(ctx, req)
	case daemon.ActionMuxKillWorkspace:
		var req daemon.MuxTargetRequest
		if err = decodeControlPayload(payload, &req); err != nil {
			return nil, err
		}
		res, err = a.handleMuxKillWorkspace(ctx, req)
	default:
		return nil, &daemon.ControlError{
			Code:    daemon.CodeControlUnsupported,
			Message: fmt.Sprintf("unsupported mux control action %q", action),
		}
	}
	if err != nil {
		return nil, err
	}
	if res == nil {
		return nil, nil
	}
	raw, err := json.Marshal(res)
	if err != nil {
		return nil, err
	}
	return raw, nil
}

func decodeControlPayload(payload json.RawMessage, dst any) error {
	if len(payload) == 0 || string(payload) == "null" {
		return nil
	}
	if err := json.Unmarshal(payload, dst); err != nil {
		return &daemon.ControlError{
			Code:    daemon.CodeControlInvalid,
			Message: "invalid control payload: " + err.Error(),
		}
	}
	return nil
}

// callOnUILoop executes fn synchronously on App's event loop goroutine.
func (a *App) callOnUILoop(ctx context.Context, fn func() error) error {
	if a == nil {
		return errors.New("app is not initialized")
	}
	if a.shuttingDown.Load() {
		return &daemon.ControlError{
			Code:    daemon.CodeShutdownInProgress,
			Message: "Dodo daemon is shutting down",
		}
	}
	done := make(chan error, 1)
	job := func() {
		if a.quit || a.shuttingDown.Load() {
			done <- &daemon.ControlError{
				Code:    daemon.CodeShutdownInProgress,
				Message: "Dodo daemon is shutting down",
			}
			return
		}
		done <- fn()
	}
	select {
	case a.updates <- job:
	case <-a.ctx.Done():
		return &daemon.ControlError{
			Code:    daemon.CodeShutdownInProgress,
			Message: "Dodo daemon is shutting down",
		}
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case err := <-done:
		return err
	case <-a.ctx.Done():
		return &daemon.ControlError{
			Code:    daemon.CodeShutdownInProgress,
			Message: "Dodo daemon is shutting down",
		}
	case <-ctx.Done():
		return ctx.Err()
	}
}

func muxPaneKindSlug(k muxPaneKind) string {
	switch k {
	case muxPaneAgent:
		return "agent"
	case muxPaneTerminal:
		return "terminal"
	case muxPaneCode:
		return "code"
	case muxPaneReview:
		return "review"
	case muxPaneOverview:
		return "overview"
	default:
		return "pane"
	}
}

func parseMuxPaneKind(s string) (muxPaneKind, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "term", "terminal", "sh", "shell":
		return muxPaneTerminal, true
	case "agent", "acp", "ai":
		return muxPaneAgent, true
	case "code", "editor", "edit":
		return muxPaneCode, true
	case "review", "diff":
		return muxPaneReview, true
	case "overview", "dash", "dashboard":
		return muxPaneOverview, true
	default:
		return 0, false
	}
}

// resolveMuxWorkspaceLocked resolves a workspace spec on the UI loop.
func (a *App) resolveMuxWorkspaceLocked(spec string) (*muxWorkspace, error) {
	mm := a.ensureMux()
	s := strings.TrimSpace(spec)
	if s == "" || strings.EqualFold(s, "active") {
		ws := mm.activeWorkspace()
		if ws == nil {
			return nil, &daemon.ControlError{Code: daemon.CodeControlNotFound, Message: "no active workspace"}
		}
		return ws, nil
	}
	if id, err := strconv.Atoi(s); err == nil && id > 0 {
		if ws := mm.findWorkspace(id); ws != nil {
			return ws, nil
		}
	}
	lower := strings.ToLower(s)
	for _, ws := range mm.Workspaces {
		if ws == nil {
			continue
		}
		title := ws.displayTitle(a.root)
		branchShort := strings.TrimPrefix(strings.TrimSpace(ws.Branch), "ade/")
		if strings.EqualFold(ws.Title, s) || strings.EqualFold(title, s) ||
			strings.EqualFold(ws.Branch, s) || (branchShort != "" && strings.EqualFold(branchShort, s)) {
			return ws, nil
		}
	}
	for _, ws := range mm.Workspaces {
		if ws == nil {
			continue
		}
		if strings.Contains(strings.ToLower(ws.displayTitle(a.root)), lower) ||
			strings.Contains(strings.ToLower(ws.Branch), lower) {
			return ws, nil
		}
	}
	return nil, &daemon.ControlError{
		Code:    daemon.CodeControlNotFound,
		Message: fmt.Sprintf("workspace %q not found", spec),
	}
}

// resolveMuxTargetLocked resolves tmux-style + semantic pane targets on the UI loop.
// Supported forms:
//   - "" or "active": active pane in active workspace
//   - "%N" or "N": global pane ID
//   - "ws:pane": workspace selector (ID/title/branch/active) + pane selector (%N/N/kind/title)
//   - "term"|"terminal"|"agent"|"code"|"review"|"overview": first matching kind in active workspace (or any workspace)
//   - workspace title/branch: active pane of that workspace
func (a *App) resolveMuxTargetLocked(target string) (*muxWorkspace, *muxPane, error) {
	mm := a.ensureMux()
	t := strings.TrimSpace(target)
	if t == "" || strings.EqualFold(t, "active") {
		ws := mm.activeWorkspace()
		if ws == nil {
			return nil, nil, &daemon.ControlError{Code: daemon.CodeControlNotFound, Message: "no active workspace"}
		}
		p := ws.activePane()
		if p == nil {
			return nil, nil, &daemon.ControlError{Code: daemon.CodeControlNotFound, Message: "no active pane"}
		}
		return ws, p, nil
	}

	// Global pane ID: "%3" or "3".
	if strings.HasPrefix(t, "%") {
		if id, err := strconv.Atoi(t[1:]); err == nil && id > 0 {
			if ws, p := mm.findPaneLocation(id); p != nil {
				return ws, p, nil
			}
			return nil, nil, &daemon.ControlError{
				Code:    daemon.CodeControlNotFound,
				Message: fmt.Sprintf("pane %%%d not found", id),
			}
		}
	}
	if id, err := strconv.Atoi(t); err == nil && id > 0 {
		if ws, p := mm.findPaneLocation(id); p != nil {
			return ws, p, nil
		}
	}

	// Compound "ws:pane" form.
	if idx := strings.IndexByte(t, ':'); idx >= 0 {
		wsSpec := strings.TrimSpace(t[:idx])
		paneSpec := strings.TrimSpace(t[idx+1:])
		ws, err := a.resolveMuxWorkspaceLocked(wsSpec)
		if err != nil {
			return nil, nil, err
		}
		if paneSpec == "" || strings.EqualFold(paneSpec, "active") {
			p := ws.activePane()
			if p == nil {
				return nil, nil, &daemon.ControlError{Code: daemon.CodeControlNotFound, Message: fmt.Sprintf("workspace %q has no active pane", ws.displayTitle(a.root))}
			}
			return ws, p, nil
		}
		p, err := a.findPaneInWorkspaceLocked(ws, paneSpec)
		if err != nil {
			return nil, nil, err
		}
		return ws, p, nil
	}

	// Semantic kind shortcut ("term", "agent", "code", "review", "overview"):
	// prefer active pane if it matches, else active workspace, else any workspace.
	if kind, ok := parseMuxPaneKind(t); ok {
		if ws := mm.activeWorkspace(); ws != nil {
			if ap := ws.activePane(); ap != nil && ap.Kind == kind {
				return ws, ap, nil
			}
			if p := ws.findPaneByKind(kind); p != nil {
				return ws, p, nil
			}
		}
		for _, ws := range mm.Workspaces {
			if ws == nil {
				continue
			}
			if p := ws.findPaneByKind(kind); p != nil {
				return ws, p, nil
			}
		}
		return nil, nil, &daemon.ControlError{
			Code:    daemon.CodeControlNotFound,
			Message: fmt.Sprintf("no %s pane open (use 'dodo mux split --kind %s' to open one)", muxPaneKindSlug(kind), muxPaneKindSlug(kind)),
		}
	}

	// Try pane title match in active workspace.
	if ws := mm.activeWorkspace(); ws != nil {
		if p, err := a.findPaneInWorkspaceLocked(ws, t); err == nil && p != nil {
			return ws, p, nil
		}
	}

	// Fallback: treat as workspace selector and return its active pane.
	if ws, err := a.resolveMuxWorkspaceLocked(t); err == nil && ws != nil {
		if p := ws.activePane(); p != nil {
			return ws, p, nil
		}
	}

	return nil, nil, &daemon.ControlError{
		Code:    daemon.CodeControlNotFound,
		Message: fmt.Sprintf("pane target %q not found", target),
	}
}

func (a *App) findPaneInWorkspaceLocked(ws *muxWorkspace, spec string) (*muxPane, error) {
	if ws == nil {
		return nil, &daemon.ControlError{Code: daemon.CodeControlNotFound, Message: "workspace not found"}
	}
	s := strings.TrimSpace(spec)
	if strings.HasPrefix(s, "%") {
		if id, err := strconv.Atoi(s[1:]); err == nil && id > 0 {
			if p := ws.findPane(id); p != nil {
				return p, nil
			}
		}
	}
	if id, err := strconv.Atoi(s); err == nil && id > 0 {
		if p := ws.findPane(id); p != nil {
			return p, nil
		}
		// 1-based positional leaf index within workspace if no exact pane ID match.
		leaves := ws.leaves()
		if id >= 1 && id <= len(leaves) {
			return leaves[id-1], nil
		}
	}
	if kind, ok := parseMuxPaneKind(s); ok {
		if ap := ws.activePane(); ap != nil && ap.Kind == kind {
			return ap, nil
		}
		if p := ws.findPaneByKind(kind); p != nil {
			return p, nil
		}
	}
	lower := strings.ToLower(s)
	for _, p := range ws.leaves() {
		if p == nil {
			continue
		}
		if strings.EqualFold(muxPaneEffectiveTitle(a, p), s) {
			return p, nil
		}
	}
	for _, p := range ws.leaves() {
		if p == nil {
			continue
		}
		if strings.Contains(strings.ToLower(muxPaneEffectiveTitle(a, p)), lower) {
			return p, nil
		}
	}
	return nil, &daemon.ControlError{
		Code:    daemon.CodeControlNotFound,
		Message: fmt.Sprintf("pane %q not found in workspace %q", spec, ws.displayTitle(a.root)),
	}
}

func (a *App) drainTerminalTabFullyLocked(tab *terminalTab) {
	if tab == nil || tab.closed || tab.session == nil {
		return
	}
	// Cap total iterations so a runaway flood cannot stall the UI loop indefinitely.
	for range 16 {
		data, more := tab.session.DrainOutput(maxTerminalDrainBytesPerTick)
		if len(data) > 0 {
			a.feedTerminalTab(tab, data)
		}
		if !more {
			tab.pendingMore = false
			break
		}
	}
}

func (a *App) muxPaneInfoLocked(ws *muxWorkspace, p *muxPane) (daemon.MuxPaneInfo, *terminal.MetadataSnapshot) {
	if p == nil {
		return daemon.MuxPaneInfo{}, nil
	}
	mm := a.ensureMux()
	wsID := 0
	wsTitle := ""
	focused := false
	zoomed := false
	worktree := false
	branch := ""
	cwd := a.root
	if ws != nil {
		wsID = ws.ID
		wsTitle = ws.displayTitle(a.root)
		focused = mm.ActiveWSID == ws.ID && ws.ActivePaneID == p.ID
		zoomed = ws.ZoomedPaneID == p.ID
		worktree = ws.Isolation == adeLaneWorktree
		branch = ws.Branch
		cwd = ws.effectiveRoot(a.root)
	}
	w, h := p.InnerRect.W, p.InnerRect.H
	if w <= 0 || h <= 0 {
		w, h = p.OuterRect.W, p.OuterRect.H
	}
	info := daemon.MuxPaneInfo{
		PaneID:         p.ID,
		WorkspaceID:    wsID,
		WorkspaceTitle: wsTitle,
		Kind:           muxPaneKindSlug(p.Kind),
		Title:          muxPaneEffectiveTitle(a, p),
		Focused:        focused,
		Zoomed:         zoomed,
		Collapsed:      p.Collapsed,
		Width:          w,
		Height:         h,
		CWD:            cwd,
		Branch:         branch,
		Worktree:       worktree,
	}
	var snap *terminal.MetadataSnapshot
	switch p.Kind {
	case muxPaneTerminal:
		if p.TermPane != nil && p.TermPane.ActiveTerm != nil {
			tab := p.TermPane.ActiveTerm
			if tab.cwd != "" {
				info.CWD = tab.cwd
			}
			info.Exited = tab.exited
			info.ExitCode = tab.exitCode
			info.Foreground = tab.foreground
			if tab.agent != "" {
				info.DetectedAgent = &daemon.MuxAgentBadge{ID: tab.agent, Name: tab.agentName}
			}
			if tab.session != nil {
				if tab.session.CWD != "" {
					info.CWD = tab.session.CWD
				}
				if tab.session.VT != nil {
					info.Width = tab.session.VT.Width()
					info.Height = tab.session.VT.Height()
				}
				info.AltScreen = tab.session.AltScreen
				if !tab.exited {
					idle := tab.session.IsShellIdle()
					info.Idle = &idle
					md := tab.session.SnapshotMetadata(a.effectiveShell())
					snap = &md
				}
			}
		}
	case muxPaneAgent:
		if p.Lane != nil && p.Lane.ACP != nil {
			st := p.Lane.ACP
			info.AgentID = st.agentID
			info.AgentState = string(st.state)
			info.AgentTurnActive = st.turnActive
			info.PendingPermissions = acpLanePendingPermCount(st)
			idle := !st.turnActive && !st.state.Busy() && info.PendingPermissions == 0
			info.Idle = &idle
		}
	}
	return info, snap
}

func (a *App) muxWorkspaceInfoLocked(ws *muxWorkspace) daemon.MuxWorkspaceInfo {
	if ws == nil {
		return daemon.MuxWorkspaceInfo{}
	}
	mm := a.ensureMux()
	info := daemon.MuxWorkspaceInfo{
		ID:           ws.ID,
		Title:        ws.displayTitle(a.root),
		Active:       mm.ActiveWSID == ws.ID,
		Worktree:     ws.Isolation == adeLaneWorktree,
		WorkRoot:     ws.WorkRoot,
		Branch:       ws.Branch,
		ActivePaneID: ws.ActivePaneID,
		ZoomedPaneID: ws.ZoomedPaneID,
	}
	for _, p := range ws.leaves() {
		pi, _ := a.muxPaneInfoLocked(ws, p)
		info.Panes = append(info.Panes, pi)
	}
	return info
}

func (a *App) handleMuxList(ctx context.Context, req daemon.MuxListRequest) (*daemon.MuxListResponse, error) {
	type inspectJob struct {
		wsIdx   int
		paneIdx int
		snap    terminal.MetadataSnapshot
	}
	var (
		resp daemon.MuxListResponse
		jobs []inspectJob
	)
	var filterKind muxPaneKind
	hasKindFilter := false
	if strings.TrimSpace(req.Kind) != "" {
		k, ok := parseMuxPaneKind(req.Kind)
		if !ok {
			return nil, &daemon.ControlError{
				Code:    daemon.CodeControlInvalid,
				Message: fmt.Sprintf("unknown pane kind %q", req.Kind),
			}
		}
		filterKind = k
		hasKindFilter = true
	}

	err := a.callOnUILoop(ctx, func() error {
		mm := a.ensureMux()
		if a.daemon != nil {
			resp.DaemonID = a.daemon.SelfID
		}
		resp.Root = a.root
		resp.ActiveWSID = mm.ActiveWSID
		if ws := mm.activeWorkspace(); ws != nil {
			resp.ActivePaneID = ws.ActivePaneID
		}
		var workspaces []*muxWorkspace
		if strings.TrimSpace(req.Workspace) != "" {
			ws, err := a.resolveMuxWorkspaceLocked(req.Workspace)
			if err != nil {
				return err
			}
			workspaces = []*muxWorkspace{ws}
		} else {
			workspaces = mm.Workspaces
		}
		for _, ws := range workspaces {
			if ws == nil {
				continue
			}
			wInfo := daemon.MuxWorkspaceInfo{
				ID:           ws.ID,
				Title:        ws.displayTitle(a.root),
				Active:       mm.ActiveWSID == ws.ID,
				Worktree:     ws.Isolation == adeLaneWorktree,
				WorkRoot:     ws.WorkRoot,
				Branch:       ws.Branch,
				ActivePaneID: ws.ActivePaneID,
				ZoomedPaneID: ws.ZoomedPaneID,
			}
			for _, p := range ws.leaves() {
				if p == nil {
					continue
				}
				if hasKindFilter && p.Kind != filterKind {
					continue
				}
				pi, snap := a.muxPaneInfoLocked(ws, p)
				if snap != nil {
					jobs = append(jobs, inspectJob{
						wsIdx:   len(resp.Workspaces),
						paneIdx: len(wInfo.Panes),
						snap:    *snap,
					})
				}
				wInfo.Panes = append(wInfo.Panes, pi)
				resp.TotalPanes++
				switch p.Kind {
				case muxPaneTerminal:
					resp.TotalTerminals++
				case muxPaneAgent:
					resp.TotalAgents++
				}
			}
			resp.Workspaces = append(resp.Workspaces, wInfo)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	// Run process-table inspection off the UI loop so rendering never blocks.
	for _, j := range jobs {
		insp := terminal.InspectSnapshot(j.snap)
		p := &resp.Workspaces[j.wsIdx].Panes[j.paneIdx]
		if insp.Foreground != "" {
			p.Foreground = insp.Foreground
		}
		if insp.Agent != "" {
			p.DetectedAgent = &daemon.MuxAgentBadge{ID: insp.Agent, Name: insp.AgentName}
		} else {
			p.DetectedAgent = nil
		}
	}
	return &resp, nil
}

func formatACPTranscriptText(st *acpState, lastLines int) (string, []string) {
	if st == nil {
		return "", nil
	}
	var sb strings.Builder
	for _, b := range st.blocks {
		if b == nil {
			continue
		}
		body := strings.TrimSpace(b.Text.String())
		switch b.Kind {
		case acpBlockUser:
			if body != "" {
				sb.WriteString("[user]\n")
				sb.WriteString(body)
				sb.WriteString("\n\n")
			}
		case acpBlockAssistant:
			if body != "" {
				sb.WriteString("[assistant]\n")
				sb.WriteString(body)
				sb.WriteString("\n\n")
			}
		case acpBlockToolCall:
			header := b.ToolName
			if header == "" {
				header = b.Title
			}
			if header == "" {
				header = "tool"
			}
			sb.WriteString(fmt.Sprintf("[tool:%s (%s)]", header, b.Status))
			if b.ArgSummary != "" {
				sb.WriteString(" " + b.ArgSummary)
			}
			sb.WriteByte('\n')
			if body != "" {
				sb.WriteString(body)
				sb.WriteByte('\n')
			}
			sb.WriteByte('\n')
		case acpBlockPlan:
			if len(b.Plan) > 0 {
				sb.WriteString("[plan]\n")
				for _, e := range b.Plan {
					sb.WriteString(fmt.Sprintf("- [%s] %s\n", e.Status, e.Content))
				}
				sb.WriteByte('\n')
			}
		case acpBlockSystem:
			if body != "" {
				sb.WriteString("[system] ")
				sb.WriteString(body)
				sb.WriteString("\n\n")
			}
		}
	}
	if st.lastError != "" {
		sb.WriteString("[error] " + st.lastError + "\n")
	}
	raw := strings.TrimRight(sb.String(), "\n")
	var lines []string
	if raw != "" {
		lines = strings.Split(raw, "\n")
	}
	if lastLines > 0 && len(lines) > lastLines {
		lines = lines[len(lines)-lastLines:]
	}
	return strings.Join(lines, "\n"), lines
}

func (a *App) handleMuxCapture(ctx context.Context, req daemon.MuxCaptureRequest) (*daemon.MuxCaptureResponse, error) {
	var (
		resp daemon.MuxCaptureResponse
		snap *terminal.MetadataSnapshot
	)
	err := a.callOnUILoop(ctx, func() error {
		ws, p, err := a.resolveMuxTargetLocked(req.Target)
		if err != nil {
			return err
		}
		if a.daemon != nil {
			resp.DaemonID = a.daemon.SelfID
		}
		info, md := a.muxPaneInfoLocked(ws, p)
		resp.WorkspaceID = info.WorkspaceID
		resp.WorkspaceTitle = info.WorkspaceTitle
		resp.PaneID = info.PaneID
		resp.Kind = info.Kind
		resp.Focused = info.Focused
		resp.Width = info.Width
		resp.Height = info.Height
		resp.CWD = info.CWD
		resp.Title = info.Title
		resp.Foreground = info.Foreground
		resp.DetectedAgent = info.DetectedAgent
		resp.Idle = info.Idle
		resp.AltScreen = info.AltScreen
		resp.Exited = info.Exited
		resp.ExitCode = info.ExitCode
		resp.AgentID = info.AgentID
		resp.AgentState = info.AgentState
		resp.AgentTurnActive = info.AgentTurnActive
		resp.PendingPermissions = info.PendingPermissions
		snap = md

		switch p.Kind {
		case muxPaneTerminal:
			if p.TermPane == nil || p.TermPane.ActiveTerm == nil || p.TermPane.ActiveTerm.session == nil {
				resp.Hash = terminal.HashScreenText("")
				resp.Changed = req.SinceHash == "" || req.SinceHash != resp.Hash
				return nil
			}
			tab := p.TermPane.ActiveTerm
			a.drainTerminalTabFullyLocked(tab)
			capRes := tab.session.CaptureScreen(terminal.CaptureOptions{
				ScrollbackLines: req.ScrollbackLines,
				LastLines:       req.LastLines,
				ANSI:            req.ANSI,
				Raw:             req.Raw,
			})
			resp.Width = capRes.Width
			resp.Height = capRes.Height
			resp.Cursor = &daemon.MuxCursorInfo{
				X:       capRes.CursorX,
				Y:       capRes.CursorY,
				Visible: capRes.CursorVisible,
			}
			resp.AltScreen = capRes.AltScreen
			resp.BracketedPaste = capRes.BracketedPaste
			if capRes.CWD != "" {
				resp.CWD = capRes.CWD
			}
			if capRes.Title != "" {
				resp.Title = capRes.Title
			}
			resp.ScrollbackLen = capRes.ScrollbackLen
			resp.Hash = capRes.Hash
			if req.SinceHash != "" && req.SinceHash == capRes.Hash {
				resp.Changed = false
			} else {
				resp.Changed = true
				resp.Text = capRes.Text
				resp.Lines = capRes.Lines
			}
			if !tab.exited {
				idle := tab.session.IsShellIdle()
				resp.Idle = &idle
				md2 := tab.session.SnapshotMetadata(a.effectiveShell())
				snap = &md2
			}
		case muxPaneAgent:
			var st *acpState
			if p.Lane != nil {
				st = p.Lane.ACP
			}
			txt, lines := formatACPTranscriptText(st, req.LastLines)
			resp.Hash = terminal.HashScreenText(txt)
			if req.SinceHash != "" && req.SinceHash == resp.Hash {
				resp.Changed = false
			} else {
				resp.Changed = true
				resp.Text = txt
				resp.Lines = lines
			}
		case muxPaneCode:
			var lines []string
			if p.EditorPane != nil && p.EditorPane.ActiveDoc != nil && p.EditorPane.ActiveDoc.Buffer != nil {
				doc := p.EditorPane.ActiveDoc
				resp.Title = doc.Path
				n := doc.Buffer.LineCount()
				start := 0
				if req.LastLines > 0 && n > req.LastLines {
					start = n - req.LastLines
				}
				for i := start; i < n; i++ {
					lines = append(lines, doc.Buffer.Line(i))
				}
			}
			txt := strings.Join(lines, "\n")
			resp.Hash = terminal.HashScreenText(txt)
			if req.SinceHash != "" && req.SinceHash == resp.Hash {
				resp.Changed = false
			} else {
				resp.Changed = true
				resp.Text = txt
				resp.Lines = lines
			}
		default:
			txt := fmt.Sprintf("[%s pane %%%d: %s]", resp.Kind, resp.PaneID, resp.Title)
			resp.Hash = terminal.HashScreenText(txt)
			if req.SinceHash != "" && req.SinceHash == resp.Hash {
				resp.Changed = false
			} else {
				resp.Changed = true
				resp.Text = txt
				resp.Lines = []string{txt}
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	if snap != nil {
		insp := terminal.InspectSnapshot(*snap)
		if insp.Foreground != "" {
			resp.Foreground = insp.Foreground
		}
		if insp.Agent != "" {
			resp.DetectedAgent = &daemon.MuxAgentBadge{ID: insp.Agent, Name: insp.AgentName}
		} else {
			resp.DetectedAgent = nil
		}
	}
	return &resp, nil
}

func isEnterKeyAction(act terminal.KeyAction) bool {
	return act.IsKey && act.Key.Code == uv.KeyEnter && act.Key.Mod == 0
}

func (a *App) handleMuxSend(ctx context.Context, req daemon.MuxSendRequest) (*daemon.MuxSendResponse, error) {
	if len(req.Args) == 0 && !req.Enter {
		return nil, &daemon.ControlError{
			Code:    daemon.CodeControlInvalid,
			Message: "send requires at least one text/key argument or --enter",
		}
	}

	var (
		paneID   int
		wsID     int
		paneKind string
		sent     int
	)
	submitDelay := time.Duration(req.DelayMs) * time.Millisecond

	err := a.callOnUILoop(ctx, func() error {
		ws, p, err := a.resolveMuxTargetLocked(req.Target)
		if err != nil {
			return err
		}
		wsID = ws.ID
		paneID = p.ID
		paneKind = muxPaneKindSlug(p.Kind)

		switch p.Kind {
		case muxPaneTerminal:
			if p.TermPane == nil {
				p.TermPane = a.newPane(paneTerminal)
			}
			a.startMuxTerminalPane(ws, p)
			tab := p.TermPane.ActiveTerm
			if tab == nil || tab.session == nil {
				return &daemon.ControlError{
					Code:    daemon.CodeControlInvalid,
					Message: fmt.Sprintf("terminal pane %%%d failed to start session", p.ID),
				}
			}
			if tab.exited {
				return &daemon.ControlError{
					Code:    daemon.CodeControlInvalid,
					Message: fmt.Sprintf("terminal pane %%%d has already exited (code %d)", p.ID, tab.exitCode),
				}
			}
			if req.Paste {
				text := strings.Join(req.Args, " ")
				if err := tab.session.SendInput(text, terminal.InputOptions{
					Submit:                    req.Enter,
					SubmitDelay:               submitDelay,
					AllowUnbracketedMultiline: true,
				}); err != nil {
					return err
				}
				sent = 1
				if req.Enter {
					sent++
				}
			} else {
				actions := terminal.ParseSendArgs(req.Args, req.Literal)
				if req.Enter {
					actions = append(actions, terminal.KeyAction{
						IsKey: true,
						Key:   uv.Key{Code: uv.KeyEnter},
					})
				}
				for i := 0; i < len(actions); i++ {
					act := actions[i]
					if act.IsKey {
						tab.session.Key(act.Key)
						sent++
						continue
					}
					// Coalesce [Text, Enter] into SendInput(..., Submit: true) so DEC ?2004
					// bracketed paste + SubmitDelay protects TUI input boxes automatically.
					submit := false
					if i+1 < len(actions) && isEnterKeyAction(actions[i+1]) {
						submit = true
						i++
						sent++
					}
					if err := tab.session.SendInput(act.Text, terminal.InputOptions{
						Submit:                    submit,
						SubmitDelay:               submitDelay,
						AllowUnbracketedMultiline: true,
					}); err != nil {
						return err
					}
					sent++
				}
			}
			a.invalidate()
			return nil

		case muxPaneAgent:
			if p.Lane == nil || p.Lane.ACP == nil {
				return &daemon.ControlError{
					Code:    daemon.CodeControlInvalid,
					Message: fmt.Sprintf("agent pane %%%d has no active ACP state", p.ID),
				}
			}
			prompt := strings.TrimSpace(strings.Join(req.Args, " "))
			if prompt == "" {
				return &daemon.ControlError{
					Code:    daemon.CodeControlInvalid,
					Message: "sending to an agent pane requires prompt text",
				}
			}
			a.withACPSession(p.Lane.ACP, func() {
				p.Lane.ACP.input = prompt
				p.Lane.ACP.inputCursor = len(prompt)
				if req.Enter || !req.Literal {
					a.sendACPPrompt()
				}
			})
			sent = 1
			a.invalidate()
			return nil

		default:
			return &daemon.ControlError{
				Code:    daemon.CodeControlUnsupported,
				Message: fmt.Sprintf("pane %%%d (%s) does not accept send input", p.ID, paneKind),
			}
		}
	})
	if err != nil {
		return nil, err
	}

	resp := &daemon.MuxSendResponse{
		PaneID:      paneID,
		WorkspaceID: wsID,
		Kind:        paneKind,
		SentActions: sent,
	}

	targetByID := fmt.Sprintf("%%%d", paneID)
	hasWait := req.WaitMatch != "" || req.WaitIdle || req.StableMs > 0 || req.WaitExit
	if hasWait {
		wResp, wErr := a.handleMuxWait(ctx, daemon.MuxWaitRequest{
			Target:          targetByID,
			Match:           req.WaitMatch,
			Idle:            req.WaitIdle,
			StableMs:        req.StableMs,
			Exit:            req.WaitExit,
			TimeoutMs:       req.TimeoutMs,
			Capture:         req.Capture,
			ScrollbackLines: req.ScrollbackLines,
			LastLines:       req.LastLines,
		})
		if wErr != nil {
			return nil, wErr
		}
		resp.Wait = wResp
		if req.Capture && wResp != nil {
			resp.Capture = wResp.Capture
		}
		return resp, nil
	}

	if req.Capture {
		// Give PTY a brief moment to echo/render immediately after send.
		select {
		case <-time.After(60 * time.Millisecond):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		capRes, capErr := a.handleMuxCapture(ctx, daemon.MuxCaptureRequest{
			Target:          targetByID,
			ScrollbackLines: req.ScrollbackLines,
			LastLines:       req.LastLines,
		})
		if capErr == nil {
			resp.Capture = capRes
		}
	}
	return resp, nil
}

func (a *App) handleMuxWait(ctx context.Context, req daemon.MuxWaitRequest) (*daemon.MuxWaitResponse, error) {
	if req.Match == "" && !req.Idle && req.StableMs <= 0 && !req.Exit {
		return nil, &daemon.ControlError{
			Code:    daemon.CodeControlInvalid,
			Message: "wait requires at least one condition: --match, --idle, --stable, or --exit",
		}
	}
	var matchRe *regexp.Regexp
	if req.Match != "" {
		re, err := regexp.Compile(req.Match)
		if err != nil {
			return nil, &daemon.ControlError{
				Code:    daemon.CodeControlInvalid,
				Message: fmt.Sprintf("invalid --match regex %q: %v", req.Match, err),
			}
		}
		matchRe = re
	}

	timeout := defaultMuxWaitTimeout
	if req.TimeoutMs > 0 {
		timeout = time.Duration(req.TimeoutMs) * time.Millisecond
	}
	interval := defaultMuxWaitInterval
	if req.IntervalMs > 0 {
		interval = time.Duration(req.IntervalMs) * time.Millisecond
		if interval < minMuxWaitInterval {
			interval = minMuxWaitInterval
		}
		if interval > maxMuxWaitInterval {
			interval = maxMuxWaitInterval
		}
	}
	stableDur := time.Duration(req.StableMs) * time.Millisecond

	start := time.Now()
	deadline := start.Add(timeout)

	var (
		lastHash     string
		lastChangeAt = start
		lastCap      *daemon.MuxCaptureResponse
		resolvedID   string
	)
	targetSpec := req.Target

	for {
		if resolvedID != "" {
			targetSpec = resolvedID
		}
		capRes, err := a.handleMuxCapture(ctx, daemon.MuxCaptureRequest{
			Target:          targetSpec,
			ScrollbackLines: req.ScrollbackLines,
			LastLines:       req.LastLines,
		})
		if err != nil {
			return nil, err
		}
		if resolvedID == "" && capRes.PaneID > 0 {
			resolvedID = fmt.Sprintf("%%%d", capRes.PaneID)
		}
		lastCap = capRes

		now := time.Now()
		if capRes.Hash != lastHash {
			lastHash = capRes.Hash
			lastChangeAt = now
		}

		allOK := true
		var reasons []string
		matchedLine := ""

		if matchRe != nil {
			found := false
			for _, line := range capRes.Lines {
				if matchRe.MatchString(line) {
					found = true
					matchedLine = line
				}
			}
			if !found && matchRe.MatchString(capRes.Text) {
				found = true
				matchedLine = matchRe.FindString(capRes.Text)
			}
			if found {
				reasons = append(reasons, "match")
			} else {
				allOK = false
			}
		}

		if req.Idle {
			if capRes.Idle != nil && *capRes.Idle {
				reasons = append(reasons, "idle")
			} else {
				allOK = false
			}
		}

		if stableDur > 0 {
			if now.Sub(lastChangeAt) >= stableDur {
				reasons = append(reasons, "stable")
			} else {
				allOK = false
			}
		}

		if req.Exit {
			if capRes.Exited {
				reasons = append(reasons, "exit")
			} else {
				allOK = false
			}
		}

		if allOK {
			res := &daemon.MuxWaitResponse{
				PaneID:      capRes.PaneID,
				WorkspaceID: capRes.WorkspaceID,
				Matched:     true,
				Reason:      strings.Join(reasons, "+"),
				MatchedLine: matchedLine,
				ElapsedMs:   time.Since(start).Milliseconds(),
			}
			if req.Capture {
				res.Capture = capRes
			}
			return res, nil
		}

		remaining := time.Until(deadline)
		if remaining <= 0 {
			timeoutResp := daemon.MuxWaitResponse{
				PaneID:      capRes.PaneID,
				WorkspaceID: capRes.WorkspaceID,
				Matched:     false,
				Reason:      "timeout",
				ElapsedMs:   time.Since(start).Milliseconds(),
			}
			if req.Capture {
				timeoutResp.Capture = lastCap
			}
			raw, _ := json.Marshal(timeoutResp)
			return nil, &daemon.ControlError{
				Code:    daemon.CodeControlTimeout,
				Message: fmt.Sprintf("wait timed out after %s on pane %%%d", timeout.Round(time.Millisecond), capRes.PaneID),
				Payload: raw,
			}
		}

		sleep := interval
		if sleep > remaining {
			sleep = remaining
		}
		select {
		case <-time.After(sleep):
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-a.ctx.Done():
			return nil, &daemon.ControlError{
				Code:    daemon.CodeShutdownInProgress,
				Message: "Dodo daemon is shutting down",
			}
		}
	}
}

func randomHexToken(nBytes int) string {
	b := make([]byte, nBytes)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%x", time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}

func wrapShellExecCommand(shell, cmd, token string) string {
	base := strings.ToLower(filepath.Base(shell))
	if strings.Contains(base, "fish") {
		return fmt.Sprintf("printf '\\n__DODO_B_%%s__\\n' '%s'; %s; set __dodo_rc $status; printf '\\n__DODO_E_%%s__:%%d\\n' '%s' $__dodo_rc", token, cmd, token)
	}
	return fmt.Sprintf("printf '\\n__DODO_B_%%s__\\n' '%s'; %s; __dodo_rc=$?; printf '\\n__DODO_E_%%s__:%%d\\n' '%s' \"$__dodo_rc\"", token, cmd, token)
}

func extractSentinelOutput(lines []string, token string) (output string, exitCode int, ok bool) {
	beginMarker := "__DODO_B_" + token + "__"
	endPrefix := "__DODO_E_" + token + "__:"
	endIdx := -1
	for i := len(lines) - 1; i >= 0; i-- {
		trimmed := strings.TrimSpace(lines[i])
		if strings.HasPrefix(trimmed, endPrefix) {
			rcStr := strings.TrimSpace(strings.TrimPrefix(trimmed, endPrefix))
			rc, err := strconv.Atoi(rcStr)
			if err == nil {
				endIdx = i
				exitCode = rc
				break
			}
		}
	}
	if endIdx < 0 {
		return "", 0, false
	}
	beginIdx := -1
	for i := endIdx - 1; i >= 0; i-- {
		if strings.TrimSpace(lines[i]) == beginMarker {
			beginIdx = i
			break
		}
	}
	if beginIdx < 0 {
		return "", exitCode, true
	}
	body := lines[beginIdx+1 : endIdx]
	// Strip leading/trailing empty sentinel spacer lines.
	for len(body) > 0 && strings.TrimSpace(body[0]) == "" {
		body = body[1:]
	}
	for len(body) > 0 && strings.TrimSpace(body[len(body)-1]) == "" {
		body = body[:len(body)-1]
	}
	return strings.Join(body, "\n"), exitCode, true
}

func (a *App) handleMuxExec(ctx context.Context, req daemon.MuxExecRequest) (*daemon.MuxExecResponse, error) {
	cmd := strings.TrimSpace(req.Command)
	if cmd == "" {
		return nil, &daemon.ControlError{
			Code:    daemon.CodeControlInvalid,
			Message: "exec requires a command",
		}
	}
	timeout := defaultMuxExecTimeout
	if req.TimeoutMs > 0 {
		timeout = time.Duration(req.TimeoutMs) * time.Millisecond
	}

	token := randomHexToken(6)
	start := time.Now()
	var (
		paneID  int
		wsID    int
		shell   string
		wrapped string
	)

	err := a.callOnUILoop(ctx, func() error {
		ws, p, err := a.resolveMuxTargetLocked(req.Target)
		if err != nil || p == nil || p.Kind != muxPaneTerminal {
			// If no target was explicitly specified (or Create is true), find or create a Terminal pane.
			if strings.TrimSpace(req.Target) == "" || req.Create {
				mm := a.ensureMux()
				if ws == nil {
					ws = mm.activeWorkspace()
				}
				if ws != nil {
					if tp := ws.findPaneByKind(muxPaneTerminal); tp != nil {
						p = tp
					} else {
						np, sErr := a.splitActiveMuxPane(splitVertical, muxPaneTerminal)
						if sErr != nil {
							return sErr
						}
						p = np
					}
				}
			} else if err != nil {
				return err
			} else {
				return &daemon.ControlError{
					Code:    daemon.CodeControlInvalid,
					Message: fmt.Sprintf("pane %%%d (%s) is not a terminal pane; pass -t term or --create", p.ID, muxPaneKindSlug(p.Kind)),
				}
			}
		}
		if p == nil || ws == nil {
			return &daemon.ControlError{Code: daemon.CodeControlNotFound, Message: "no terminal pane available for exec"}
		}
		if p.TermPane == nil {
			p.TermPane = a.newPane(paneTerminal)
		}
		a.startMuxTerminalPane(ws, p)
		tab := p.TermPane.ActiveTerm
		if tab == nil || tab.session == nil {
			return &daemon.ControlError{
				Code:    daemon.CodeControlInvalid,
				Message: fmt.Sprintf("terminal pane %%%d failed to start", p.ID),
			}
		}
		if tab.exited {
			return &daemon.ControlError{
				Code:    daemon.CodeControlInvalid,
				Message: fmt.Sprintf("terminal pane %%%d has exited", p.ID),
			}
		}
		paneID = p.ID
		wsID = ws.ID
		shell = a.effectiveShell()
		wrapped = wrapShellExecCommand(shell, cmd, token)
		return tab.session.SendInput(wrapped, terminal.InputOptions{
			Submit:                    true,
			AllowUnbracketedMultiline: true,
		})
	})
	if err != nil {
		return nil, err
	}

	endPattern := fmt.Sprintf(`(?m)^\s*__DODO_E_%s__:-?\d+\s*$`, regexp.QuoteMeta(token))
	wResp, wErr := a.handleMuxWait(ctx, daemon.MuxWaitRequest{
		Target:          fmt.Sprintf("%%%d", paneID),
		Match:           endPattern,
		TimeoutMs:       int(timeout / time.Millisecond),
		Capture:         true,
		ScrollbackLines: muxExecScrollbackLines,
	})
	if wErr != nil {
		return nil, wErr
	}
	var lines []string
	if wResp != nil && wResp.Capture != nil {
		lines = wResp.Capture.Lines
	}
	out, rc, ok := extractSentinelOutput(lines, token)
	if !ok {
		return nil, &daemon.ControlError{
			Code:    daemon.CodeControlInvalid,
			Message: "failed to parse command exit sentinel from terminal output",
		}
	}
	return &daemon.MuxExecResponse{
		PaneID:      paneID,
		WorkspaceID: wsID,
		ExitCode:    rc,
		Output:      out,
		ElapsedMs:   time.Since(start).Milliseconds(),
	}, nil
}

func (a *App) handleMuxSplit(ctx context.Context, req daemon.MuxSplitRequest) (*daemon.MuxSplitResponse, error) {
	axis := splitHorizontal
	switch strings.ToLower(strings.TrimSpace(req.Axis)) {
	case "", "h", "horizontal", "right", "col":
		axis = splitHorizontal
	case "v", "vertical", "down", "row":
		axis = splitVertical
	default:
		return nil, &daemon.ControlError{
			Code:    daemon.CodeControlInvalid,
			Message: fmt.Sprintf("invalid split axis %q (use horizontal or vertical)", req.Axis),
		}
	}

	kind := muxPaneTerminal
	if strings.TrimSpace(req.Kind) != "" {
		k, ok := parseMuxPaneKind(req.Kind)
		if !ok {
			return nil, &daemon.ControlError{
				Code:    daemon.CodeControlInvalid,
				Message: fmt.Sprintf("invalid pane kind %q", req.Kind),
			}
		}
		kind = k
	}

	var resp daemon.MuxSplitResponse
	err := a.callOnUILoop(ctx, func() error {
		mm := a.ensureMux()
		prevWSID := mm.ActiveWSID
		var prevPaneID int
		if curWS := mm.activeWorkspace(); curWS != nil {
			prevPaneID = curWS.ActivePaneID
		}

		ws, targetPane, err := a.resolveMuxTargetLocked(req.Target)
		if err != nil {
			return err
		}
		// Temporarily focus target pane so splitActiveMuxPane splits it directly.
		mm.ActiveWSID = ws.ID
		ws.ActivePaneID = targetPane.ID

		np, err := a.splitActiveMuxPane(axis, kind)
		if err != nil {
			return err
		}
		if strings.TrimSpace(req.Title) != "" {
			np.Title = strings.TrimSpace(req.Title)
		}
		if kind == muxPaneTerminal {
			if np.TermPane == nil {
				np.TermPane = a.newPane(paneTerminal)
			}
			dir := strings.TrimSpace(req.Dir)
			if dir != "" {
				origFocus := a.focus
				a.newTerminalInPane(np.TermPane, dir)
				a.focus = origFocus
			} else {
				a.startMuxTerminalPane(ws, np)
			}
			if strings.TrimSpace(req.Title) != "" && np.TermPane.ActiveTerm != nil {
				np.TermPane.ActiveTerm.customName = strings.TrimSpace(req.Title)
			}
			if strings.TrimSpace(req.Cmd) != "" && np.TermPane.ActiveTerm != nil && np.TermPane.ActiveTerm.session != nil {
				_ = np.TermPane.ActiveTerm.session.SendInput(req.Cmd, terminal.InputOptions{
					Submit:                    true,
					AllowUnbracketedMultiline: true,
				})
			}
		}

		if req.Focus != nil && !*req.Focus {
			if prevWS := mm.findWorkspace(prevWSID); prevWS != nil {
				if prevP := prevWS.findPane(prevPaneID); prevP != nil {
					a.focusMuxPane(prevP)
				}
			}
		}

		pi, _ := a.muxPaneInfoLocked(ws, np)
		resp.Pane = pi
		a.invalidate()
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &resp, nil
}

func (a *App) handleMuxNewWorkspace(ctx context.Context, req daemon.MuxNewWorkspaceRequest) (*daemon.MuxNewWorkspaceResponse, error) {
	if strings.TrimSpace(req.Worktree) != "" {
		type wtRes struct {
			lane *adeLane
			err  error
		}
		ch := make(chan wtRes, 1)
		err := a.callOnUILoop(ctx, func() error {
			a.adeCreateWorktreeLane(req.Worktree, func(lane *adeLane, err error) {
				ch <- wtRes{lane: lane, err: err}
			})
			return nil
		})
		if err != nil {
			return nil, err
		}
		var got wtRes
		select {
		case got = <-ch:
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-a.ctx.Done():
			return nil, &daemon.ControlError{Code: daemon.CodeShutdownInProgress, Message: "Dodo daemon is shutting down"}
		}
		if got.err != nil {
			return nil, got.err
		}
		var resp daemon.MuxNewWorkspaceResponse
		err = a.callOnUILoop(ctx, func() error {
			mm := a.ensureMux()
			ws, _ := mm.findLaneLocation(got.lane.ID)
			if ws == nil {
				ws = mm.activeWorkspace()
			}
			if ws == nil {
				return &daemon.ControlError{Code: daemon.CodeControlNotFound, Message: "created worktree workspace not found"}
			}
			if strings.TrimSpace(req.Title) != "" {
				ws.Title = strings.TrimSpace(req.Title)
			}
			if strings.EqualFold(strings.TrimSpace(req.Kind), "terminal") || strings.EqualFold(strings.TrimSpace(req.Kind), "term") {
				if np, sErr := a.splitActiveMuxPane(splitHorizontal, muxPaneTerminal); sErr == nil && np != nil {
					a.startMuxTerminalPane(ws, np)
				}
			}
			resp.Workspace = a.muxWorkspaceInfoLocked(ws)
			a.invalidate()
			return nil
		})
		if err != nil {
			return nil, err
		}
		return &resp, nil
	}

	var resp daemon.MuxNewWorkspaceResponse
	err := a.callOnUILoop(ctx, func() error {
		ws, _, err := a.createMuxWorkspace(req.Title, req.AgentID, adeLaneShared, "", "", "")
		if err != nil {
			return err
		}
		if strings.EqualFold(strings.TrimSpace(req.Kind), "terminal") || strings.EqualFold(strings.TrimSpace(req.Kind), "term") {
			if np, sErr := a.splitActiveMuxPane(splitHorizontal, muxPaneTerminal); sErr == nil && np != nil {
				a.startMuxTerminalPane(ws, np)
			}
		}
		resp.Workspace = a.muxWorkspaceInfoLocked(ws)
		a.invalidate()
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &resp, nil
}

func (a *App) handleMuxFocus(ctx context.Context, req daemon.MuxTargetRequest) (*daemon.MuxOKResponse, error) {
	var resp daemon.MuxOKResponse
	err := a.callOnUILoop(ctx, func() error {
		ws, p, err := a.resolveMuxTargetLocked(req.Target)
		if err != nil {
			return err
		}
		a.focusMuxPane(p)
		resp = daemon.MuxOKResponse{
			OK:          true,
			WorkspaceID: ws.ID,
			PaneID:      p.ID,
			Message:     fmt.Sprintf("focused pane %%%d in workspace %s", p.ID, ws.displayTitle(a.root)),
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &resp, nil
}

func (a *App) handleMuxZoom(ctx context.Context, req daemon.MuxZoomRequest) (*daemon.MuxZoomResponse, error) {
	var resp daemon.MuxZoomResponse
	err := a.callOnUILoop(ctx, func() error {
		ws, p, err := a.resolveMuxTargetLocked(req.Target)
		if err != nil {
			return err
		}
		switch strings.ToLower(strings.TrimSpace(req.Mode)) {
		case "", "toggle":
			if ws.ZoomedPaneID == p.ID {
				ws.ZoomedPaneID = 0
			} else {
				ws.ZoomedPaneID = p.ID
				a.focusMuxPane(p)
			}
		case "on", "true", "1":
			ws.ZoomedPaneID = p.ID
			a.focusMuxPane(p)
		case "off", "false", "0":
			ws.ZoomedPaneID = 0
		default:
			return &daemon.ControlError{
				Code:    daemon.CodeControlInvalid,
				Message: fmt.Sprintf("invalid zoom mode %q (use toggle, on, or off)", req.Mode),
			}
		}
		a.syncLegacyADEFromMux()
		a.invalidate()
		resp = daemon.MuxZoomResponse{
			WorkspaceID:  ws.ID,
			PaneID:       p.ID,
			Zoomed:       ws.ZoomedPaneID != 0,
			ZoomedPaneID: ws.ZoomedPaneID,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &resp, nil
}

func (a *App) handleMuxResize(ctx context.Context, req daemon.MuxResizeRequest) (*daemon.MuxOKResponse, error) {
	var dir muxNavDir
	switch strings.ToLower(strings.TrimSpace(req.Dir)) {
	case "l", "left":
		dir = muxDirLeft
	case "r", "right":
		dir = muxDirRight
	case "u", "up":
		dir = muxDirUp
	case "d", "down":
		dir = muxDirDown
	default:
		return nil, &daemon.ControlError{
			Code:    daemon.CodeControlInvalid,
			Message: fmt.Sprintf("invalid resize direction %q (use left, right, up, or down)", req.Dir),
		}
	}
	step := req.Step
	if step <= 0 {
		step = 0.05
	}
	var resp daemon.MuxOKResponse
	err := a.callOnUILoop(ctx, func() error {
		ws, p, err := a.resolveMuxTargetLocked(req.Target)
		if err != nil {
			return err
		}
		changed := resizeMuxPane(ws.Root, p.ID, dir, step)
		a.invalidate()
		msg := "resized pane"
		if !changed {
			msg = "pane could not be resized further in that direction"
		}
		resp = daemon.MuxOKResponse{
			OK:          true,
			WorkspaceID: ws.ID,
			PaneID:      p.ID,
			Message:     msg,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &resp, nil
}

func (a *App) handleMuxLayout(ctx context.Context, req daemon.MuxLayoutRequest) (*daemon.MuxOKResponse, error) {
	var preset muxLayoutPreset
	switch strings.ToLower(strings.TrimSpace(req.Preset)) {
	case "main-left", "main", "main+stack", "default":
		preset = muxPresetMainLeft
	case "columns", "even-horizontal", "equal-h", "h":
		preset = muxPresetEqualH
	case "rows", "even-vertical", "equal-v", "v":
		preset = muxPresetEqualV
	case "grid", "tiled":
		preset = muxPresetGrid
	default:
		return nil, &daemon.ControlError{
			Code:    daemon.CodeControlInvalid,
			Message: fmt.Sprintf("unknown layout preset %q (use main-left, columns, rows, or grid)", req.Preset),
		}
	}
	var resp daemon.MuxOKResponse
	err := a.callOnUILoop(ctx, func() error {
		ws, err := a.resolveMuxWorkspaceLocked(req.Workspace)
		if err != nil {
			return err
		}
		ws.ZoomedPaneID = 0
		ws.Preset = preset
		ws.Root = buildPresetMuxTree(ws.leaves(), preset)
		a.syncLegacyADEFromMux()
		a.invalidate()
		resp = daemon.MuxOKResponse{
			OK:          true,
			WorkspaceID: ws.ID,
			Message:     "applied layout " + muxPresetLabel(preset),
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &resp, nil
}

func (a *App) handleMuxKillPane(ctx context.Context, req daemon.MuxTargetRequest) (*daemon.MuxOKResponse, error) {
	var resp daemon.MuxOKResponse
	err := a.callOnUILoop(ctx, func() error {
		ws, p, err := a.resolveMuxTargetLocked(req.Target)
		if err != nil {
			return err
		}
		if p.Kind == muxPaneAgent && p.Lane != nil && p.Lane.ACP != nil && p.Lane.ACP.turnActive && !req.Force {
			return &daemon.ControlError{
				Code:    daemon.CodeControlInvalid,
				Message: fmt.Sprintf("agent pane %%%d has an active turn; pass --force to stop and close", p.ID),
			}
		}
		a.closeMuxPane(p.ID, true)
		resp = daemon.MuxOKResponse{
			OK:          true,
			WorkspaceID: ws.ID,
			PaneID:      p.ID,
			Message:     fmt.Sprintf("closed pane %%%d", p.ID),
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &resp, nil
}

func (a *App) handleMuxKillWorkspace(ctx context.Context, req daemon.MuxTargetRequest) (*daemon.MuxOKResponse, error) {
	var resp daemon.MuxOKResponse
	err := a.callOnUILoop(ctx, func() error {
		mm := a.ensureMux()
		ws, err := a.resolveMuxWorkspaceLocked(req.Target)
		if err != nil {
			return err
		}
		if len(mm.Workspaces) <= 1 {
			return &daemon.ControlError{
				Code:    daemon.CodeControlInvalid,
				Message: "cannot close the last workspace",
			}
		}
		if !req.Force {
			for _, l := range ws.agentLanes() {
				if l != nil && l.ACP != nil && l.ACP.turnActive {
					return &daemon.ControlError{
						Code:    daemon.CodeControlInvalid,
						Message: fmt.Sprintf("workspace %q has a running agent; pass --force to close", ws.displayTitle(a.root)),
					}
				}
			}
		}
		a.closeMuxWorkspace(ws.ID, true)
		resp = daemon.MuxOKResponse{
			OK:          true,
			WorkspaceID: ws.ID,
			Message:     fmt.Sprintf("closed workspace %q", ws.displayTitle(a.root)),
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &resp, nil
}
