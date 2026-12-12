package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"dodo/internal/config"
	"dodo/internal/core"
	"dodo/internal/daemon"
	"dodo/internal/terminal"
	"dodo/internal/tui"
	"github.com/gdamore/tcell/v3"
)

var (
	version = "0.2.0"
	buildID = "dev"
)

func main() {
	if len(os.Args) >= 3 && os.Args[1] == daemon.SpawnHelperArg {
		if err := daemon.RunSpawnHelper(os.Args[2:]); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	code, err := run()
	if err != nil {
		fmt.Fprintln(os.Stderr, "dodo:", err)
		if code == 0 {
			code = 1
		}
		os.Exit(code)
	}
	if code != 0 {
		os.Exit(code)
	}
}

func run() (int, error) {
	if len(os.Args) >= 2 && (os.Args[1] == "mux" || os.Args[1] == "mx") {
		return runMuxCLI(os.Args[2:])
	}
	if len(os.Args) >= 2 && os.Args[1] == "hook" {
		return runHookCLI(os.Args[2:])
	}
	if len(os.Args) >= 2 && os.Args[1] == "inbox" {
		return runInboxCLI(os.Args[2:])
	}

	cfgFlag := flag.String("config", config.Path(), "configuration file")
	doctor := flag.Bool("doctor", false, "check toolchain, built-in dodo agent, and ACP Agents")
	noDaemon := flag.Bool("no-daemon", false, "run directly in foreground without background daemon")
	listDaemons := flag.Bool("list-daemons", false, "list running background project daemons")
	killDaemon := flag.Bool("kill-daemon", false, "stop the background daemon matching the current or given directory")
	killAllDaemons := flag.Bool("kill-all-daemons", false, "stop all running background daemons")
	force := flag.Bool("force", false, "force stop background daemon(s)")
	showVersion := flag.Bool("version", false, "print version")

	// Built-in dodo agent headless CLI & standard ACP v1 stdio server flags.
	agentRun := flag.String("agent-run", "", "run the built-in dodo agent headlessly on a single prompt ("+agentRunExitCodeHelp+")")
	agentMode := flag.String("agent-mode", "", "override dodo mode for --agent-run (auto|plan|ask|review)")
	agentProvider := flag.String("agent-provider", "", "override dodo LLM provider ID for --agent-run")
	agentModel := flag.String("agent-model", "", "override dodo model ID for --agent-run")
	agentAutoApprove := flag.Bool("agent-auto-approve", false, "auto-approve tool permissions in --agent-run or --acp-serve mode")
	agentTrustWorkspaceMCP := flag.Bool("agent-trust-workspace-mcp", false, "trust and launch workspace .dodo/mcp.json / .mcp.json servers during --agent-run")
	agentJSON := flag.Bool("agent-json", false, "emit NDJSON harness events to stdout during --agent-run")
	agentMaxSteps := flag.Int("agent-max-steps", -1, "optional per-turn model/tool step cap for --agent-run (-1 = use config, 0 = unlimited)")
	agentMaxCost := flag.Float64("agent-max-cost", -1, "optional estimated USD budget for --agent-run (-1 = use config, 0 = unlimited)")
	agentTimeout := flag.Duration("agent-timeout", 0, "optional wall-clock timeout for --agent-run, e.g. 30m (0 = none)")
	acpServe := flag.Bool("acp-serve", false, "expose the built-in dodo agent as a standard ACP v1 stdio server")

	// Internal daemon launcher flags.
	daemonServe := flag.Bool("daemon-serve", false, "")
	daemonHeadless := flag.Bool("daemon-headless", false, "")
	daemonID := flag.String("daemon-id", "", "")
	daemonSock := flag.String("daemon-sock", "", "")
	daemonMeta := flag.String("daemon-meta", "", "")
	daemonReadyFD := flag.Int("daemon-ready-fd", -1, "")

	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "Usage: dodo [options] [directory]")
		fmt.Fprintln(os.Stderr, "       dodo mux <command> [args...]")
		fmt.Fprintln(os.Stderr, "       dodo hook <emit|config|install|uninstall|status|test> [args...]")
		fmt.Fprintln(os.Stderr, "       dodo inbox <list|send|ack|watch|clear|path> [args...]")
		fmt.Fprintln(os.Stderr, "")
		flag.VisitAll(func(f *flag.Flag) {
			if strings.HasPrefix(f.Name, "daemon-") {
				return
			}
			s := fmt.Sprintf("  -%s", f.Name)
			name, usage := flag.UnquoteUsage(f)
			if name != "" {
				s += " " + name
			}
			if len(s) <= 4 {
				s += "\t"
			} else {
				s += "\n    \t"
			}
			s += usage
			if f.DefValue != "" && f.DefValue != "false" && f.DefValue != "0" {
				s += fmt.Sprintf(" (default %q)", f.DefValue)
			}
			fmt.Fprintln(os.Stderr, s)
		})
	}
	flag.Parse()

	if *showVersion {
		fmt.Println("dodo", version)
		return 0, nil
	}

	cfgPath := *cfgFlag
	if abs, err := filepath.Abs(cfgPath); err == nil {
		cfgPath = abs
	}

	if *daemonServe {
		if err := runDaemonServer(cfgPath, *daemonHeadless, *daemonID, *daemonSock, *daemonMeta, *daemonReadyFD, flag.Arg(0)); err != nil {
			return 1, err
		}
		return 0, nil
	}

	if *listDaemons {
		return 0, cmdListDaemons(cfgPath)
	}
	if *killAllDaemons {
		return 0, cmdKillAllDaemons(cfgPath, *force)
	}
	if *killDaemon {
		return 0, cmdKillDaemon(cfgPath, flag.Arg(0), *force)
	}

	cfg, err := config.Load(cfgPath)
	if err != nil {
		return 1, err
	}
	if *doctor {
		fmt.Print(config.Doctor(cfg))
		return 0, nil
	}
	if *acpServe {
		return 0, runACPServerCLI(cfg, *agentAutoApprove)
	}
	if strings.TrimSpace(*agentRun) != "" {
		return runNativeAgentCLI(cfg, agentCLIOptions{
			Prompt:            *agentRun,
			Mode:              *agentMode,
			ProviderID:        *agentProvider,
			Model:             *agentModel,
			AutoApprove:       *agentAutoApprove,
			TrustWorkspaceMCP: *agentTrustWorkspaceMCP,
			JSONOutput:        *agentJSON,
			Workspace:         flag.Arg(0),
			MaxSteps:          *agentMaxSteps,
			MaxCostUSD:        *agentMaxCost,
			Timeout:           *agentTimeout,
		})
	}

	posArg := flag.Arg(0)
	if *noDaemon || !daemon.Supported() {
		return 0, runStandalone(cfg, posArg)
	}
	return runWithDaemon(cfgPath, posArg)
}

