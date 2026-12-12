package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"dodo/internal/daemon"
	"dodo/internal/terminal"
)

func muxCmdStop(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux stop", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	var force, idleOnly bool
	fs.BoolVar(&force, "f", false, "force shutdown even with active terminals/agents")
	fs.BoolVar(&force, "force", false, "force shutdown even with active terminals/agents")
	fs.BoolVar(&idleOnly, "idle", false, "only shut down if daemon has no active clients, agents, or terminals")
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
	if idleOnly && !force {
		err = daemon.RequestIdleShutdown(rd.SocketPath, 5*time.Second)
	} else {
		err = daemon.RequestShutdown(rd.SocketPath, force, 5*time.Second)
	}
	if err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, map[string]any{"ok": true, "daemonId": rd.DaemonID, "root": rd.Root})
	}
	label := rd.DaemonID
	if label == "" {
		label = rd.SocketPath
	}
	fmt.Fprintf(env.Stdout, "Stopped Dodo daemon %s\n", label)
	return 0, nil
}

func muxCmdShellInit(_ muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux shell-init", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	posArgs, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	shell := "zsh"
	if len(posArgs) > 0 {
		shell = posArgs[0]
	}
	script, err := terminal.ShellInitScript(shell)
	if err != nil {
		return 1, err
	}
	fmt.Fprint(env.Stdout, script)
	return 0, nil
}

