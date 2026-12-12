package core

import (
	"context"
	"fmt"
	"strings"

	"dodo/internal/agent/tools"
	"dodo/internal/daemon"
	"dodo/internal/inbox"
)

func (m *WorkspaceManager) workspaceByIDLocked(id int) *Workspace {
	for _, ws := range m.workspaces {
		if ws.ID == id {
			return ws
		}
	}
	return nil
}

// InboxPath returns the backing JSONL file path of the shared inbox (or "" in-memory).
func (m *WorkspaceManager) InboxPath() string {
	if m == nil || m.inbox == nil {
		return ""
	}
	return m.inbox.Path()
}

// PostInbox appends a message to the shared inbox, emits an `inbox.message`
// mux event, and notifies attached UI clients.
func (m *WorkspaceManager) PostInbox(msg inbox.Message) inbox.Message {
	saved, _ := m.postInboxErr(msg)
	return saved
}

func (m *WorkspaceManager) postInboxErr(msg inbox.Message) (inbox.Message, error) {
	if m == nil || m.inbox == nil {
		return msg, fmt.Errorf("shared inbox is unavailable")
	}
	if msg.Workspace == "" && msg.WorkspaceID > 0 {
		m.mu.RLock()
		if ws := m.workspaceByIDLocked(msg.WorkspaceID); ws != nil {
			msg.Workspace = ws.DisplayTitle()
		}
		m.mu.RUnlock()
	}
	saved, err := m.inbox.Post(msg)
	if err != nil {
		return inbox.Message{}, err
	}
	detail := saved.From
	if saved.To != "" && saved.To != "*" {
		detail += "->" + saved.To
	}
	if saved.Kind != "" {
		detail += ":" + saved.Kind
	}
	m.publishEvent(daemon.MuxEvent{
		Type:        "inbox.message",
		WorkspaceID: saved.WorkspaceID,
		PaneID:      saved.PaneID,
		Detail:      detail,
		Text:        saved.Summary(),
	})
	m.emitChange()
	return saved, nil
}

// ListInbox returns inbox messages matching filter in ascending ID order.
func (m *WorkspaceManager) ListInbox(f inbox.Filter) []inbox.Message {
	if m == nil || m.inbox == nil {
		return nil
	}
	return m.inbox.List(f)
}

// AckInbox marks messages as read for reader and notifies attached UI clients.
func (m *WorkspaceManager) AckInbox(reader string, upToID uint64, ids []uint64) int {
	n, _ := m.ackInboxErr(reader, upToID, ids)
	return n
}

func (m *WorkspaceManager) ackInboxErr(reader string, upToID uint64, ids []uint64) (int, error) {
	if m == nil || m.inbox == nil {
		return 0, fmt.Errorf("shared inbox is unavailable")
	}
	n, err := m.inbox.Ack(reader, upToID, ids)
	if err != nil {
		return 0, err
	}
	if n > 0 {
		m.emitChange()
	}
	return n, nil
}

// ClearInbox removes inbox messages (all when workspaceID <= 0, or scoped to workspaceID).
func (m *WorkspaceManager) ClearInbox(workspaceID int) int {
	n, _ := m.clearInboxErr(workspaceID)
	return n
}

func (m *WorkspaceManager) clearInboxErr(workspaceID int) (int, error) {
	if m == nil || m.inbox == nil {
		return 0, fmt.Errorf("shared inbox is unavailable")
	}
	n, err := m.inbox.Clear(workspaceID)
	if err != nil {
		return 0, err
	}
	if n > 0 {
		m.emitChange()
	}
	return n, nil
}

// UnreadInboxCount returns unread messages for reader across all or one workspace.
func (m *WorkspaceManager) UnreadInboxCount(reader string, workspaceID int) int {
	if m == nil || m.inbox == nil {
		return 0
	}
	return m.inbox.UnreadCount(reader, workspaceID)
}

// LatestInboxNotice returns the latest message ID and copy for TUI toast triggers.
func (m *WorkspaceManager) LatestInboxNotice() (uint64, *inbox.Message) {
	if m == nil || m.inbox == nil {
		return 0, nil
	}
	return m.inbox.LatestNotice()
}

