package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"dodo/internal/config"
	"dodo/internal/daemon"
	"dodo/internal/inbox"
)

func runInboxCLI(args []string) (int, error) {
	return runInboxCLIWithGlobals(muxGlobalOpts{ConfigPath: config.Path()}, args, defaultMuxCLIEnv())
}

func runInboxCLIWithGlobals(globals muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	if len(args) == 0 {
		return inboxCmdList(globals, nil, env)
	}
	sub := strings.ToLower(strings.TrimSpace(args[0]))
	switch sub {
	case "help", "-h", "--help":
		printInboxHelp(env.Stdout)
		return 0, nil
	case "list", "ls", "read":
		return inboxCmdList(globals, args[1:], env)
	case "send", "post", "push":
		return inboxCmdSend(globals, args[1:], env)
	case "ack", "mark-read":
		return inboxCmdAck(globals, args[1:], env)
	case "watch", "tail", "follow":
		return inboxCmdWatch(globals, args[1:], env)
	case "clear":
		return inboxCmdClear(globals, args[1:], env)
	case "path":
		return inboxCmdPath(globals, args[1:], env)
	default:
		if strings.HasPrefix(sub, "-") {
			return inboxCmdList(globals, args, env)
		}
		return 1, fmt.Errorf("unknown inbox subcommand %q (run 'dodo inbox help')", sub)
	}
}

func printInboxHelp(w io.Writer) {
	fmt.Fprint(w, `Dodo Inbox CLI — shared multi-harness mailbox for hooks & agent collaboration

Usage:
  dodo inbox <command> [options] [args...]
  dodo mux inbox <command> [options] [args...]

Commands:
  list (ls, read)    List messages in the shared inbox (online via daemon, or offline JSONL fallback)
  send (post)        Post a message to the shared inbox (broadcast "*" or direct "@claude", "@codex", etc.)
  ack                Mark messages as read for a reader (--reader human|claude|codex|dodo)
  watch              Stream incoming inbox.message events live from the Dodo daemon
  clear              Clear inbox messages (current workspace or --all)
  path               Print the persistent JSONL inbox file path ($DODO_INBOX_FILE)

Examples:
  dodo inbox list --unread
  dodo inbox list --to codex --unread --json
  dodo inbox send --from claude --to codex "Auth refactor ready for review"
  dodo inbox ack --reader codex --all
  dodo inbox watch --json
  dodo inbox path
`)
}

func resolveOfflineInboxPath(cfgPath, dirFlag, fileOverride string) string {
	if p := strings.TrimSpace(fileOverride); p != "" {
		return p
	}
	if p := strings.TrimSpace(os.Getenv("DODO_INBOX_FILE")); p != "" {
		return p
	}
	root := strings.TrimSpace(dirFlag)
	if root == "" {
		root, _ = os.Getwd()
	}
	cfgDir := ""
	if strings.TrimSpace(cfgPath) != "" {
		cfgDir = filepath.Dir(cfgPath)
	}
	return inbox.DefaultPath(cfgDir, root)
}