func resolveRootArg(arg string) (string, error) {
	if strings.TrimSpace(arg) == "" {
		return os.Getwd()
	}
	abs, err := filepath.Abs(arg)
	if err != nil {
		return "", err
	}
	st, err := os.Stat(abs)
	if err == nil && !st.IsDir() {
		return filepath.Dir(abs), nil
	}
	return abs, nil
}

func runStandalone(cfg config.Config, target string) error {
	root, err := resolveRootArg(target)
	if err != nil {
		return err
	}
	tty, err := tcell.NewDevTty()
	if err != nil {
		return err
	}
	inputTTY := terminal.NewInputTty(tty, os.Getenv("TERM"))
	colorTTY := terminal.NewColorTty(inputTTY)
	screen, err := tcell.NewTerminfoScreenFromTty(colorTTY)
	if err != nil {
		_ = tty.Close()
		return err
	}
	if err = screen.Init(); err != nil {
		_ = tty.Close()
		return err
	}
	defer screen.Fini()
	if cfg.MouseCapture {
		screen.EnableMouse()
	}
	screen.EnablePaste()
	colorTTY.RequestColors()

	var app *tui.App
	mgr := core.NewWorkspaceManager(core.ManagerOptions{
		Root:   root,
		Config: cfg,
		OnChange: func() {
			if app != nil {
				app.Notify()
			}
		},
	})
	defer mgr.Close()

	app = tui.New(tui.AppOptions{
		Manager: mgr,
		Config:  cfg,
		Screen:  screen,
		Version: version,
	})
	return app.Run(context.Background())
}

