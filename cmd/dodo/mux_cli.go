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
	"text/tabwriter"
	"time"

	"dodo/internal/config"
	"dodo/internal/daemon"
	"github.com/gdamore/tcell/v3"
)

const muxExitTimeout = 124

type muxGlobalOpts struct {
	ConfigPath string
	DaemonID   string
	SocketPath string
	Dir        string
	Target     string
	JSON       bool
}

type muxCLIEnv struct {
	Stdout io.Writer
	Stderr io.Writer
	Stdin  io.Reader
}

func defaultMuxCLIEnv() muxCLIEnv {
	return muxCLIEnv{
		Stdout: os.Stdout,
		Stderr: os.Stderr,
		Stdin:  os.Stdin,
	}
}

func runMuxCLI(args []string) (int, error) {
	return runMuxCLIWithEnv(args, defaultMuxCLIEnv())
}

// extractMuxGlobals strips global flags (--config, --daemon, --socket, --dir,
// --json) that appear before the subcommand name, returning the remaining args.
func extractMuxGlobals(args []string) (muxGlobalOpts, []string, error) {
	opts := muxGlobalOpts{
		ConfigPath: config.Path(),
	}
	var rest []string
	i := 0
	for i < len(args) {
		a := args[i]
		if a == "--" {
			rest = append(rest, args[i:]...)
			break
		}
		if !strings.HasPrefix(a, "-") || a == "-" {
			rest = append(rest, args[i:]...)
			break
		}
		switch {
		case a == "--json":
			opts.JSON = true
			i++
		case a == "-h" || a == "--help":
			return opts, []string{"help"}, nil
		case a == "--config" || a == "-config":
			if i+1 >= len(args) {
				return opts, nil, errors.New("--config requires a value")
			}
			opts.ConfigPath = args[i+1]
			i += 2
		case strings.HasPrefix(a, "--config="):
			opts.ConfigPath = strings.TrimPrefix(a, "--config=")
			i++
		case a == "--daemon":
			if i+1 >= len(args) {
				return opts, nil, errors.New("--daemon requires an ID")
			}
			opts.DaemonID = args[i+1]
			i += 2
		case strings.HasPrefix(a, "--daemon="):
			opts.DaemonID = strings.TrimPrefix(a, "--daemon=")
			i++
		case a == "--socket":
			if i+1 >= len(args) {
				return opts, nil, errors.New("--socket requires a path")
			}
			opts.SocketPath = args[i+1]
			i += 2
		case strings.HasPrefix(a, "--socket="):
			opts.SocketPath = strings.TrimPrefix(a, "--socket=")
			i++
		case a == "--dir":
			if i+1 >= len(args) {
				return opts, nil, errors.New("--dir requires a directory path")
			}
			opts.Dir = args[i+1]
			i += 2
		case strings.HasPrefix(a, "--dir="):
			opts.Dir = strings.TrimPrefix(a, "--dir=")
			i++
		case a == "-t" || a == "--target":
			if i+1 >= len(args) {
				return opts, nil, errors.New("-t/--target requires a target spec")
			}
			opts.Target = args[i+1]
			i += 2
		case strings.HasPrefix(a, "--target="):
			opts.Target = strings.TrimPrefix(a, "--target=")
			i++
		case strings.HasPrefix(a, "-t") && len(a) > 2:
			opts.Target = a[2:]
			i++
		default:
			return opts, nil, fmt.Errorf("unknown flag %q (run 'dodo mux help')", a)
		}
	}
	if abs, err := filepath.Abs(opts.ConfigPath); err == nil {
		opts.ConfigPath = abs
	}
	return opts, rest, nil
}

func bindCommonMuxFlags(fs *flag.FlagSet, g *muxGlobalOpts) {
	bindOnce := func(name string, fn func()) {
		if fs.Lookup(name) == nil {
			fn()
		}
	}
	bindOnce("config", func() { fs.StringVar(&g.ConfigPath, "config", g.ConfigPath, "configuration file") })
	bindOnce("daemon", func() { fs.StringVar(&g.DaemonID, "daemon", g.DaemonID, "target daemon ID") })
	bindOnce("socket", func() { fs.StringVar(&g.SocketPath, "socket", g.SocketPath, "target daemon socket path") })
	bindOnce("dir", func() { fs.StringVar(&g.Dir, "dir", g.Dir, "target project directory") })
	bindOnce("json", func() { fs.BoolVar(&g.JSON, "json", g.JSON, "emit structured JSON output") })
}

func bindTargetMuxFlag(fs *flag.FlagSet, g *muxGlobalOpts) {
	fs.StringVar(&g.Target, "t", g.Target, "target pane or workspace (e.g. %2, term, agent, ws:term)")
	fs.StringVar(&g.Target, "target", g.Target, "target pane or workspace")
}

// parseInterspersedFlags allows flags to appear before or after positional
// arguments (stopping flag scanning at "--"), so ergonomic invocations like
// `dodo mux send -t term "go test ./..." Enter --wait-idle --capture` work
// naturally without Go's default flag.FlagSet stopping at the first positional.
func parseInterspersedFlags(fs *flag.FlagSet, args []string) ([]string, error) {
	type boolFlagger interface {
		IsBoolFlag() bool
	}
	var flagArgs []string
	var posArgs []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			posArgs = append(posArgs, args[i+1:]...)
			break
		}
		if len(a) > 1 && a[0] == '-' {
			raw := a[1:]
			if strings.HasPrefix(raw, "-") {
				raw = raw[1:]
			}
			name := raw
			hasEq := false
			if eq := strings.IndexByte(raw, '='); eq >= 0 {
				name = raw[:eq]
				hasEq = true
			}
			if f := fs.Lookup(name); f != nil {
				flagArgs = append(flagArgs, a)
				isBool := false
				if bf, ok := f.Value.(boolFlagger); ok && bf.IsBoolFlag() {
					isBool = true
				}
				if !isBool && !hasEq {
					if i+1 >= len(args) {
						return nil, fmt.Errorf("flag needs an argument: %s", a)
					}
					i++
					flagArgs = append(flagArgs, args[i])
				}
				continue
			}
			// Unknown flags before any positional arg should still error via fs.Parse;
			// after a positional arg, keep as positional (e.g. `mux send ls -la`).
			if len(posArgs) == 0 {
				flagArgs = append(flagArgs, a)
				continue
			}
		}
		posArgs = append(posArgs, a)
	}
	if err := fs.Parse(flagArgs); err != nil {
		return nil, err
	}
	posArgs = append(posArgs, fs.Args()...)
	return posArgs, nil
}

