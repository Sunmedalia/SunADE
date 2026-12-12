package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"dodo/internal/config"
	"dodo/internal/daemon"
)

func runHookCLI(args []string) (int, error) {
	return runHookCLIWithEnv(args, defaultMuxCLIEnv())
}

func runHookCLIWithEnv(args []string, env muxCLIEnv) (int, error) {
	return runHookCLIWithGlobals(muxGlobalOpts{ConfigPath: config.Path()}, args, env)
}

func runHookCLIWithGlobals(globals muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	if len(args) == 0 {
		printHookHelp(env.Stdout)
		return 0, nil
	}
	sub := strings.ToLower(strings.TrimSpace(args[0]))
	switch sub {
	case "help", "-h", "--help":
		printHookHelp(env.Stdout)
		return 0, nil
	case "emit", "send", "report":
		return hookCmdEmit(globals, args[1:], env)
	case "config", "snippet", "print":
		return hookCmdConfig(args[1:], env)
	case "install":
		return hookCmdInstall(args[1:], env)
	case "uninstall", "remove":
		return hookCmdUninstall(args[1:], env)
	case "status":
		return hookCmdStatus(args[1:], env)
	default:
		if strings.HasPrefix(sub, "-") {
			return hookCmdEmit(globals, args, env)
		}
		return 1, fmt.Errorf("unknown hook subcommand %q (run 'dodo hook help')", sub)
	}
}

func printHookHelp(w io.Writer) {
	fmt.Fprint(w, `Dodo Hook CLI — bridge external AI CLI agents into the Dodo workbench

Usage:
  dodo hook <command> [options] [args...]
  dodo mux hook <command> [options] [args...]

Commands:
  emit [flags] [payload]     Receive a hook event (from stdin JSON or flags) and forward to Dodo
  config <agent>             Print ready-to-paste hook configuration (claude|gemini|codex|cursor|generic)
  install <agent>            Install Dodo hooks into an agent's settings (claude|gemini|codex|cursor)
  uninstall <agent>          Remove Dodo hooks from an agent's settings (claude|gemini|codex|cursor)
  status                     Detect installed harnesses, hook status, and daemon reachability

Emit Flags:
  --agent <name>             External agent ID (claude, codex, gemini, cursor, opencode, etc.)
  --event <event>            Event name (PreToolUse, PostToolUse, PermissionRequest, Stop, etc.)
  --tool <name>              Optional tool name (Bash, Edit, Write, Read, etc.)
  --message <text>           Optional status message or notification detail
  --file <path>              Optional edited file path (triggers Diff Review refresh)
  -t, --target <pane>        Target pane (defaults to $DODO_PANE_ID or active/CWD-matched terminal)
  --cwd <dir>                Working directory of the external agent
  --socket <path>            Explicit Dodo daemon Unix socket path
  --daemon <id>              Target Dodo daemon ID
  --dir <path>               Project directory to match a running Dodo daemon
  --strict                   Return non-zero error if no Dodo daemon is running (default: silent no-op)
  --json                     Emit machine-readable JSON response

Install / Uninstall Flags:
  --project                  Write to project-local config (e.g. .claude/settings.local.json)
  --config-file <path>       Override target settings file path
  --binary <cmd>             Command/path to invoke dodo (default: "dodo")
  --dry-run                  Print the resulting config without modifying disk

Examples:
  dodo hook install claude
  dodo hook install gemini --project
  dodo hook install cursor
  dodo hook config codex
  dodo hook status
`)
}