func muxCmdEvents(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux events", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	bindTargetMuxFlag(fs, &g)
	var typesCSV, timeoutStr string
	fs.StringVar(&typesCSV, "types", "", "comma-separated event types filter (e.g. pane.exited,agent.permission)")
	fs.StringVar(&timeoutStr, "timeout", "", "optional stream duration before exiting (e.g. 30s)")
	if _, err := parseInterspersedFlags(fs, args); err != nil {
		return 1, err
	}
	var types []string
	for _, t := range strings.Split(typesCSV, ",") {
		if t = strings.TrimSpace(t); t != "" {
			types = append(types, t)
		}
	}
	rd, err := resolveMuxDaemon(g)
	if err != nil {
		return 1, err
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if strings.TrimSpace(timeoutStr) != "" {
		dur, err := parseFlexibleDuration(timeoutStr, 0)
		if err != nil {
			return 1, err
		}
		if dur > 0 {
			var tCancel context.CancelFunc
			ctx, tCancel = context.WithTimeout(ctx, dur)
			defer tCancel()
		}
	}
	err = daemon.Subscribe(ctx, rd.SocketPath, daemon.MuxSubscribeRequest{
		Kind:   "events",
		Target: strings.TrimSpace(g.Target),
		Types:  types,
	}, func(raw json.RawMessage) error {
		if g.JSON {
			_, werr := fmt.Fprintf(env.Stdout, "%s\n", string(raw))
			return werr
		}
		var ev daemon.MuxEvent
		if json.Unmarshal(raw, &ev) != nil {
			_, werr := fmt.Fprintf(env.Stdout, "%s\n", string(raw))
			return werr
		}
		ts := time.UnixMilli(ev.TimestampMs).Format("15:04:05.000")
		var parts []string
		if ev.WorkspaceID > 0 {
			parts = append(parts, fmt.Sprintf("ws=%d", ev.WorkspaceID))
		}
		if ev.PaneID > 0 {
			parts = append(parts, fmt.Sprintf("pane=%%%d", ev.PaneID))
		}
		if ev.ExitCode != nil {
			parts = append(parts, fmt.Sprintf("exit=%d", *ev.ExitCode))
		}
		if ev.Detail != "" {
			parts = append(parts, ev.Detail)
		}
		_, werr := fmt.Fprintf(env.Stdout, "%s  %-22s  %s\n", ts, ev.Type, strings.Join(parts, " "))
		return werr
	})
	if err != nil {
		return 1, err
	}
	return 0, nil
}

func muxCmdFollow(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux follow", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	bindTargetMuxFlag(fs, &g)
	var ansiOut, noSnapshot bool
	var scrollback int
	var timeoutStr string
	fs.BoolVar(&ansiOut, "e", false, "preserve ANSI colors and attributes")
	fs.BoolVar(&ansiOut, "ansi", false, "preserve ANSI colors and attributes")
	fs.BoolVar(&noSnapshot, "no-snapshot", false, "only emit new output arriving after attach")
	fs.IntVar(&scrollback, "S", 200, "scrollback lines to track for delta detection")
	fs.IntVar(&scrollback, "scrollback", 200, "scrollback lines to track for delta detection")
	fs.StringVar(&timeoutStr, "timeout", "", "optional follow duration before exiting")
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
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if strings.TrimSpace(timeoutStr) != "" {
		dur, err := parseFlexibleDuration(timeoutStr, 0)
		if err != nil {
			return 1, err
		}
		if dur > 0 {
			var tCancel context.CancelFunc
			ctx, tCancel = context.WithTimeout(ctx, dur)
			defer tCancel()
		}
	}
	err = daemon.Subscribe(ctx, rd.SocketPath, daemon.MuxSubscribeRequest{
		Kind:            "follow",
		Target:          effectivePaneTarget(target, rd),
		ANSI:            ansiOut,
		ScrollbackLines: scrollback,
		IncludeSnapshot: !noSnapshot,
	}, func(raw json.RawMessage) error {
		if g.JSON {
			_, werr := fmt.Fprintf(env.Stdout, "%s\n", string(raw))
			return werr
		}
		var ev daemon.MuxEvent
		if json.Unmarshal(raw, &ev) != nil {
			return nil
		}
		if ev.Text != "" {
			_, werr := fmt.Fprintln(env.Stdout, ev.Text)
			return werr
		}
		return nil
	})
	if err != nil {
		return 1, err
	}
	return 0, nil
}

func muxCmdHide(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	return muxSimpleTargetAction(g, args, env, "mux hide", daemon.ActionMuxHide)
}

func muxCmdShow(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	return muxSimpleTargetAction(g, args, env, "mux show", daemon.ActionMuxShow)
}

func muxSimpleTargetAction(g muxGlobalOpts, args []string, env muxCLIEnv, name, action string) (int, error) {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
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
	if err := daemon.Control(ctx, rd.SocketPath, action, daemon.MuxTargetRequest{
		Target: effectivePaneTarget(target, rd),
	}, &resp); err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	return 0, nil
}

func muxCmdToggle(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux toggle", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	var ws string
	fs.StringVar(&ws, "w", "", "target workspace")
	fs.StringVar(&ws, "workspace", "", "target workspace")
	posArgs, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if len(posArgs) == 0 {
		return 1, errors.New("toggle requires a pane kind (terminal|diff|files|agent)")
	}
	rd, err := resolveMuxDaemon(g)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	var resp daemon.MuxOKResponse
	if err := daemon.Control(ctx, rd.SocketPath, daemon.ActionMuxToggle, daemon.MuxToggleRequest{
		Workspace: ws,
		Kind:      posArgs[0],
	}, &resp); err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	fmt.Fprintf(env.Stdout, "%s %%%d\n", resp.Message, resp.PaneID)
	return 0, nil
}

func muxCmdNewTab(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux new-tab", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	var ws, kind, title string
	var detach bool
	fs.StringVar(&ws, "w", "", "target workspace")
	fs.StringVar(&ws, "workspace", "", "target workspace")
	fs.StringVar(&kind, "k", "agent", "initial pane kind: agent|terminal|files|diff")
	fs.StringVar(&kind, "kind", "agent", "initial pane kind: agent|terminal|files|diff")
	fs.StringVar(&title, "title", "", "tab title")
	fs.StringVar(&title, "n", "", "tab title")
	fs.BoolVar(&detach, "d", false, "do not focus the newly created tab")
	fs.BoolVar(&detach, "detach", false, "do not focus the newly created tab")
	posArgs, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if title == "" && len(posArgs) > 0 {
		title = posArgs[0]
	}
	focus := !detach
	rd, err := resolveMuxDaemon(g)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var resp daemon.MuxNewTabResponse
	if err := daemon.Control(ctx, rd.SocketPath, daemon.ActionMuxNewTab, daemon.MuxNewTabRequest{
		Workspace: ws,
		Kind:      kind,
		Title:     title,
		Focus:     &focus,
	}, &resp); err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	fmt.Fprintf(env.Stdout, "@%d (%%%d)\n", resp.Tab.ID, resp.Pane.PaneID)
	return 0, nil
}

func muxCmdListTabs(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux list-tabs", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	var ws string
	fs.StringVar(&ws, "w", "", "target workspace")
	fs.StringVar(&ws, "workspace", "", "target workspace")
	if _, err := parseInterspersedFlags(fs, args); err != nil {
		return 1, err
	}
	rd, err := resolveMuxDaemon(g)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	var resp daemon.MuxListTabsResponse
	if err := daemon.Control(ctx, rd.SocketPath, daemon.ActionMuxListTabs, daemon.MuxListTabsRequest{
		Workspace: ws,
	}, &resp); err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	tw := tabwriter.NewWriter(env.Stdout, 0, 2, 2, ' ', 0)
	fmt.Fprintln(tw, "TAB\tINDEX\tTITLE\tPANES\tHIDDEN\tACTIVE_PANE")
	for _, tb := range resp.Tabs {
		idStr := fmt.Sprintf("@%d", tb.ID)
		if tb.Active {
			idStr += "*"
		}
		fmt.Fprintf(tw, "%s\t%d\t%s\t%d\t%d\t%%%d\n", idStr, tb.Index, tb.Title, tb.PaneCount, tb.HiddenCount, tb.ActivePaneID)
	}
	return 0, tw.Flush()
}

func muxCmdSwitchTab(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux switch-tab", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	var ws string
	fs.StringVar(&ws, "w", "", "target workspace")
	fs.StringVar(&ws, "workspace", "", "target workspace")
	posArgs, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if len(posArgs) == 0 {
		return 1, errors.New("switch-tab requires a tab spec (@id, index, title, next, or prev)")
	}
	rd, err := resolveMuxDaemon(g)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	var resp daemon.MuxOKResponse
	if err := daemon.Control(ctx, rd.SocketPath, daemon.ActionMuxSwitchTab, daemon.MuxSwitchTabRequest{
		Workspace: ws,
		Tab:       posArgs[0],
	}, &resp); err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	return 0, nil
}

func muxCmdRenameTab(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux rename-tab", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	var ws, tab string
	fs.StringVar(&ws, "w", "", "target workspace")
	fs.StringVar(&ws, "workspace", "", "target workspace")
	fs.StringVar(&tab, "tab", "", "target tab (defaults to active tab)")
	posArgs, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	title := strings.Join(posArgs, " ")
	rd, err := resolveMuxDaemon(g)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	var resp daemon.MuxOKResponse
	if err := daemon.Control(ctx, rd.SocketPath, daemon.ActionMuxRenameTab, daemon.MuxRenameRequest{
		Workspace: ws,
		Tab:       tab,
		Title:     title,
	}, &resp); err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	return 0, nil
}

func muxCmdKillTab(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux kill-tab", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	var ws, tab string
	var force bool
	fs.StringVar(&ws, "w", "", "target workspace")
	fs.StringVar(&ws, "workspace", "", "target workspace")
	fs.StringVar(&tab, "tab", "", "target tab (defaults to active tab)")
	fs.BoolVar(&force, "f", false, "force close tab with busy agents/terminals")
	fs.BoolVar(&force, "force", false, "force close tab with busy agents/terminals")
	posArgs, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if tab == "" && len(posArgs) > 0 {
		tab = posArgs[0]
	}
	rd, err := resolveMuxDaemon(g)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	var resp daemon.MuxOKResponse
	if err := daemon.Control(ctx, rd.SocketPath, daemon.ActionMuxKillTab, daemon.MuxKillTabRequest{
		Workspace: ws,
		Tab:       tab,
		Force:     force,
	}, &resp); err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	return 0, nil
}

func muxCmdRenameWorkspace(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux rename-workspace", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	bindTargetMuxFlag(fs, &g)
	var ws string
	fs.StringVar(&ws, "w", "", "target workspace")
	fs.StringVar(&ws, "workspace", "", "target workspace")
	posArgs, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if ws == "" {
		ws = g.Target
	}
	title := strings.Join(posArgs, " ")
	rd, err := resolveMuxDaemon(g)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	var resp daemon.MuxOKResponse
	if err := daemon.Control(ctx, rd.SocketPath, daemon.ActionMuxRenameWorkspace, daemon.MuxRenameRequest{
		Workspace: ws,
		Title:     title,
	}, &resp); err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	return 0, nil
}

func muxCmdRenamePane(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux rename-pane", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	bindTargetMuxFlag(fs, &g)
	posArgs, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	title := strings.Join(posArgs, " ")
	rd, err := resolveMuxDaemon(g)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	var resp daemon.MuxOKResponse
	if err := daemon.Control(ctx, rd.SocketPath, daemon.ActionMuxRenamePane, daemon.MuxRenameRequest{
		Target: effectivePaneTarget(g.Target, rd),
		Title:  title,
	}, &resp); err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	return 0, nil
}

func muxCmdRespawnPane(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux respawn-pane", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	bindTargetMuxFlag(fs, &g)
	var force bool
	fs.BoolVar(&force, "f", false, "force respawn busy terminal pane")
	fs.BoolVar(&force, "force", false, "force respawn busy terminal pane")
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
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var resp daemon.MuxOKResponse
	if err := daemon.Control(ctx, rd.SocketPath, daemon.ActionMuxRespawnPane, daemon.MuxTargetRequest{
		Target: effectivePaneTarget(target, rd),
		Force:  force,
	}, &resp); err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	return 0, nil
}

func muxCmdSwapPane(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux swap-pane", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	bindTargetMuxFlag(fs, &g)
	var src string
	fs.StringVar(&src, "s", "", "source pane (defaults to active pane)")
	fs.StringVar(&src, "source", "", "source pane (defaults to active pane)")
	posArgs, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	dst := g.Target
	if len(posArgs) >= 2 && src == "" && dst == "" {
		src, dst = posArgs[0], posArgs[1]
	} else if len(posArgs) >= 1 && dst == "" {
		dst = posArgs[0]
	}
	if strings.TrimSpace(dst) == "" {
		return 1, errors.New("swap-pane requires a target pane (e.g. dodo mux swap-pane %2 or swap-pane %1 %2)")
	}
	rd, err := resolveMuxDaemon(g)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	var resp daemon.MuxOKResponse
	if err := daemon.Control(ctx, rd.SocketPath, daemon.ActionMuxSwapPane, daemon.MuxSwapPaneRequest{
		Source: effectivePaneTarget(src, rd),
		Target: dst,
	}, &resp); err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	return 0, nil
}

func muxCmdPermissions(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux permissions", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	bindTargetMuxFlag(fs, &g)
	if _, err := parseInterspersedFlags(fs, args); err != nil {
		return 1, err
	}
	rd, err := resolveMuxDaemon(g)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	var resp daemon.MuxPermissionsResponse
	if err := daemon.Control(ctx, rd.SocketPath, daemon.ActionMuxPermissions, daemon.MuxPermissionsRequest{
		Target: strings.TrimSpace(g.Target),
	}, &resp); err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	if len(resp.Permissions) == 0 {
		fmt.Fprintln(env.Stdout, "No pending permission requests.")
		return 0, nil
	}
	tw := tabwriter.NewWriter(env.Stdout, 0, 2, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tPANE\tAGENT\tTOOL\tTITLE\tDETAIL")
	for _, p := range resp.Permissions {
		fmt.Fprintf(tw, "%s\t%%%d\t%s\t%s\t%s\t%s\n", p.ID, p.PaneID, p.AgentName, p.ToolName, p.Title, p.Detail)
	}
	return 0, tw.Flush()
}

func muxCmdApprove(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux approve", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	bindTargetMuxFlag(fs, &g)
	var permID string
	var allow, always, deny, cancelFlag bool
	fs.StringVar(&permID, "id", "", "specific permission ID (defaults to oldest pending)")
	fs.BoolVar(&allow, "allow", false, "allow once")
	fs.BoolVar(&always, "always", false, "allow always (when permitted)")
	fs.BoolVar(&deny, "deny", false, "reject permission request")
	fs.BoolVar(&deny, "reject", false, "reject permission request")
	fs.BoolVar(&cancelFlag, "cancel", false, "cancel permission request")
	posArgs, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if permID == "" && len(posArgs) > 0 {
		permID = posArgs[0]
	}
	chosen := 0
	for _, b := range []bool{allow, always, deny, cancelFlag} {
		if b {
			chosen++
		}
	}
	if chosen > 1 {
		return 1, errors.New("approve accepts only one of --allow, --always, --deny, or --cancel")
	}
	decision := ""
	switch {
	case always:
		decision = "allow_always"
	case deny:
		decision = "reject"
	case cancelFlag:
		decision = "cancel"
	case allow:
		decision = "allow_once"
	default:
		return 1, errors.New("approve requires one of --allow, --always, --deny, or --cancel")
	}
	rd, err := resolveMuxDaemon(g)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	var resp daemon.MuxApproveResponse
	if err := daemon.Control(ctx, rd.SocketPath, daemon.ActionMuxApprove, daemon.MuxApproveRequest{
		Target:       strings.TrimSpace(g.Target),
		PermissionID: permID,
		Decision:     decision,
	}, &resp); err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	fmt.Fprintf(env.Stdout, "%s %s on %%%d\n", resp.Decision, resp.PermissionID, resp.PaneID)
	return 0, nil
}

func muxCmdAgent(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux agent", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	bindTargetMuxFlag(fs, &g)
	var providerID string
	var followUp bool
	fs.StringVar(&providerID, "provider", "", "provider ID (for `agent model`)")
	fs.BoolVar(&followUp, "follow", false, "queue as follow-up after current turn (for `agent queue`)")
	posArgs, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if len(posArgs) == 0 {
		return 1, errors.New("agent requires an operation: cancel|mode|model|switch|queue|clear|compact|rewind")
	}
	op := posArgs[0]
	val := strings.TrimSpace(strings.Join(posArgs[1:], " "))
	rd, err := resolveMuxDaemon(g)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var resp daemon.MuxAgentResponse
	if err := daemon.Control(ctx, rd.SocketPath, daemon.ActionMuxAgent, daemon.MuxAgentRequest{
		Target:     strings.TrimSpace(g.Target),
		Op:         op,
		Value:      val,
		ProviderID: providerID,
		FollowUp:   followUp,
	}, &resp); err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	if resp.Message != "" {
		fmt.Fprintln(env.Stdout, resp.Message)
	} else if resp.Mode != "" {
		fmt.Fprintln(env.Stdout, resp.Mode)
	} else if resp.Model != "" {
		fmt.Fprintln(env.Stdout, resp.Model)
	} else if resp.AgentID != "" {
		fmt.Fprintln(env.Stdout, resp.AgentID)
	}
	return 0, nil
}

func muxCmdOpen(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux open", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	bindTargetMuxFlag(fs, &g)
	posArgs, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if len(posArgs) == 0 {
		return 1, errors.New("open requires a file path (e.g. dodo mux open main.go:42)")
	}
	pathSpec := posArgs[0]
	line := 0
	if idx := strings.LastIndexByte(pathSpec, ':'); idx > 0 {
		if n, err := strconv.Atoi(pathSpec[idx+1:]); err == nil && n > 0 {
			line = n
			pathSpec = pathSpec[:idx]
		}
	}
	rd, err := resolveMuxDaemon(g)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var resp daemon.MuxOpenResponse
	if err := daemon.Control(ctx, rd.SocketPath, daemon.ActionMuxOpen, daemon.MuxOpenRequest{
		Target: strings.TrimSpace(g.Target),
		Path:   pathSpec,
		Line:   line,
	}, &resp); err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	fmt.Fprintf(env.Stdout, "opened %s in %%%d\n", resp.Path, resp.PaneID)
	return 0, nil
}

func muxCmdDumpLayout(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux dump-layout", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	var ws string
	fs.StringVar(&ws, "w", "", "target workspace")
	fs.StringVar(&ws, "workspace", "", "target workspace")
	posArgs, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if ws == "" && len(posArgs) > 0 {
		ws = posArgs[0]
	}
	rd, err := resolveMuxDaemon(g)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	var spec daemon.MuxLayoutSpec
	if err := daemon.Control(ctx, rd.SocketPath, daemon.ActionMuxDumpLayout, daemon.MuxTargetRequest{
		Target: ws,
	}, &spec); err != nil {
		return 1, err
	}
	return 0, writeJSON(env.Stdout, spec)
}

func muxCmdApplyLayout(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux apply", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	var ws string
	var newWS, force bool
	fs.StringVar(&ws, "w", "", "target workspace")
	fs.StringVar(&ws, "workspace", "", "target workspace")
	fs.BoolVar(&newWS, "new-workspace", false, "create a new workspace instead of replacing current workspace tabs")
	fs.BoolVar(&force, "f", false, "force replace busy agents/terminals in target workspace")
	fs.BoolVar(&force, "force", false, "force replace busy agents/terminals in target workspace")
	posArgs, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if len(posArgs) == 0 {
		return 1, errors.New("apply requires a layout JSON file path (or '-' for stdin)")
	}
	var raw []byte
	if posArgs[0] == "-" {
		raw, err = io.ReadAll(env.Stdin)
	} else {
		raw, err = os.ReadFile(posArgs[0])
	}
	if err != nil {
		return 1, err
	}
	var spec daemon.MuxLayoutSpec
	if err := json.Unmarshal(raw, &spec); err != nil {
		return 1, fmt.Errorf("invalid layout JSON: %w", err)
	}
	rd, err := resolveMuxDaemon(g)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	defer cancel()
	var resp daemon.MuxApplyLayoutResponse
	if err := daemon.Control(ctx, rd.SocketPath, daemon.ActionMuxApplyLayout, daemon.MuxApplyLayoutRequest{
		Workspace:    ws,
		NewWorkspace: newWS,
		Force:        force,
		Spec:         spec,
	}, &resp); err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	fmt.Fprintf(env.Stdout, "applied layout to workspace %d (%s, %d tab(s), %d pane(s))\n",
		resp.Workspace.ID, resp.Workspace.Title, len(resp.Workspace.Tabs), len(resp.Workspace.Panes))
	return 0, nil
}

func muxCmdBatch(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux batch", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	var stopOnError bool
	var timeoutStr string
	fs.BoolVar(&stopOnError, "stop-on-error", false, "stop executing remaining batch items after first error")
	fs.StringVar(&timeoutStr, "timeout", "60s", "batch RPC timeout (default 60s)")
	posArgs, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	timeout, err := parseFlexibleDuration(timeoutStr, 60*time.Second)
	if err != nil {
		return 1, err
	}
	var r io.Reader = env.Stdin
	if len(posArgs) > 0 && posArgs[0] != "-" {
		f, err := os.Open(posArgs[0])
		if err != nil {
			return 1, err
		}
		defer f.Close()
		r = f
	}
	data, err := io.ReadAll(r)
	if err != nil {
		return 1, err
	}
	items, err := parseMuxBatchItems(data)
	if err != nil {
		return 1, err
	}
	rd, err := resolveMuxDaemon(g)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout+5*time.Second)
	defer cancel()
	var resp daemon.MuxBatchResponse
	if err := daemon.Control(ctx, rd.SocketPath, daemon.ActionMuxBatch, daemon.MuxBatchRequest{
		Items:       items,
		StopOnError: stopOnError,
	}, &resp); err != nil {
		return 1, err
	}
	if err := writeJSON(env.Stdout, resp); err != nil {
		return 1, err
	}
	if !resp.OK {
		return 1, nil
	}
	return 0, nil
}

func parseMuxBatchItems(data []byte) ([]daemon.MuxBatchItem, error) {
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" {
		return nil, errors.New("batch input is empty")
	}
	// Accept either a JSON array of items or newline-delimited JSON objects (JSONL).
	if strings.HasPrefix(trimmed, "[") {
		var items []daemon.MuxBatchItem
		if err := json.Unmarshal([]byte(trimmed), &items); err != nil {
			return nil, fmt.Errorf("invalid batch JSON array: %w", err)
		}
		return items, nil
	}
	var items []daemon.MuxBatchItem
	sc := bufio.NewScanner(strings.NewReader(trimmed))
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	lineNo := 0
	for sc.Scan() {
		lineNo++
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "//") {
			continue
		}
		var item daemon.MuxBatchItem
		if err := json.Unmarshal([]byte(line), &item); err != nil {
			return nil, fmt.Errorf("invalid batch JSONL line %d: %w", lineNo, err)
		}
		if strings.TrimSpace(item.Action) == "" {
			return nil, fmt.Errorf("batch line %d missing action", lineNo)
		}
		items = append(items, item)
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	return items, nil
}