// handleAgentInboxTool executes a built-in native agent's Inbox tool request
// through WorkspaceManager so sent messages publish mux events and update TUI.
func (m *WorkspaceManager) handleAgentInboxTool(_ context.Context, wsID, paneID int, agentName string, req tools.InboxRequest) (string, error) {
	if m == nil || m.inbox == nil {
		return "", fmt.Errorf("shared inbox is unavailable")
	}
	if req.Action == "send" {
		body := strings.TrimSpace(req.Message)
		title := strings.TrimSpace(req.Title)
		if body == "" && title == "" {
			return "", fmt.Errorf("Inbox send requires message or title")
		}
		if title == "" {
			title = body
			if nl := strings.IndexByte(title, '\n'); nl >= 0 {
				title = title[:nl]
			}
		}
		from := inbox.NormalizeRecipient(agentName)
		if from == "" {
			from = "dodo"
		}
		saved, err := m.postInboxErr(inbox.Message{
			WorkspaceID: wsID,
			PaneID:      paneID,
			From:        from,
			To:          req.To,
			Kind:        "message",
			Title:       title,
			Body:        body,
		})
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("Posted inbox #%d (%s -> %s): %s", saved.ID, saved.From, saved.To, saved.Summary()), nil
	}
	wsTitle := ""
	m.mu.RLock()
	if ws := m.workspaceByIDLocked(wsID); ws != nil {
		wsTitle = ws.DisplayTitle()
	}
	m.mu.RUnlock()
	out, err := tools.ExecuteInboxRequest(m.inbox, agentName, wsID, wsTitle, paneID, req)
	if err == nil && req.Action == "ack" {
		m.emitChange()
	}
	return out, err
}

// FocusPaneByID switches to the workspace & tab containing paneID and focuses it.
func (m *WorkspaceManager) FocusPaneByID(paneID int) (*Workspace, *Pane) {
	if paneID <= 0 {
		return nil, nil
	}
	m.mu.Lock()
	for _, ws := range m.workspaces {
		if p := ws.Panes[paneID]; p != nil {
			m.focusPaneLocked(ws, p)
			if p.tab != nil {
				p.tab.ZoomedPaneID = 0
			}
			m.mu.Unlock()
			m.emitChange()
			return ws, p
		}
	}
	m.mu.Unlock()
	return nil, nil
}

