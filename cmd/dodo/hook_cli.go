package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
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
	case "test", "verify", "check":
		return hookCmdTest(globals, args[1:], env)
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
  config <agent>             Print ready-to-paste hook configuration (claude|gemini|codex|cursor|agy|pi|opencode|generic)
  install <agent>            Install or repair Dodo hooks in an agent's settings (claude|gemini|codex|cursor|agy|pi|opencode)
  uninstall <agent>          Remove Dodo hooks from an agent's settings with preview & confirmation
  status                     Detect installed harnesses, hook health, and daemon reachability
  test <agent>               Verify installed hook config, binary path, and end-to-end daemon delivery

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

Install / Uninstall / Test Flags:
  --project                  Use project-local config (e.g. .claude/settings.local.json)
  --config-file <path>       Override target settings file path
  --binary <cmd>             Command/path to invoke dodo (default: auto-resolved dodo binary)
  --dry-run                  Preview changes without modifying disk
  -y, --yes                  Skip interactive confirmation prompt during uninstall

Examples:
  dodo hook install claude
  dodo hook test claude
  dodo hook install gemini --project
  dodo hook uninstall claude
  dodo hook uninstall claude --yes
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

	d, err := resolveHookDaemon(opts, req.CWD)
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
			// Claude Code parses hookSpecificOutput JSON on stdout ONLY when
			// exit code is 0 (exit code 2 ignores stdout and only reads stderr).
			out := map[string]any{
				"hookSpecificOutput": map[string]any{
					"hookEventName":            "PreToolUse",
					"permissionDecision":       "deny",
					"permissionDecisionReason": reason,
				},
			}
			_ = json.NewEncoder(env.Stdout).Encode(out)
			return 0, nil
		}
		if strings.EqualFold(req.Agent, "agy") {
			// Antigravity expects exit 0 + protojson {"decision":"deny","reason":...} on stdout.
			_ = json.NewEncoder(env.Stdout).Encode(map[string]any{
				"decision": "deny",
				"reason":   reason,
			})
			return 0, nil
		}
		if strings.EqualFold(req.Agent, "codex") {
			// Codex hooks.json treats exit code 2 + stderr as a hard block signal,
			// and also understands {"decision":"block","reason":...} on stdout.
			if env.Stderr != nil {
				fmt.Fprintln(env.Stderr, reason)
			}
			_ = json.NewEncoder(env.Stdout).Encode(map[string]any{
				"decision": "block",
				"reason":   reason,
			})
			return 2, nil
		}
		_ = json.NewEncoder(env.Stdout).Encode(map[string]any{
			"decision": "deny",
			"reason":   reason,
		})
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
		if strings.EqualFold(req.Agent, "agy") {
			_ = json.NewEncoder(env.Stdout).Encode(map[string]any{
				"decision": "ask",
				"reason":   resp.Reason,
			})
			return 0, nil
		}
	}

	if strings.TrimSpace(resp.AdditionalContext) != "" && !*jsonOut {
		switch strings.ToLower(strings.TrimSpace(req.Agent)) {
		case "claude", "codex":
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
		case "agy":
			// Antigravity PreInvocation strict protojson schema uses injectSteps.
			out := map[string]any{
				"injectSteps": []any{
					map[string]any{
						"systemMessage": map[string]any{
							"systemMessage": resp.AdditionalContext,
						},
					},
				},
			}
			_ = json.NewEncoder(env.Stdout).Encode(out)
			return 0, nil
		}
	}

	if strings.TrimSpace(resp.Feedback) != "" && !*jsonOut && strings.EqualFold(req.Agent, "claude") {
		normEv := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(req.Event), "-", "_"))
		if normEv == "posttooluse" || normEv == "post_tool_use" || normEv == "postedit" || normEv == "post_edit" {
			out := map[string]any{
				"hookSpecificOutput": map[string]any{
					"hookEventName":     "PostToolUse",
					"additionalContext": resp.Feedback,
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
		return 0, nil
	}
	if strings.EqualFold(req.Agent, "agy") {
		// Antigravity hooks expect a valid JSON object on stdout.
		fmt.Fprintln(env.Stdout, "{}")
	}
	return 0, nil
}

// resolveHookDaemon finds the target Dodo daemon for a hook invocation.
// Beyond standard resolveMuxDaemon matching (DODO_DAEMON_SOCK / daemon root),
// external terminals running in a Git worktree or secondary workspace opened
// inside a live Dodo daemon fall back to matching against each daemon's open
// workspaces via ActionMuxList.
func resolveHookDaemon(opts muxGlobalOpts, cwd string) (resolvedDaemon, error) {
	d, err := resolveMuxDaemon(opts)
	if err == nil {
		return d, nil
	}
	if strings.TrimSpace(opts.SocketPath) != "" || strings.TrimSpace(opts.DaemonID) != "" {
		return d, err
	}
	targetDir := strings.TrimSpace(cwd)
	if targetDir == "" {
		targetDir = strings.TrimSpace(opts.Dir)
	}
	if targetDir == "" {
		return d, err
	}
	targetCanon := daemon.CanonicalPath(targetDir)
	if targetCanon == "" {
		return d, err
	}
	list, listErr := daemon.List(opts.ConfigPath)
	if listErr != nil || len(list) == 0 {
		return d, err
	}
	var best resolvedDaemon
	bestScore := -1
	for _, info := range list {
		ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		var muxList daemon.MuxListResponse
		rpcErr := daemon.Control(ctx, info.SocketPath, daemon.ActionMuxList, nil, &muxList)
		cancel()
		if rpcErr != nil {
			continue
		}
		for _, ws := range muxList.Workspaces {
			wsRoot := daemon.CanonicalPath(ws.WorkRoot)
			if wsRoot == "" || !daemon.IsPathWithin(wsRoot, targetCanon) {
				continue
			}
			score := len(wsRoot)
			if wsRoot == targetCanon {
				score += 1000
			}
			if score > bestScore {
				bestScore = score
				best = resolvedDaemon{
					SocketPath: info.SocketPath,
					DaemonID:   info.ID,
					Root:       ws.WorkRoot,
				}
			}
		}
	}
	if bestScore >= 0 {
		return best, nil
	}
	return d, err
}

func hookCLISupportsAdditionalContext(agent string) bool {
	switch strings.ToLower(strings.TrimSpace(agent)) {
	case "claude", "gemini", "codex", "agy":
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
		req.Event = str("hook_event_name", "hookEventName", "event", "type")
	}
	if req.Agent == "" {
		req.Agent = str("agent", "agent_name")
	}
	if req.Tool == "" {
		req.Tool = str("tool_name", "toolName", "tool")
	}
	if req.SessionID == "" {
		req.SessionID = str("session_id", "sessionId", "conversationId", "thread-id", "thread_id")
	}
	if req.CWD == "" {
		req.CWD = str("cwd", "workspace", "working_directory")
	}
	if req.FilePath == "" {
		req.FilePath = str("file_path", "filePath", "path")
	}
	if req.Message == "" {
		req.Message = str("message", "last_assistant_message", "last-assistant-message", "error", "reason", "prompt", "lastUserInput", "title", "notification_type", "terminationReason")
	}
	if tc, ok := m["toolCall"].(map[string]any); ok {
		if req.Tool == "" {
			if name, ok := tc["name"].(string); ok && strings.TrimSpace(name) != "" {
				req.Tool = strings.TrimSpace(name)
			}
		}
		if args, ok := tc["args"].(map[string]any); ok {
			if req.FilePath == "" {
				for _, k := range []string{"Path", "TargetFile", "AbsolutePath", "file_path", "path"} {
					if v, ok := args[k].(string); ok && strings.TrimSpace(v) != "" {
						req.FilePath = strings.TrimSpace(v)
						break
					}
				}
			}
			if req.Message == "" {
				for _, k := range []string{"CommandLine", "command", "Query", "Path", "TargetFile", "file_path", "path"} {
					if v, ok := args[k].(string); ok && strings.TrimSpace(v) != "" {
						req.Message = strings.TrimSpace(v)
						break
					}
				}
			}
		}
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
	binary := fs.String("binary", "", "dodo binary command")
	pos, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if len(pos) == 0 {
		return 1, errors.New("usage: dodo hook config <claude|gemini|codex|cursor|agy|pi|opencode|generic>")
	}
	bin, _ := config.ResolveDodoBinary(*binary)
	snippet, err := config.ExternalHookConfigSnippet(pos[0], bin)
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
	binary := fs.String("binary", "", "dodo binary command (default: auto-resolved)")
	dryRun := fs.Bool("dry-run", false, "print resulting file without writing")

	pos, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if len(pos) == 0 {
		return 1, errors.New("usage: dodo hook install <claude|gemini|codex|cursor|agy|pi|opencode> [--project] [--dry-run]")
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
	bin, resolved := config.ResolveDodoBinary(*binary)
	res, err := config.InstallExternalHook(agent, path, bin, *dryRun)
	if err != nil {
		return 1, err
	}
	if *dryRun {
		fmt.Fprint(env.Stdout, res.Preview)
		return 0, nil
	}
	if res.AlreadyInstalled {
		fmt.Fprintf(env.Stdout, "Dodo hooks for %s already installed and up to date in %s (binary: %s)\n", res.Agent, res.Path, res.Binary)
	} else {
		var parts []string
		if res.Added > 0 {
			parts = append(parts, fmt.Sprintf("installed %d (%s)", res.Added, strings.Join(res.AddedEvents, ", ")))
		}
		if res.Updated > 0 {
			parts = append(parts, fmt.Sprintf("repaired/updated %d (%s)", res.Updated, strings.Join(res.UpdatedEvents, ", ")))
		}
		fmt.Fprintf(env.Stdout, "Configured Dodo hooks for %s in %s: %s\n", res.Agent, res.Path, strings.Join(parts, "; "))
		fmt.Fprintf(env.Stdout, "  Binary: %s\n", res.Binary)
	}
	if !resolved && env.Stderr != nil {
		fmt.Fprintf(env.Stderr, "Warning: %q was not found on PATH; if hooks do not fire, reinstall with --binary /abs/path/to/dodo\n", bin)
	}
	return 0, nil
}

func hookCmdUninstall(args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("hook uninstall", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	project := fs.Bool("project", false, "uninstall from project-local settings")
	cfgFile := fs.String("config-file", "", "override settings file path")
	dryRun := fs.Bool("dry-run", false, "preview hooks to remove without modifying disk")
	yes := fs.Bool("yes", false, "skip interactive confirmation prompt")
	yesShort := fs.Bool("y", false, "skip interactive confirmation prompt")

	pos, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if len(pos) == 0 {
		return 1, errors.New("usage: dodo hook uninstall <claude|gemini|codex|cursor|agy|pi|opencode> [--project] [--dry-run] [--yes]")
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
	plan, err := config.PlanUninstallExternalHook(agent, path)
	if err != nil {
		return 1, err
	}
	switch {
	case plan.NotFound:
		fmt.Fprintf(env.Stdout, "No %s settings found at %s\n", plan.Agent, plan.Path)
		return 0, nil
	case plan.Removed == 0:
		fmt.Fprintf(env.Stdout, "No Dodo hooks found in %s\n", plan.Path)
		return 0, nil
	}

	fmt.Fprintf(env.Stdout, "Will remove %d Dodo hook(s) for %s:\n", plan.Removed, plan.Agent)
	fmt.Fprintf(env.Stdout, "  File:   %s\n", plan.Path)
	fmt.Fprintf(env.Stdout, "  Events (%d): %s\n", len(plan.RemovedEvents), strings.Join(plan.RemovedEvents, ", "))
	for _, entry := range plan.RemovedEntries {
		fmt.Fprintf(env.Stdout, "    - %-20s %s\n", entry.Event, entry.Command)
	}
	if plan.PreservedUser {
		fmt.Fprintln(env.Stdout, "  (Other user settings and custom hooks in this file will be preserved.)")
	}
	if plan.SkippedCombined > 0 {
		fmt.Fprintf(env.Stdout, "  Note: %d combined shell hook(s) will be preserved untouched.\n", plan.SkippedCombined)
	}
	if *dryRun {
		fmt.Fprintln(env.Stdout, "Dry-run: no files were modified.")
		return 0, nil
	}

	if !(*yes || *yesShort) {
		if env.Stdin == nil {
			return 1, errors.New("uninstall requires confirmation (re-run with --yes/-y or --dry-run)")
		}
		fmt.Fprint(env.Stdout, "Confirm uninstall? [y/N]: ")
		line, readErr := bufio.NewReader(env.Stdin).ReadString('\n')
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return 1, readErr
		}
		ans := strings.ToLower(strings.TrimSpace(line))
		if ans != "y" && ans != "yes" {
			fmt.Fprintln(env.Stdout, "Uninstall cancelled. No files were modified.")
			return 0, nil
		}
	}

	res, err := config.UninstallExternalHook(agent, path)
	if err != nil {
		return 1, err
	}
	fmt.Fprintf(env.Stdout, "Removed %d Dodo hook(s) for %s from %s\n", res.Removed, res.Agent, res.Path)
	if len(res.RemovedEvents) > 0 {
		fmt.Fprintf(env.Stdout, "  Deleted events: %s\n", strings.Join(res.RemovedEvents, ", "))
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
			case st.Hooked && st.NeedsRepair:
				state = "needs repair"
			case st.Hooked:
				state = "hooked"
			case st.Detected:
				state = "detected"
			}
			fmt.Fprintf(env.Stdout, "  %-10s %-14s (%s)\n", st.ID, state, st.SettingsPath)
			for _, issue := range st.HookIssues {
				fmt.Fprintf(env.Stdout, "             ! %s\n", issue)
			}
			if st.NeedsRepair {
				if *project {
					fmt.Fprintf(env.Stdout, "             → fix: dodo hook install %s --project\n", st.ID)
				} else {
					fmt.Fprintf(env.Stdout, "             → fix: dodo hook install %s\n", st.ID)
				}
			}
		} else if st.Detected {
			fmt.Fprintf(env.Stdout, "  %-10s %-14s (%s)\n", st.ID, "detected", st.BinaryPath)
		}
	}
	if d, dErr := resolveMuxDaemon(muxGlobalOpts{ConfigPath: config.Path()}); dErr == nil {
		fmt.Fprintf(env.Stdout, "  %-10s %-14s (%s)\n", "daemon", "reachable", d.SocketPath)
	} else {
		fmt.Fprintf(env.Stdout, "  %-10s %s\n", "daemon", "not running")
	}
	return 0, nil
}

func hookCmdTest(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("hook test", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	project := fs.Bool("project", false, "test project-local settings")
	cfgFile := fs.String("config-file", "", "override settings file path")
	sockPath := fs.String("socket", g.SocketPath, "daemon socket path")
	daemonID := fs.String("daemon", g.DaemonID, "daemon id")
	dirFlag := fs.String("dir", g.Dir, "project directory")
	cfgPath := fs.String("config", g.ConfigPath, "dodo config path")

	pos, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if len(pos) == 0 {
		return 1, errors.New("usage: dodo hook test <claude|gemini|codex|cursor|agy|pi|opencode> [--project]")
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

	failed := false
	insp := config.InspectExternalHook(agent, path)
	fmt.Fprintf(env.Stdout, "Testing Dodo hook for %s (%s)\n", agent, path)
	if !insp.Installed {
		fmt.Fprintf(env.Stdout, "  [FAIL] No Dodo hooks installed in %s\n", path)
		fmt.Fprintf(env.Stdout, "         → run: dodo hook install %s\n", agent)
		return 1, nil
	}
	fmt.Fprintf(env.Stdout, "  [OK]   Installed events (%d): %s\n", len(insp.Events), strings.Join(insp.Events, ", "))
	if len(insp.Issues) > 0 {
		failed = true
		for _, issue := range insp.Issues {
			fmt.Fprintf(env.Stdout, "  [FAIL] %s\n", issue)
		}
		fmt.Fprintf(env.Stdout, "         → run: dodo hook install %s to repair\n", agent)
	} else {
		fmt.Fprintln(env.Stdout, "  [OK]   Hook configuration schema & binary path look valid")
	}

	cwd := strings.TrimSpace(*dirFlag)
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	opts := muxGlobalOpts{
		ConfigPath: *cfgPath,
		DaemonID:   *daemonID,
		SocketPath: *sockPath,
		Dir:        *dirFlag,
	}
	if opts.ConfigPath == "" {
		opts.ConfigPath = config.Path()
	}
	d, dErr := resolveHookDaemon(opts, cwd)
	if dErr != nil {
		fmt.Fprintf(env.Stdout, "  [FAIL] Dodo daemon not reachable: %v\n", dErr)
		fmt.Fprintln(env.Stdout, "         → start Dodo in this project (without --no-daemon) before testing")
		return 1, nil
	}
	fmt.Fprintf(env.Stdout, "  [OK]   Dodo daemon reachable (%s)\n", d.SocketPath)

	// Invoke the installed binary end-to-end when available; otherwise fall back to RPC smoke check.
	bin := ""
	if len(insp.Commands) > 0 {
		bin = config.ExtractShellCommandBinary(insp.Commands[0])
	}
	if bin != "" {
		sample, _ := json.Marshal(map[string]any{
			"hook_event_name":   "Notification",
			"notification_type": "idle_prompt",
			"message":           "dodo hook self-test",
			"cwd":               cwd,
		})
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, bin, "hook", "emit", "--strict", "--no-inbox", "--agent", agent, "--socket", d.SocketPath)
		cmd.Stdin = bytes.NewReader(sample)
		var outBuf, errBuf bytes.Buffer
		cmd.Stdout = &outBuf
		cmd.Stderr = &errBuf
		if runErr := cmd.Run(); runErr != nil {
			failed = true
			detail := strings.TrimSpace(errBuf.String())
			if detail == "" {
				detail = runErr.Error()
			}
			fmt.Fprintf(env.Stdout, "  [FAIL] End-to-end command execution failed (%s): %s\n", filepath.Base(bin), detail)
		} else {
			fmt.Fprintf(env.Stdout, "  [OK]   End-to-end hook emit succeeded via %s\n", bin)
		}
	}

	if failed {
		return 1, nil
	}
	fmt.Fprintf(env.Stdout, "All hook checks passed for %s.\n", agent)
	return 0, nil
}