func callMuxInbox(g muxGlobalOpts, req daemon.MuxInboxRequest) (daemon.MuxInboxResponse, bool, error) {
	d, err := resolveMuxDaemon(g)
	if err != nil {
		return daemon.MuxInboxResponse{}, false, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var resp daemon.MuxInboxResponse
	if err := daemon.Control(ctx, d.SocketPath, daemon.ActionMuxInbox, req, &resp); err != nil {
		return daemon.MuxInboxResponse{}, true, err
	}
	return resp, true, nil
}

func inboxCmdList(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("inbox list", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	bindCommonMuxFlags(fs, &g)
	bindTargetMuxFlag(fs, &g)

	unread := fs.Bool("unread", false, "only show unread messages")
	to := fs.String("to", "", "filter messages addressed to recipient (plus broadcasts)")
	direct := fs.Bool("direct", false, "with --to, only match direct messages (exclude broadcasts)")
	from := fs.String("from", "", "filter by sender")
	kind := fs.String("kind", "", "filter by kind (hook|message|permission|error|done)")
	reader := fs.String("reader", "", "reader identity for unread status (default: --to or human)")
	sinceID := fs.Uint64("since", 0, "only return messages with ID > since")
	limit := fs.Int("limit", 30, "maximum number of messages to show")
	allWS := fs.Bool("all", false, "include messages from all workspaces")
	fileOverride := fs.String("inbox-file", "", "override JSONL inbox file path (offline mode)")

	if _, err := parseInterspersedFlags(fs, args); err != nil {
		return 1, err
	}

	req := daemon.MuxInboxRequest{
		Action:        "list",
		Target:        firstString(g.Target, os.Getenv("DODO_PANE_ID")),
		AllWorkspaces: *allWS,
		From:          *from,
		To:            *to,
		DirectOnly:    *direct,
		Kind:          *kind,
		Reader:        *reader,
		UnreadOnly:    *unread,
		SinceID:       *sinceID,
		Limit:         *limit,
	}

	var resp daemon.MuxInboxResponse
	if *fileOverride == "" {
		if r, ok, err := callMuxInbox(g, req); ok && err == nil {
			resp = r
		}
	}
	if !resp.OK {
		// Offline JSONL fallback so any harness can inspect the inbox even without a daemon.
		path := resolveOfflineInboxPath(g.ConfigPath, g.Dir, *fileOverride)
		st, err := inbox.Open(path, inbox.DefaultMaxMessages)
		if err != nil {
			return 1, err
		}
		f := inbox.Filter{
			SinceID: *sinceID,
			From:    *from,
			Kind:    *kind,
			Limit:   *limit,
		}
		if *direct && *to != "" {
			f.DirectTo = *to
		} else if *to != "" {
			f.To = *to
		}
		rdr := strings.TrimSpace(*reader)
		if *unread {
			if rdr == "" {
				if *to != "" && *to != "*" {
					rdr = *to
				} else {
					rdr = "human"
				}
			}
			f.UnreadFor = rdr
		}
		if rdr == "" {
			rdr = "human"
		}
		resp = daemon.MuxInboxResponse{
			OK:       true,
			Path:     path,
			Messages: st.List(f),
			Unread:   st.UnreadCount(rdr, 0),
		}
	}

	if g.JSON {
		enc := json.NewEncoder(env.Stdout)
		enc.SetIndent("", "  ")
		return 0, enc.Encode(resp)
	}
	if len(resp.Messages) == 0 {
		fmt.Fprintln(env.Stdout, "(inbox empty)")
		return 0, nil
	}
	checkReader := strings.TrimSpace(*reader)
	if checkReader == "" {
		if *to != "" && *to != "*" {
			checkReader = *to
		} else {
			checkReader = "human"
		}
	}
	for _, m := range resp.Messages {
		mark := " "
		if !m.IsReadBy(checkReader) {
			mark = "*"
		}
		route := m.From
		if !m.IsBroadcast() {
			route += " -> @" + m.To
		}
		paneTag := ""
		if m.PaneID > 0 {
			paneTag = fmt.Sprintf(" %%%d", m.PaneID)
		}
		fmt.Fprintf(env.Stdout, "%s #%-4d %s  [%-16s%s] (%s)  %s\n",
			mark, m.ID, m.Timestamp.Local().Format("15:04:05"), route, paneTag, m.Kind, m.Summary())
		if m.Body != "" && m.Body != m.Title {
			fmt.Fprintf(env.Stdout, "        %s\n", strings.ReplaceAll(strings.TrimSpace(m.Body), "\n", "\n        "))
		}
	}
	return 0, nil
}

func inboxCmdSend(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("inbox send", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	bindCommonMuxFlags(fs, &g)
	bindTargetMuxFlag(fs, &g)

	from := fs.String("from", "", "sender harness/agent name (e.g. claude, codex, dodo, human)")
	to := fs.String("to", "*", "recipient (* for broadcast, or agent name like claude/codex)")
	kind := fs.String("kind", "message", "message kind (message|hook|permission|error|done)")
	title := fs.String("title", "", "optional concise headline")
	attach := fs.String("file", "", "optional related file path")
	fileOverride := fs.String("inbox-file", "", "override JSONL inbox file path (offline mode)")

	pos, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	body := strings.TrimSpace(strings.Join(pos, " "))
	if body == "" && env.Stdin != nil && !isTerminalReader(env.Stdin) {
		if b, readErr := io.ReadAll(io.LimitReader(env.Stdin, 64*1024)); readErr == nil {
			body = strings.TrimSpace(string(b))
		}
	}
	if body == "" && strings.TrimSpace(*title) == "" {
		return 1, errors.New("usage: dodo inbox send [--from <agent>] [--to <target|*>] <message>")
	}
	sender := strings.TrimSpace(*from)
	if sender == "" {
		sender = "cli"
	}

	req := daemon.MuxInboxRequest{
		Action:   "send",
		Target:   firstString(g.Target, os.Getenv("DODO_PANE_ID")),
		From:     sender,
		To:       *to,
		Kind:     *kind,
		Title:    *title,
		Body:     body,
		FilePath: *attach,
	}

	var resp daemon.MuxInboxResponse
	if *fileOverride == "" {
		if r, ok, err := callMuxInbox(g, req); ok && err == nil {
			resp = r
		}
	}
	if !resp.OK {
		path := resolveOfflineInboxPath(g.ConfigPath, g.Dir, *fileOverride)
		st, err := inbox.Open(path, inbox.DefaultMaxMessages)
		if err != nil {
			return 1, err
		}
		t := strings.TrimSpace(*title)
		if t == "" {
			t = body
			if nl := strings.IndexByte(t, '\n'); nl >= 0 {
				t = t[:nl]
			}
		}
		saved, err := st.Post(inbox.Message{
			From:     sender,
			To:       *to,
			Kind:     *kind,
			Title:    t,
			Body:     body,
			FilePath: *attach,
		})
		if err != nil {
			return 1, err
		}
		resp = daemon.MuxInboxResponse{
			OK:       true,
			Path:     path,
			Message:  &saved,
			Affected: 1,
		}
	}

	if g.JSON {
		enc := json.NewEncoder(env.Stdout)
		enc.SetIndent("", "  ")
		return 0, enc.Encode(resp)
	}
	if resp.Message != nil {
		fmt.Fprintf(env.Stdout, "Posted inbox #%d (%s -> %s): %s\n",
			resp.Message.ID, resp.Message.From, resp.Message.To, resp.Message.Summary())
	}
	return 0, nil
}

func inboxCmdAck(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("inbox ack", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	bindCommonMuxFlags(fs, &g)

	reader := fs.String("reader", "human", "reader identity (human|claude|codex|gemini|dodo)")
	upTo := fs.Uint64("up-to", 0, "mark all messages with ID <= up-to as read")
	all := fs.Bool("all", false, "mark all messages as read for reader")
	fileOverride := fs.String("inbox-file", "", "override JSONL inbox file path (offline mode)")

	pos, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	var ids []uint64
	for _, p := range pos {
		n, parseErr := strconv.ParseUint(strings.TrimPrefix(strings.TrimSpace(p), "#"), 10, 64)
		if parseErr != nil {
			return 1, fmt.Errorf("invalid message id %q", p)
		}
		ids = append(ids, n)
	}
	if !*all && *upTo == 0 && len(ids) == 0 {
		*all = true
	}

	req := daemon.MuxInboxRequest{
		Action: "ack",
		Reader: *reader,
		UpToID: *upTo,
		IDs:    ids,
	}
	var resp daemon.MuxInboxResponse
	if *fileOverride == "" {
		if r, ok, err := callMuxInbox(g, req); ok && err == nil {
			resp = r
		}
	}
	if !resp.OK {
		path := resolveOfflineInboxPath(g.ConfigPath, g.Dir, *fileOverride)
		st, err := inbox.Open(path, inbox.DefaultMaxMessages)
		if err != nil {
			return 1, err
		}
		n, err := st.Ack(*reader, *upTo, ids)
		if err != nil {
			return 1, err
		}
		resp = daemon.MuxInboxResponse{
			OK:       true,
			Path:     path,
			Affected: n,
			Unread:   st.UnreadCount(*reader, 0),
		}
	}
	if g.JSON {
		enc := json.NewEncoder(env.Stdout)
		enc.SetIndent("", "  ")
		return 0, enc.Encode(resp)
	}
	fmt.Fprintf(env.Stdout, "Marked %d message(s) read for %s (%d remaining unread)\n", resp.Affected, *reader, resp.Unread)
	return 0, nil
}

func inboxCmdClear(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("inbox clear", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	bindCommonMuxFlags(fs, &g)
	allWS := fs.Bool("all", true, "clear messages across all workspaces")
	fileOverride := fs.String("inbox-file", "", "override JSONL inbox file path (offline mode)")

	if _, err := parseInterspersedFlags(fs, args); err != nil {
		return 1, err
	}
	req := daemon.MuxInboxRequest{
		Action:        "clear",
		AllWorkspaces: *allWS,
	}
	var resp daemon.MuxInboxResponse
	if *fileOverride == "" {
		if r, ok, err := callMuxInbox(g, req); ok && err == nil {
			resp = r
		}
	}
	if !resp.OK {
		path := resolveOfflineInboxPath(g.ConfigPath, g.Dir, *fileOverride)
		st, err := inbox.Open(path, inbox.DefaultMaxMessages)
		if err != nil {
			return 1, err
		}
		n, err := st.Clear(0)
		if err != nil {
			return 1, err
		}
		resp = daemon.MuxInboxResponse{OK: true, Path: path, Affected: n}
	}
	if g.JSON {
		enc := json.NewEncoder(env.Stdout)
		enc.SetIndent("", "  ")
		return 0, enc.Encode(resp)
	}
	fmt.Fprintf(env.Stdout, "Cleared %d inbox message(s)\n", resp.Affected)
	return 0, nil
}

func inboxCmdPath(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("inbox path", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	bindCommonMuxFlags(fs, &g)
	if _, err := parseInterspersedFlags(fs, args); err != nil {
		return 1, err
	}
	path := ""
	if r, ok, err := callMuxInbox(g, daemon.MuxInboxRequest{Action: "path"}); ok && err == nil && r.Path != "" {
		path = r.Path
	}
	if path == "" {
		path = resolveOfflineInboxPath(g.ConfigPath, g.Dir, "")
	}
	if g.JSON {
		return 0, json.NewEncoder(env.Stdout).Encode(map[string]any{"ok": true, "path": path})
	}
	fmt.Fprintln(env.Stdout, path)
	return 0, nil
}

func inboxCmdWatch(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("inbox watch", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	bindCommonMuxFlags(fs, &g)
	if _, err := parseInterspersedFlags(fs, args); err != nil {
		return 1, err
	}
	d, err := resolveMuxDaemon(g)
	if err != nil {
		return 1, err
	}
	ctx := context.Background()
	subReq := daemon.MuxSubscribeRequest{
		Kind:  "events",
		Types: []string{"inbox.message"},
	}
	err = daemon.Subscribe(ctx, d.SocketPath, subReq, func(raw json.RawMessage) error {
		if g.JSON {
			fmt.Fprintln(env.Stdout, string(raw))
			return nil
		}
		var ev daemon.MuxEvent
		if json.Unmarshal(raw, &ev) == nil {
			ts := time.UnixMilli(ev.TimestampMs).Local().Format("15:04:05")
			fmt.Fprintf(env.Stdout, "%s  [ws:%d %%%d] %s  %s\n", ts, ev.WorkspaceID, ev.PaneID, ev.Detail, ev.Text)
		}
		return nil
	})
	if err != nil {
		return 1, err
	}
	return 0, nil
}