func (m *WorkspaceManager) muxInbox(req daemon.MuxInboxRequest) (daemon.MuxInboxResponse, error) {
	action := strings.ToLower(strings.TrimSpace(req.Action))
	if action == "" {
		action = "list"
	}
	switch action {
	case "path":
		return daemon.MuxInboxResponse{
			OK:   true,
			Path: m.InboxPath(),
		}, nil

	case "list":
		wsID := 0
		if !req.AllWorkspaces {
			wsID = req.WorkspaceID
			if wsID <= 0 && strings.TrimSpace(req.Target) != "" {
				m.mu.RLock()
				if ws, _, err := m.resolveTargetLocked(req.Target); err == nil && ws != nil {
					wsID = ws.ID
				}
				m.mu.RUnlock()
			}
		}
		reader := strings.TrimSpace(req.Reader)
		f := inbox.Filter{
			WorkspaceID: wsID,
			SinceID:     req.SinceID,
			From:        req.From,
			Kind:        req.Kind,
			Limit:       req.Limit,
		}
		if req.DirectOnly && req.To != "" {
			f.DirectTo = req.To
		} else if req.To != "" {
			f.To = req.To
		}
		if req.UnreadOnly {
			if reader == "" {
				if req.To != "" && req.To != "*" {
					reader = req.To
				} else {
					reader = "human"
				}
			}
			f.UnreadFor = reader
		}
		msgs := m.ListInbox(f)
		unreadReader := reader
		if unreadReader == "" {
			unreadReader = "human"
		}
		return daemon.MuxInboxResponse{
			OK:       true,
			Path:     m.InboxPath(),
			Messages: msgs,
			Unread:   m.UnreadInboxCount(unreadReader, wsID),
		}, nil

	case "send":
		body := strings.TrimSpace(req.Body)
		title := strings.TrimSpace(req.Title)
		if body == "" && title == "" {
			return daemon.MuxInboxResponse{}, invalidControl("inbox send requires title or body")
		}
		if title == "" {
			title = body
			if nl := strings.IndexByte(title, '\n'); nl >= 0 {
				title = title[:nl]
			}
		}
		wsID := req.WorkspaceID
		wsTitle := ""
		paneID := 0
		m.mu.RLock()
		if strings.TrimSpace(req.Target) != "" {
			if ws, p, err := m.resolveTargetLocked(req.Target); err == nil && ws != nil {
				if wsID <= 0 {
					wsID = ws.ID
					wsTitle = ws.DisplayTitle()
					if p != nil {
						paneID = p.ID
					}
				} else if ws.ID == wsID {
					wsTitle = ws.DisplayTitle()
					if p != nil {
						paneID = p.ID
					}
				}
			}
		}
		if wsID == 0 {
			if ws := m.activeWorkspaceLocked(); ws != nil {
				wsID = ws.ID
				wsTitle = ws.DisplayTitle()
				if paneID == 0 {
					if p := ws.ActivePane(); p != nil {
						paneID = p.ID
					}
				}
			}
		} else if wsTitle == "" {
			if ws := m.workspaceByIDLocked(wsID); ws != nil {
				wsTitle = ws.DisplayTitle()
			}
		}
		m.mu.RUnlock()

		from := strings.TrimSpace(req.From)
		if from == "" {
			from = "external"
		}
		kind := strings.TrimSpace(req.Kind)
		if kind == "" {
			kind = "message"
		}
		saved, err := m.postInboxErr(inbox.Message{
			WorkspaceID: wsID,
			Workspace:   wsTitle,
			PaneID:      paneID,
			From:        from,
			To:          req.To,
			Kind:        kind,
			Event:       req.Event,
			Title:       title,
			Body:        body,
			FilePath:    req.FilePath,
		})
		if err != nil {
			return daemon.MuxInboxResponse{}, err
		}
		return daemon.MuxInboxResponse{
			OK:       true,
			Path:     m.InboxPath(),
			Message:  &saved,
			Affected: 1,
		}, nil

	case "ack":
		reader := strings.TrimSpace(req.Reader)
		if reader == "" {
			reader = "human"
		}
		n, err := m.ackInboxErr(reader, req.UpToID, req.IDs)
		if err != nil {
			return daemon.MuxInboxResponse{}, err
		}
		return daemon.MuxInboxResponse{
			OK:       true,
			Path:     m.InboxPath(),
			Affected: n,
			Unread:   m.UnreadInboxCount(reader, req.WorkspaceID),
		}, nil

	case "clear":
		if req.AllWorkspaces {
			n, err := m.clearInboxErr(0)
			if err != nil {
				return daemon.MuxInboxResponse{}, err
			}
			return daemon.MuxInboxResponse{
				OK:       true,
				Path:     m.InboxPath(),
				Affected: n,
			}, nil
		}
		wsID := req.WorkspaceID
		if wsID <= 0 && strings.TrimSpace(req.Target) != "" {
			m.mu.RLock()
			ws, _, err := m.resolveTargetLocked(req.Target)
			m.mu.RUnlock()
			if err != nil {
				return daemon.MuxInboxResponse{}, err
			}
			if ws != nil {
				wsID = ws.ID
			}
		}
		if wsID <= 0 {
			m.mu.RLock()
			if ws := m.activeWorkspaceLocked(); ws != nil {
				wsID = ws.ID
			}
			m.mu.RUnlock()
		}
		if wsID <= 0 {
			return daemon.MuxInboxResponse{}, invalidControl("cannot determine workspace to clear; specify --workspace or pass --all")
		}
		n, err := m.clearInboxErr(wsID)
		if err != nil {
			return daemon.MuxInboxResponse{}, err
		}
		return daemon.MuxInboxResponse{
			OK:       true,
			Path:     m.InboxPath(),
			Affected: n,
		}, nil

	default:
		return daemon.MuxInboxResponse{}, invalidControl(fmt.Sprintf("unknown inbox action %q (expected list|send|ack|clear|path)", req.Action))
	}
}
