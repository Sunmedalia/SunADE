package main

import (
	"bytes"
	"flag"
	"strings"
	"testing"
	"time"

	"dodo/internal/daemon"
)

func TestExtractMuxGlobals(t *testing.T) {
	opts, rest, err := extractMuxGlobals([]string{"--daemon", "abc123", "--json", "-t", "term", "capture", "-n", "20"})
	if err != nil {
		t.Fatalf("extractMuxGlobals failed: %v", err)
	}
	if opts.DaemonID != "abc123" || !opts.JSON || opts.Target != "term" {
		t.Fatalf("unexpected globals: %+v", opts)
	}
	if len(rest) != 3 || rest[0] != "capture" || rest[1] != "-n" || rest[2] != "20" {
		t.Fatalf("unexpected rest: %v", rest)
	}

	// Inline -t%3 and --socket=...
	opts2, rest2, err := extractMuxGlobals([]string{"--socket=/tmp/x.sock", "-t%3", "ls"})
	if err != nil {
		t.Fatalf("extractMuxGlobals 2 failed: %v", err)
	}
	if opts2.SocketPath != "/tmp/x.sock" || opts2.Target != "%3" || len(rest2) != 1 || rest2[0] != "ls" {
		t.Fatalf("unexpected globals2=%+v rest2=%v", opts2, rest2)
	}
}

func TestParseInterspersedFlags(t *testing.T) {
	fs := flag.NewFlagSet("send", flag.ContinueOnError)
	var target string
	var waitIdle, capture bool
	var scrollback int
	fs.StringVar(&target, "t", "", "")
	fs.BoolVar(&waitIdle, "wait-idle", false, "")
	fs.BoolVar(&capture, "capture", false, "")
	fs.IntVar(&scrollback, "S", 0, "")

	pos, err := parseInterspersedFlags(fs, []string{
		"-t", "term", "go test ./...", "Enter", "--wait-idle", "--capture", "-S", "-200", "--", "--literal-flag",
	})
	if err != nil {
		t.Fatalf("parseInterspersedFlags failed: %v", err)
	}
	if target != "term" || !waitIdle || !capture || scrollback != -200 {
		t.Fatalf("unexpected parsed flags: target=%q waitIdle=%v capture=%v S=%d", target, waitIdle, capture, scrollback)
	}
	wantPos := []string{"go test ./...", "Enter", "--literal-flag"}
	if len(pos) != len(wantPos) {
		t.Fatalf("unexpected pos len: got %v want %v", pos, wantPos)
	}
	for i := range wantPos {
		if pos[i] != wantPos[i] {
			t.Fatalf("pos[%d]=%q want %q", i, pos[i], wantPos[i])
		}
	}
}

func TestParseFlexibleDuration(t *testing.T) {
	d, err := parseFlexibleDuration("500ms", time.Second)
	if err != nil || d != 500*time.Millisecond {
		t.Fatalf("got %v, %v", d, err)
	}
	d, err = parseFlexibleDuration("2.5", time.Second)
	if err != nil || d != 2500*time.Millisecond {
		t.Fatalf("got %v, %v", d, err)
	}
	d, err = parseFlexibleDuration("", 3*time.Second)
	if err != nil || d != 3*time.Second {
		t.Fatalf("got %v, %v", d, err)
	}
	if _, err := parseFlexibleDuration("not-a-dur", time.Second); err == nil {
		t.Fatal("expected error for invalid duration")
	}
}

func TestMuxHelpAndListFormatting(t *testing.T) {
	var out, errBuf bytes.Buffer
	code, err := runMuxCLIWithEnv([]string{"help"}, muxCLIEnv{Stdout: &out, Stderr: &errBuf})
	if err != nil || code != 0 {
		t.Fatalf("mux help failed: code=%d err=%v", code, err)
	}
	if !strings.Contains(out.String(), "dodo mux") || !strings.Contains(out.String(), "capture") || !strings.Contains(out.String(), "send-keys") {
		t.Fatalf("unexpected help output: %s", out.String())
	}

	idleTrue := true
	resp := daemon.MuxListResponse{
		DaemonID:   "d123",
		Root:       "/repo",
		TotalPanes: 2,
		Workspaces: []daemon.MuxWorkspaceInfo{
			{
				ID:     1,
				Title:  "main",
				Active: true,
				Panes: []daemon.MuxPaneInfo{
					{PaneID: 1, WorkspaceID: 1, Kind: "agent", Title: "Native", Width: 60, Height: 30, Focused: true, AgentID: "native", AgentState: "idle"},
					{PaneID: 2, WorkspaceID: 1, Kind: "terminal", Title: "zsh", Width: 60, Height: 30, Idle: &idleTrue, DetectedAgent: &daemon.MuxAgentBadge{ID: "claude", Name: "Claude Code"}, CWD: "/repo"},
				},
			},
		},
	}
	var tbl bytes.Buffer
	if err := formatMuxListOutput(&tbl, resp, "tree"); err != nil {
		t.Fatalf("formatMuxListOutput failed: %v", err)
	}
	s := tbl.String()
	for _, want := range []string{"%1*", "%2", "Claude Code", "idle", "main", "/repo"} {
		if !strings.Contains(s, want) {
			t.Fatalf("expected %q in list output:\n%s", want, s)
		}
	}
}

func TestEffectivePaneTargetEnvFallback(t *testing.T) {
	t.Setenv("DODO_PANE_ID", "%7")
	if got := effectivePaneTarget("", resolvedDaemon{SameEnv: true}); got != "%7" {
		t.Fatalf("expected %%7 from env, got %q", got)
	}
	if got := effectivePaneTarget("term", resolvedDaemon{SameEnv: true}); got != "term" {
		t.Fatalf("explicit target should override env, got %q", got)
	}
	if got := effectivePaneTarget("", resolvedDaemon{SameEnv: false}); got != "" {
		t.Fatalf("different daemon should not inherit DODO_PANE_ID, got %q", got)
	}
}

func TestMuxSubcommandsDoNotPanicOnFlagRegistration(t *testing.T) {
	cmds := []struct {
		name string
		fn   func(muxGlobalOpts, []string, muxCLIEnv) (int, error)
	}{
		{"start", muxCmdStart},
		{"attach", muxCmdAttach},
		{"ls", func(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
			return muxCmdList(g, args, env, "all")
		}},
		{"capture", muxCmdCapture},
		{"send", muxCmdSend},
		{"wait", muxCmdWait},
		{"exec", muxCmdExec},
		{"split", muxCmdSplit},
		{"new-workspace", muxCmdNewWorkspace},
		{"focus", muxCmdFocus},
		{"zoom", muxCmdZoom},
		{"resize", muxCmdResize},
		{"layout", muxCmdLayout},
		{"kill-pane", muxCmdKillPane},
		{"kill-workspace", muxCmdKillWorkspace},
	}
	for _, c := range cmds {
		t.Run(c.name, func(t *testing.T) {
			var out, errb bytes.Buffer
			env := muxCLIEnv{Stdout: &out, Stderr: &errb}
			defer func() {
				if r := recover(); r != nil {
					t.Fatalf("mux %s panicked during flag registration: %v", c.name, r)
				}
			}()
			_, _ = c.fn(muxGlobalOpts{}, []string{"-h"}, env)
		})
	}
}
