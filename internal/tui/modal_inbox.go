package tui

import (
	"fmt"
	"strings"
	"time"

	"dodo/internal/inbox"
)

// syncInboxNotice pops a bottom-bar Toast whenever a new high-signal message
// arrives in the shared inbox (e.g. from an external agent hook or peer harness).
func (a *App) syncInboxNotice() {
	if a.mgr == nil {
		return
	}
	id, msg := a.mgr.LatestInboxNotice()
	if id == 0 || id <= a.lastInboxNoticeID || msg == nil {
		return
	}
	a.lastInboxNoticeID = id
	if inbox.NormalizeRecipient(msg.From) == "human" {
		return
	}
	icon := a.inboxKindIcon(msg.Kind)
	route := msg.From
	if !msg.IsBroadcast() {
		route += "→@" + msg.To
	}
	a.toast = fmt.Sprintf("%s [%s] %s", icon, route, msg.Summary())
	a.toastUntil = time.Now().Add(5 * time.Second)
}

func (a *App) inboxKindIcon(kind string) string {
	switch kind {
	case "permission":
		if a.ascii {
			return "!"
		}
		return "⚠"
	case "error":
		if a.ascii {
			return "x"
		}
		return "✕"
	case "done":
		if a.ascii {
			return "ok"
		}
		return "✓"
	default:
		if a.ascii {
			return "M"
		}
		return "✉"
	}
}

// openInboxModal displays Dodo's shared multi-harness inbox with unread
// indicators, jump-to-pane navigation, mark-all-read, and quick message compose.
func (a *App) openInboxModal() {
	if a.mgr == nil {
		return
	}
	msgs := a.mgr.ListInbox(inbox.Filter{Limit: 80})
	unread := a.mgr.UnreadInboxCount("human", 0)

	items := []ModalItem{
		{
			Label:  "+ Send Message to Harness…",
			Detail: "Post a broadcast or direct @agent message (e.g. @codex please review)",
			Badge:  "Send",
			Action: a.openSendInboxModal,
		},
	}
	if unread > 0 {
		items = append(items, ModalItem{
			Label:  fmt.Sprintf("✓ Mark All Read (%d)", unread),
			Detail: "Acknowledge all unread inbox notifications for human",
			Badge:  "Ack",
			Action: func() {
				n := a.mgr.AckInbox("human", 0, nil)
				a.Toast(fmt.Sprintf("Marked %d inbox message(s) read", n))
			},
		})
	}

	if len(msgs) == 0 {
		items = append(items, ModalItem{
			Label:  "(Inbox is empty)",
			Detail: "Hook alerts (Stop, PermissionRequest, Error) & `dodo inbox send` messages appear here",
		})
	} else {
		// Show newest messages first.
		for i := len(msgs) - 1; i >= 0; i-- {
			m := msgs[i]
			unreadMark := ""
			badge := m.Kind
			if !m.IsReadBy("human") {
				unreadMark = "● "
				if a.ascii {
					unreadMark = "* "
				}
				badge = "new · " + m.Kind
			}
			route := m.From
			if !m.IsBroadcast() {
				route += "→@" + m.To
			}
			lbl := fmt.Sprintf("%s%s [%s] %s", unreadMark, a.inboxKindIcon(m.Kind), route, m.Summary())
			var meta []string
			meta = append(meta, m.Timestamp.Local().Format("15:04:05"))
			if m.Workspace != "" {
				meta = append(meta, m.Workspace)
			}
			if m.PaneID > 0 {
				meta = append(meta, fmt.Sprintf("%%%d", m.PaneID))
			}
			if m.Body != "" && m.Body != m.Title {
				bodyLine := strings.ReplaceAll(strings.TrimSpace(m.Body), "\n", " ")
				if len(bodyLine) > 64 {
					bodyLine = strings.ToValidUTF8(bodyLine[:64], "") + "…"
				}
				meta = append(meta, bodyLine)
			}
			msgCopy := m
			items = append(items, ModalItem{
				Label:  lbl,
				Detail: strings.Join(meta, " · "),
				Badge:  badge,
				Action: func() {
					a.mgr.AckInbox("human", 0, []uint64{msgCopy.ID})
					if msgCopy.PaneID > 0 {
						if ws, _ := a.mgr.FocusPaneByID(msgCopy.PaneID); ws != nil {
							a.SyncFocusWithActivePane()
							a.Toast(fmt.Sprintf("[%s] %s", msgCopy.From, msgCopy.Summary()))
							return
						}
					}
					a.Toast(fmt.Sprintf("#%d [%s] %s", msgCopy.ID, msgCopy.From, msgCopy.Summary()))
				},
			})
		}
		items = append(items, ModalItem{
			Label:  "× Clear Inbox",
			Detail: "Remove all messages from the shared inbox",
			Badge:  "Clear",
			Action: func() {
				n := a.mgr.ClearInbox(0)
				a.Toast(fmt.Sprintf("Cleared %d inbox message(s)", n))
			},
		})
	}

	title := "Agent Inbox"
	if unread > 0 {
		title = fmt.Sprintf("Agent Inbox (%d unread)", unread)
	}
	a.openModal(&Modal{
		Title:       title,
		Placeholder: "Filter by agent, event, or message…",
		Hint:        "Enter jumps to source pane & marks read · Alt+I opens · Esc close",
		Filterable:  true,
		mouseSelect: true,
		Items:       items,
	})
}

func (a *App) openSendInboxModal() {
	a.openModal(&Modal{
		Title:       "Send to Agent Inbox",
		Placeholder: "@codex review auth.go  (or plain text to broadcast to all harnesses)…",
		Hint:        "Prefix @agent for direct delivery · Enter sends · Esc cancels",
		OnSubmit: func(raw string) {
			a.postHumanInboxText(raw)
		},
	})
}

func (a *App) postHumanInboxText(raw string) {
	text := strings.TrimSpace(raw)
	if text == "" || a.mgr == nil {
		return
	}
	to := "*"
	body := text
	if strings.HasPrefix(text, "@") {
		if sp := strings.IndexAny(text, " \t"); sp > 1 {
			to = strings.TrimPrefix(text[:sp], "@")
			body = strings.TrimSpace(text[sp+1:])
		}
	}
	if body == "" {
		return
	}
	wsID, wsTitle, paneID := 0, "", 0
	if ws := a.mgr.ActiveWorkspace(); ws != nil {
		wsID = ws.ID
		wsTitle = ws.DisplayTitle()
		if p := ws.ActivePane(); p != nil {
			paneID = p.ID
		}
	}
	saved := a.mgr.PostInbox(inbox.Message{
		WorkspaceID: wsID,
		Workspace:   wsTitle,
		PaneID:      paneID,
		From:        "human",
		To:          to,
		Kind:        "message",
		Title:       body,
		Body:        body,
	})
	dest := "all harnesses"
	if !saved.IsBroadcast() {
		dest = "@" + saved.To
	}
	a.Toast(fmt.Sprintf("Sent inbox #%d to %s", saved.ID, dest))
}
