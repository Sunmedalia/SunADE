package core

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"

	"dodo/internal/agent/harness"
	"dodo/internal/config"
	"dodo/internal/daemon"
	"dodo/internal/inbox"
)

// ExternalAgentStatus tracks live lifecycle telemetry reported by an external
// CLI agent (e.g. Claude Code, Codex, Gemini CLI, OpenCode) running inside a
// terminal pane via `dodo hook` / `dodo mux hook`.
type ExternalAgentStatus struct {
	Agent     string    `json:"agent"`
	State     string    `json:"state"` // "running" | "permission" | "completed" | "idle" | "error"
	Tool      string    `json:"tool,omitempty"`
	Message   string    `json:"message,omitempty"`
	SessionID string    `json:"sessionId,omitempty"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// ExternalHookClassification maps a raw external agent event name + optional
// payload into dodo's canonical state, internal hook event, and side effects.
type ExternalHookClassification struct {
	State         string // "running" | "permission" | "completed" | "idle" | "error" | "clear"
	DodoEvent     string // optional "PreToolUse" | "PostToolUse" | "PostEdit" | "Stop"
	RefreshDiff   bool
	PostInbox     bool
	InboxKind     string // "permission" | "done" | "error" | "hook"
	InjectContext bool   // true on turn-start hooks (UserPromptSubmit / BeforeAgent) to deliver direct unread inbox context
}

// ClassifyExternalHookEvent normalizes event names from Claude Code, Codex,
// Gemini CLI, OpenCode, and generic scripts into dodo's unified state model.
func ClassifyExternalHookEvent(event, tool, message string, payload map[string]any) ExternalHookClassification {
	ev := strings.ToLower(strings.TrimSpace(event))
	ev = strings.ReplaceAll(ev, "-", "_")
	lowTool := strings.ToLower(strings.TrimSpace(tool))
	lowMsg := strings.ToLower(strings.TrimSpace(message))

	isEditTool := lowTool == "edit" || lowTool == "write" || lowTool == "multiedit" ||
		lowTool == "notebookedit" || lowTool == "write_file" || lowTool == "replace" ||
		lowTool == "patch" || lowTool == "apply_patch" || lowTool == "edit_file" ||
		lowTool == "write_to_file" || lowTool == "replace_file_content" || lowTool == "multi_replace_file_content"

	switch ev {
	case "clear", "reset", "session_end", "sessionend":
		return ExternalHookClassification{State: "clear"}

	case "pretooluse", "pre_tool_use", "pre_tool", "beforetool", "before_tool":
		return ExternalHookClassification{State: "running", DodoEvent: "PreToolUse"}

	case "postedit", "post_edit":
		return ExternalHookClassification{State: "running", DodoEvent: "PostEdit", RefreshDiff: true}

	case "posttooluse", "post_tool_use", "post_tool", "aftertool", "after_tool":
		if payload != nil {
			if errStr, ok := payload["error"].(string); ok && strings.TrimSpace(errStr) != "" {
				return ExternalHookClassification{State: "error", PostInbox: true, InboxKind: "error"}
			}
		}
		c := ExternalHookClassification{State: "running", DodoEvent: "PostToolUse"}
		if isEditTool {
			c.RefreshDiff = true
		}
		return c

	case "posttoolusefailure", "post_tool_use_failure", "tool_error", "error", "failed", "failure":
		return ExternalHookClassification{State: "error", PostInbox: true, InboxKind: "error"}

	case "permissionrequest", "permission_request", "permission", "ask", "waiting_permission", "approval":
		return ExternalHookClassification{State: "permission", PostInbox: true, InboxKind: "permission"}

	case "notification", "notify":
		nt := ""
		if payload != nil {
			if s, ok := payload["notification_type"].(string); ok {
				nt = strings.ToLower(strings.TrimSpace(s))
			}
			if nt == "" {
				if s, ok := payload["type"].(string); ok {
					nt = strings.ToLower(strings.TrimSpace(s))
				}
			}
		}
		switch {
		case strings.Contains(nt, "permission") || strings.Contains(nt, "approval") ||
			strings.Contains(lowMsg, "permission") || strings.Contains(lowMsg, "approval"):
			return ExternalHookClassification{State: "permission", PostInbox: true, InboxKind: "permission"}
		case strings.Contains(nt, "idle") || strings.Contains(nt, "complete"):
			return ExternalHookClassification{State: "idle", PostInbox: true, InboxKind: "hook"}
		case strings.Contains(nt, "error") || strings.Contains(nt, "fail"):
			return ExternalHookClassification{State: "error", PostInbox: true, InboxKind: "error"}
		default:
			return ExternalHookClassification{State: "completed", PostInbox: true, InboxKind: "hook"}
		}

	case "stop", "subagentstop", "subagent_stop", "afteragent", "after_agent",
		"agent_turn_complete", "turn_complete", "complete", "completed", "done":
		return ExternalHookClassification{State: "completed", DodoEvent: "Stop", RefreshDiff: true, PostInbox: true, InboxKind: "done"}

	case "idle", "ready", "waiting_input":
		return ExternalHookClassification{State: "idle"}

	case "userpromptsubmit", "user_prompt_submit", "beforeagent", "before_agent":
		return ExternalHookClassification{State: "running", InjectContext: true}

	case "preinvocation", "pre_invocation":
		// AGY fires PreInvocation before every model call in a turn; only inject
		// unread inbox context on invocationNum == 0 (start of turn).
		inject := true
		if payload != nil {
			if n, ok := payload["invocationNum"].(float64); ok && n > 0 {
				inject = false
			}
		}
		return ExternalHookClassification{State: "running", InjectContext: inject}

	case "beforemodel", "before_model", "aftermodel", "after_model", "postinvocation", "post_invocation",
		"subagentstart", "subagent_start", "sessionstart", "session_start",
		"start", "running", "thinking", "turn_start", "exec", "working":
		return ExternalHookClassification{State: "running"}

	default:
		if strings.Contains(ev, "perm") || strings.Contains(ev, "approv") {
			return ExternalHookClassification{State: "permission", PostInbox: true, InboxKind: "permission"}
		}
		if strings.Contains(ev, "err") || strings.Contains(ev, "fail") {
			return ExternalHookClassification{State: "error", PostInbox: true, InboxKind: "error"}
		}
		if strings.Contains(ev, "stop") || strings.Contains(ev, "done") || strings.Contains(ev, "complete") {
			return ExternalHookClassification{State: "completed", DodoEvent: "Stop", PostInbox: true, InboxKind: "done"}
		}
		return ExternalHookClassification{State: "running"}
	}
}

func canonicalHookPath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	clean := filepath.Clean(p)
	if resolved, err := filepath.EvalSymlinks(clean); err == nil && resolved != "" {
		return filepath.Clean(resolved)
	}
	return clean
}

func (m *WorkspaceManager) resolveHookTargetLocked(target, cwd string) (*Workspace, *Pane) {
	if strings.TrimSpace(target) != "" {
		if ws, p, err := m.resolveTargetLocked(target); err == nil && ws != nil && p != nil {
			return ws, p
		}
	}
	if cleanCWD := canonicalHookPath(cwd); cleanCWD != "" {
		var bestWS *Workspace
		var bestPane *Pane
		bestScore := -1
		var bestAnyWS *Workspace
		bestAnyScore := -1
		for _, ws := range m.workspaces {
			wsRoot := canonicalHookPath(ws.Root)
			if wsScore := pathMatchScore(cleanCWD, wsRoot); wsScore >= 0 {
				if ws.ID == m.activeWSID {
					wsScore += 1
				}
				if wsScore > bestAnyScore {
					bestAnyScore = wsScore
					bestAnyWS = ws
				}
			}
			for _, p := range ws.Panes {
				if p == nil || p.Kind != PaneTerminal {
					continue
				}
				paneDir := wsRoot
				if t := p.ActiveTerminal(); t != nil {
					if t.Session != nil && t.Session.CWD != "" {
						paneDir = canonicalHookPath(t.Session.CWD)
					} else if t.Dir != "" {
						paneDir = canonicalHookPath(t.Dir)
					}
				}
				score := pathMatchScore(cleanCWD, paneDir)
				if score < 0 {
					score = pathMatchScore(cleanCWD, wsRoot)
				}
				if score >= 0 {
					if ws.ID == m.activeWSID {
						score += 1
					}
					if score > bestScore {
						bestScore = score
						bestWS = ws
						bestPane = p
					}
				}
			}
		}
		if bestWS != nil && bestPane != nil {
			return bestWS, bestPane
		}
		if bestAnyWS != nil {
			if p := bestAnyWS.ActivePane(); p != nil {
				return bestAnyWS, p
			}
		}
	}
	ws := m.activeWorkspaceLocked()
	if ws == nil {
		return nil, nil
	}
	if p := ws.ActivePane(); p != nil && p.Kind == PaneTerminal {
		return ws, p
	}
	if p := ws.FindPaneByKindAny(PaneTerminal); p != nil {
		return ws, p
	}
	return ws, ws.ActivePane()
}

func pathMatchScore(cwd, dir string) int {
	if cwd == "" || dir == "" {
		return -1
	}
	if cwd == dir {
		return len(dir) + 1000
	}
	prefix := dir
	if !strings.HasSuffix(prefix, string(filepath.Separator)) {
		prefix += string(filepath.Separator)
	}
	if strings.HasPrefix(cwd, prefix) {
		return len(dir)
	}
	return -1
}

// muxHook handles `ActionMuxHook` RPC calls emitted by `dodo hook` / `dodo mux hook`.
func (m *WorkspaceManager) muxHook(ctx context.Context, req daemon.MuxHookRequest) (daemon.MuxHookResponse, error) {
	if strings.TrimSpace(req.Event) == "" {
		return daemon.MuxHookResponse{}, invalidControl("hook event is required")
	}
	agentName := strings.TrimSpace(req.Agent)
	if agentName == "" {
		agentName = "external"
	}
	cls := ClassifyExternalHookEvent(req.Event, req.Tool, req.Message, req.Payload)
	if req.FilePath != "" {
		cls.RefreshDiff = true
	}

	m.mu.Lock()
	ws, p := m.resolveHookTargetLocked(req.Target, req.CWD)
	if ws == nil || p == nil {
		m.mu.Unlock()
		return daemon.MuxHookResponse{}, notFoundControl("no matching workspace or pane for hook")
	}
	wsID := ws.ID
	wsTitle := ws.DisplayTitle()
	wsRoot := ws.Root
	tabID := 0
	if p.tab != nil {
		tabID = p.tab.ID
	}
	paneID := p.ID
	review := ws.Review
	cfg := m.cfg

	if cls.State == "clear" {
		p.SetExternalAgent(nil)
	} else {
		msg := strings.TrimSpace(req.Message)
		if msg == "" && strings.TrimSpace(req.Tool) != "" {
			msg = strings.TrimSpace(req.Tool)
			if req.FilePath != "" {
				msg += " " + filepath.Base(req.FilePath)
			}
		}
		if len(msg) > 120 {
			msg = strings.ToValidUTF8(msg[:120], "") + "…"
		}
		p.SetExternalAgent(&ExternalAgentStatus{
			Agent:     agentName,
			State:     cls.State,
			Tool:      strings.TrimSpace(req.Tool),
			Message:   msg,
			SessionID: strings.TrimSpace(req.SessionID),
			UpdatedAt: time.Now(),
		})
	}
	m.mu.Unlock()

	// Publish granular hook event and canonical agent lifecycle events so
	// `dodo mux events` and `dodo mux wait` react immediately.
	m.publishEvent(daemon.MuxEvent{
		Type:        "external_agent.hook",
		WorkspaceID: wsID,
		TabID:       tabID,
		PaneID:      paneID,
		Detail:      agentName + ":" + req.Event,
		Text:        strings.TrimSpace(req.Message),
	})
	switch cls.State {
	case "running":
		m.publishEvent(daemon.MuxEvent{
			Type:        "agent.turn_start",
			WorkspaceID: wsID,
			TabID:       tabID,
			PaneID:      paneID,
			Detail:      agentName,
		})
	case "permission":
		detail := strings.TrimSpace(req.Message)
		if detail == "" {
			detail = agentName + " waiting for approval"
		}
		m.publishEvent(daemon.MuxEvent{
			Type:        "agent.permission",
			WorkspaceID: wsID,
			TabID:       tabID,
			PaneID:      paneID,
			Detail:      detail,
		})
	case "completed", "idle", "clear":
		m.publishEvent(daemon.MuxEvent{
			Type:        "agent.turn_end",
			WorkspaceID: wsID,
			TabID:       tabID,
			PaneID:      paneID,
			Detail:      agentName,
		})
	case "error":
		m.publishEvent(daemon.MuxEvent{
			Type:        "agent.error",
			WorkspaceID: wsID,
			TabID:       tabID,
			PaneID:      paneID,
			Detail:      strings.TrimSpace(req.Message),
		})
	}

	if cls.RefreshDiff && review != nil {
		go func() {
			_ = review.RefreshFromGit(context.Background())
			m.emitChange()
		}()
	}

	resp := daemon.MuxHookResponse{
		OK:          true,
		WorkspaceID: wsID,
		PaneID:      paneID,
		Agent:       agentName,
		State:       cls.State,
	}

	// Deliver high-signal hook events (or explicit --inbox requests) into the shared inbox.
	deliverInbox := cls.PostInbox
	if req.DeliverInbox != nil {
		deliverInbox = *req.DeliverInbox
	}
	if deliverInbox && m.inbox != nil {
		kind := cls.InboxKind
		if kind == "" {
			kind = "hook"
		}
		title := buildHookInboxTitle(agentName, kind, req.Event, req.Tool, req.Message, req.FilePath)
		saved := m.PostInbox(inbox.Message{
			WorkspaceID: wsID,
			Workspace:   wsTitle,
			PaneID:      paneID,
			From:        agentName,
			To:          "*",
			Kind:        kind,
			Event:       req.Event,
			Title:       title,
			Body:        strings.TrimSpace(req.Message),
			FilePath:    req.FilePath,
		})
		resp.InboxID = saved.ID
	}

	// Optionally evaluate dodo's configured hooks for this agent (with recursion guard).
	if cls.DodoEvent != "" && !req.FromHook && os.Getenv("DODO_HOOK_ACTIVE") != "1" {
		if hooks := hooksForExternalAgent(cfg, agentName); len(hooks) > 0 {
			runner := harness.NewHookRunner(wsRoot, false, false, hooks)
			payload := map[string]any{
				"agent":     agentName,
				"rawEvent":  req.Event,
				"tool":      req.Tool,
				"message":   req.Message,
				"filePath":  req.FilePath,
				"sessionId": req.SessionID,
				"cwd":       req.CWD,
				"paneId":    paneID,
			}
			if len(req.Payload) > 0 {
				payload["raw"] = req.Payload
			}
			toolName := normalizeExternalHookTool(req.Tool)
			var feedbacks []string
			// External agents like Claude Code emit PostToolUse for Edit/Write rather than a
			// separate PostEdit event; trigger PostEdit hooks too when an edit occurred.
			if cls.DodoEvent == "PostToolUse" && cls.RefreshDiff {
				peDec := runner.RunEvent(ctx, "PostEdit", toolName, payload)
				if fb := strings.TrimSpace(peDec.Feedback); fb != "" {
					feedbacks = append(feedbacks, fb)
				}
			}
			dec := runner.RunEvent(ctx, cls.DodoEvent, toolName, payload)
			resp.Decision = dec.Decision
			resp.Reason = dec.Reason
			if fb := strings.TrimSpace(dec.Feedback); fb != "" {
				feedbacks = append(feedbacks, fb)
			}
			resp.Feedback = strings.Join(feedbacks, "\n")
		}
	}

	// On turn-start hooks (UserPromptSubmit / BeforeAgent), deliver only unread
	// messages explicitly addressed to this harness (to == @<agent>) when the
	// client accepts context injection (explicitly via AcceptContext, or by
	// default only for claude/gemini) and no hook decision overrides output.
	acceptCtx := supportsHookContextInjection(agentName)
	if req.AcceptContext != nil {
		acceptCtx = *req.AcceptContext
	}
	if cls.InjectContext && acceptCtx && resp.Decision == "" && m.inbox != nil && agentName != "" && agentName != "external" {
		directUnread := m.inbox.List(inbox.Filter{
			WorkspaceID: wsID,
			DirectTo:    agentName,
			UnreadFor:   agentName,
			Limit:       5,
		})
		if len(directUnread) > 0 {
			resp.AdditionalContext = inbox.FormatDirectContext(agentName, directUnread)
			ids := make([]uint64, len(directUnread))
			for i, msg := range directUnread {
				ids[i] = msg.ID
			}
			_, _ = m.inbox.Ack(agentName, 0, ids)
		}
	}

	m.emitChange()
	return resp, nil
}

func supportsHookContextInjection(agentName string) bool {
	switch strings.ToLower(strings.TrimSpace(agentName)) {
	case "claude", "gemini", "codex", "agy":
		return true
	default:
		return false
	}
}

func hooksForExternalAgent(cfg config.Config, agentName string) []config.AgentHookConfig {
	low := strings.ToLower(strings.TrimSpace(agentName))
	agCfg, ok := cfg.Agents[low]
	if !ok {
		return nil
	}
	var out []config.AgentHookConfig
	if agCfg.InheritHooks && len(cfg.NativeAgent.Hooks) > 0 {
		out = append(out, cfg.NativeAgent.Hooks...)
	}
	if len(agCfg.Hooks) > 0 {
		out = append(out, agCfg.Hooks...)
	}
	return out
}

func normalizeExternalHookTool(tool string) string {
	switch strings.ToLower(strings.TrimSpace(tool)) {
	case "bash", "shell", "run_shell_command", "run_command", "terminal", "command":
		return "Command"
	case "read", "read_file", "view_file":
		return "Read"
	case "write", "write_file", "write_to_file":
		return "Write"
	case "edit", "edit_file", "replace", "replace_file_content", "apply_patch":
		return "Edit"
	case "multiedit", "multi_replace_file_content":
		return "MultiEdit"
	case "glob", "list_dir", "find_by_name":
		return "Glob"
	case "grep", "search", "grep_search":
		return "Grep"
	default:
		return strings.TrimSpace(tool)
	}
}

func buildHookInboxTitle(agent, kind, event, tool, message, filePath string) string {
	msg := strings.TrimSpace(message)
	if nl := strings.IndexByte(msg, '\n'); nl >= 0 {
		msg = strings.TrimSpace(msg[:nl])
	}
	if len(msg) > 96 {
		msg = strings.ToValidUTF8(msg[:96], "") + "…"
	}
	switch kind {
	case "permission":
		if msg != "" {
			return "Permission: " + msg
		}
		if tool != "" {
			return "Permission requested for " + tool
		}
		return "Waiting for approval"
	case "done":
		if msg != "" {
			return "Done: " + msg
		}
		return "Turn completed"
	case "error":
		if msg != "" {
			return "Error: " + msg
		}
		if tool != "" {
			return tool + " failed"
		}
		return "Hook reported an error"
	default:
		if msg != "" {
			return msg
		}
		if filePath != "" {
			return event + ": " + filepath.Base(filePath)
		}
		if tool != "" {
			return event + " (" + tool + ")"
		}
		return event
	}
}