func runMuxCLIWithEnv(args []string, env muxCLIEnv) (int, error) {
	globals, rest, err := extractMuxGlobals(args)
	if err != nil {
		return 1, err
	}
	if len(rest) == 0 {
		printMuxHelp(env.Stdout)
		return 0, nil
	}
	sub := strings.ToLower(strings.TrimSpace(rest[0]))
	subArgs := rest[1:]

	switch sub {
	case "help", "-h", "--help":
		printMuxHelp(env.Stdout)
		return 0, nil
	case "start", "new-session", "new":
		return muxCmdStart(globals, subArgs, env)
	case "stop", "kill-daemon":
		return muxCmdStop(globals, subArgs, env)
	case "attach", "a":
		return muxCmdAttach(globals, subArgs, env)
	case "ls", "list":
		return muxCmdList(globals, subArgs, env, "tree")
	case "list-panes", "lsp", "panes":
		return muxCmdList(globals, subArgs, env, "panes")
	case "list-workspaces", "lsw", "windows", "ws":
		return muxCmdList(globals, subArgs, env, "workspaces")
	case "capture", "capture-pane", "cap":
		return muxCmdCapture(globals, subArgs, env)
	case "send", "send-keys":
		return muxCmdSend(globals, subArgs, env)
	case "wait":
		return muxCmdWait(globals, subArgs, env)
	case "exec", "run":
		return muxCmdExec(globals, subArgs, env)
	case "events":
		return muxCmdEvents(globals, subArgs, env)
	case "follow", "watch", "tail":
		return muxCmdFollow(globals, subArgs, env)
	case "shell-init":
		return muxCmdShellInit(globals, subArgs, env)
	case "split", "split-window", "sp":
		return muxCmdSplit(globals, subArgs, env)
	case "new-workspace", "new-window", "neww":
		return muxCmdNewWorkspace(globals, subArgs, env)
	case "focus", "select-pane", "selectp":
		return muxCmdFocus(globals, subArgs, env)
	case "zoom":
		return muxCmdZoom(globals, subArgs, env)
	case "resize", "resize-pane", "resizep":
		return muxCmdResize(globals, subArgs, env)
	case "layout", "select-layout":
		return muxCmdLayout(globals, subArgs, env)
	case "hide":
		return muxCmdHide(globals, subArgs, env)
	case "show", "restore":
		return muxCmdShow(globals, subArgs, env)
	case "toggle":
		return muxCmdToggle(globals, subArgs, env)
	case "new-tab":
		return muxCmdNewTab(globals, subArgs, env)
	case "list-tabs", "lst", "tabs":
		return muxCmdListTabs(globals, subArgs, env)
	case "switch-tab", "select-tab":
		return muxCmdSwitchTab(globals, subArgs, env)
	case "rename-tab":
		return muxCmdRenameTab(globals, subArgs, env)
	case "kill-tab":
		return muxCmdKillTab(globals, subArgs, env)
	case "rename-workspace", "rename-window":
		return muxCmdRenameWorkspace(globals, subArgs, env)
	case "rename-pane":
		return muxCmdRenamePane(globals, subArgs, env)
	case "respawn-pane", "respawnp":
		return muxCmdRespawnPane(globals, subArgs, env)
	case "swap-pane", "swapp":
		return muxCmdSwapPane(globals, subArgs, env)
	case "kill-pane", "killp":
		return muxCmdKillPane(globals, subArgs, env)
	case "kill-workspace", "kill-window", "killw":
		return muxCmdKillWorkspace(globals, subArgs, env)
	case "permissions", "perms":
		return muxCmdPermissions(globals, subArgs, env)
	case "approve", "perm":
		return muxCmdApprove(globals, subArgs, env)
	case "agent":
		return muxCmdAgent(globals, subArgs, env)
	case "open":
		return muxCmdOpen(globals, subArgs, env)
	case "dump-layout":
		return muxCmdDumpLayout(globals, subArgs, env)
	case "apply", "apply-layout":
		return muxCmdApplyLayout(globals, subArgs, env)
	case "batch":
		return muxCmdBatch(globals, subArgs, env)
	case "hook":
		return runHookCLIWithGlobals(globals, subArgs, env)
	case "inbox":
		return runInboxCLIWithGlobals(globals, subArgs, env)
	default:
		return 1, fmt.Errorf("unknown mux subcommand %q (run 'dodo mux help')", sub)
	}
}

