package core

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"dodo/internal/agent"
	"dodo/internal/daemon"
	"dodo/internal/review"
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
		res, err := m.muxKillWorkspace(ctx, req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionMuxHide:
		var req daemon.MuxTargetRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.muxHide(req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionMuxShow:
		var req daemon.MuxTargetRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.muxShow(req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionMuxToggle:
		var req daemon.MuxToggleRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.muxToggle(req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionMuxNewTab:
		var req daemon.MuxNewTabRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.muxNewTab(req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionMuxListTabs:
		var req daemon.MuxListTabsRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.muxListTabs(req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionMuxSwitchTab:
		var req daemon.MuxSwitchTabRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.muxSwitchTab(req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionMuxRenameTab:
		var req daemon.MuxRenameRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.muxRenameTab(req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionMuxKillTab:
		var req daemon.MuxKillTabRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.muxKillTab(req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionMuxRenameWorkspace:
		var req daemon.MuxRenameRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.muxRenameWorkspace(req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionMuxRenamePane:
		var req daemon.MuxRenameRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.muxRenamePane(req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionMuxRespawnPane:
		var req daemon.MuxTargetRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.muxRespawnPane(req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionMuxSwapPane:
		var req daemon.MuxSwapPaneRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.muxSwapPane(req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionMuxPermissions:
		var req daemon.MuxPermissionsRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.muxPermissions(req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionMuxApprove:
		var req daemon.MuxApproveRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.muxApprove(req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionMuxAgent:
		var req daemon.MuxAgentRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.muxAgent(ctx, req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionMuxOpen:
		var req daemon.MuxOpenRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.muxOpen(ctx, req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionMuxHook:
		var req daemon.MuxHookRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.muxHook(ctx, req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionMuxInbox:
		var req daemon.MuxInboxRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.muxInbox(req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionMuxDumpLayout:
		var req daemon.MuxTargetRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.muxDumpLayout(req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionMuxApplyLayout:
		var req daemon.MuxApplyLayoutRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.muxApplyLayout(ctx, req)
		if err != nil {
			return nil, err
		}
		return marshalControl(res)

	case daemon.ActionMuxBatch:
		var req daemon.MuxBatchRequest
		if err := decodeOptionalJSON(payload, &req); err != nil {
			return nil, invalidControl(err.Error())
		}
		res, err := m.muxBatch(ctx, req)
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

func busyControl(msg string) error {
	return &daemon.ControlError{Code: daemon.CodeControlBusy, Message: msg}
}

type paneInspectTask struct {
	wsIdx   int
	paneIdx int
	snap    terminal.MetadataSnapshot
}

func applyInspectTasks(workspaces []*daemon.MuxWorkspaceInfo, tasks []paneInspectTask) {
	for _, task := range tasks {
		if task.wsIdx < 0 || task.wsIdx >= len(workspaces) {
			continue
		}
		ws := workspaces[task.wsIdx]
		if task.paneIdx < 0 || task.paneIdx >= len(ws.Panes) {
			continue
		}
		insp := terminal.InspectSnapshot(task.snap)
		p := &ws.Panes[task.paneIdx]
		p.Foreground = insp.Foreground
		if insp.Agent != "" {
			p.DetectedAgent = &daemon.MuxAgentBadge{
				ID:   insp.Agent,
				Name: insp.AgentName,
			}
		}
	}
}

func (m *WorkspaceManager) paneTabMetaLocked(ws *Workspace, tab *WorkspaceTab) (tabID, tabIdx int, tabTitle string) {
	if tab == nil {
		return 0, 0, ""
	}
	for i, t := range ws.tabs {
		if t == tab {
			return tab.ID, i + 1, tabTitleLocked(ws, tab)
		}
	}
	return tab.ID, 0, tabTitleLocked(ws, tab)
}

func (m *WorkspaceManager) paneInfoLocked(ws *Workspace, p *Pane) (daemon.MuxPaneInfo, *terminal.MetadataSnapshot) {
	tabID, tabIdx, tabTitle := m.paneTabMetaLocked(ws, p.tab)
	info := daemon.MuxPaneInfo{
		PaneID:         p.ID,
		WorkspaceID:    ws.ID,
		WorkspaceTitle: ws.DisplayTitle(),
		TabID:          tabID,
		TabIndex:       tabIdx,
		TabTitle:       tabTitle,
		Kind:           string(p.Kind),
		Focused:        ws.ID == m.activeWSID && ws.WorkspaceTab == p.tab && ws.ActivePaneID == p.ID,
		Zoomed:         p.tab != nil && p.tab.ZoomedPaneID == p.ID,
		Collapsed:      p.tab != nil && p.tab.hiddenIndex(p.ID) >= 0,
		Width:          p.Rect.W,
		Height:         p.Rect.H,
		CWD:            ws.Root,
		Branch:         ws.Branch,
		Worktree:       ws.IsWorktree,
	}
	var metaSnap *terminal.MetadataSnapshot
	switch p.Kind {
	case PaneAgent:
		if p.Agent != nil {
			snap := p.Agent.Snapshot()
			info.Title = snap.AgentName
			info.AgentID = snap.AgentID
			info.AgentState = snap.State
			info.AgentTurnActive = snap.TurnActive
			info.PendingPermissions = len(snap.Permissions)
			info.FeedSeq = p.Agent.Revision()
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
				info.Width = t.Session.Width
				info.Height = t.Session.Height
				info.AltScreen = t.Session.AltScreen
				if t.Session.CWD != "" {
					info.CWD = t.Session.CWD
				}
				if !t.CustomTitle && t.Session.Title != "" {
					info.Title = t.Session.Title
				}
				if !t.Exited {
					snap := t.Session.SnapshotMetadata(m.cfg.Shell)
					metaSnap = &snap
				}
				t.VTMu.Unlock()

				info.FeedSeq = t.Session.CurrentFeedSeq()
				osc := t.Session.OSC133State()
				info.ShellState = osc.State
				if osc.HasExitCode {
					ec := osc.LastExitCode
					info.LastExitCode = &ec
				}
				idle := !t.Exited && t.Session.IsShellIdle()
				info.Idle = &idle
			}
		} else {
			info.Title = "terminal"
		}
		if ext := p.ExternalAgentStatus(); ext != nil {
			info.ExternalAgent = ext.Agent
			info.ExternalAgentState = ext.State
			info.ExternalAgentMsg = ext.Message
			if ext.State == "permission" {
				info.PendingPermissions = 1
			}
			if ext.State == "running" {
				busy := false
				info.Idle = &busy
			}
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
	return info, metaSnap
}

func (m *WorkspaceManager) wsTabsInfoLocked(ws *Workspace) []daemon.MuxTabInfo {
	tabs := make([]daemon.MuxTabInfo, 0, len(ws.tabs))
	for i, tab := range ws.tabs {
		tabs = append(tabs, daemon.MuxTabInfo{
			ID:           tab.ID,
			WorkspaceID:  ws.ID,
			Index:        i + 1,
			Title:        tabTitleLocked(ws, tab),
			Active:       tab == ws.WorkspaceTab,
			ActivePaneID: tab.ActivePaneID,
			ZoomedPaneID: tab.ZoomedPaneID,
			PaneCount:    len(tab.allPaneIDs()),
			HiddenCount:  len(tab.Hidden),
		})
	}
	return tabs
}

func (m *WorkspaceManager) wsInfoWithInspectLocked(ws *Workspace) (daemon.MuxWorkspaceInfo, []paneInspectTask) {
	panes := make([]daemon.MuxPaneInfo, 0, len(ws.Panes))
	var tasks []paneInspectTask
	for _, tab := range ws.tabs {
		for _, id := range tab.allPaneIDs() {
			if p := ws.Panes[id]; p != nil {
				info, meta := m.paneInfoLocked(ws, p)
				panes = append(panes, info)
				if meta != nil {
					tasks = append(tasks, paneInspectTask{
						wsIdx:   0,
						paneIdx: len(panes) - 1,
						snap:    *meta,
					})
				}
			}
		}
	}
	activeTabID := 0
	if ws.WorkspaceTab != nil {
		activeTabID = ws.WorkspaceTab.ID
	}
	return daemon.MuxWorkspaceInfo{
		ID:           ws.ID,
		Title:        ws.DisplayTitle(),
		Active:       ws.ID == m.activeWSID,
		Worktree:     ws.IsWorktree,
		WorkRoot:     ws.Root,
		Branch:       ws.Branch,
		ActiveTabID:  activeTabID,
		ActivePaneID: ws.ActivePaneID,
		ZoomedPaneID: ws.ZoomedPaneID,
		Tabs:         m.wsTabsInfoLocked(ws),
		Panes:        panes,
	}, tasks
}

// --- Target Resolution v2 ---

func (m *WorkspaceManager) resolveTargetLocked(target string) (*Workspace, *Pane, error) {
	t := strings.TrimSpace(target)
	low := strings.ToLower(t)

	// 1. Empty / active / "." -> active pane in active workspace.
	if t == "" || low == "active" || t == "." {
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

	// 2. Global %N pane ID.
	if strings.HasPrefix(t, "%") {
		id, err := strconv.Atoi(strings.TrimPrefix(t, "%"))
		if err != nil {
			return nil, nil, invalidControl("invalid pane id " + t)
		}
		return m.findPaneByIDLocked(id)
	}

	// 3. Relative / directional targets (tmux & WezTerm style).
	switch low {
	case "last", "{last}":
		if m.lastPaneID > 0 {
			if ws, p, err := m.findPaneByIDLocked(m.lastPaneID); err == nil {
				return ws, p, nil
			}
		}
		return nil, nil, notFoundControl("no previous pane")
	case "next", "{next}", "prev", "{prev}":
		ws := m.activeWorkspaceLocked()
		if ws == nil || ws.WorkspaceTab == nil {
			return nil, nil, notFoundControl("no active workspace")
		}
		ids := ws.Layout.LeafIDs()
		if len(ids) == 0 {
			return nil, nil, notFoundControl("no visible panes")
		}
		curIdx := 0
		for i, id := range ids {
			if id == ws.ActivePaneID {
				curIdx = i
				break
			}
		}
		delta := 1
		if low == "prev" || low == "{prev}" {
			delta = -1
		}
		nextID := ids[(curIdx+delta+len(ids))%len(ids)]
		return ws, ws.Panes[nextID], nil
	case "left", "right", "up", "down":
		ws := m.activeWorkspaceLocked()
		if ws == nil || ws.WorkspaceTab == nil {
			return nil, nil, notFoundControl("no active workspace")
		}
		dir := DirLeft
		switch low {
		case "right":
			dir = DirRight
		case "up":
			dir = DirUp
		case "down":
			dir = DirDown
		}
		ids := ws.Layout.LeafIDs()
		rects := make(map[int]Rect, len(ids))
		for _, id := range ids {
			if p := ws.Panes[id]; p != nil && p.Rect.W > 0 && p.Rect.H > 0 {
				rects[id] = p.Rect
			}
		}
		if nextID, ok := NavigateRects(rects, ws.ActivePaneID, dir); ok {
			return ws, ws.Panes[nextID], nil
		}
		return nil, nil, notFoundControl("no pane in direction " + low)
	}

	// 4. Predicate selectors (Kitty-inspired): agent:<id>, title:<substr>, cwd:<substr>, state:<busy|idle|perm>, kind:<k>.
	if ws, p, matched, err := m.resolvePredicateTargetLocked(t); matched {
		return ws, p, err
	}

	// 5. Scoped target: ws:pane or ws:tab.pane (e.g. "fix-auth:term", "2:1.agent", "main:%3").
	if colon := strings.IndexByte(t, ':'); colon >= 0 {
		wsPart := strings.TrimSpace(t[:colon])
		panePart := strings.TrimSpace(t[colon+1:])
		ws := m.findWorkspaceByTargetLocked(wsPart)
		if ws == nil {
			return nil, nil, notFoundControl("workspace " + wsPart + " not found")
		}
		return m.resolvePaneInWorkspaceLocked(ws, panePart)
	}

	// 6. Pane kind alias (searches active tab visible -> active tab hidden -> other tabs -> other workspaces).
	if kind, ok := NormalizePaneKind(low); ok {
		if ws := m.activeWorkspaceLocked(); ws != nil {
			if p := ws.FindPaneByKindAny(kind); p != nil {
				return ws, p, nil
			}
		}
		for _, ws := range m.workspaces {
			if p := ws.FindPaneByKindAny(kind); p != nil {
				return ws, p, nil
			}
		}
		return nil, nil, notFoundControl("no pane of kind " + string(kind))
	}

	// 7. Workspace target (ID, title, or branch).
	if ws := m.findWorkspaceByTargetLocked(t); ws != nil {
		if p := ws.ActivePane(); p != nil {
			return ws, p, nil
		}
	}

	// 8. Bare numeric pane ID fallback (e.g. "3" when no workspace has ID 3).
	if id, err := strconv.Atoi(t); err == nil {
		if ws, p, err := m.findPaneByIDLocked(id); err == nil {
			return ws, p, nil
		}
	}

	// 9. Pane title match (active workspace first, then all workspaces).
	if ws := m.activeWorkspaceLocked(); ws != nil {
		if p := m.findPaneByTitleInWorkspaceLocked(ws, t); p != nil {
			return ws, p, nil
		}
	}
	for _, ws := range m.workspaces {
		if p := m.findPaneByTitleInWorkspaceLocked(ws, t); p != nil {
			return ws, p, nil
		}
	}

	return nil, nil, notFoundControl("target " + t + " not found")
}

func (m *WorkspaceManager) findPaneByIDLocked(id int) (*Workspace, *Pane, error) {
	for _, ws := range m.workspaces {
		if p := ws.Panes[id]; p != nil {
			return ws, p, nil
		}
	}
	return nil, nil, notFoundControl(fmt.Sprintf("pane %%%d not found", id))
}

func (m *WorkspaceManager) resolvePredicateTargetLocked(t string) (*Workspace, *Pane, bool, error) {
	colon := strings.IndexByte(t, ':')
	if colon <= 0 {
		return nil, nil, false, nil
	}
	prefix := strings.ToLower(strings.TrimSpace(t[:colon]))
	val := strings.TrimSpace(t[colon+1:])
	switch prefix {
	case "kind", "title", "cwd", "agent", "state":
	default:
		return nil, nil, false, nil
	}
	if val == "" {
		return nil, nil, true, invalidControl("empty predicate value in " + t)
	}
	valLow := strings.ToLower(val)

	// Search active workspace first, then remaining workspaces.
	order := make([]*Workspace, 0, len(m.workspaces))
	if aws := m.activeWorkspaceLocked(); aws != nil {
		order = append(order, aws)
	}
	for _, ws := range m.workspaces {
		if len(order) > 0 && ws == order[0] {
			continue
		}
		order = append(order, ws)
	}
	for _, ws := range order {
		for _, tab := range ws.tabs {
			for _, id := range tab.allPaneIDs() {
				p := ws.Panes[id]
				if p == nil {
					continue
				}
				info, _ := m.paneInfoLocked(ws, p)
				switch prefix {
				case "kind":
					if k, ok := NormalizePaneKind(valLow); ok && p.Kind == k {
						return ws, p, true, nil
					}
				case "title":
					if strings.Contains(strings.ToLower(info.Title), valLow) {
						return ws, p, true, nil
					}
				case "cwd":
					if strings.Contains(strings.ToLower(info.CWD), valLow) {
						return ws, p, true, nil
					}
				case "agent":
					if strings.EqualFold(info.AgentID, val) || strings.Contains(strings.ToLower(info.Title), valLow) {
						return ws, p, true, nil
					}
				case "state":
					switch valLow {
					case "busy", "running":
						if (!info.Exited && info.Idle != nil && !*info.Idle) || info.AgentTurnActive {
							return ws, p, true, nil
						}
					case "idle":
						if info.Idle != nil && *info.Idle && !info.Exited {
							return ws, p, true, nil
						}
					case "perm", "permission":
						if info.PendingPermissions > 0 {
							return ws, p, true, nil
						}
					case "hidden":
						if info.Collapsed {
							return ws, p, true, nil
						}
					case "exited":
						if info.Exited {
							return ws, p, true, nil
						}
					}
				}
			}
		}
	}
	return nil, nil, true, notFoundControl("no pane matching " + t)
}

func (m *WorkspaceManager) resolvePaneInWorkspaceLocked(ws *Workspace, panePart string) (*Workspace, *Pane, error) {
	if panePart == "" || strings.EqualFold(panePart, "active") {
		p := ws.ActivePane()
		if p == nil {
			return nil, nil, notFoundControl("workspace has no active pane")
		}
		return ws, p, nil
	}

	// Support tab.pane syntax (e.g. "1.term", "@2.agent", "tests.%5").
	var targetTab *WorkspaceTab
	if dot := strings.IndexByte(panePart, '.'); dot > 0 {
		tabPart := strings.TrimSpace(panePart[:dot])
		rest := strings.TrimSpace(panePart[dot+1:])
		if tb := m.findTabInWorkspaceLocked(ws, tabPart); tb != nil {
			targetTab = tb
			panePart = rest
			if panePart == "" || strings.EqualFold(panePart, "active") {
				if p := ws.Panes[tb.ActivePaneID]; p != nil {
					return ws, p, nil
				}
				if ids := tb.allPaneIDs(); len(ids) > 0 {
					return ws, ws.Panes[ids[0]], nil
				}
				return nil, nil, notFoundControl("tab has no panes")
			}
		}
	}

	// %N or bare N inside workspace.
	numStr := strings.TrimPrefix(panePart, "%")
	if id, err := strconv.Atoi(numStr); err == nil {
		if p := ws.Panes[id]; p != nil && (targetTab == nil || p.tab == targetTab) {
			return ws, p, nil
		}
		return nil, nil, notFoundControl(fmt.Sprintf("pane %%%d not found in workspace %s", id, ws.DisplayTitle()))
	}

	// Kind alias.
	if kind, ok := NormalizePaneKind(strings.ToLower(panePart)); ok {
		if targetTab != nil {
			for _, id := range targetTab.allPaneIDs() {
				if p := ws.Panes[id]; p != nil && p.Kind == kind {
					return ws, p, nil
				}
			}
			return nil, nil, notFoundControl("no pane of kind " + string(kind) + " in tab")
		}
		if p := ws.FindPaneByKindAny(kind); p != nil {
			return ws, p, nil
		}
		return nil, nil, notFoundControl("no pane of kind " + string(kind) + " in workspace " + ws.DisplayTitle())
	}

	// Title match.
	if targetTab != nil {
		low := strings.ToLower(panePart)
		for _, id := range targetTab.allPaneIDs() {
			if p := ws.Panes[id]; p != nil {
				info, _ := m.paneInfoLocked(ws, p)
				if strings.EqualFold(info.Title, panePart) || strings.Contains(strings.ToLower(info.Title), low) {
					return ws, p, nil
				}
			}
		}
		return nil, nil, notFoundControl("pane " + panePart + " not found in tab")
	}
	if p := m.findPaneByTitleInWorkspaceLocked(ws, panePart); p != nil {
		return ws, p, nil
	}
	return nil, nil, notFoundControl("pane " + panePart + " not found in workspace " + ws.DisplayTitle())
}

func (m *WorkspaceManager) findPaneByTitleInWorkspaceLocked(ws *Workspace, title string) *Pane {
	low := strings.ToLower(strings.TrimSpace(title))
	if low == "" {
		return nil
	}
	var partial *Pane
	for _, tab := range ws.tabs {
		for _, id := range tab.allPaneIDs() {
			p := ws.Panes[id]
			if p == nil {
				continue
			}
			info, _ := m.paneInfoLocked(ws, p)
			tLow := strings.ToLower(info.Title)
			if tLow == low {
				return p
			}
			if partial == nil && strings.Contains(tLow, low) {
				partial = p
			}
		}
	}
	return partial
}

func (m *WorkspaceManager) findTabInWorkspaceLocked(ws *Workspace, spec string) *WorkspaceTab {
	if ws == nil {
		return nil
	}
	s := strings.TrimSpace(spec)
	if s == "" || strings.EqualFold(s, "active") {
		return ws.WorkspaceTab
	}
	// @ID matches exact tab.ID.
	if strings.HasPrefix(s, "@") {
		if id, err := strconv.Atoi(strings.TrimPrefix(s, "@")); err == nil {
			for _, tab := range ws.tabs {
				if tab.ID == id {
					return tab
				}
			}
		}
		return nil
	}
	low := strings.ToLower(s)
	if low == "next" || low == "prev" {
		if len(ws.tabs) == 0 {
			return nil
		}
		cur := 0
		for i, tab := range ws.tabs {
			if tab == ws.WorkspaceTab {
				cur = i
				break
			}
		}
		delta := 1
		if low == "prev" {
			delta = -1
		}
		return ws.tabs[(cur+delta+len(ws.tabs))%len(ws.tabs)]
	}
	// Numeric: prefer exact tab.ID, then 1-based index.
	if n, err := strconv.Atoi(s); err == nil {
		for _, tab := range ws.tabs {
			if tab.ID == n {
				return tab
			}
		}
		if n >= 1 && n <= len(ws.tabs) {
			return ws.tabs[n-1]
		}
	}
	// Title match.
	for _, tab := range ws.tabs {
		if strings.EqualFold(tabTitleLocked(ws, tab), s) || strings.EqualFold(tab.Title, s) {
			return tab
		}
	}
	return nil
}

func (m *WorkspaceManager) findWorkspaceByTargetLocked(target string) *Workspace {
	t := strings.TrimSpace(target)
	if t == "" || strings.EqualFold(t, "active") {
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

// --- Busy Protection Helper ---

func paneBusyForMuxLocked(p *Pane) (bool, string) {
	if p == nil {
		return false, ""
	}
	if p.Agent != nil {
		snap := p.Agent.summary()
		if snap.TurnActive {
			return true, fmt.Sprintf("agent pane %%%d has an active turn (use -f/--force to close)", p.ID)
		}
		if len(snap.Permissions) > 0 {
			return true, fmt.Sprintf("agent pane %%%d has %d pending permission(s) (use -f/--force to close)", p.ID, len(snap.Permissions))
		}
	}
	if p.Kind == PaneTerminal {
		for _, t := range p.Terms {
			if t.Session != nil && !t.Exited && !t.Session.IsShellIdle() {
				return true, fmt.Sprintf("terminal pane %%%d has a running foreground command (use -f/--force to close)", p.ID)
			}
		}
	}
	return false, ""
}

// --- List ---

func (m *WorkspaceManager) muxList(req daemon.MuxListRequest) daemon.MuxListResponse {
	m.mu.RLock()
	res := daemon.MuxListResponse{
		DaemonID:   m.daemonID,
		Root:       m.root,
		ActiveWSID: m.activeWSID,
	}
	if aws := m.activeWorkspaceLocked(); aws != nil {
		res.ActivePaneID = aws.ActivePaneID
	}
	wantKind, hasKind := NormalizePaneKind(strings.ToLower(strings.TrimSpace(req.Kind)))
	var allTasks []paneInspectTask
	for _, ws := range m.workspaces {
		if req.Workspace != "" {
			if m.findWorkspaceByTargetLocked(req.Workspace) != ws {
				continue
			}
		}
		wi, wsTasks := m.wsInfoWithInspectLocked(ws)
		wsIdx := len(res.Workspaces)
		if hasKind {
			var filtered []daemon.MuxPaneInfo
			var filteredTasks []paneInspectTask
			taskByOldIdx := make(map[int]terminal.MetadataSnapshot, len(wsTasks))
			for _, tk := range wsTasks {
				taskByOldIdx[tk.paneIdx] = tk.snap
			}
			for oldIdx, pi := range wi.Panes {
				if PaneKind(pi.Kind) == wantKind {
					newIdx := len(filtered)
					filtered = append(filtered, pi)
					if snap, ok := taskByOldIdx[oldIdx]; ok {
						filteredTasks = append(filteredTasks, paneInspectTask{wsIdx: wsIdx, paneIdx: newIdx, snap: snap})
					}
				}
			}
			wi.Panes = filtered
			allTasks = append(allTasks, filteredTasks...)
		} else {
			for _, tk := range wsTasks {
				tk.wsIdx = wsIdx
				allTasks = append(allTasks, tk)
			}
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
	m.mu.RUnlock()

	wsPtrs := make([]*daemon.MuxWorkspaceInfo, len(res.Workspaces))
	for i := range res.Workspaces {
		wsPtrs[i] = &res.Workspaces[i]
	}
	applyInspectTasks(wsPtrs, allTasks)
	return res
}

// --- Capture ---

// preResolveAgentPredicate resolves `agent:<id>` selectors against live
// terminal-hosted AI agents (e.g. Claude Code / Codex running inside a PTY)
// without holding m.mu during OS process-table inspection.
func (m *WorkspaceManager) preResolveAgentPredicate(target string) string {
	trimmed := strings.TrimSpace(target)
	colon := strings.IndexByte(trimmed, ':')
	if colon <= 0 || !strings.EqualFold(strings.TrimSpace(trimmed[:colon]), "agent") {
		return target
	}
	val := strings.TrimSpace(trimmed[colon+1:])
	if val == "" {
		return target
	}
	// Fast path: already matches a PaneAgent or pane title under lock.
	m.mu.RLock()
	if _, _, err := m.resolveTargetLocked(trimmed); err == nil {
		m.mu.RUnlock()
		return target
	}
	type termCand struct {
		paneID int
		snap   terminal.MetadataSnapshot
	}
	var cands []termCand
	order := make([]*Workspace, 0, len(m.workspaces))
	if aws := m.activeWorkspaceLocked(); aws != nil {
		order = append(order, aws)
	}
	for _, ws := range m.workspaces {
		if len(order) > 0 && ws == order[0] {
			continue
		}
		order = append(order, ws)
	}
	for _, ws := range order {
		for _, tab := range ws.tabs {
			for _, id := range tab.allPaneIDs() {
				p := ws.Panes[id]
				if p == nil || p.Kind != PaneTerminal {
					continue
				}
				t := p.ActiveTerminal()
				if t == nil || t.Session == nil || t.Exited {
					continue
				}
				t.VTMu.Lock()
				snap := t.Session.SnapshotMetadata(m.cfg.Shell)
				t.VTMu.Unlock()
				cands = append(cands, termCand{paneID: p.ID, snap: snap})
			}
		}
	}
	m.mu.RUnlock()

	valLow := strings.ToLower(val)
	for _, c := range cands {
		insp := terminal.InspectSnapshot(c.snap)
		if insp.Agent != "" && (strings.EqualFold(insp.Agent, val) || strings.Contains(strings.ToLower(insp.AgentName), valLow)) {
			return fmt.Sprintf("%%%d", c.paneID)
		}
	}
	return target
}

func (m *WorkspaceManager) muxCapture(req daemon.MuxCaptureRequest) (daemon.MuxCaptureResponse, error) {
	req.Target = m.preResolveAgentPredicate(req.Target)
	m.mu.RLock()
	ws, p, err := m.resolveTargetLocked(req.Target)
	if err != nil {
		m.mu.RUnlock()
		return daemon.MuxCaptureResponse{}, err
	}
	info, metaSnap := m.paneInfoLocked(ws, p)

	// Fast unchanged path via SinceSeq before doing any screen/transcript rendering.
	if req.SinceSeq > 0 && info.FeedSeq > 0 && info.FeedSeq == req.SinceSeq {
		m.mu.RUnlock()
		return daemon.MuxCaptureResponse{
			DaemonID:           m.daemonID,
			WorkspaceID:        info.WorkspaceID,
			WorkspaceTitle:     info.WorkspaceTitle,
			TabID:              info.TabID,
			PaneID:             info.PaneID,
			Kind:               info.Kind,
			Focused:            info.Focused,
			Width:              info.Width,
			Height:             info.Height,
			AltScreen:          info.AltScreen,
			CWD:                info.CWD,
			Title:              info.Title,
			Idle:               info.Idle,
			Exited:             info.Exited,
			ExitCode:           info.ExitCode,
			FeedSeq:            info.FeedSeq,
			ShellState:         info.ShellState,
			LastExitCode:       info.LastExitCode,
			AgentID:            info.AgentID,
			AgentState:         info.AgentState,
			AgentTurnActive:    info.AgentTurnActive,
			PendingPermissions: info.PendingPermissions,
			Changed:            false,
		}, nil
	}

	var text string
	var cursor *daemon.MuxCursorInfo
	var scrollbackLen int
	var altScreen, bracketedPaste bool
	var feedSeq, cmdSeq uint64
	var shellState string
	var lastExitCode *int
	var agentCap *daemon.MuxAgentCapture

	switch p.Kind {
	case PaneTerminal:
		if t := p.ActiveTerminal(); t != nil && t.Session != nil {
			t.VTMu.Lock()
			cap := t.Session.CaptureScreen(terminal.CaptureOptions{
				ScrollbackLines: req.ScrollbackLines,
				ANSI:            req.ANSI,
				Raw:             req.Raw,
				JoinWrapped:     req.JoinWrapped,
				LastCommand:     req.LastCommand,
			})
			t.VTMu.Unlock()
			text = cap.Text
			cursor = &daemon.MuxCursorInfo{X: cap.CursorX, Y: cap.CursorY, Visible: cap.CursorVisible}
			scrollbackLen = cap.ScrollbackLen
			altScreen = cap.AltScreen
			bracketedPaste = cap.BracketedPaste
			feedSeq = cap.FeedSeq
			shellState = cap.ShellState
			cmdSeq = cap.CmdSeq
			lastExitCode = cap.LastExitCode
			info.Width = cap.Width
			info.Height = cap.Height
			if cap.CWD != "" {
				info.CWD = cap.CWD
			}
		}
	case PaneAgent:
		if p.Agent != nil {
			text = p.Agent.RenderPlainText()
			feedSeq = p.Agent.Revision()
			agentCap = buildAgentCapture(ws.ID, p.ID, p.Agent.Snapshot())
		}
	case PaneDiff:
		files := ws.Review.Files()
		text = renderDiffCapture(files, req.Full)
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

	var fg string
	var detAgent *daemon.MuxAgentBadge
	if metaSnap != nil {
		insp := terminal.InspectSnapshot(*metaSnap)
		fg = insp.Foreground
		if insp.Agent != "" {
			detAgent = &daemon.MuxAgentBadge{ID: insp.Agent, Name: insp.AgentName}
		}
	}

	var lines []string
	if text != "" {
		lines = strings.Split(text, "\n")
	} else {
		lines = []string{}
	}
	if req.LastLines > 0 && len(lines) > req.LastLines {
		lines = lines[len(lines)-req.LastLines:]
		text = strings.Join(lines, "\n")
	}
	hash := terminal.HashScreenText(text)
	changed := req.SinceHash == "" || req.SinceHash != hash
	if !changed {
		text = ""
		lines = nil
	}
	return daemon.MuxCaptureResponse{
		DaemonID:           m.daemonID,
		WorkspaceID:        info.WorkspaceID,
		WorkspaceTitle:     info.WorkspaceTitle,
		TabID:              info.TabID,
		PaneID:             info.PaneID,
		Kind:               info.Kind,
		Focused:            info.Focused,
		Width:              info.Width,
		Height:             info.Height,
		Cursor:             cursor,
		AltScreen:          altScreen,
		BracketedPaste:     bracketedPaste,
		CWD:                info.CWD,
		Title:              info.Title,
		Foreground:         fg,
		DetectedAgent:      detAgent,
		Idle:               info.Idle,
		Exited:             info.Exited,
		ExitCode:           info.ExitCode,
		ScrollbackLen:      scrollbackLen,
		FeedSeq:            feedSeq,
		ShellState:         shellState,
		CmdSeq:             cmdSeq,
		LastExitCode:       lastExitCode,
		AgentID:            info.AgentID,
		AgentState:         info.AgentState,
		AgentTurnActive:    info.AgentTurnActive,
		PendingPermissions: info.PendingPermissions,
		Agent:              agentCap,
		Hash:               hash,
		Changed:            changed,
		Text:               text,
		Lines:              lines,
	}, nil
}

func buildAgentCapture(wsID, paneID int, snap AgentSnapshot) *daemon.MuxAgentCapture {
	ac := &daemon.MuxAgentCapture{
		AgentID:      snap.AgentID,
		AgentName:    snap.AgentName,
		ProviderID:   snap.ProviderID,
		Model:        snap.Model,
		Mode:         snap.Mode,
		State:        snap.State,
		TurnActive:   snap.TurnActive,
		InputTokens:  snap.InputTokens,
		OutputTokens: snap.OutputTokens,
		CostUSD:      snap.CostUSD,
		Verification: snap.Verification,
		LastError:    snap.LastError,
		Queued:       append([]string(nil), snap.Queued...),
	}
	for _, it := range snap.Items {
		switch it.Kind {
		case ItemAssistant:
			if strings.TrimSpace(it.Text) != "" {
				ac.LastAssistantText = it.Text
			}
		case ItemToolCall:
			ac.ToolCalls = append(ac.ToolCalls, daemon.MuxAgentToolCallInfo{
				ID:         it.ID,
				Name:       it.ToolName,
				Title:      it.Title,
				Status:     it.ToolStatus,
				DurationMs: it.DurationMs,
			})
		}
	}
	for _, perm := range snap.Permissions {
		ac.Permissions = append(ac.Permissions, permissionToDTO(wsID, paneID, perm))
	}
	return ac
}

func permissionToDTO(wsID, paneID int, p *PendingPermission) daemon.MuxPermissionInfo {
	pi := daemon.MuxPermissionInfo{
		ID:          p.ID,
		WorkspaceID: wsID,
		PaneID:      paneID,
		AgentName:   p.AgentName,
		ToolName:    p.ToolName,
		Title:       p.Title,
		Detail:      p.Detail,
		Risk:        p.Risk,
		CanAlways:   p.CanAlways(),
	}
	for _, o := range p.Options {
		pi.Options = append(pi.Options, daemon.MuxPermissionOption{
			ID:   o.OptionID,
			Kind: o.Kind,
			Name: o.Name,
		})
	}
	return pi
}

func renderDiffCapture(files []*review.File, full bool) string {
	var b strings.Builder
	for _, f := range files {
		if !full {
			fmt.Fprintf(&b, "%s (+%d -%d)\n", f.RelPath, f.Added, f.Removed)
			continue
		}
		fmt.Fprintf(&b, "--- a/%s\n+++ b/%s\n", f.RelPath, f.RelPath)
		for _, h := range f.Hunks {
			fmt.Fprintf(&b, "@@ -%d,%d +%d,%d @@\n", h.DisplayOldLo+1, max(0, h.DisplayOldHi-h.DisplayOldLo), h.DisplayNewLo+1, max(0, h.DisplayNewHi-h.DisplayNewLo))
			for _, row := range h.Rows {
				switch {
				case row.Removed && row.Added:
					fmt.Fprintf(&b, "-%s\n+%s\n", row.OldLine, row.NewLine)
				case row.Removed:
					fmt.Fprintf(&b, "-%s\n", row.OldLine)
				case row.Added:
					fmt.Fprintf(&b, "+%s\n", row.NewLine)
				default:
					fmt.Fprintf(&b, " %s\n", row.NewLine)
				}
			}
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

// --- Send ---

func (m *WorkspaceManager) muxSend(ctx context.Context, req daemon.MuxSendRequest) (daemon.MuxSendResponse, error) {
	req.Target = m.preResolveAgentPredicate(req.Target)
	m.mu.RLock()
	ws, p, err := m.resolveTargetLocked(req.Target)
	if err != nil {
		m.mu.RUnlock()
		return daemon.MuxSendResponse{}, err
	}
	kind := p.Kind
	paneID := p.ID
	wsID := ws.ID
	agentCtrl := p.Agent
	var termSess *terminal.Session
	if kind == PaneTerminal {
		if t := p.ActiveTerminal(); t != nil {
			termSess = t.Session
		}
	}
	m.mu.RUnlock()

	var preFeedSeq, preCmdSeq uint64
	wasIdle := false
	submits := false
	sent := 0

	switch kind {
	case PaneAgent:
		if agentCtrl == nil {
			return daemon.MuxSendResponse{}, invalidControl("agent pane has no controller")
		}
		prompt := strings.Join(req.Args, " ")
		if prompt != "" {
			if err := agentCtrl.Send(prompt, nil); err != nil {
				return daemon.MuxSendResponse{}, invalidControl(err.Error())
			}
			sent = 1
		}
	case PaneTerminal:
		if termSess == nil {
			return daemon.MuxSendResponse{}, invalidControl("terminal pane has no running shell")
		}
		preFeedSeq = termSess.CurrentFeedSeq()
		preCmdSeq = termSess.OSC133State().CmdSeq
		wasIdle = termSess.IsShellIdle()

		delay := time.Duration(req.DelayMs) * time.Millisecond
		if req.Paste {
			payload := strings.Join(req.Args, " ")
			termSess.Paste(payload)
			sent++
			if req.Enter {
				submits = true
				submitDelay := delay
				if submitDelay <= 0 {
					submitDelay = 60 * time.Millisecond
				}
				select {
				case <-time.After(submitDelay):
				case <-ctx.Done():
					return daemon.MuxSendResponse{}, ctx.Err()
				}
				termSess.Key(uv.Key{Code: uv.KeyEnter})
				sent++
			}
		} else {
			actions := terminal.ParseSendArgs(req.Args, req.Literal)
			if req.Enter {
				actions = append(actions, terminal.KeyAction{IsKey: true, Key: uv.Key{Code: uv.KeyEnter}})
			}
			for i, act := range actions {
				if i > 0 && delay > 0 {
					select {
					case <-time.After(delay):
					case <-ctx.Done():
						return daemon.MuxSendResponse{}, ctx.Err()
					}
				}
				if act.IsKey {
					if act.Key.Code == uv.KeyEnter {
						submits = true
					}
					termSess.Key(act.Key)
				} else if act.Text != "" {
					if strings.ContainsAny(act.Text, "\r\n") {
						submits = true
					}
					_ = termSess.SendInput(act.Text, terminal.InputOptions{AllowUnbracketedMultiline: true})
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
	if req.WaitMatch != "" || req.WaitIdle || req.WaitPermission || req.StableMs > 0 || req.WaitExit {
		wres, err := m.muxWait(ctx, daemon.MuxWaitRequest{
			Target:          fmt.Sprintf("%%%d", paneID),
			Match:           req.WaitMatch,
			Idle:            req.WaitIdle,
			Permission:      req.WaitPermission,
			StableMs:        req.StableMs,
			Exit:            req.WaitExit,
			TimeoutMs:       req.TimeoutMs,
			Capture:         req.Capture,
			ScrollbackLines: req.ScrollbackLines,
			LastLines:       req.LastLines,
			JoinWrapped:     req.JoinWrapped,
			LastCommand:     req.LastCommand,
			AfterSend:       kind == PaneTerminal && submits && wasIdle,
			PreFeedSeq:      preFeedSeq,
			PreCmdSeq:       preCmdSeq,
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
			JoinWrapped:     req.JoinWrapped,
			LastCommand:     req.LastCommand,
		})
		if err == nil {
			res.Capture = &cap
		}
	}
	return res, nil
}

// --- Event-Driven Wait ---

func (m *WorkspaceManager) muxWait(ctx context.Context, req daemon.MuxWaitRequest) (daemon.MuxWaitResponse, error) {
	var re *regexp.Regexp
	if req.Match != "" {
		var err error
		re, err = regexp.Compile(req.Match)
		if err != nil {
			return daemon.MuxWaitResponse{}, invalidControl("invalid match regex: " + err.Error())
		}
	}
	fallbackInterval := time.Duration(req.IntervalMs) * time.Millisecond
	if fallbackInterval <= 0 {
		fallbackInterval = 100 * time.Millisecond
	}
	timeout := time.Duration(req.TimeoutMs) * time.Millisecond
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	stableDur := time.Duration(req.StableMs) * time.Millisecond

	// Resolve target pane ID upfront so we can subscribe to its events directly.
	req.Target = m.preResolveAgentPredicate(req.Target)
	m.mu.RLock()
	initWS, initPane, err := m.resolveTargetLocked(req.Target)
	if err != nil {
		m.mu.RUnlock()
		return daemon.MuxWaitResponse{}, err
	}
	initWSID := initWS.ID
	targetPaneID := initPane.ID
	targetSpec := fmt.Sprintf("%%%d", targetPaneID)
	m.mu.RUnlock()

	evCh, unsub := m.events.Subscribe(targetPaneID, 64)
	defer unsub()

	start := time.Now()
	deadline := start.Add(timeout)

	lastHash := ""
	lastSeq := uint64(0)
	hasSeq := false
	stableSince := start
	lastFeedAt := start
	sawBusy := false
	sawNewOutput := false

	const afterSendGrace = 180 * time.Millisecond
	const afterSendQuietGrace = 120 * time.Millisecond

	var lastCap daemon.MuxCaptureResponse
	haveCap := false

	ticker := time.NewTicker(fallbackInterval)
	defer ticker.Stop()

	for {
		// Fast-skip CaptureScreen when only matching text and FeedSeq has not advanced.
		needCapture := !haveCap || req.Idle || req.Exit || req.Permission || stableDur > 0
		if !needCapture {
			curSeq := m.paneCurrentSeq(targetPaneID)
			if curSeq == 0 || !hasSeq || curSeq != lastSeq {
				needCapture = true
			}
		}

		if needCapture {
			cap, err := m.muxCapture(daemon.MuxCaptureRequest{
				Target:          targetSpec,
				ScrollbackLines: req.ScrollbackLines,
				LastLines:       req.LastLines,
				JoinWrapped:     req.JoinWrapped,
				LastCommand:     req.LastCommand,
			})
			if err != nil {
				// Terminal panes exiting with code 0 are auto-closed by OnExited;
				// when waiting for --exit, treat pane disappearance as an exit match.
				var ce *daemon.ControlError
				if req.Exit && errors.As(err, &ce) && ce.Code == daemon.CodeControlNotFound {
					resp := daemon.MuxWaitResponse{
						PaneID:      targetPaneID,
						WorkspaceID: initWSID,
						Matched:     true,
						Reason:      "exit",
						ElapsedMs:   time.Since(start).Milliseconds(),
					}
					if req.Capture && haveCap {
						capCopy := lastCap
						capCopy.Exited = true
						resp.Capture = &capCopy
					}
					return resp, nil
				}
				return daemon.MuxWaitResponse{}, err
			}
			lastCap = cap
			haveCap = true
			if cap.FeedSeq > 0 {
				if hasSeq && cap.FeedSeq != lastSeq {
					lastFeedAt = time.Now()
				}
				if req.AfterSend && cap.FeedSeq > req.PreFeedSeq {
					sawNewOutput = true
				}
				lastSeq = cap.FeedSeq
				hasSeq = true
			}
		}

		cap := lastCap
		if cap.Idle != nil && !*cap.Idle {
			sawBusy = true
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
		if !matched && req.Permission && cap.PendingPermissions > 0 {
			matched = true
			reason = "permission"
		}
		if !matched && req.Idle && cap.Idle != nil && *cap.Idle {
			if !req.AfterSend {
				matched = true
				reason = "idle"
			} else {
				// Anti-race gate after `send ... Enter --wait-idle`:
				// 1. OSC 133 command completion incremented CmdSeq -> deterministic!
				// 2. Observed busy -> idle transition -> deterministic!
				// 3. Builtin command with no child fork: wait brief quiet grace after output.
				if cap.CmdSeq > req.PreCmdSeq {
					matched = true
					reason = "idle"
				} else if sawBusy {
					matched = true
					reason = "idle"
				} else if sawNewOutput && time.Since(lastFeedAt) >= afterSendQuietGrace {
					matched = true
					reason = "idle"
				} else if time.Since(start) >= afterSendGrace && !sawNewOutput {
					matched = true
					reason = "idle"
				}
			}
		}
		if !matched && stableDur > 0 {
			if cap.Hash != lastHash {
				lastHash = cap.Hash
				stableSince = time.Now()
			} else if (!req.AfterSend || sawNewOutput || time.Since(start) >= afterSendGrace) && time.Since(stableSince) >= stableDur {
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

		remaining := time.Until(deadline)
		if remaining <= 0 {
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

		waitTimer := time.NewTimer(remaining)
		select {
		case <-evCh:
			waitTimer.Stop()
			// Drain bursty events for this pane so we re-check once per burst.
			for draining := true; draining; {
				select {
				case <-evCh:
				default:
					draining = false
				}
			}
		case <-ticker.C:
			waitTimer.Stop()
		case <-waitTimer.C:
		case <-ctx.Done():
			waitTimer.Stop()
			return daemon.MuxWaitResponse{}, ctx.Err()
		}
	}
}

func (m *WorkspaceManager) paneCurrentSeq(paneID int) uint64 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, ws := range m.workspaces {
		if p := ws.Panes[paneID]; p != nil {
			switch p.Kind {
			case PaneTerminal:
				if t := p.ActiveTerminal(); t != nil && t.Session != nil {
					return t.Session.CurrentFeedSeq()
				}
			case PaneAgent:
				if p.Agent != nil {
					return p.Agent.Revision()
				}
			}
			return 0
		}
	}
	return 0
}

// --- Exec (Stateless Fast Default + Optional --in-pane Real PTY Shell Execution) ---

func (m *WorkspaceManager) muxExec(ctx context.Context, req daemon.MuxExecRequest) (daemon.MuxExecResponse, error) {
	if strings.TrimSpace(req.Command) == "" {
		return daemon.MuxExecResponse{}, invalidControl("command is required")
	}
	if req.InPane {
		return m.muxExecInPane(ctx, req)
	}

	if strings.TrimSpace(req.Target) != "" {
		req.Target = m.preResolveAgentPredicate(req.Target)
	}
	m.mu.RLock()
	var ws *Workspace
	var p *Pane
	var err error
	if strings.TrimSpace(req.Target) != "" {
		ws, p, err = m.resolveTargetLocked(req.Target)
		if err != nil {
			m.mu.RUnlock()
			return daemon.MuxExecResponse{}, err
		}
	} else {
		ws = m.activeWorkspaceLocked()
		if ws == nil {
			m.mu.RUnlock()
			return daemon.MuxExecResponse{}, notFoundControl("no active workspace")
		}
		p = ws.ActivePane()
	}
	cwd := ws.Root
	wsID := ws.ID
	paneID := 0
	if p != nil {
		paneID = p.ID
		if p.Kind == PaneTerminal {
			if t := p.ActiveTerminal(); t != nil {
				if t.Session != nil {
					t.VTMu.Lock()
					if t.Session.CWD != "" {
						cwd = t.Session.CWD
					} else if t.Dir != "" {
						cwd = t.Dir
					}
					t.VTMu.Unlock()
				} else if t.Dir != "" {
					cwd = t.Dir
				}
			}
		}
	}
	muxEnv := m.paneMuxEnvLocked(wsID, paneID)
	m.mu.RUnlock()

	timeout := time.Duration(req.TimeoutMs) * time.Millisecond
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	start := time.Now()
	host := agent.NewLocalHostEnv(cwd, false, true)
	host.ExtraEnv = muxEnv
	res, err := host.RunHostCommand(ctx, agent.CommandRequest{
		Command: req.Command,
		CWD:     cwd,
		Timeout: timeout,
	}, nil)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return daemon.MuxExecResponse{}, &daemon.ControlError{
				Code:    daemon.CodeControlTimeout,
				Message: "mux exec timed out",
			}
		}
		return daemon.MuxExecResponse{}, invalidControl(err.Error())
	}
	return daemon.MuxExecResponse{
		PaneID:      paneID,
		WorkspaceID: wsID,
		ExitCode:    res.ExitCode,
		Output:      res.Output,
		ElapsedMs:   time.Since(start).Milliseconds(),
		InPane:      false,
	}, nil
}

func (m *WorkspaceManager) muxExecInPane(ctx context.Context, req daemon.MuxExecRequest) (daemon.MuxExecResponse, error) {
	timeout := time.Duration(req.TimeoutMs) * time.Millisecond
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	start := time.Now()
	deadline := start.Add(timeout)

	if strings.TrimSpace(req.Target) != "" {
		req.Target = m.preResolveAgentPredicate(req.Target)
	}
	m.mu.Lock()
	var ws *Workspace
	var p *Pane
	var err error
	created := false
	if strings.TrimSpace(req.Target) != "" {
		ws, p, err = m.resolveTargetLocked(req.Target)
		if err != nil {
			if !req.Create {
				m.mu.Unlock()
				return daemon.MuxExecResponse{}, err
			}
			ws = m.activeWorkspaceLocked()
			if ws == nil {
				m.mu.Unlock()
				return daemon.MuxExecResponse{}, notFoundControl("no active workspace")
			}
			p = m.splitPaneLocked(ws, ws.ActivePane(), SplitHorizontal, PaneTerminal, 0.50)
			created = true
		}
	} else {
		ws = m.activeWorkspaceLocked()
		if ws == nil {
			m.mu.Unlock()
			return daemon.MuxExecResponse{}, notFoundControl("no active workspace")
		}
		p = ws.FindPaneByKindAny(PaneTerminal)
		if p == nil && req.Create {
			p = m.splitPaneLocked(ws, ws.ActivePane(), SplitHorizontal, PaneTerminal, 0.50)
			created = true
		}
		if p == nil {
			m.mu.Unlock()
			return daemon.MuxExecResponse{}, notFoundControl("no terminal pane found (pass --create to open one)")
		}
	}
	if p.Kind != PaneTerminal {
		if req.Create {
			p = m.splitPaneLocked(ws, p, SplitHorizontal, PaneTerminal, 0.50)
			created = true
		} else {
			m.mu.Unlock()
			return daemon.MuxExecResponse{}, invalidControl(fmt.Sprintf("pane %%%d is %s, not a terminal pane", p.ID, p.Kind))
		}
	}
	t := p.ActiveTerminal()
	if t == nil || t.Session == nil || t.Exited {
		m.mu.Unlock()
		return daemon.MuxExecResponse{}, invalidControl("target terminal pane has no running shell")
	}
	sess := t.Session
	paneID := p.ID
	wsID := ws.ID
	m.mu.Unlock()

	if created {
		m.emitChange()
		// Wait briefly for the newly spawned shell's startup scripts to finish and reach prompt.
		initTimeout := min(time.Until(deadline), 3*time.Second)
		if initTimeout > 0 {
			_, _ = m.muxWait(ctx, daemon.MuxWaitRequest{
				Target:    fmt.Sprintf("%%%d", paneID),
				Idle:      true,
				TimeoutMs: int(initTimeout / time.Millisecond),
			})
		}
	}

	if !sess.IsShellIdle() {
		return daemon.MuxExecResponse{}, busyControl(fmt.Sprintf("terminal pane %%%d is busy; wait for idle or target another pane", paneID))
	}

	tok := randomHexToken(6)
	startMarker := "__DODO_S_" + tok + "__"
	endPrefix := "__DODO_E_" + tok + ":"
	endRe := regexp.MustCompile(`^__DODO_E_` + tok + `:(-?[0-9]+)__$`)

	wrapped := fmt.Sprintf(" printf '\\n%s\\n'; { %s\n}; __dodo_ec=$?; printf '\\n%s%%d__\\n' \"$__dodo_ec\"", startMarker, req.Command, endPrefix)

	evCh, unsub := m.events.Subscribe(paneID, 64)
	defer unsub()

	if err := sess.SendInput(wrapped, terminal.InputOptions{Submit: true, AllowUnbracketedMultiline: true}); err != nil {
		return daemon.MuxExecResponse{}, invalidControl(err.Error())
	}

	targetSpec := fmt.Sprintf("%%%d", paneID)
	ticker := time.NewTicker(40 * time.Millisecond)
	defer ticker.Stop()

	var lastCap daemon.MuxCaptureResponse
	haveCap := false
	for {
		cap, err := m.muxCapture(daemon.MuxCaptureRequest{
			Target:          targetSpec,
			ScrollbackLines: 2000,
			JoinWrapped:     true,
		})
		if err != nil {
			// If the command exited the shell itself with code 0, OnExited auto-closes the pane.
			var ce *daemon.ControlError
			if errors.As(err, &ce) && ce.Code == daemon.CodeControlNotFound {
				var out string
				if haveCap {
					out = extractOutputAfterMarker(lastCap.Lines, startMarker)
				}
				return daemon.MuxExecResponse{
					PaneID:      paneID,
					WorkspaceID: wsID,
					ExitCode:    0,
					Output:      out,
					ElapsedMs:   time.Since(start).Milliseconds(),
					InPane:      true,
				}, nil
			}
			return daemon.MuxExecResponse{}, err
		}
		lastCap = cap
		haveCap = true
		// Scan from bottom up to find exact endMarker line and matching startMarker line.
		endIdx := -1
		exitCode := 0
		for i := len(cap.Lines) - 1; i >= 0; i-- {
			line := strings.TrimSpace(cap.Lines[i])
			if m := endRe.FindStringSubmatch(line); len(m) == 2 {
				endIdx = i
				exitCode, _ = strconv.Atoi(m[1])
				break
			}
		}
		if endIdx >= 0 {
			startIdx := -1
			for i := endIdx - 1; i >= 0; i-- {
				if strings.TrimSpace(cap.Lines[i]) == startMarker {
					startIdx = i
					break
				}
			}
			var outLines []string
			if startIdx >= 0 && startIdx+1 <= endIdx {
				outLines = cap.Lines[startIdx+1 : endIdx]
				// Strip the single trailing blank line caused by the `\n` prefix
				// before endMarker when the command already ended with a newline.
				if len(outLines) > 0 && outLines[len(outLines)-1] == "" {
					outLines = outLines[:len(outLines)-1]
				}
			}
			return daemon.MuxExecResponse{
				PaneID:      paneID,
				WorkspaceID: wsID,
				ExitCode:    exitCode,
				Output:      strings.Join(outLines, "\n"),
				ElapsedMs:   time.Since(start).Milliseconds(),
				InPane:      true,
			}, nil
		}
		if cap.Exited {
			return daemon.MuxExecResponse{
				PaneID:      paneID,
				WorkspaceID: wsID,
				ExitCode:    cap.ExitCode,
				Output:      extractOutputAfterMarker(cap.Lines, startMarker),
				ElapsedMs:   time.Since(start).Milliseconds(),
				InPane:      true,
			}, nil
		}

		remaining := time.Until(deadline)
		if remaining <= 0 {
			return daemon.MuxExecResponse{}, &daemon.ControlError{
				Code:    daemon.CodeControlTimeout,
				Message: "mux exec --in-pane timed out",
			}
		}
		waitTimer := time.NewTimer(remaining)
		select {
		case <-evCh:
			waitTimer.Stop()
			for draining := true; draining; {
				select {
				case <-evCh:
				default:
					draining = false
				}
			}
		case <-ticker.C:
			waitTimer.Stop()
		case <-waitTimer.C:
		case <-ctx.Done():
			waitTimer.Stop()
			return daemon.MuxExecResponse{}, ctx.Err()
		}
	}
}

func extractOutputAfterMarker(lines []string, startMarker string) string {
	for i := len(lines) - 1; i >= 0; i-- {
		if strings.TrimSpace(lines[i]) == startMarker {
			if i+1 < len(lines) {
				return strings.Join(lines[i+1:], "\n")
			}
			return ""
		}
	}
	return ""
}

func randomHexToken(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// --- Split ---

func (m *WorkspaceManager) muxSplit(req daemon.MuxSplitRequest) (daemon.MuxSplitResponse, error) {
	axis := SplitHorizontal
	if strings.EqualFold(strings.TrimSpace(req.Axis), "vertical") {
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
	ratio := req.Ratio
	if ratio <= 0 {
		ratio = 0.50
	}

	req.Target = m.preResolveAgentPredicate(req.Target)
	m.mu.Lock()
	ws, target, err := m.resolveTargetLocked(req.Target)
	if err != nil {
		m.mu.Unlock()
		return daemon.MuxSplitResponse{}, err
	}
	spawnDir := strings.TrimSpace(req.Dir)
	if spawnDir != "" {
		if !filepath.IsAbs(spawnDir) {
			spawnDir = filepath.Join(ws.Root, spawnDir)
		}
		spawnDir = filepath.Clean(spawnDir)
		st, statErr := os.Stat(spawnDir)
		if statErr != nil || !st.IsDir() {
			m.mu.Unlock()
			return daemon.MuxSplitResponse{}, invalidControl(fmt.Sprintf("invalid directory %q", req.Dir))
		}
	}
	tab := target.tab
	prevActive := tab.ActivePaneID
	p := m.splitPaneWithOptsLocked(ws, target, axis, kind, ratio, req.Before, terminalSpawnOpts{
		Dir:   spawnDir,
		Title: strings.TrimSpace(req.Title),
		Cmd:   strings.TrimSpace(req.Cmd),
	})
	if req.Focus != nil && !*req.Focus {
		tab.ActivePaneID = prevActive
	}
	info, meta := m.paneInfoLocked(ws, p)
	m.mu.Unlock()

	if meta != nil {
		insp := terminal.InspectSnapshot(*meta)
		info.Foreground = insp.Foreground
		if insp.Agent != "" {
			info.DetectedAgent = &daemon.MuxAgentBadge{ID: insp.Agent, Name: insp.AgentName}
		}
	}
	m.emitChange()
	return daemon.MuxSplitResponse{Pane: info}, nil
}

// --- New Workspace ---

func (m *WorkspaceManager) muxNewWorkspace(ctx context.Context, req daemon.MuxNewWorkspaceRequest) (daemon.MuxNewWorkspaceResponse, error) {
	kind := PaneAgent
	if req.Kind != "" {
		k, ok := NormalizePaneKind(strings.ToLower(strings.TrimSpace(req.Kind)))
		if !ok {
			return daemon.MuxNewWorkspaceResponse{}, invalidControl("unknown pane kind " + req.Kind)
		}
		kind = k
	}
	var ws *Workspace
	var err error
	if strings.TrimSpace(req.Worktree) != "" {
		ws, _, err = m.CreateWorktreeWorkspace(ctx, req.Worktree, "", kind)
		if err != nil {
			return daemon.MuxNewWorkspaceResponse{}, invalidControl(err.Error())
		}
		if title := strings.TrimSpace(req.Title); title != "" {
			m.RenameWorkspace(ws.ID, title)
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
	wi, tasks := m.wsInfoWithInspectLocked(ws)
	m.mu.RUnlock()
	applyInspectTasks([]*daemon.MuxWorkspaceInfo{&wi}, tasks)
	return daemon.MuxNewWorkspaceResponse{Workspace: wi}, nil
}

// --- Focus / Zoom / Resize / Layout ---

func (m *WorkspaceManager) muxFocus(req daemon.MuxTargetRequest) (daemon.MuxOKResponse, error) {
	req.Target = m.preResolveAgentPredicate(req.Target)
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
	tabID := 0
	if ws.WorkspaceTab != nil {
		tabID = ws.WorkspaceTab.ID
	}
	m.mu.Unlock()
	m.emitChange()
	return daemon.MuxOKResponse{OK: true, WorkspaceID: wsID, TabID: tabID, PaneID: paneID}, nil
}

func (m *WorkspaceManager) muxZoom(req daemon.MuxZoomRequest) (daemon.MuxZoomResponse, error) {
	req.Target = m.preResolveAgentPredicate(req.Target)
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
	req.Target = m.preResolveAgentPredicate(req.Target)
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
	tab := ws.WorkspaceTab
	if strings.TrimSpace(req.Tab) != "" {
		tab = m.findTabInWorkspaceLocked(ws, req.Tab)
		if tab == nil {
			m.mu.Unlock()
			return daemon.MuxOKResponse{}, notFoundControl("tab " + req.Tab + " not found")
		}
	}
	node, err := BuildPresetLayout(tab.Layout.LeafIDs(), preset)
	if err != nil {
		m.mu.Unlock()
		return daemon.MuxOKResponse{}, invalidControl(err.Error())
	}
	tab.Layout = node
	tab.ZoomedPaneID = 0
	wsID, tabID := ws.ID, tab.ID
	m.mu.Unlock()
	m.emitChange()
	return daemon.MuxOKResponse{OK: true, WorkspaceID: wsID, TabID: tabID}, nil
}

// --- Kill Pane / Kill Workspace (with Busy Safety Guard) ---

func (m *WorkspaceManager) muxKillPane(req daemon.MuxTargetRequest) (daemon.MuxOKResponse, error) {
	req.Target = m.preResolveAgentPredicate(req.Target)
	m.mu.Lock()
	ws, p, err := m.resolveTargetLocked(req.Target)
	if err != nil {
		m.mu.Unlock()
		return daemon.MuxOKResponse{}, err
	}
	if !req.Force {
		if busy, reason := paneBusyForMuxLocked(p); busy {
			m.mu.Unlock()
			return daemon.MuxOKResponse{}, busyControl(reason)
		}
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

func (m *WorkspaceManager) muxKillWorkspace(ctx context.Context, req daemon.MuxTargetRequest) (daemon.MuxOKResponse, error) {
	m.mu.Lock()
	ws := m.findWorkspaceByTargetLocked(req.Target)
	if ws == nil {
		m.mu.Unlock()
		return daemon.MuxOKResponse{}, notFoundControl("workspace not found")
	}
	if !req.Force {
		for _, p := range ws.Panes {
			if busy, reason := paneBusyForMuxLocked(p); busy {
				m.mu.Unlock()
				return daemon.MuxOKResponse{}, busyControl(reason)
			}
		}
	}
	wsID := ws.ID
	isWT := ws.IsWorktree
	wtRoot := ws.Root
	m.mu.Unlock()

	if err := m.CloseWorkspace(wsID); err != nil {
		return daemon.MuxOKResponse{}, invalidControl(err.Error())
	}
	msg := ""
	if req.RemoveWorktree && isWT {
		if err := m.RemoveWorktree(ctx, wtRoot, nil); err != nil {
			msg = err.Error()
		} else {
			msg = "worktree removed: " + wtRoot
		}
	}
	return daemon.MuxOKResponse{OK: true, WorkspaceID: wsID, Message: msg}, nil
}

// --- Hide / Show / Toggle (Dodo Keep-Alive Companion Feature) ---

func (m *WorkspaceManager) muxHide(req daemon.MuxTargetRequest) (daemon.MuxOKResponse, error) {
	req.Target = m.preResolveAgentPredicate(req.Target)
	m.mu.Lock()
	ws, p, err := m.resolveTargetLocked(req.Target)
	if err != nil {
		m.mu.Unlock()
		return daemon.MuxOKResponse{}, err
	}
	if err := m.hidePaneLocked(p); err != nil {
		m.mu.Unlock()
		return daemon.MuxOKResponse{}, invalidControl(err.Error())
	}
	wsID, paneID := ws.ID, p.ID
	m.mu.Unlock()
	m.emitChange()
	return daemon.MuxOKResponse{OK: true, WorkspaceID: wsID, PaneID: paneID}, nil
}

func (m *WorkspaceManager) muxShow(req daemon.MuxTargetRequest) (daemon.MuxOKResponse, error) {
	req.Target = m.preResolveAgentPredicate(req.Target)
	m.mu.Lock()
	ws, p, err := m.resolveTargetLocked(req.Target)
	if err != nil {
		m.mu.Unlock()
		return daemon.MuxOKResponse{}, err
	}
	m.focusPaneLocked(ws, p)
	wsID, paneID := ws.ID, p.ID
	m.mu.Unlock()
	m.emitChange()
	return daemon.MuxOKResponse{OK: true, WorkspaceID: wsID, PaneID: paneID}, nil
}

func (m *WorkspaceManager) muxToggle(req daemon.MuxToggleRequest) (daemon.MuxOKResponse, error) {
	kind, ok := NormalizePaneKind(strings.ToLower(strings.TrimSpace(req.Kind)))
	if !ok {
		return daemon.MuxOKResponse{}, invalidControl("unknown pane kind " + req.Kind)
	}
	m.mu.Lock()
	ws := m.findWorkspaceByTargetLocked(req.Workspace)
	if ws == nil {
		m.mu.Unlock()
		return daemon.MuxOKResponse{}, notFoundControl("workspace not found")
	}
	var msg string
	var paneID int
	if p := ws.FindPaneByKind(kind); p != nil && len(ws.Layout.LeafIDs()) > 1 {
		paneID = p.ID
		if err := m.hidePaneLocked(p); err != nil {
			m.mu.Unlock()
			return daemon.MuxOKResponse{}, invalidControl(err.Error())
		}
		msg = "hidden"
	} else {
		p := m.openKindLocked(ws, kind)
		paneID = p.ID
		msg = "shown"
	}
	wsID := ws.ID
	m.mu.Unlock()
	m.emitChange()
	return daemon.MuxOKResponse{OK: true, WorkspaceID: wsID, PaneID: paneID, Message: msg}, nil
}

// --- Tabs (3-Tier Model Parity) ---

func (m *WorkspaceManager) muxNewTab(req daemon.MuxNewTabRequest) (daemon.MuxNewTabResponse, error) {
	kind := PaneAgent
	if req.Kind != "" {
		k, ok := NormalizePaneKind(strings.ToLower(strings.TrimSpace(req.Kind)))
		if !ok {
			return daemon.MuxNewTabResponse{}, invalidControl("unknown pane kind " + req.Kind)
		}
		kind = k
	}
	m.mu.Lock()
	ws := m.findWorkspaceByTargetLocked(req.Workspace)
	if ws == nil {
		m.mu.Unlock()
		return daemon.MuxNewTabResponse{}, notFoundControl("workspace not found")
	}
	prevTab := ws.WorkspaceTab
	p := m.newWorkspaceTabLocked(ws, kind)
	tab := p.tab
	if title := strings.TrimSpace(req.Title); title != "" {
		tab.Title = title
	}
	if req.Focus != nil && !*req.Focus && prevTab != nil {
		ws.WorkspaceTab = prevTab
	}
	paneInfo, meta := m.paneInfoLocked(ws, p)
	tabIdx := len(ws.tabs)
	tabInfo := daemon.MuxTabInfo{
		ID:           tab.ID,
		WorkspaceID:  ws.ID,
		Index:        tabIdx,
		Title:        tabTitleLocked(ws, tab),
		Active:       tab == ws.WorkspaceTab,
		ActivePaneID: tab.ActivePaneID,
		ZoomedPaneID: tab.ZoomedPaneID,
		PaneCount:    len(tab.allPaneIDs()),
		HiddenCount:  len(tab.Hidden),
	}
	m.mu.Unlock()

	if meta != nil {
		insp := terminal.InspectSnapshot(*meta)
		paneInfo.Foreground = insp.Foreground
		if insp.Agent != "" {
			paneInfo.DetectedAgent = &daemon.MuxAgentBadge{ID: insp.Agent, Name: insp.AgentName}
		}
	}
	m.emitChange()
	return daemon.MuxNewTabResponse{Tab: tabInfo, Pane: paneInfo}, nil
}

func (m *WorkspaceManager) muxListTabs(req daemon.MuxListTabsRequest) (daemon.MuxListTabsResponse, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	ws := m.findWorkspaceByTargetLocked(req.Workspace)
	if ws == nil {
		return daemon.MuxListTabsResponse{}, notFoundControl("workspace not found")
	}
	return daemon.MuxListTabsResponse{
		WorkspaceID: ws.ID,
		Tabs:        m.wsTabsInfoLocked(ws),
	}, nil
}

func (m *WorkspaceManager) muxSwitchTab(req daemon.MuxSwitchTabRequest) (daemon.MuxOKResponse, error) {
	m.mu.Lock()
	ws := m.findWorkspaceByTargetLocked(req.Workspace)
	if ws == nil {
		m.mu.Unlock()
		return daemon.MuxOKResponse{}, notFoundControl("workspace not found")
	}
	tab := m.findTabInWorkspaceLocked(ws, req.Tab)
	if tab == nil {
		m.mu.Unlock()
		return daemon.MuxOKResponse{}, notFoundControl("tab " + req.Tab + " not found")
	}
	m.activeWSID = ws.ID
	ws.WorkspaceTab = tab
	wsID, tabID, paneID := ws.ID, tab.ID, tab.ActivePaneID
	m.mu.Unlock()
	m.emitChange()
	return daemon.MuxOKResponse{OK: true, WorkspaceID: wsID, TabID: tabID, PaneID: paneID}, nil
}

func (m *WorkspaceManager) muxRenameTab(req daemon.MuxRenameRequest) (daemon.MuxOKResponse, error) {
	m.mu.Lock()
	ws := m.findWorkspaceByTargetLocked(req.Workspace)
	if ws == nil {
		m.mu.Unlock()
		return daemon.MuxOKResponse{}, notFoundControl("workspace not found")
	}
	tab := m.findTabInWorkspaceLocked(ws, req.Tab)
	if tab == nil {
		m.mu.Unlock()
		return daemon.MuxOKResponse{}, notFoundControl("tab " + req.Tab + " not found")
	}
	tab.Title = strings.TrimSpace(req.Title)
	wsID, tabID := ws.ID, tab.ID
	m.mu.Unlock()
	m.emitChange()
	return daemon.MuxOKResponse{OK: true, WorkspaceID: wsID, TabID: tabID}, nil
}

func (m *WorkspaceManager) muxKillTab(req daemon.MuxKillTabRequest) (daemon.MuxOKResponse, error) {
	m.mu.Lock()
	ws := m.findWorkspaceByTargetLocked(req.Workspace)
	if ws == nil {
		m.mu.Unlock()
		return daemon.MuxOKResponse{}, notFoundControl("workspace not found")
	}
	tab := m.findTabInWorkspaceLocked(ws, req.Tab)
	if tab == nil {
		m.mu.Unlock()
		return daemon.MuxOKResponse{}, notFoundControl("tab " + req.Tab + " not found")
	}
	if !req.Force {
		for _, id := range tab.allPaneIDs() {
			if busy, reason := paneBusyForMuxLocked(ws.Panes[id]); busy {
				m.mu.Unlock()
				return daemon.MuxOKResponse{}, busyControl(reason)
			}
		}
	}
	wsID, tabID := ws.ID, tab.ID
	m.mu.Unlock()
	if err := m.CloseWorkspaceTab(wsID, tabID); err != nil {
		return daemon.MuxOKResponse{}, invalidControl(err.Error())
	}
	return daemon.MuxOKResponse{OK: true, WorkspaceID: wsID, TabID: tabID}, nil
}

// --- Rename Workspace / Rename Pane / Respawn Pane / Swap Pane ---

func (m *WorkspaceManager) muxRenameWorkspace(req daemon.MuxRenameRequest) (daemon.MuxOKResponse, error) {
	target := req.Workspace
	if target == "" {
		target = req.Target
	}
	m.mu.Lock()
	ws := m.findWorkspaceByTargetLocked(target)
	if ws == nil {
		m.mu.Unlock()
		return daemon.MuxOKResponse{}, notFoundControl("workspace not found")
	}
	ws.Title = strings.TrimSpace(req.Title)
	wsID := ws.ID
	m.mu.Unlock()
	m.emitChange()
	return daemon.MuxOKResponse{OK: true, WorkspaceID: wsID}, nil
}

func (m *WorkspaceManager) muxRenamePane(req daemon.MuxRenameRequest) (daemon.MuxOKResponse, error) {
	req.Target = m.preResolveAgentPredicate(req.Target)
	m.mu.Lock()
	ws, p, err := m.resolveTargetLocked(req.Target)
	if err != nil {
		m.mu.Unlock()
		return daemon.MuxOKResponse{}, err
	}
	if p.Kind != PaneTerminal {
		m.mu.Unlock()
		return daemon.MuxOKResponse{}, invalidControl("only terminal panes support custom titles")
	}
	t := p.ActiveTerminal()
	if t == nil {
		m.mu.Unlock()
		return daemon.MuxOKResponse{}, invalidControl("terminal pane has no active tab")
	}
	title := strings.TrimSpace(req.Title)
	if title == "" {
		t.CustomTitle = false
		if t.Session != nil {
			t.VTMu.Lock()
			if t.Session.Title != "" {
				t.Title = t.Session.Title
			}
			t.VTMu.Unlock()
		}
	} else {
		t.Title = title
		t.CustomTitle = true
	}
	wsID, paneID := ws.ID, p.ID
	m.mu.Unlock()
	m.emitChange()
	return daemon.MuxOKResponse{OK: true, WorkspaceID: wsID, PaneID: paneID}, nil
}

func (m *WorkspaceManager) muxRespawnPane(req daemon.MuxTargetRequest) (daemon.MuxOKResponse, error) {
	req.Target = m.preResolveAgentPredicate(req.Target)
	m.mu.Lock()
	ws, p, err := m.resolveTargetLocked(req.Target)
	if err != nil {
		m.mu.Unlock()
		return daemon.MuxOKResponse{}, err
	}
	if p.Kind != PaneTerminal {
		m.mu.Unlock()
		return daemon.MuxOKResponse{}, invalidControl("respawn-pane only supports terminal panes")
	}
	if !req.Force {
		if busy, reason := paneBusyForMuxLocked(p); busy {
			m.mu.Unlock()
			return daemon.MuxOKResponse{}, busyControl(reason)
		}
	}
	var dir, title string
	var oldSess *terminal.Session
	if old := p.ActiveTerminal(); old != nil {
		dir = old.Dir
		if old.CustomTitle {
			title = old.Title
		}
		for i, tab := range p.Terms {
			if tab == old {
				p.Terms = append(p.Terms[:i], p.Terms[i+1:]...)
				oldSess = old.Session
				break
			}
		}
	}
	m.spawnTerminalTabWithOptsLocked(ws, p, terminalSpawnOpts{Dir: dir, Title: title})
	wsID, paneID := ws.ID, p.ID
	m.mu.Unlock()
	if oldSess != nil {
		go oldSess.Close()
	}
	m.emitChange()
	return daemon.MuxOKResponse{OK: true, WorkspaceID: wsID, PaneID: paneID}, nil
}

func (m *WorkspaceManager) muxSwapPane(req daemon.MuxSwapPaneRequest) (daemon.MuxOKResponse, error) {
	if strings.TrimSpace(req.Target) == "" {
		return daemon.MuxOKResponse{}, invalidControl("swap-pane requires a target pane")
	}
	req.Source = m.preResolveAgentPredicate(req.Source)
	req.Target = m.preResolveAgentPredicate(req.Target)
	m.mu.Lock()
	wsA, pA, err := m.resolveTargetLocked(req.Source)
	if err != nil {
		m.mu.Unlock()
		return daemon.MuxOKResponse{}, err
	}
	wsB, pB, err := m.resolveTargetLocked(req.Target)
	if err != nil {
		m.mu.Unlock()
		return daemon.MuxOKResponse{}, err
	}
	if wsA != wsB {
		m.mu.Unlock()
		return daemon.MuxOKResponse{}, invalidControl("cannot swap panes across different workspaces")
	}
	if pA.ID == pB.ID {
		m.mu.Unlock()
		return daemon.MuxOKResponse{OK: true, WorkspaceID: wsA.ID, PaneID: pA.ID}, nil
	}
	m.ensureVisibleLocked(pA)
	m.ensureVisibleLocked(pB)
	leafA := pA.tab.Layout.FindLeaf(pA.ID)
	leafB := pB.tab.Layout.FindLeaf(pB.ID)
	if leafA == nil || leafB == nil {
		m.mu.Unlock()
		return daemon.MuxOKResponse{}, invalidControl("cannot locate panes in layout")
	}
	tabA, tabB := pA.tab, pB.tab
	leafA.PaneID, leafB.PaneID = pB.ID, pA.ID
	pA.tab, pB.tab = tabB, tabA
	if tabA != tabB {
		if tabA.ActivePaneID == pA.ID {
			tabA.ActivePaneID = pB.ID
		}
		if tabB.ActivePaneID == pB.ID {
			tabB.ActivePaneID = pA.ID
		}
		if tabA.ZoomedPaneID == pA.ID {
			tabA.ZoomedPaneID = 0
		}
		if tabB.ZoomedPaneID == pB.ID {
			tabB.ZoomedPaneID = 0
		}
	}
	wsID, paneID := wsA.ID, pA.ID
	m.mu.Unlock()
	m.emitChange()
	return daemon.MuxOKResponse{OK: true, WorkspaceID: wsID, PaneID: paneID}, nil
}

// --- AI-Agent Native Control Plane ---

func (m *WorkspaceManager) muxPermissions(req daemon.MuxPermissionsRequest) (daemon.MuxPermissionsResponse, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []daemon.MuxPermissionInfo
	if strings.TrimSpace(req.Target) != "" {
		ws, p, err := m.resolveTargetLocked(req.Target)
		if err != nil {
			return daemon.MuxPermissionsResponse{}, err
		}
		if p.Agent != nil {
			for _, perm := range p.Agent.Snapshot().Permissions {
				out = append(out, permissionToDTO(ws.ID, p.ID, perm))
			}
		}
		return daemon.MuxPermissionsResponse{Permissions: out}, nil
	}
	for _, ws := range m.workspaces {
		for _, tab := range ws.tabs {
			for _, id := range tab.allPaneIDs() {
				if p := ws.Panes[id]; p != nil && p.Agent != nil {
					for _, perm := range p.Agent.Snapshot().Permissions {
						out = append(out, permissionToDTO(ws.ID, p.ID, perm))
					}
				}
			}
		}
	}
	return daemon.MuxPermissionsResponse{Permissions: out}, nil
}

func (m *WorkspaceManager) muxApprove(req daemon.MuxApproveRequest) (daemon.MuxApproveResponse, error) {
	decision := strings.ToLower(strings.TrimSpace(req.Decision))
	switch decision {
	case "allow", "allow_once", "once", "yes", "y":
		decision = "allow_once"
	case "always", "allow_always":
		decision = "allow_always"
	case "deny", "reject", "no", "n":
		decision = "reject"
	case "cancel":
		decision = "cancel"
	default:
		return daemon.MuxApproveResponse{}, invalidControl("invalid decision " + req.Decision + " (use allow|always|deny|cancel)")
	}

	m.mu.RLock()
	var targetWS *Workspace
	var targetPane *Pane
	var permID string

	if strings.TrimSpace(req.Target) != "" {
		ws, p, err := m.resolveTargetLocked(req.Target)
		if err != nil {
			m.mu.RUnlock()
			return daemon.MuxApproveResponse{}, err
		}
		targetWS, targetPane = ws, p
	} else {
		// Search for matching permission ID or first pending permission across all workspaces.
		for _, ws := range m.workspaces {
			for _, tab := range ws.tabs {
				for _, id := range tab.allPaneIDs() {
					p := ws.Panes[id]
					if p == nil || p.Agent == nil {
						continue
					}
					for _, perm := range p.Agent.Snapshot().Permissions {
						if req.PermissionID == "" || perm.ID == req.PermissionID {
							targetWS, targetPane, permID = ws, p, perm.ID
							break
						}
					}
					if targetPane != nil {
						break
					}
				}
				if targetPane != nil {
					break
				}
			}
			if targetPane != nil {
				break
			}
		}
	}
	if targetPane == nil || targetPane.Agent == nil {
		m.mu.RUnlock()
		return daemon.MuxApproveResponse{}, notFoundControl("no agent pane with pending permission found")
	}
	agentCtrl := targetPane.Agent
	wsID, paneID := targetWS.ID, targetPane.ID
	if permID == "" {
		permID = strings.TrimSpace(req.PermissionID)
		if permID == "" {
			if perms := agentCtrl.Snapshot().Permissions; len(perms) > 0 {
				permID = perms[0].ID
			}
		}
	}
	m.mu.RUnlock()

	if !agentCtrl.ResolvePermission(permID, decision) {
		return daemon.MuxApproveResponse{}, invalidControl("could not resolve permission (not found or allow_always not permitted for high-risk command)")
	}
	return daemon.MuxApproveResponse{
		OK:           true,
		WorkspaceID:  wsID,
		PaneID:       paneID,
		PermissionID: permID,
		Decision:     decision,
	}, nil
}

func (m *WorkspaceManager) muxAgent(ctx context.Context, req daemon.MuxAgentRequest) (daemon.MuxAgentResponse, error) {
	target := strings.TrimSpace(req.Target)
	if target == "" {
		target = "agent"
	}
	m.mu.RLock()
	ws, p, err := m.resolveTargetLocked(target)
	if err != nil {
		m.mu.RUnlock()
		return daemon.MuxAgentResponse{}, err
	}
	if p.Kind != PaneAgent || p.Agent == nil {
		m.mu.RUnlock()
		return daemon.MuxAgentResponse{}, invalidControl(fmt.Sprintf("pane %%%d is not an agent pane", p.ID))
	}
	ag := p.Agent
	wsID, paneID := ws.ID, p.ID
	m.mu.RUnlock()

	op := strings.ToLower(strings.TrimSpace(req.Op))
	resp := daemon.MuxAgentResponse{
		OK:          true,
		WorkspaceID: wsID,
		PaneID:      paneID,
		Op:          op,
	}
	switch op {
	case "cancel":
		ag.Cancel()
		resp.Message = "cancelled"
	case "mode":
		if strings.TrimSpace(req.Value) == "" {
			return daemon.MuxAgentResponse{}, invalidControl("mode value is required (auto|plan|ask|review|bypass)")
		}
		if err := ag.SetMode(strings.TrimSpace(req.Value)); err != nil {
			return daemon.MuxAgentResponse{}, invalidControl(err.Error())
		}
		resp.Mode = ag.Snapshot().Mode
	case "model":
		provID := strings.TrimSpace(req.ProviderID)
		model := strings.TrimSpace(req.Value)
		if provID == "" && strings.Contains(model, "/") {
			if p0, m0, ok := strings.Cut(model, "/"); ok {
				provID, model = strings.TrimSpace(p0), strings.TrimSpace(m0)
			}
		}
		if model == "" {
			return daemon.MuxAgentResponse{}, invalidControl("model value is required (e.g. provider/model or model-id)")
		}
		if provID == "" {
			provID = ag.Snapshot().ProviderID
		}
		if err := ag.SetNativeProviderModel(provID, model); err != nil {
			return daemon.MuxAgentResponse{}, invalidControl(err.Error())
		}
		snap := ag.Snapshot()
		resp.Model = snap.Model
	case "switch":
		if strings.TrimSpace(req.Value) == "" {
			return daemon.MuxAgentResponse{}, invalidControl("agent id is required")
		}
		if err := ag.SwitchAgent(strings.TrimSpace(req.Value)); err != nil {
			return daemon.MuxAgentResponse{}, invalidControl(err.Error())
		}
		resp.AgentID = ag.Snapshot().AgentID
	case "queue":
		if strings.TrimSpace(req.Value) == "" {
			return daemon.MuxAgentResponse{}, invalidControl("queue prompt is required")
		}
		if err := ag.Queue(req.Value, nil, req.FollowUp); err != nil {
			return daemon.MuxAgentResponse{}, invalidControl(err.Error())
		}
		resp.Message = "queued"
	case "clear":
		if err := ag.Clear(); err != nil {
			return daemon.MuxAgentResponse{}, invalidControl(err.Error())
		}
		resp.Message = "cleared"
	case "compact":
		msg, err := ag.CompactWithFocus(ctx, req.Value)
		if err != nil {
			return daemon.MuxAgentResponse{}, invalidControl(err.Error())
		}
		resp.Message = msg
	case "rewind":
		msg, err := ag.RewindTo(ctx, req.Value)
		if err != nil {
			return daemon.MuxAgentResponse{}, invalidControl(err.Error())
		}
		resp.Message = msg
	default:
		return daemon.MuxAgentResponse{}, invalidControl("unknown agent op " + req.Op + " (use cancel|mode|model|switch|queue|clear|compact|rewind)")
	}
	return resp, nil
}

// --- Open File in Files Pane ---

func (m *WorkspaceManager) muxOpen(ctx context.Context, req daemon.MuxOpenRequest) (daemon.MuxOpenResponse, error) {
	if strings.TrimSpace(req.Path) == "" {
		return daemon.MuxOpenResponse{}, invalidControl("file path is required")
	}
	m.mu.Lock()
	var ws *Workspace
	var p *Pane
	if strings.TrimSpace(req.Target) != "" {
		var err error
		ws, p, err = m.resolveTargetLocked(req.Target)
		if err != nil {
			m.mu.Unlock()
			return daemon.MuxOpenResponse{}, err
		}
	} else {
		ws = m.activeWorkspaceLocked()
		if ws == nil {
			m.mu.Unlock()
			return daemon.MuxOpenResponse{}, notFoundControl("no active workspace")
		}
	}
	if p == nil || p.Kind != PaneFiles {
		p = m.openKindLocked(ws, PaneFiles)
	} else {
		m.focusPaneLocked(ws, p)
	}
	fc := p.Files
	if fc == nil {
		fc = ws.Files
	}
	wsID, paneID := ws.ID, p.ID
	m.mu.Unlock()

	if err := fc.OpenFile(ctx, req.Path); err != nil {
		return daemon.MuxOpenResponse{}, invalidControl(err.Error())
	}
	m.emitChange()
	return daemon.MuxOpenResponse{
		OK:          true,
		WorkspaceID: wsID,
		PaneID:      paneID,
		Path:        fc.Snapshot().RelPath,
		Line:        req.Line,
	}, nil
}

// --- Batch RPC ---

func (m *WorkspaceManager) muxBatch(ctx context.Context, req daemon.MuxBatchRequest) (daemon.MuxBatchResponse, error) {
	if len(req.Items) == 0 {
		return daemon.MuxBatchResponse{OK: true, Results: []daemon.MuxBatchResult{}}, nil
	}
	resp := daemon.MuxBatchResponse{
		OK:      true,
		Results: make([]daemon.MuxBatchResult, 0, len(req.Items)),
	}
	for i, item := range req.Items {
		if ctx.Err() != nil {
			return resp, ctx.Err()
		}
		if item.Action == daemon.ActionMuxBatch {
			resp.OK = false
			resp.Results = append(resp.Results, daemon.MuxBatchResult{
				Index:  i,
				Action: item.Action,
				OK:     false,
				Code:   daemon.CodeControlInvalid,
				Error:  "nested mux.batch is not allowed",
			})
			if req.StopOnError {
				break
			}
			continue
		}
		raw, err := m.HandleControlRPC(ctx, item.Action, item.Payload)
		if err != nil {
			resp.OK = false
			code := ""
			var ce *daemon.ControlError
			if errors.As(err, &ce) {
				code = ce.Code
			}
			resp.Results = append(resp.Results, daemon.MuxBatchResult{
				Index:  i,
				Action: item.Action,
				OK:     false,
				Code:   code,
				Error:  err.Error(),
			})
			if req.StopOnError {
				break
			}
			continue
		}
		resp.Results = append(resp.Results, daemon.MuxBatchResult{
			Index:  i,
			Action: item.Action,
			OK:     true,
			Result: raw,
		})
	}
	return resp, nil
}