func runWithDaemon(cfgPath, targetArg string) (int, error) {
	devTty, err := tcell.NewDevTty()
	if err != nil {
		return 1, err
	}
	targetDir, targetFile, err := daemon.ResolveTarget(targetArg)
	if err != nil {
		_ = devTty.Close()
		return 1, err
	}
	runtimeDir, err := daemon.RuntimeDir(cfgPath)
	if err != nil {
		_ = devTty.Close()
		return 1, err
	}

	var notice daemon.DetachPayload
	var attachErr error
	for attempt := range 2 {
		var sockPath string
		var matchedExisting bool
		err = daemon.WithRegistryLock(runtimeDir, func() error {
			list, listErr := daemon.ListInDir(runtimeDir)
			if listErr != nil {
				return listErr
			}
			if match, ok := daemon.FindBestMatch(list, targetDir); ok {
				sockPath = match.SocketPath
				matchedExisting = true
				return nil
			}
			id, idErr := daemon.GenerateID()
			if idErr != nil {
				return idErr
			}
			sockPath = filepath.Join(runtimeDir, id+".sock")
			metaPath := filepath.Join(runtimeDir, id+".json")
			exe, exeErr := os.Executable()
			if exeErr != nil {
				return exeErr
			}
			spawnArgs := []string{
				"--daemon-serve",
				"--daemon-id", id,
				"--daemon-sock", sockPath,
				"--daemon-meta", metaPath,
				"--config", cfgPath,
				targetDir,
			}
			return daemon.SpawnAndWait(exe, spawnArgs, 8*time.Second)
		})
		if err != nil {
			_ = devTty.Close()
			return 1, err
		}

		notice, attachErr = daemon.AttachWithOptions(sockPath, targetDir, targetFile, devTty, daemon.AttachOptions{
			WorkspaceMode: "ade",
		})
		if attachErr == nil {
			break
		}
		if attempt == 0 && matchedExisting && (errors.Is(attachErr, syscall.ECONNREFUSED) || errors.Is(attachErr, syscall.ECONNRESET) || os.IsNotExist(attachErr) || strings.Contains(attachErr.Error(), "shutting down")) {
			continue
		}
		break
	}

	if notice.Message != "" {
		fmt.Fprintln(os.Stderr, notice.Message)
	}
	if attachErr != nil {
		return 1, attachErr
	}
	return notice.ExitCode, nil
}

func runDaemonServer(cfgPath string, headless bool, id, sockPath, metaPath string, readyFD int, targetArg string) error {
	daemon.IgnoreSIGHUP()
	if id == "" || sockPath == "" || metaPath == "" {
		err := errors.New("missing internal daemon arguments")
		daemon.SignalReady(readyFD, err)
		return err
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		daemon.SignalReady(readyFD, err)
		return err
	}
	root, err := resolveRootArg(targetArg)
	if err != nil {
		daemon.SignalReady(readyFD, err)
		return err
	}

	var app *tui.App
	mgr := core.NewWorkspaceManager(core.ManagerOptions{
		Root:       root,
		Config:     cfg,
		DaemonID:   id,
		DaemonSock: sockPath,
		OnChange: func() {
			if app != nil {
				app.Notify()
			}
		},
	})
	defer mgr.Close()

	srv, err := daemon.NewServer(id, sockPath, metaPath, cfgPath, version, root)
	if err != nil {
		daemon.SignalReady(readyFD, err)
		return err
	}
	defer srv.Close()

	app = tui.New(tui.AppOptions{
		Manager:  mgr,
		Config:   cfg,
		Daemon:   srv,
		Headless: headless,
		Version:  version,
	})

	attachTimeout := 15 * time.Second
	if headless {
		attachTimeout = 0
	}
	srv.Start(attachTimeout)
	daemon.SignalReady(readyFD, nil)
	return app.RunDaemon(context.Background())
}

func cmdListDaemons(cfgPath string) error {
	if !daemon.Supported() {
		return daemon.ErrUnsupported
	}
	runtimeDir, err := daemon.RuntimeDir(cfgPath)
	if err != nil {
		return err
	}
	list, err := daemon.ListInDir(runtimeDir)
	if err != nil {
		return err
	}
	if len(list) == 0 {
		fmt.Println("No running dodo daemons.")
		return nil
	}
	tw := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tPID\tSTATE\tAGENTS\tTERMS\tROOT")
	for _, d := range list {
		state := "detached"
		if d.Attached {
			state = "attached"
		}
		fmt.Fprintf(tw, "%s\t%d\t%s\t%d\t%d\t%s\n", d.ID, d.PID, state, d.ActiveAgents, d.Terminals, d.Root)
	}
	return tw.Flush()
}

func cmdKillDaemon(cfgPath, targetArg string, force bool) error {
	if !daemon.Supported() {
		return daemon.ErrUnsupported
	}
	targetDir, _, err := daemon.ResolveTarget(targetArg)
	if err != nil {
		return err
	}
	runtimeDir, err := daemon.RuntimeDir(cfgPath)
	if err != nil {
		return err
	}
	list, err := daemon.ListInDir(runtimeDir)
	if err != nil {
		return err
	}
	match, ok := daemon.FindBestMatch(list, targetDir)
	if !ok {
		return fmt.Errorf("no running daemon matches %s", targetDir)
	}
	return daemon.RequestShutdown(match.SocketPath, force, 8*time.Second)
}

func cmdKillAllDaemons(cfgPath string, force bool) error {
	if !daemon.Supported() {
		return daemon.ErrUnsupported
	}
	runtimeDir, err := daemon.RuntimeDir(cfgPath)
	if err != nil {
		return err
	}
	list, err := daemon.ListInDir(runtimeDir)
	if err != nil {
		return err
	}
	for _, d := range list {
		if err := daemon.RequestShutdown(d.SocketPath, force, 8*time.Second); err != nil {
			return err
		}
	}
	return nil
}
