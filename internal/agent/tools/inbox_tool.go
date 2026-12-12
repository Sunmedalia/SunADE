package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"dodo/internal/inbox"
)

// InboxRequest describes one operation invoked by the built-in Inbox tool.
type InboxRequest struct {
	Action     string   `json:"action"` // "list" | "send" | "ack"
	To         string   `json:"to,omitempty"`
	UnreadOnly bool     `json:"unread_only,omitempty"`
	SinceID    uint64   `json:"since_id,omitempty"`
	Limit      int      `json:"limit,omitempty"`
	Title      string   `json:"title,omitempty"`
	Message    string   `json:"message,omitempty"`
	IDs        []uint64 `json:"ids,omitempty"`
	UpToID     uint64   `json:"up_to_id,omitempty"`
}

// InboxTool allows the built-in dodo agent to read hook notifications and
// exchange asynchronous messages with peer harnesses via Dodo's shared inbox.
type InboxTool struct{}

func (InboxTool) Name() string   { return "Inbox" }
func (InboxTool) Kind() string   { return "other" }
func (InboxTool) ReadOnly() bool { return true }
func (InboxTool) Description() string {
	return "Read or post messages in Dodo's shared multi-harness inbox (hook alerts and messages from Claude Code, Codex, Gemini CLI, Cursor, or human)."
}

func (InboxTool) Schema() json.RawMessage {
	return json.RawMessage(`{
  "type": "object",
  "properties": {
    "action": {
      "type": "string",
      "enum": ["list", "send", "ack"],
      "description": "Operation to perform: list messages, send a message to another harness or broadcast '*', or ack (mark read)."
    },
    "to": {
      "type": "string",
      "description": "Recipient harness name (e.g. 'claude', 'codex', 'gemini', 'human', or '*' for broadcast)."
    },
    "unread_only": {
      "type": "boolean",
      "description": "For action='list', return only messages unread by this agent."
    },
    "since_id": {
      "type": "integer",
      "description": "For action='list', return only messages with id > since_id."
    },
    "limit": {
      "type": "integer",
      "description": "For action='list', maximum number of recent messages to return (default 20)."
    },
    "title": {
      "type": "string",
      "description": "For action='send', optional short headline."
    },
    "message": {
      "type": "string",
      "description": "For action='send', message body to deliver to the shared inbox."
    },
    "ids": {
      "type": "array",
      "items": { "type": "integer" },
      "description": "For action='ack', specific message IDs to mark as read."
    },
    "up_to_id": {
      "type": "integer",
      "description": "For action='ack', mark all messages with id <= up_to_id as read (0 = all)."
    }
  },
  "required": ["action"]
}`)
}

func (InboxTool) Execute(ctx context.Context, ec *ExecContext, rawInput json.RawMessage) ToolOutput {
	var req InboxRequest
	if err := json.Unmarshal(rawInput, &req); err != nil {
		return ToolOutput{Text: "invalid Inbox input: " + err.Error(), IsError: true}
	}
	req.Action = strings.ToLower(strings.TrimSpace(req.Action))
	if req.Action == "" {
		req.Action = "list"
	}
	if ec != nil && ec.InboxHandler != nil {
		out, err := ec.InboxHandler(ctx, req)
		if err != nil {
			return ToolOutput{Text: err.Error(), IsError: true, Title: "Inbox " + req.Action}
		}
		return ToolOutput{Text: out, Title: "Inbox " + req.Action}
	}

	// Standalone fallback: read/write $DODO_INBOX_FILE or default workspace JSONL inbox.
	inboxPath := strings.TrimSpace(os.Getenv("DODO_INBOX_FILE"))
	if inboxPath == "" && ec != nil && ec.Host != nil {
		inboxPath = inbox.DefaultPath("", ec.Host.WorkspaceRoot())
	}
	st, err := inbox.Open(inboxPath, inbox.DefaultMaxMessages)
	if err != nil {
		return ToolOutput{Text: "open inbox failed: " + err.Error(), IsError: true}
	}
	agentName := "dodo"
	if ec != nil && strings.TrimSpace(ec.AgentName) != "" {
		agentName = ec.AgentName
	}
	out, err := ExecuteInboxRequest(st, agentName, 0, "", 0, req)
	if err != nil {
		return ToolOutput{Text: err.Error(), IsError: true, Title: "Inbox " + req.Action}
	}
	return ToolOutput{Text: out, Title: "Inbox " + req.Action}
}

// ExecuteInboxRequest executes an InboxRequest against st and returns a concise
// human- and LLM-friendly text summary.
func ExecuteInboxRequest(st *inbox.Store, agentName string, wsID int, wsTitle string, paneID int, req InboxRequest) (string, error) {
	if st == nil {
		return "", fmt.Errorf("shared inbox is unavailable")
	}
	reader := inbox.NormalizeRecipient(agentName)
	if reader == "" {
		reader = "dodo"
	}
	switch req.Action {
	case "list":
		limit := req.Limit
		if limit <= 0 {
			limit = 20
		}
		f := inbox.Filter{
			WorkspaceID: wsID,
			SinceID:     req.SinceID,
			To:          req.To,
			Limit:       limit,
		}
		if f.To == "" {
			f.To = reader
		}
		if req.UnreadOnly {
			f.UnreadFor = reader
		}
		msgs := st.List(f)
		if len(msgs) == 0 {
			return "(no matching inbox messages)", nil
		}
		var sb strings.Builder
		for _, m := range msgs {
			mark := " "
			if !m.IsReadBy(reader) {
				mark = "*"
			}
			route := m.From
			if !m.IsBroadcast() {
				route += " -> @" + m.To
			}
			fmt.Fprintf(&sb, "%s #%d [%s] (%s) %s: %s\n",
				mark, m.ID, m.Timestamp.Local().Format("15:04:05"), m.Kind, route, m.Summary())
			if m.Body != "" && m.Body != m.Title {
				fmt.Fprintf(&sb, "    %s\n", strings.TrimSpace(m.Body))
			}
		}
		return strings.TrimRight(sb.String(), "\n"), nil

	case "send":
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
		saved, err := st.Post(inbox.Message{
			WorkspaceID: wsID,
			Workspace:   wsTitle,
			PaneID:      paneID,
			From:        reader,
			To:          req.To,
			Kind:        "message",
			Title:       title,
			Body:        body,
		})
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("Posted inbox #%d (%s -> %s): %s", saved.ID, saved.From, saved.To, saved.Summary()), nil

	case "ack":
		n, err := st.Ack(reader, req.UpToID, req.IDs)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("Marked %d message(s) read for %s (%d remaining unread)", n, reader, st.UnreadCount(reader, wsID)), nil

	default:
		return "", fmt.Errorf("unknown Inbox action %q (expected list|send|ack)", req.Action)
	}
}