func hookCmdEmit(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("hook emit", flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	agentName := fs.String("agent", "", "external agent id")
	eventName := fs.String("event", "", "hook event name")
	toolName := fs.String("tool", "", "tool name")
	message := fs.String("message", "", "status message")
	filePath := fs.String("file", "", "edited file path")
	sessionID := fs.String("session", "", "external session id")
	cwd := fs.String("cwd", "", "working directory")
	target := fs.String("target", g.Target, "target pane")
	targetShort := fs.String("t", "", "target pane")
	sockPath := fs.String("socket", g.SocketPath, "daemon socket path")
	daemonID := fs.String("daemon", g.DaemonID, "daemon id")
	dirFlag := fs.String("dir", g.Dir, "project directory")
	cfgPath := fs.String("config", g.ConfigPath, "dodo config path")
	jsonOut := fs.Bool("json", g.JSON, "json output")
	strict := fs.Bool("strict", false, "fail if no dodo daemon is running")
	forceInbox := fs.Bool("inbox", false, "always deliver this hook event to the shared inbox")
	noInbox := fs.Bool("no-inbox", false, "suppress delivering this hook event to the shared inbox")

	pos, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}

	req := daemon.MuxHookRequest{
		Target:    firstString(*targetShort, *target, os.Getenv("DODO_PANE_ID")),
		Agent:     strings.TrimSpace(*agentName),
		Event:     strings.TrimSpace(*eventName),
		Tool:      strings.TrimSpace(*toolName),
		Message:   strings.TrimSpace(*message),
		FilePath:  strings.TrimSpace(*filePath),
		SessionID: strings.TrimSpace(*sessionID),
		CWD:       strings.TrimSpace(*cwd),
		FromHook:  os.Getenv("DODO_HOOK_ACTIVE") == "1",
	}
	if *forceInbox {
		v := true
		req.DeliverInbox = &v
	} else if *noInbox {
		v := false
		req.DeliverInbox = &v
	}

	var rawPayload []byte
	for _, p := range pos {
		trimmed := strings.TrimSpace(p)
		if strings.HasPrefix(trimmed, "{") && json.Valid([]byte(trimmed)) {
			rawPayload = []byte(trimmed)
			break
		}
		if req.Event == "" {
			req.Event = trimmed
		} else if req.Message == "" {
			req.Message = trimmed
		}
	}
	if len(rawPayload) == 0 && env.Stdin != nil && !isTerminalReader(env.Stdin) {
		if b, readErr := io.ReadAll(io.LimitReader(env.Stdin, 512*1024)); readErr == nil {
			trimmed := strings.TrimSpace(string(b))
			if strings.HasPrefix(trimmed, "{") {
				rawPayload = []byte(trimmed)
			}
		}
	}
	if len(rawPayload) > 0 {
		mergeHookPayload(&req, rawPayload)
	}
	if req.CWD == "" {
		if wd, wdErr := os.Getwd(); wdErr == nil {
			req.CWD = wd
		}
	}
	if req.Event == "" {
		if *strict {
			return 1, errors.New("hook event is required (via --event or JSON payload)")
		}
		return 0, nil
	}
	// Explicitly advertise whether this CLI invocation will actually output
	// `additionalContext` to the caller so the daemon never prematurely
	// acknowledges unread direct messages for non-injecting clients.
	acceptCtx := *jsonOut || hookCLISupportsAdditionalContext(req.Agent)
	req.AcceptContext = &acceptCtx

	opts := muxGlobalOpts{
		ConfigPath: *cfgPath,
		DaemonID:   *daemonID,
		SocketPath: *sockPath,
		Dir:        *dirFlag,
	}
	if opts.ConfigPath == "" {
		opts.ConfigPath = config.Path()
	}
	if opts.Dir == "" && opts.SocketPath == "" && opts.DaemonID == "" && os.Getenv("DODO_DAEMON_SOCK") == "" && req.CWD != "" {
		opts.Dir = req.CWD
	}

	d, err := resolveMuxDaemon(opts)
	if err != nil {
		if *strict {
			return 1, err
		}
		return 0, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var resp daemon.MuxHookResponse
	if err := daemon.Control(ctx, d.SocketPath, daemon.ActionMuxHook, req, &resp); err != nil {
		if *strict {
			return 1, err
		}
		return 0, nil
	}

	switch strings.ToLower(strings.TrimSpace(resp.Decision)) {
	case "deny":
		reason := strings.TrimSpace(resp.Reason)
		if reason == "" {
			reason = "blocked by dodo hook"
		}
		if strings.EqualFold(req.Agent, "claude") {
			out := map[string]any{
				"hookSpecificOutput": map[string]any{
					"hookEventName":            "PreToolUse",
					"permissionDecision":       "deny",
					"permissionDecisionReason": reason,
				},
			}
			_ = json.NewEncoder(env.Stdout).Encode(out)
		} else {
			_ = json.NewEncoder(env.Stdout).Encode(map[string]any{
				"decision": "deny",
				"reason":   reason,
			})
		}
		return 2, nil
	case "ask":
		if strings.EqualFold(req.Agent, "claude") {
			out := map[string]any{
				"hookSpecificOutput": map[string]any{
					"hookEventName":            "PreToolUse",
					"permissionDecision":       "ask",
					"permissionDecisionReason": resp.Reason,
				},
			}
			_ = json.NewEncoder(env.Stdout).Encode(out)
			return 0, nil
		}
	}

	if strings.TrimSpace(resp.AdditionalContext) != "" && !*jsonOut {
		switch strings.ToLower(strings.TrimSpace(req.Agent)) {
		case "claude":
			out := map[string]any{
				"hookSpecificOutput": map[string]any{
					"hookEventName":     "UserPromptSubmit",
					"additionalContext": resp.AdditionalContext,
				},
			}
			_ = json.NewEncoder(env.Stdout).Encode(out)
			return 0, nil
		case "gemini":
			out := map[string]any{
				"hookSpecificOutput": map[string]any{
					"hookEventName":     "BeforeAgent",
					"additionalContext": resp.AdditionalContext,
				},
			}
			_ = json.NewEncoder(env.Stdout).Encode(out)
			return 0, nil
		}
	}

	if *jsonOut {
		enc := json.NewEncoder(env.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(resp)
	}
	return 0, nil
}

func hookCLISupportsAdditionalContext(agent string) bool {
	switch strings.ToLower(strings.TrimSpace(agent)) {
	case "claude", "gemini":
		return true
	default:
		return false
	}
}

func isTerminalReader(r io.Reader) bool {
	f, ok := r.(*os.File)
	if !ok {
		return false
	}
	fi, err := f.Stat()
	if err != nil {
		return false
	}
	return fi.Mode()&os.ModeCharDevice != 0
}

func firstString(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func mergeHookPayload(req *daemon.MuxHookRequest, raw []byte) {
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil || len(m) == 0 {
		return
	}
	req.Payload = m
	str := func(keys ...string) string {
		for _, k := range keys {
			if v, ok := m[k].(string); ok && strings.TrimSpace(v) != "" {
				return strings.TrimSpace(v)
			}
		}
		return ""
	}
	if req.Event == "" {
		req.Event = str("hook_event_name", "event", "type")
	}
	if req.Agent == "" {
		req.Agent = str("agent", "agent_name")
	}
	if req.Tool == "" {
		req.Tool = str("tool_name", "tool")
	}
	if req.SessionID == "" {
		req.SessionID = str("session_id", "sessionId", "thread-id", "thread_id")
	}
	if req.CWD == "" {
		req.CWD = str("cwd", "workspace", "working_directory")
	}
	if req.FilePath == "" {
		req.FilePath = str("file_path", "filePath", "path")
	}
	if req.Message == "" {
		req.Message = str("message", "last-assistant-message", "reason", "notification_type")
	}
	if ti, ok := m["tool_input"].(map[string]any); ok {
		if req.FilePath == "" {
			for _, k := range []string{"file_path", "path", "target_file", "notebook_path"} {
				if v, ok := ti[k].(string); ok && strings.TrimSpace(v) != "" {
					req.FilePath = strings.TrimSpace(v)
					break
				}
			}
		}
		if req.Message == "" {
			for _, k := range []string{"command", "description", "file_path", "path", "pattern"} {
				if v, ok := ti[k].(string); ok && strings.TrimSpace(v) != "" {
					req.Message = strings.TrimSpace(v)
					break
				}
			}
		}
	}
}

func hookCmdConfig(args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("hook config", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	binary := fs.String("binary", "dodo", "dodo binary command")
	pos, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if len(pos) == 0 {
		return 1, errors.New("usage: dodo hook config <claude|gemini|codex|cursor|generic>")
	}
	snippet, err := config.ExternalHookConfigSnippet(pos[0], *binary)
	if err != nil {
		return 1, err
	}
	fmt.Fprint(env.Stdout, snippet)
	return 0, nil
}

func hookCmdInstall(args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("hook install", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	project := fs.Bool("project", false, "install into project-local settings")
	cfgFile := fs.String("config-file", "", "override settings file path")
	binary := fs.String("binary", "dodo", "dodo binary command")
	dryRun := fs.Bool("dry-run", false, "print resulting file without writing")

	pos, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if len(pos) == 0 {
		return 1, errors.New("usage: dodo hook install <claude|gemini|codex|cursor> [--project] [--dry-run]")
	}
	agent, err := config.NormalizeHookAgentID(pos[0])
	if err != nil {
		return 1, err
	}
	path := strings.TrimSpace(*cfgFile)
	if path == "" {
		path, err = config.ExternalHookSettingsPath(agent, *project, "", "")
		if err != nil {
			return 1, err
		}
	}
	res, err := config.InstallExternalHook(agent, path, *binary, *dryRun)
	if err != nil {
		return 1, err
	}
	if *dryRun {
		fmt.Fprint(env.Stdout, res.Preview)
		return 0, nil
	}
	if res.AlreadyInstalled {
		fmt.Fprintf(env.Stdout, "Dodo hooks for %s already installed in %s\n", res.Agent, res.Path)
	} else {
		fmt.Fprintf(env.Stdout, "Installed %d Dodo hook(s) for %s in %s\n", res.Added, res.Agent, res.Path)
	}
	return 0, nil
}

func hookCmdUninstall(args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("hook uninstall", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	project := fs.Bool("project", false, "uninstall from project-local settings")
	cfgFile := fs.String("config-file", "", "override settings file path")

	pos, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if len(pos) == 0 {
		return 1, errors.New("usage: dodo hook uninstall <claude|gemini|codex|cursor> [--project]")
	}
	agent, err := config.NormalizeHookAgentID(pos[0])
	if err != nil {
		return 1, err
	}
	path := strings.TrimSpace(*cfgFile)
	if path == "" {
		path, err = config.ExternalHookSettingsPath(agent, *project, "", "")
		if err != nil {
			return 1, err
		}
	}
	res, err := config.UninstallExternalHook(agent, path)
	if err != nil {
		return 1, err
	}
	switch {
	case res.NotFound:
		fmt.Fprintf(env.Stdout, "No %s settings found at %s\n", res.Agent, res.Path)
	case res.Removed == 0:
		fmt.Fprintf(env.Stdout, "No Dodo hooks found in %s\n", res.Path)
	default:
		fmt.Fprintf(env.Stdout, "Removed %d Dodo hook(s) for %s from %s\n", res.Removed, res.Agent, res.Path)
	}
	return 0, nil
}

func hookCmdStatus(args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("hook status", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	project := fs.Bool("project", false, "check project-local settings")
	_, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	scope := "user"
	if *project {
		scope = "project"
	}
	statuses := config.DetectExternalHarnesses(config.HarnessDetectOptions{
		Project: *project,
	})
	fmt.Fprintf(env.Stdout, "Dodo External Agent Hooks (%s scope)\n", scope)
	for _, st := range statuses {
		state := "not found"
		if st.SupportsHook {
			switch {
			case st.Hooked:
				state = "hooked"
			case st.Detected:
				state = "detected"
			}
			fmt.Fprintf(env.Stdout, "  %-10s %-10s (%s)\n", st.ID, state, st.SettingsPath)
		} else if st.Detected {
			fmt.Fprintf(env.Stdout, "  %-10s %-10s (%s)\n", st.ID, "detected", st.BinaryPath)
		}
	}
	if d, dErr := resolveMuxDaemon(muxGlobalOpts{ConfigPath: config.Path()}); dErr == nil {
		fmt.Fprintf(env.Stdout, "  %-10s %-10s (%s)\n", "daemon", "reachable", d.SocketPath)
	} else {
		fmt.Fprintf(env.Stdout, "  %-10s %s\n", "daemon", "not running")
	}
	return 0, nil
}