func printMuxHelp(w io.Writer) {
	fmt.Fprint(w, `Dodo Mux CLI — tmux-compatible terminal & agent multiplexer control

Usage:
  dodo mux [global-flags] <command> [options] [args...]
  dodo mx  [global-flags] <command> [options] [args...]

Global Flags:
  --daemon <id>       Target a specific running Dodo daemon ID (or prefix)
  --socket <path>     Target an explicit daemon Unix socket path
  --dir <path>        Target the daemon matching a project directory
  --config <path>     Configuration file path
  --json              Emit machine-readable JSON output

Session & Inspection:
  start [dir]         Start (or reuse) a headless background Dodo daemon
  stop [dir]          Stop the target daemon (-f/--force, --idle)
  attach [dir]        Attach interactive TUI to the target daemon
  ls                  List all workspaces, tabs, and panes (with live CWD/proc/agent/idle)
  list-panes (lsp)    List panes in flat tabular format
  list-workspaces     List workspaces (lsw)
  list-tabs (lst)     List tabs in a workspace (-w <ws>)
  shell-init <shell>  Print OSC 133 + OSC 7 shell integration script (zsh|bash|fish)

Screen Perception, Streaming & Automation:
  capture (cap)       Capture terminal VT screen (or structured agent transcript / diff / file)
                        -t <target>  -S <scrollback>  -n <last-lines>  -e/--ansi
                        -J/--join-wrapped  --last-cmd  --full  --raw
                        --since-hash <hash>  --since-seq <n>  --json
  send (send-keys)    Send smart keys or bracketed-paste text to a pane
                        -t <target>  -l/--literal  --paste  --enter  --delay <dur>
                        --stdin  --wait-match <re>  --wait-idle  --wait-permission
                        --stable <dur>  --wait-exit  --timeout <dur>  --capture
                        -J/--join-wrapped  --last-cmd
  wait                Event-driven wait for match, shell/agent idle, permission, stability, or exit
                        -t <target>  --match <re>  --idle  --permission  --stable <dur>
                        --exit  --interval <dur>  --timeout <dur>  --capture   (exit 124 on timeout)
  exec (run)          Run a command and return clean output + exact exit code
                        -t <target>  --timeout <dur>  --in-pane/--pty  --create  <command...>
  events              Stream live workbench events (NDJSON with --json; -t, --types)
  follow (watch)      Stream live output deltas from a pane (-t, -e/--ansi, --no-snapshot)

AI Agent & Workbench Control:
  permissions (perms) List pending Agent permission requests (-t <target>, --json)
  approve (perm)      Approve or reject a pending permission (-t, --id, --allow|--always|--deny|--cancel)
  agent <op> [val]    Control Agent pane: cancel | mode | model | switch | queue | clear | compact | rewind
  open <path[:line]>  Open a file in the Files preview pane (-t <target>)

Layout, Tabs, Hide-Keepalive & Workspace Control:
  split (sp)          Split a pane (-h|-v, -k terminal|agent|files|diff, -c dir, --title, --ratio, -b, -d, [cmd])
  new-workspace       Create a workspace (-n title, -w/--worktree slug, --agent, --kind)
  new-tab             Create a tab in a workspace (-w, -k, --title, -d)
  switch-tab          Switch active tab (-w, <id|index|title|next|prev>)
  rename-tab          Rename a tab (-w, --tab, <title>)
  kill-tab            Close a tab (-w, --tab, -f/--force)
  hide / show         Hide (keep-alive) or restore a pane ([target] / -t <target>)
  toggle <kind>       Toggle keep-alive companion pane (terminal|diff|files|agent)
  focus (select-pane) Focus a pane or workspace ([target] / -t <target>)
  zoom                Toggle/set pane zoom (-t <target>, --on|--off|--toggle)
  resize              Resize pane (-L|-R|-U|-D, --step 0.05, -Z for zoom)
  layout              Apply preset layout (main-left|columns|rows|grid, -w, --tab)
  swap-pane           Swap two panes ([-s src] <dst>)
  rename-workspace    Rename a workspace (-w, <title>)
  rename-pane         Set custom title on a terminal pane (-t, <title>)
  respawn-pane        Restart shell in a terminal pane (-t, -f/--force)
  kill-pane (killp)   Close a pane ([target] / -t <target>, -f/--force for busy panes)
  kill-workspace      Close a workspace ([target] / -t <target>, -f/--force, --remove-worktree)
  dump-layout         Export workspace layout as declarative JSON (-w)
  apply <file|->      Apply a declarative layout JSON (-w, --new-workspace)
  batch [file]        Execute batch JSONL control RPCs over one connection (--stop-on-error)
  hook <cmd>          Bridge external CLI agents (emit|config|install|uninstall|status)
  inbox <cmd>         Shared multi-harness mailbox (list|send|ack|watch|clear|path)

Target Formats (-t):
  "" / active / .     Active pane (or $DODO_PANE_ID when inside a Dodo terminal/agent)
  %3                  Global pane ID
  last|next|prev      Previous focused pane or next/prev visible pane
  left|right|up|down  Neighbor pane in direction
  term|agent|diff|files  Matching pane kind (active tab -> hidden -> other tabs -> other workspaces)
  ws:pane             Workspace (ID, title, or branch) + pane (%ID, kind, or title)
  ws:tab.pane         Workspace + tab (index, @ID, or title) + pane
  agent:X / title:X / cwd:X / state:busy|idle|perm|hidden  Predicate selectors

Examples:
  dodo mux start .
  dodo mux split -v -k terminal -c ./internal --title tests
  dodo mux send -t tests "go test ./..." Enter --wait-idle --capture
  dodo mux exec --in-pane -t tests "pwd"
  dodo mux capture -t tests --last-cmd -J --json
  dodo mux events --json
  dodo mux permissions --json && dodo mux approve --allow
  dodo mux dump-layout > layout.json && dodo mux apply --new-workspace layout.json
`)
}

type resolvedDaemon struct {
	SocketPath string
	DaemonID   string
	Root       string
	SameEnv    bool
}

func resolveMuxDaemon(g muxGlobalOpts) (resolvedDaemon, error) {
	if !daemon.Supported() {
		return resolvedDaemon{}, daemon.ErrUnsupported
	}
	if strings.TrimSpace(g.SocketPath) != "" {
		return resolvedDaemon{
			SocketPath: g.SocketPath,
			SameEnv:    g.SocketPath == os.Getenv("DODO_DAEMON_SOCK"),
		}, nil
	}

	// If no explicit daemon/dir overrides were passed and we are inside a Dodo
	// terminal pane, use its injected socket directly for zero-latency RPC.
	envSock := strings.TrimSpace(os.Getenv("DODO_DAEMON_SOCK"))
	envID := strings.TrimSpace(os.Getenv("DODO_DAEMON_ID"))
	if g.DaemonID == "" && g.Dir == "" && envSock != "" {
		if _, err := os.Stat(envSock); err == nil {
			return resolvedDaemon{
				SocketPath: envSock,
				DaemonID:   envID,
				SameEnv:    true,
			}, nil
		}
	}

	list, err := daemon.List(g.ConfigPath)
	if err != nil {
		return resolvedDaemon{}, err
	}

	if g.DaemonID != "" {
		want := strings.TrimSpace(g.DaemonID)
		var prefixMatches []daemon.Info
		for _, info := range list {
			if info.ID == want {
				return resolvedDaemon{
					SocketPath: info.SocketPath,
					DaemonID:   info.ID,
					Root:       info.Root,
					SameEnv:    info.ID == envID,
				}, nil
			}
			if strings.HasPrefix(info.ID, want) {
				prefixMatches = append(prefixMatches, info)
			}
		}
		if len(prefixMatches) == 1 {
			m := prefixMatches[0]
			return resolvedDaemon{
				SocketPath: m.SocketPath,
				DaemonID:   m.ID,
				Root:       m.Root,
				SameEnv:    m.ID == envID,
			}, nil
		}
		if len(prefixMatches) > 1 {
			return resolvedDaemon{}, fmt.Errorf("ambiguous daemon ID prefix %q (%d matches)", want, len(prefixMatches))
		}
		return resolvedDaemon{}, fmt.Errorf("no running Dodo daemon with ID %q", want)
	}

	if g.Dir != "" {
		targetDir, _, err := daemon.ResolveTarget(g.Dir)
		if err != nil {
			return resolvedDaemon{}, err
		}
		if match, ok := daemon.FindBestMatch(list, targetDir); ok {
			return resolvedDaemon{
				SocketPath: match.SocketPath,
				DaemonID:   match.ID,
				Root:       match.Root,
				SameEnv:    match.ID == envID,
			}, nil
		}
		return resolvedDaemon{}, fmt.Errorf("no running Dodo daemon for %s (start one with 'dodo mux start %s')", targetDir, g.Dir)
	}

	if envID != "" {
		for _, info := range list {
			if info.ID == envID {
				return resolvedDaemon{
					SocketPath: info.SocketPath,
					DaemonID:   info.ID,
					Root:       info.Root,
					SameEnv:    true,
				}, nil
			}
		}
	}

	if cwd, err := os.Getwd(); err == nil {
		if match, ok := daemon.FindBestMatch(list, cwd); ok {
			return resolvedDaemon{
				SocketPath: match.SocketPath,
				DaemonID:   match.ID,
				Root:       match.Root,
				SameEnv:    match.ID == envID,
			}, nil
		}
	}

	if len(list) == 1 {
		m := list[0]
		return resolvedDaemon{
			SocketPath: m.SocketPath,
			DaemonID:   m.ID,
			Root:       m.Root,
			SameEnv:    m.ID == envID,
		}, nil
	}
	if len(list) == 0 {
		return resolvedDaemon{}, errors.New("no running Dodo daemons found (start one with 'dodo mux start')")
	}
	var ids []string
	for _, info := range list {
		ids = append(ids, fmt.Sprintf("%s (%s)", info.ID, info.Root))
	}
	return resolvedDaemon{}, fmt.Errorf("multiple Dodo daemons running; specify --daemon or --dir: %s", strings.Join(ids, ", "))
}

func effectivePaneTarget(explicit string, rd resolvedDaemon) string {
	if strings.TrimSpace(explicit) != "" {
		return strings.TrimSpace(explicit)
	}
	if rd.SameEnv {
		if envPane := strings.TrimSpace(os.Getenv("DODO_PANE_ID")); envPane != "" {
			return envPane
		}
	}
	return ""
}

func writeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func parseFlexibleDuration(s string, defaultVal time.Duration) (time.Duration, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return defaultVal, nil
	}
	if d, err := time.ParseDuration(s); err == nil {
		return d, nil
	}
	// Accept plain numeric seconds (e.g. "10" -> 10s) for CLI ergonomics.
	if f, err := strconv.ParseFloat(s, 64); err == nil {
		return time.Duration(f * float64(time.Second)), nil
	}
	return 0, fmt.Errorf("invalid duration %q (use e.g. 500ms, 5s, 2m)", s)
}

func muxCmdStart(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux start", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	noSession := fs.Bool("no-session", false, "start without restoring workspace session")
	posArgs, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if !daemon.Supported() {
		return 1, daemon.ErrUnsupported
	}
	dirArg := g.Dir
	if len(posArgs) > 0 {
		dirArg = posArgs[0]
	}
	targetDir, targetFile, err := daemon.ResolveTarget(dirArg)
	if err != nil {
		return 1, err
	}
	runtimeDir, err := daemon.RuntimeDir(g.ConfigPath)
	if err != nil {
		return 1, err
	}

	type startResult struct {
		DaemonID   string `json:"daemonId"`
		Root       string `json:"root"`
		SocketPath string `json:"socketPath"`
		Reused     bool   `json:"reused"`
	}
	var out startResult

	err = daemon.WithRegistryLock(runtimeDir, func() error {
		list, listErr := daemon.ListInDir(runtimeDir)
		if listErr != nil {
			return listErr
		}
		if match, ok := daemon.FindBestMatch(list, targetDir); ok && daemon.CanonicalPath(match.Root) == daemon.CanonicalPath(targetDir) {
			out = startResult{
				DaemonID:   match.ID,
				Root:       match.Root,
				SocketPath: match.SocketPath,
				Reused:     true,
			}
			return nil
		}
		id, idErr := daemon.GenerateID()
		if idErr != nil {
			return idErr
		}
		sockPath := filepath.Join(runtimeDir, id+".sock")
		metaPath := filepath.Join(runtimeDir, id+".json")
		exe, exeErr := os.Executable()
		if exeErr != nil {
			return exeErr
		}
		spawnArgs := []string{
			"--daemon-serve",
			"--daemon-headless",
			"--daemon-id", id,
			"--daemon-sock", sockPath,
			"--daemon-meta", metaPath,
			"--config", g.ConfigPath,
		}
		if *noSession {
			spawnArgs = append(spawnArgs, "--no-session")
		}
		if targetFile != "" {
			spawnArgs = append(spawnArgs, targetFile)
		} else {
			spawnArgs = append(spawnArgs, targetDir)
		}
		if err := daemon.SpawnAndWait(exe, spawnArgs, 8*time.Second); err != nil {
			return err
		}
		out = startResult{
			DaemonID:   id,
			Root:       targetDir,
			SocketPath: sockPath,
			Reused:     false,
		}
		return nil
	})
	if err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, out)
	}
	verb := "Started"
	if out.Reused {
		verb = "Reusing"
	}
	fmt.Fprintf(env.Stdout, "%s Dodo daemon %s (%s)\n", verb, out.DaemonID, out.Root)
	return 0, nil
}

func muxCmdAttach(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux attach", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	posArgs, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if len(posArgs) > 0 && g.Dir == "" {
		g.Dir = posArgs[0]
	}
	rd, err := resolveMuxDaemon(g)
	if err != nil {
		return 1, err
	}
	devTty, err := tcell.NewDevTty()
	if err != nil {
		return 1, err
	}
	targetDir := rd.Root
	if targetDir == "" {
		targetDir, _, _ = daemon.ResolveTarget(g.Dir)
	}
	notice, attachErr := daemon.AttachWithOptions(rd.SocketPath, targetDir, "", devTty, daemon.AttachOptions{
		WorkspaceMode: "ade",
	})
	if notice.Message != "" {
		fmt.Fprintln(env.Stderr, notice.Message)
	}
	if attachErr != nil {
		return 1, attachErr
	}
	return notice.ExitCode, nil
}

func muxCmdList(g muxGlobalOpts, args []string, env muxCLIEnv, view string) (int, error) {
	fs := flag.NewFlagSet("mux "+view, flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	var wsFilter, kindFilter string
	var listDaemonsOnly bool
	fs.StringVar(&wsFilter, "w", "", "filter by workspace ID/title/branch")
	fs.StringVar(&wsFilter, "workspace", "", "filter by workspace ID/title/branch")
	fs.StringVar(&kindFilter, "kind", "", "filter by pane kind (terminal|agent|code|review)")
	fs.BoolVar(&listDaemonsOnly, "daemons", false, "list running daemons instead of panes")
	if _, err := parseInterspersedFlags(fs, args); err != nil {
		return 1, err
	}
	if listDaemonsOnly {
		list, err := daemon.List(g.ConfigPath)
		if err != nil {
			return 1, err
		}
		if g.JSON {
			return 0, writeJSON(env.Stdout, list)
		}
		if len(list) == 0 {
			fmt.Fprintln(env.Stdout, "No running Dodo daemons.")
			return 0, nil
		}
		tw := tabwriter.NewWriter(env.Stdout, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, "ID\tPID\tSTATE\tTERMS\tAGENTS\tROOT")
		for _, info := range list {
			st := "headless"
			if info.Attached {
				st = "attached"
			}
			fmt.Fprintf(tw, "%s\t%d\t%s\t%d\t%d\t%s\n", info.ID, info.PID, st, info.Terminals, info.ActiveLanes, info.Root)
		}
		return 0, tw.Flush()
	}

	rd, err := resolveMuxDaemon(g)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	var resp daemon.MuxListResponse
	if err := daemon.Control(ctx, rd.SocketPath, daemon.ActionMuxList, daemon.MuxListRequest{
		Workspace: wsFilter,
		Kind:      kindFilter,
	}, &resp); err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	return 0, formatMuxListOutput(env.Stdout, resp, view)
}

func formatMuxListOutput(w io.Writer, resp daemon.MuxListResponse, view string) error {
	tw := tabwriter.NewWriter(w, 0, 2, 2, ' ', 0)
	switch view {
	case "workspaces":
		fmt.Fprintln(tw, "ID\tTITLE\tBRANCH\tPANES\tACTIVE\tROOT")
		for _, ws := range resp.Workspaces {
			act := ""
			if ws.Active {
				act = "*"
			}
			branch := ws.Branch
			if branch == "" {
				branch = "-"
			}
			root := ws.WorkRoot
			if root == "" {
				root = resp.Root
			}
			fmt.Fprintf(tw, "%d\t%s\t%s\t%d\t%s\t%s\n", ws.ID, ws.Title, branch, len(ws.Panes), act, root)
		}
		return tw.Flush()

	case "panes":
		fmt.Fprintln(tw, "PANE\tWS\tKIND\tTITLE\tSIZE\tSTATE\tPROC/AGENT\tCWD")
		for _, ws := range resp.Workspaces {
			for _, p := range ws.Panes {
				printPaneRow(tw, ws, p)
			}
		}
		return tw.Flush()

	default: // "tree"
		fmt.Fprintf(w, "Daemon %s  Root: %s  (%d workspace(s), %d pane(s))\n", resp.DaemonID, resp.Root, len(resp.Workspaces), resp.TotalPanes)
		fmt.Fprintln(tw, "PANE\tWS\tKIND\tTITLE\tSIZE\tSTATE\tPROC/AGENT\tCWD")
		for _, ws := range resp.Workspaces {
			for _, p := range ws.Panes {
				printPaneRow(tw, ws, p)
			}
		}
		return tw.Flush()
	}
}

func printPaneRow(tw *tabwriter.Writer, ws daemon.MuxWorkspaceInfo, p daemon.MuxPaneInfo) {
	idStr := fmt.Sprintf("%%%d", p.PaneID)
	if p.Focused {
		idStr += "*"
	}
	if p.Zoomed {
		idStr += "Z"
	}
	if p.Collapsed {
		idStr += "H" // hidden: alive but out of the layout
	}
	wsLabel := fmt.Sprintf("%d:%s", ws.ID, ws.Title)
	if len(ws.Tabs) > 1 && p.TabIndex > 0 {
		wsLabel = fmt.Sprintf("%d:%s[T%d]", ws.ID, ws.Title, p.TabIndex)
	}
	size := fmt.Sprintf("%dx%d", p.Width, p.Height)
	state := "-"
	proc := "-"
	switch p.Kind {
	case "terminal":
		if p.Exited {
			state = fmt.Sprintf("exited(%d)", p.ExitCode)
		} else if p.Idle != nil && *p.Idle {
			state = "idle"
		} else {
			state = "busy"
		}
		if p.AltScreen {
			state += "+alt"
		}
		if p.DetectedAgent != nil {
			proc = p.DetectedAgent.Name
		} else if p.Foreground != "" {
			proc = p.Foreground
		}
	case "agent":
		if p.AgentTurnActive {
			state = "running"
		} else if p.PendingPermissions > 0 {
			state = fmt.Sprintf("perm(%d)", p.PendingPermissions)
		} else if p.AgentState != "" {
			state = p.AgentState
		} else {
			state = "idle"
		}
		if p.AgentID != "" {
			proc = p.AgentID
		}
	}
	fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", idStr, wsLabel, p.Kind, p.Title, size, state, proc, p.CWD)
}

func muxCmdCapture(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux capture", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	bindTargetMuxFlag(fs, &g)
	var scrollback, lastLines int
	var ansiOut, rawOut, joinWrapped, lastCmd, fullDiff bool
	var sinceHash string
	var sinceSeq uint64
	fs.IntVar(&scrollback, "S", 0, "include N scrollback lines above viewport (negative values like -200 accepted)")
	fs.IntVar(&scrollback, "scrollback", 0, "include N scrollback lines above viewport")
	fs.IntVar(&lastLines, "n", 0, "return only the last N lines")
	fs.IntVar(&lastLines, "last", 0, "return only the last N lines")
	fs.BoolVar(&ansiOut, "e", false, "preserve ANSI SGR colors and attributes")
	fs.BoolVar(&ansiOut, "ansi", false, "preserve ANSI SGR colors and attributes")
	fs.BoolVar(&rawOut, "raw", false, "preserve trailing spaces and empty rows")
	fs.BoolVar(&joinWrapped, "J", false, "join soft-wrapped physical lines")
	fs.BoolVar(&joinWrapped, "join-wrapped", false, "join soft-wrapped physical lines")
	fs.BoolVar(&lastCmd, "last-cmd", false, "capture only the last OSC 133 command output")
	fs.BoolVar(&fullDiff, "full", false, "include full unified diff hunks for diff panes")
	fs.StringVar(&sinceHash, "since-hash", "", "return empty text if screen hash is unchanged")
	fs.Uint64Var(&sinceSeq, "since-seq", 0, "return empty text if pane output sequence is unchanged")
	if _, err := parseInterspersedFlags(fs, args); err != nil {
		return 1, err
	}
	if scrollback < 0 {
		scrollback = -scrollback
	}
	rd, err := resolveMuxDaemon(g)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var resp daemon.MuxCaptureResponse
	if err := daemon.Control(ctx, rd.SocketPath, daemon.ActionMuxCapture, daemon.MuxCaptureRequest{
		Target:          effectivePaneTarget(g.Target, rd),
		ScrollbackLines: scrollback,
		LastLines:       lastLines,
		ANSI:            ansiOut,
		Raw:             rawOut,
		JoinWrapped:     joinWrapped,
		LastCommand:     lastCmd,
		Full:            fullDiff,
		SinceHash:       sinceHash,
		SinceSeq:        sinceSeq,
	}, &resp); err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	if resp.Text != "" {
		fmt.Fprintln(env.Stdout, resp.Text)
	}
	return 0, nil
}

func muxCmdSend(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux send", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	bindTargetMuxFlag(fs, &g)
	var (
		literal, paste, enter, readStdin           bool
		delayStr, waitMatch, stableStr             string
		waitIdle, waitPerm, waitExit, captureAfter bool
		joinWrapped, lastCmd                       bool
		timeoutStr                                 string
		scrollback, lastLines                      int
	)
	fs.BoolVar(&literal, "l", false, "send text literally without key-name parsing")
	fs.BoolVar(&literal, "literal", false, "send text literally without key-name parsing")
	fs.BoolVar(&paste, "paste", false, "send via bracketed paste")
	fs.BoolVar(&enter, "enter", false, "press Enter after sending")
	fs.BoolVar(&enter, "E", false, "press Enter after sending")
	fs.BoolVar(&readStdin, "stdin", false, "read text to send from stdin")
	fs.StringVar(&delayStr, "delay", "", "submit delay before Enter (e.g. 60ms)")
	fs.StringVar(&waitMatch, "wait-match", "", "wait for screen text matching regex after send")
	fs.BoolVar(&waitIdle, "wait-idle", false, "wait for shell/agent idle after send")
	fs.BoolVar(&waitPerm, "wait-permission", false, "wake immediately if agent requests permission")
	fs.StringVar(&stableStr, "stable", "", "wait for screen hash to stay unchanged for duration (e.g. 500ms)")
	fs.BoolVar(&waitExit, "wait-exit", false, "wait for terminal process to exit after send")
	fs.StringVar(&timeoutStr, "timeout", "30s", "timeout when waiting (e.g. 30s)")
	fs.BoolVar(&captureAfter, "capture", false, "capture and output screen after send/wait")
	fs.BoolVar(&joinWrapped, "J", false, "join soft-wrapped lines during wait/capture")
	fs.BoolVar(&joinWrapped, "join-wrapped", false, "join soft-wrapped lines during wait/capture")
	fs.BoolVar(&lastCmd, "last-cmd", false, "capture only last OSC 133 command output")
	fs.IntVar(&scrollback, "S", 0, "scrollback lines when --capture is set")
	fs.IntVar(&scrollback, "scrollback", 0, "scrollback lines when --capture is set")
	fs.IntVar(&lastLines, "n", 0, "last N lines when --capture is set")
	fs.IntVar(&lastLines, "last", 0, "last N lines when --capture is set")
	sendArgs, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if scrollback < 0 {
		scrollback = -scrollback
	}
	delay, err := parseFlexibleDuration(delayStr, 0)
	if err != nil {
		return 1, err
	}
	stableDur, err := parseFlexibleDuration(stableStr, 0)
	if err != nil {
		return 1, err
	}
	timeout, err := parseFlexibleDuration(timeoutStr, 30*time.Second)
	if err != nil {
		return 1, err
	}

	if readStdin {
		raw, err := io.ReadAll(env.Stdin)
		if err != nil {
			return 1, err
		}
		sendArgs = append([]string{string(raw)}, sendArgs...)
		if !paste {
			literal = true
		}
	}
	if len(sendArgs) == 0 && !enter {
		return 1, errors.New("send requires text/key arguments, --stdin, or --enter")
	}

	rd, err := resolveMuxDaemon(g)
	if err != nil {
		return 1, err
	}
	rpcTimeout := timeout + 5*time.Second
	if rpcTimeout < 10*time.Second {
		rpcTimeout = 10 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), rpcTimeout)
	defer cancel()

	var resp daemon.MuxSendResponse
	err = daemon.Control(ctx, rd.SocketPath, daemon.ActionMuxSend, daemon.MuxSendRequest{
		Target:          effectivePaneTarget(g.Target, rd),
		Args:            sendArgs,
		Literal:         literal,
		Paste:           paste,
		Enter:           enter,
		DelayMs:         int(delay / time.Millisecond),
		WaitMatch:       waitMatch,
		WaitIdle:        waitIdle,
		WaitPermission:  waitPerm,
		StableMs:        int(stableDur / time.Millisecond),
		WaitExit:        waitExit,
		TimeoutMs:       int(timeout / time.Millisecond),
		Capture:         captureAfter,
		ScrollbackLines: scrollback,
		LastLines:       lastLines,
		JoinWrapped:     joinWrapped,
		LastCommand:     lastCmd,
	}, &resp)
	if err != nil {
		return handleWaitControlError(err, g.JSON, captureAfter, env)
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	if captureAfter && resp.Capture != nil && resp.Capture.Text != "" {
		fmt.Fprintln(env.Stdout, resp.Capture.Text)
	}
	return 0, nil
}

func handleWaitControlError(err error, asJSON, capture bool, env muxCLIEnv) (int, error) {
	var ce *daemon.ControlError
	if errors.As(err, &ce) && ce.Code == daemon.CodeControlTimeout {
		if len(ce.Payload) > 0 {
			var wResp daemon.MuxWaitResponse
			if json.Unmarshal(ce.Payload, &wResp) == nil {
				if asJSON {
					_ = writeJSON(env.Stdout, wResp)
					return muxExitTimeout, nil
				}
				if capture && wResp.Capture != nil && wResp.Capture.Text != "" {
					fmt.Fprintln(env.Stdout, wResp.Capture.Text)
				}
			}
		}
		return muxExitTimeout, err
	}
	return 1, err
}

func muxCmdWait(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux wait", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	bindTargetMuxFlag(fs, &g)
	var (
		matchRe, stableStr, intervalStr, timeoutStr string
		idle, perm, exitCond, captureAfter          bool
		joinWrapped, lastCmd                        bool
		scrollback, lastLines                       int
	)
	fs.StringVar(&matchRe, "m", "", "wait until screen text matches regex")
	fs.StringVar(&matchRe, "match", "", "wait until screen text matches regex")
	fs.BoolVar(&idle, "idle", false, "wait until shell/agent is idle")
	fs.BoolVar(&perm, "permission", false, "wait until agent requests permission approval")
	fs.StringVar(&stableStr, "stable", "", "wait until screen hash is stable for duration (e.g. 500ms)")
	fs.BoolVar(&exitCond, "exit", false, "wait until terminal process exits")
	fs.StringVar(&intervalStr, "interval", "100ms", "fallback check interval (default 100ms; event-driven)")
	fs.StringVar(&timeoutStr, "timeout", "30s", "wait timeout (default 30s)")
	fs.BoolVar(&captureAfter, "capture", false, "capture and output screen when wait finishes")
	fs.BoolVar(&joinWrapped, "J", false, "join soft-wrapped lines while matching/capturing")
	fs.BoolVar(&joinWrapped, "join-wrapped", false, "join soft-wrapped lines while matching/capturing")
	fs.BoolVar(&lastCmd, "last-cmd", false, "inspect/capture only last OSC 133 command output")
	fs.IntVar(&scrollback, "S", 0, "scrollback lines to inspect/capture")
	fs.IntVar(&scrollback, "scrollback", 0, "scrollback lines to inspect/capture")
	fs.IntVar(&lastLines, "n", 0, "last N lines to inspect/capture")
	fs.IntVar(&lastLines, "last", 0, "last N lines to inspect/capture")
	if _, err := parseInterspersedFlags(fs, args); err != nil {
		return 1, err
	}
	if scrollback < 0 {
		scrollback = -scrollback
	}
	stableDur, err := parseFlexibleDuration(stableStr, 0)
	if err != nil {
		return 1, err
	}
	interval, err := parseFlexibleDuration(intervalStr, 100*time.Millisecond)
	if err != nil {
		return 1, err
	}
	timeout, err := parseFlexibleDuration(timeoutStr, 30*time.Second)
	if err != nil {
		return 1, err
	}
	if matchRe == "" && !idle && !perm && stableDur <= 0 && !exitCond {
		return 1, errors.New("wait requires at least one of --match, --idle, --permission, --stable, or --exit")
	}

	rd, err := resolveMuxDaemon(g)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout+5*time.Second)
	defer cancel()

	var resp daemon.MuxWaitResponse
	err = daemon.Control(ctx, rd.SocketPath, daemon.ActionMuxWait, daemon.MuxWaitRequest{
		Target:          effectivePaneTarget(g.Target, rd),
		Match:           matchRe,
		Idle:            idle,
		Permission:      perm,
		StableMs:        int(stableDur / time.Millisecond),
		Exit:            exitCond,
		IntervalMs:      int(interval / time.Millisecond),
		TimeoutMs:       int(timeout / time.Millisecond),
		Capture:         captureAfter,
		ScrollbackLines: scrollback,
		LastLines:       lastLines,
		JoinWrapped:     joinWrapped,
		LastCommand:     lastCmd,
	}, &resp)
	if err != nil {
		return handleWaitControlError(err, g.JSON, captureAfter, env)
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	if captureAfter && resp.Capture != nil && resp.Capture.Text != "" {
		fmt.Fprintln(env.Stdout, resp.Capture.Text)
	}
	return 0, nil
}

func muxCmdExec(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux exec", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	bindTargetMuxFlag(fs, &g)
	var timeoutStr string
	var create, inPane bool
	fs.StringVar(&timeoutStr, "timeout", "60s", "command timeout (default 60s)")
	fs.BoolVar(&create, "create", false, "create a terminal pane if target does not exist (with --in-pane)")
	fs.BoolVar(&inPane, "in-pane", false, "execute inside a real terminal pane PTY (preserves shell env/cwd)")
	fs.BoolVar(&inPane, "pty", false, "execute inside a real terminal pane PTY (alias for --in-pane)")
	if err := fs.Parse(args); err != nil {
		return 1, err
	}
	cmd := strings.TrimSpace(strings.Join(fs.Args(), " "))
	if cmd == "" {
		return 1, errors.New("exec requires a command (e.g. dodo mux exec 'git status')")
	}
	timeout, err := parseFlexibleDuration(timeoutStr, 60*time.Second)
	if err != nil {
		return 1, err
	}
	rd, err := resolveMuxDaemon(g)
	if err != nil {
		return 1, err
	}
	target := strings.TrimSpace(g.Target)
	if inPane && target == "" && !create {
		create = true
	}

	ctx, cancel := context.WithTimeout(context.Background(), timeout+5*time.Second)
	defer cancel()

	var resp daemon.MuxExecResponse
	err = daemon.Control(ctx, rd.SocketPath, daemon.ActionMuxExec, daemon.MuxExecRequest{
		Target:    target,
		Command:   cmd,
		TimeoutMs: int(timeout / time.Millisecond),
		Create:    create,
		InPane:    inPane,
	}, &resp)
	if err != nil {
		var ce *daemon.ControlError
		if errors.As(err, &ce) && ce.Code == daemon.CodeControlTimeout {
			return muxExitTimeout, err
		}
		return 1, err
	}
	if g.JSON {
		if err := writeJSON(env.Stdout, resp); err != nil {
			return 1, err
		}
		return resp.ExitCode, nil
	}
	if resp.Output != "" {
		fmt.Fprintln(env.Stdout, resp.Output)
	}
	return resp.ExitCode, nil
}

func muxCmdSplit(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux split", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	bindTargetMuxFlag(fs, &g)
	var horiz, vert, detach, before bool
	var axis, kind, cwd, title string
	var ratio float64
	fs.BoolVar(&horiz, "h", false, "split horizontally (left/right)")
	fs.BoolVar(&vert, "v", false, "split vertically (top/bottom)")
	fs.StringVar(&axis, "axis", "", "split axis: horizontal|vertical")
	fs.StringVar(&kind, "k", "terminal", "pane kind: terminal|agent|files|diff")
	fs.StringVar(&kind, "kind", "terminal", "pane kind: terminal|agent|files|diff")
	fs.StringVar(&cwd, "c", "", "working directory for new terminal pane")
	fs.StringVar(&cwd, "cwd", "", "working directory for new terminal pane")
	fs.StringVar(&title, "title", "", "custom pane title")
	fs.Float64Var(&ratio, "ratio", 0.50, "split ratio (0.15..0.85)")
	fs.BoolVar(&before, "b", false, "place new pane before (left/top of) target pane")
	fs.BoolVar(&before, "before", false, "place new pane before (left/top of) target pane")
	fs.BoolVar(&detach, "d", false, "do not focus the newly created pane")
	fs.BoolVar(&detach, "detach", false, "do not focus the newly created pane")
	posArgs, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if axis == "" {
		if vert {
			axis = "vertical"
		} else if horiz {
			axis = "horizontal"
		} else {
			axis = "horizontal"
		}
	}
	cmd := strings.TrimSpace(strings.Join(posArgs, " "))
	focus := !detach

	rd, err := resolveMuxDaemon(g)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var resp daemon.MuxSplitResponse
	if err := daemon.Control(ctx, rd.SocketPath, daemon.ActionMuxSplit, daemon.MuxSplitRequest{
		Target: effectivePaneTarget(g.Target, rd),
		Axis:   axis,
		Kind:   kind,
		Dir:    cwd,
		Cmd:    cmd,
		Title:  title,
		Ratio:  ratio,
		Before: before,
		Focus:  &focus,
	}, &resp); err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	fmt.Fprintf(env.Stdout, "%%%d\n", resp.Pane.PaneID)
	return 0, nil
}

func muxCmdNewWorkspace(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux new-workspace", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	var title, worktree, agentID, kind string
	fs.StringVar(&title, "n", "", "workspace title")
	fs.StringVar(&title, "title", "", "workspace title")
	fs.StringVar(&worktree, "w", "", "create isolated Git worktree with branch slug")
	fs.StringVar(&worktree, "worktree", "", "create isolated Git worktree with branch slug")
	fs.StringVar(&agentID, "agent", "", "agent ID for initial agent pane")
	fs.StringVar(&kind, "kind", "", "optional extra pane kind (e.g. terminal)")
	posArgs, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if title == "" && len(posArgs) > 0 {
		title = posArgs[0]
	}
	rd, err := resolveMuxDaemon(g)
	if err != nil {
		return 1, err
	}
	timeout := 10 * time.Second
	if worktree != "" {
		timeout = 35 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	var resp daemon.MuxNewWorkspaceResponse
	if err := daemon.Control(ctx, rd.SocketPath, daemon.ActionMuxNewWorkspace, daemon.MuxNewWorkspaceRequest{
		Title:    title,
		Worktree: worktree,
		AgentID:  agentID,
		Kind:     kind,
	}, &resp); err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	fmt.Fprintf(env.Stdout, "workspace %d (%s)\n", resp.Workspace.ID, resp.Workspace.Title)
	return 0, nil
}

func muxCmdFocus(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux focus", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	bindTargetMuxFlag(fs, &g)
	posArgs, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	target := g.Target
	if target == "" && len(posArgs) > 0 {
		target = posArgs[0]
	}
	rd, err := resolveMuxDaemon(g)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	var resp daemon.MuxOKResponse
	if err := daemon.Control(ctx, rd.SocketPath, daemon.ActionMuxFocus, daemon.MuxTargetRequest{
		Target: effectivePaneTarget(target, rd),
	}, &resp); err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	if resp.Message != "" {
		fmt.Fprintln(env.Stdout, resp.Message)
	}
	return 0, nil
}

func muxCmdZoom(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux zoom", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	bindTargetMuxFlag(fs, &g)
	var on, off bool
	fs.BoolVar(&on, "on", false, "zoom pane on")
	fs.BoolVar(&off, "off", false, "unzoom workspace")
	posArgs, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	mode := "toggle"
	if on {
		mode = "on"
	} else if off {
		mode = "off"
	}
	target := g.Target
	if target == "" && len(posArgs) > 0 {
		target = posArgs[0]
	}
	rd, err := resolveMuxDaemon(g)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	var resp daemon.MuxZoomResponse
	if err := daemon.Control(ctx, rd.SocketPath, daemon.ActionMuxZoom, daemon.MuxZoomRequest{
		Target: effectivePaneTarget(target, rd),
		Mode:   mode,
	}, &resp); err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	if resp.Zoomed {
		fmt.Fprintf(env.Stdout, "zoomed %%%d\n", resp.ZoomedPaneID)
	} else {
		fmt.Fprintln(env.Stdout, "unzoomed")
	}
	return 0, nil
}

func muxCmdResize(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux resize", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	bindTargetMuxFlag(fs, &g)
	var left, right, up, down, zoomToggle bool
	var dir string
	var step float64
	fs.BoolVar(&left, "L", false, "resize left")
	fs.BoolVar(&right, "R", false, "resize right")
	fs.BoolVar(&up, "U", false, "resize up")
	fs.BoolVar(&down, "D", false, "resize down")
	fs.BoolVar(&zoomToggle, "Z", false, "toggle pane zoom (tmux resize-pane -Z compatibility)")
	fs.StringVar(&dir, "direction", "", "direction: left|right|up|down")
	fs.Float64Var(&step, "step", 0.05, "ratio step (default 0.05)")
	posArgs, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if zoomToggle {
		rd, err := resolveMuxDaemon(g)
		if err != nil {
			return 1, err
		}
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		var resp daemon.MuxZoomResponse
		if err := daemon.Control(ctx, rd.SocketPath, daemon.ActionMuxZoom, daemon.MuxZoomRequest{
			Target: effectivePaneTarget(g.Target, rd),
			Mode:   "toggle",
		}, &resp); err != nil {
			return 1, err
		}
		if g.JSON {
			return 0, writeJSON(env.Stdout, resp)
		}
		return 0, nil
	}
	if dir == "" {
		switch {
		case left:
			dir = "left"
		case right:
			dir = "right"
		case up:
			dir = "up"
		case down:
			dir = "down"
		case len(posArgs) > 0:
			dir = posArgs[0]
		}
	}
	if dir == "" {
		return 1, errors.New("resize requires a direction (-L, -R, -U, -D, or left|right|up|down)")
	}
	rd, err := resolveMuxDaemon(g)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	var resp daemon.MuxOKResponse
	if err := daemon.Control(ctx, rd.SocketPath, daemon.ActionMuxResize, daemon.MuxResizeRequest{
		Target: effectivePaneTarget(g.Target, rd),
		Dir:    dir,
		Step:   step,
	}, &resp); err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	if resp.Message != "" {
		fmt.Fprintln(env.Stdout, resp.Message)
	}
	return 0, nil
}

func muxCmdLayout(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux layout", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	var ws, tab string
	fs.StringVar(&ws, "w", "", "target workspace")
	fs.StringVar(&ws, "workspace", "", "target workspace")
	fs.StringVar(&tab, "tab", "", "target tab")
	posArgs, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if len(posArgs) == 0 {
		return 1, errors.New("layout requires a preset: main-left | columns | rows | grid")
	}
	preset := strings.ToLower(strings.TrimSpace(posArgs[0]))
	// Accept common tmux layout names seamlessly.
	switch preset {
	case "main-vertical":
		preset = "main-left"
	case "even-horizontal":
		preset = "columns"
	case "even-vertical":
		preset = "rows"
	case "tiled":
		preset = "grid"
	}
	rd, err := resolveMuxDaemon(g)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	var resp daemon.MuxOKResponse
	if err := daemon.Control(ctx, rd.SocketPath, daemon.ActionMuxLayout, daemon.MuxLayoutRequest{
		Workspace: ws,
		Tab:       tab,
		Preset:    preset,
	}, &resp); err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	if resp.Message != "" {
		fmt.Fprintln(env.Stdout, resp.Message)
	}
	return 0, nil
}

func muxCmdKillPane(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux kill-pane", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	bindTargetMuxFlag(fs, &g)
	var force bool
	fs.BoolVar(&force, "f", false, "force close running agent pane")
	fs.BoolVar(&force, "force", false, "force close running agent pane")
	posArgs, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	target := g.Target
	if target == "" && len(posArgs) > 0 {
		target = posArgs[0]
	}
	rd, err := resolveMuxDaemon(g)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	var resp daemon.MuxOKResponse
	if err := daemon.Control(ctx, rd.SocketPath, daemon.ActionMuxKillPane, daemon.MuxTargetRequest{
		Target: effectivePaneTarget(target, rd),
		Force:  force,
	}, &resp); err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	if resp.Message != "" {
		fmt.Fprintln(env.Stdout, resp.Message)
	}
	return 0, nil
}

func muxCmdKillWorkspace(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux kill-workspace", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	bindTargetMuxFlag(fs, &g)
	var force, removeWT bool
	fs.BoolVar(&force, "f", false, "force close workspace with busy agents/terminals")
	fs.BoolVar(&force, "force", false, "force close workspace with busy agents/terminals")
	fs.BoolVar(&removeWT, "remove-worktree", false, "also safely remove git worktree directory after closing")
	posArgs, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	target := g.Target
	if target == "" && len(posArgs) > 0 {
		target = posArgs[0]
	}
	rd, err := resolveMuxDaemon(g)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	var resp daemon.MuxOKResponse
	if err := daemon.Control(ctx, rd.SocketPath, daemon.ActionMuxKillWorkspace, daemon.MuxTargetRequest{
		Target:         target,
		Force:          force,
		RemoveWorktree: removeWT,
	}, &resp); err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	if resp.Message != "" {
		fmt.Fprintln(env.Stdout, resp.Message)
	}
	return 0, nil
}
