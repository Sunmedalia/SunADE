package ui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"testing"
	"time"

	"dodo/internal/daemon"
	"github.com/gdamore/tcell/v3/vt"
)

func startMuxControlTestApp(t *testing.T) *App {
	t.Helper()
	a, mt := testApp(t)
	mt.SetSize(vt.Coord{X: 120, Y: 32})
	a.screen.Sync()
	a.cfg.Shell = "/bin/sh"
	a.cfg.ShellArgs = nil
	a.daemon = &DaemonHost{
		SelfID:     "testd001",
		SocketPath: "/tmp/dodo-testd001.sock",
	}
	a.ade = nil
	a.mux = nil
	a.enterADEMode()
	a.draw()

	loopDone := make(chan struct{})
	stopLoop := make(chan struct{})
	go func() {
		defer close(loopDone)
		for {
			select {
			case fn := <-a.updates:
				if fn != nil {
					fn()
				}
			case <-stopLoop:
				return
			case <-a.ctx.Done():
				return
			}
		}
	}()
	t.Cleanup(func() {
		close(stopLoop)
		<-loopDone
	})
	return a
}

func invokeMuxControl[Req any, Resp any](t *testing.T, a *App, ctx context.Context, action string, req Req) (Resp, error) {
	t.Helper()
	var zero Resp
	rawReq, err := json.Marshal(req)
	if err != nil {
		t.Fatalf("marshal %s req: %v", action, err)
	}
	rawResp, err := a.HandleMuxControl(ctx, action, rawReq)
	if err != nil {
		return zero, err
	}
	if len(rawResp) > 0 {
		if err := json.Unmarshal(rawResp, &zero); err != nil {
			t.Fatalf("unmarshal %s resp: %v (raw=%s)", action, err, string(rawResp))
		}
	}
	return zero, nil
}

func TestMuxControlListSplitZoomResizeLayoutAndWorkspaces(t *testing.T) {
	a := startMuxControlTestApp(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// 1. Initial list has 1 workspace with 1 agent pane.
	listResp, err := invokeMuxControl[daemon.MuxListRequest, daemon.MuxListResponse](t, a, ctx, daemon.ActionMuxList, daemon.MuxListRequest{})
	if err != nil {
		t.Fatalf("mux.list failed: %v", err)
	}
	if listResp.DaemonID != "testd001" {
		t.Fatalf("expected daemonId testd001, got %q", listResp.DaemonID)
	}
	if len(listResp.Workspaces) != 1 || listResp.TotalPanes != 1 {
		t.Fatalf("expected 1 workspace / 1 pane, got %d / %d", len(listResp.Workspaces), listResp.TotalPanes)
	}
	agentPaneID := listResp.Workspaces[0].Panes[0].PaneID

	// 2. Split horizontally with a Code pane without stealing focus.
	focusFalse := false
	splitResp, err := invokeMuxControl[daemon.MuxSplitRequest, daemon.MuxSplitResponse](t, a, ctx, daemon.ActionMuxSplit, daemon.MuxSplitRequest{
		Axis:  "horizontal",
		Kind:  "code",
		Title: "ScratchCode",
		Focus: &focusFalse,
	})
	if err != nil {
		t.Fatalf("mux.split failed: %v", err)
	}
	if splitResp.Pane.Kind != "code" || splitResp.Pane.Title != "ScratchCode" {
		t.Fatalf("unexpected split pane: %+v", splitResp.Pane)
	}
	// Focus should remain on original agent pane.
	listResp2, err := invokeMuxControl[daemon.MuxListRequest, daemon.MuxListResponse](t, a, ctx, daemon.ActionMuxList, daemon.MuxListRequest{})
	if err != nil {
		t.Fatalf("mux.list 2 failed: %v", err)
	}
	if listResp2.ActivePaneID != agentPaneID {
		t.Fatalf("expected focus to stay on %%%d, got %%%d", agentPaneID, listResp2.ActivePaneID)
	}

	// 3. Focus code pane by semantic kind, zoom on/off, resize, apply layout.
	if _, err := invokeMuxControl[daemon.MuxTargetRequest, daemon.MuxOKResponse](t, a, ctx, daemon.ActionMuxFocus, daemon.MuxTargetRequest{Target: "code"}); err != nil {
		t.Fatalf("mux.focus code failed: %v", err)
	}
	zoomOn, err := invokeMuxControl[daemon.MuxZoomRequest, daemon.MuxZoomResponse](t, a, ctx, daemon.ActionMuxZoom, daemon.MuxZoomRequest{Target: "code", Mode: "on"})
	if err != nil || !zoomOn.Zoomed || zoomOn.ZoomedPaneID != splitResp.Pane.PaneID {
		t.Fatalf("mux.zoom on failed: resp=%+v err=%v", zoomOn, err)
	}
	zoomOff, err := invokeMuxControl[daemon.MuxZoomRequest, daemon.MuxZoomResponse](t, a, ctx, daemon.ActionMuxZoom, daemon.MuxZoomRequest{Target: "code", Mode: "off"})
	if err != nil || zoomOff.Zoomed {
		t.Fatalf("mux.zoom off failed: resp=%+v err=%v", zoomOff, err)
	}
	if _, err := invokeMuxControl[daemon.MuxResizeRequest, daemon.MuxOKResponse](t, a, ctx, daemon.ActionMuxResize, daemon.MuxResizeRequest{
		Target: fmt.Sprintf("%%%d", splitResp.Pane.PaneID),
		Dir:    "left",
		Step:   0.1,
	}); err != nil {
		t.Fatalf("mux.resize failed: %v", err)
	}
	if _, err := invokeMuxControl[daemon.MuxLayoutRequest, daemon.MuxOKResponse](t, a, ctx, daemon.ActionMuxLayout, daemon.MuxLayoutRequest{Preset: "rows"}); err != nil {
		t.Fatalf("mux.layout failed: %v", err)
	}

	// 4. Create a second workspace and close it.
	wsResp, err := invokeMuxControl[daemon.MuxNewWorkspaceRequest, daemon.MuxNewWorkspaceResponse](t, a, ctx, daemon.ActionMuxNewWorkspace, daemon.MuxNewWorkspaceRequest{
		Title: "dev-tab",
	})
	if err != nil || wsResp.Workspace.Title != "dev-tab" {
		t.Fatalf("mux.new_workspace failed: resp=%+v err=%v", wsResp, err)
	}
	if _, err := invokeMuxControl[daemon.MuxTargetRequest, daemon.MuxOKResponse](t, a, ctx, daemon.ActionMuxKillWorkspace, daemon.MuxTargetRequest{
		Target: "dev-tab",
		Force:  true,
	}); err != nil {
		t.Fatalf("mux.kill_workspace failed: %v", err)
	}

	// 5. Kill the Code pane.
	if _, err := invokeMuxControl[daemon.MuxTargetRequest, daemon.MuxOKResponse](t, a, ctx, daemon.ActionMuxKillPane, daemon.MuxTargetRequest{
		Target: fmt.Sprintf("%%%d", splitResp.Pane.PaneID),
	}); err != nil {
		t.Fatalf("mux.kill_pane failed: %v", err)
	}
}

func TestMuxControlTerminalSendCaptureWaitExecAndEnvInjection(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX /bin/sh PTY test runs on Unix platforms")
	}
	a := startMuxControlTestApp(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	// 1. Split a live Terminal pane.
	splitResp, err := invokeMuxControl[daemon.MuxSplitRequest, daemon.MuxSplitResponse](t, a, ctx, daemon.ActionMuxSplit, daemon.MuxSplitRequest{
		Axis:  "vertical",
		Kind:  "terminal",
		Title: "test-sh",
	})
	if err != nil {
		t.Fatalf("mux.split terminal failed: %v", err)
	}
	paneTarget := fmt.Sprintf("%%%d", splitResp.Pane.PaneID)

	// 2. Verify injected DODO_* env vars via mux.exec!
	execEnv, err := invokeMuxControl[daemon.MuxExecRequest, daemon.MuxExecResponse](t, a, ctx, daemon.ActionMuxExec, daemon.MuxExecRequest{
		Target:    paneTarget,
		Command:   `printf '%s|%s|%s|%s' "$DODO_DAEMON_ID" "$DODO_DAEMON_SOCK" "$DODO_WORKSPACE_ID" "$DODO_PANE_ID"`,
		TimeoutMs: 8000,
	})
	if err != nil {
		t.Fatalf("mux.exec env check failed: %v", err)
	}
	wantEnv := fmt.Sprintf("testd001|/tmp/dodo-testd001.sock|%d|%%%d", splitResp.Pane.WorkspaceID, splitResp.Pane.PaneID)
	if execEnv.ExitCode != 0 || !strings.Contains(execEnv.Output, wantEnv) {
		t.Fatalf("unexpected injected env: rc=%d out=%q want substring %q", execEnv.ExitCode, execEnv.Output, wantEnv)
	}

	// 3. Verify mux.exec captures non-zero exit codes accurately.
	execFail, err := invokeMuxControl[daemon.MuxExecRequest, daemon.MuxExecResponse](t, a, ctx, daemon.ActionMuxExec, daemon.MuxExecRequest{
		Target:    paneTarget,
		Command:   `echo "boom-line"; (exit 42)`,
		TimeoutMs: 8000,
	})
	if err != nil {
		t.Fatalf("mux.exec non-zero failed: %v", err)
	}
	if execFail.ExitCode != 42 || !strings.Contains(execFail.Output, "boom-line") {
		t.Fatalf("expected exitCode=42 and 'boom-line', got rc=%d out=%q", execFail.ExitCode, execFail.Output)
	}

	// 4. Test mux.send with chained --wait-match + --capture.
	sendResp, err := invokeMuxControl[daemon.MuxSendRequest, daemon.MuxSendResponse](t, a, ctx, daemon.ActionMuxSend, daemon.MuxSendRequest{
		Target:    "term",
		Args:      []string{`printf '\033[31mRED_HELLO_99\033[0m\n'`, "Enter"},
		WaitMatch: `RED_HELLO_99`,
		TimeoutMs: 8000,
		Capture:   true,
	})
	if err != nil {
		t.Fatalf("mux.send with wait-match failed: %v", err)
	}
	if sendResp.Wait == nil || !sendResp.Wait.Matched || sendResp.Capture == nil || !strings.Contains(sendResp.Capture.Text, "RED_HELLO_99") {
		t.Fatalf("unexpected send+wait+capture response: %+v", sendResp)
	}

	// 5. Test mux.capture --since-hash fast-path & --ansi output.
	capPlain, err := invokeMuxControl[daemon.MuxCaptureRequest, daemon.MuxCaptureResponse](t, a, ctx, daemon.ActionMuxCapture, daemon.MuxCaptureRequest{
		Target: paneTarget,
	})
	if err != nil || !capPlain.Changed || capPlain.Hash == "" {
		t.Fatalf("mux.capture plain failed: resp=%+v err=%v", capPlain, err)
	}
	capSame, err := invokeMuxControl[daemon.MuxCaptureRequest, daemon.MuxCaptureResponse](t, a, ctx, daemon.ActionMuxCapture, daemon.MuxCaptureRequest{
		Target:    paneTarget,
		SinceHash: capPlain.Hash,
	})
	if err != nil || capSame.Changed || capSame.Text != "" {
		t.Fatalf("expected unchanged fast-path, got resp=%+v err=%v", capSame, err)
	}
	capANSI, err := invokeMuxControl[daemon.MuxCaptureRequest, daemon.MuxCaptureResponse](t, a, ctx, daemon.ActionMuxCapture, daemon.MuxCaptureRequest{
		Target: paneTarget,
		ANSI:   true,
	})
	if err != nil || !strings.Contains(capANSI.Text, "\x1b[") {
		t.Fatalf("expected ANSI escape sequences in --ansi capture, got %q (err=%v)", capANSI.Text, err)
	}

	// 6. Test mux.wait --stable succeeds quickly and unmatched --match returns CodeControlTimeout.
	waitStable, err := invokeMuxControl[daemon.MuxWaitRequest, daemon.MuxWaitResponse](t, a, ctx, daemon.ActionMuxWait, daemon.MuxWaitRequest{
		Target:    paneTarget,
		StableMs:  80,
		TimeoutMs: 3000,
	})
	if err != nil || !waitStable.Matched || waitStable.Reason != "stable" {
		t.Fatalf("mux.wait --stable failed: resp=%+v err=%v", waitStable, err)
	}

	_, err = invokeMuxControl[daemon.MuxWaitRequest, daemon.MuxWaitResponse](t, a, ctx, daemon.ActionMuxWait, daemon.MuxWaitRequest{
		Target:    paneTarget,
		Match:     "THIS_TOKEN_WILL_NEVER_APPEAR_XYZ",
		TimeoutMs: 120,
		Capture:   true,
	})
	var ce *daemon.ControlError
	if !errors.As(err, &ce) || ce.Code != daemon.CodeControlTimeout {
		t.Fatalf("expected CodeControlTimeout, got %v", err)
	}
	if len(ce.Payload) == 0 {
		t.Fatalf("expected timeout error to carry captured payload")
	}
}

func TestMuxControlAgentPaneCapture(t *testing.T) {
	a := startMuxControlTestApp(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Seed a user + assistant transcript block on the active Agent pane.
	err := a.callOnUILoop(ctx, func() error {
		ap := a.activeMuxPane()
		if ap == nil || ap.Lane == nil || ap.Lane.ACP == nil {
			return errors.New("missing active agent pane")
		}
		b1 := &acpTranscriptBlock{Kind: acpBlockUser}
		b1.Text.WriteString("explain mux")
		b2 := &acpTranscriptBlock{Kind: acpBlockAssistant}
		b2.Text.WriteString("Dodo uses a unified BSP split tree.")
		ap.Lane.ACP.blocks = append(ap.Lane.ACP.blocks, b1, b2)
		return nil
	})
	if err != nil {
		t.Fatalf("seed agent transcript: %v", err)
	}

	capResp, err := invokeMuxControl[daemon.MuxCaptureRequest, daemon.MuxCaptureResponse](t, a, ctx, daemon.ActionMuxCapture, daemon.MuxCaptureRequest{
		Target: "agent",
	})
	if err != nil {
		t.Fatalf("mux.capture agent failed: %v", err)
	}
	if capResp.Kind != "agent" {
		t.Fatalf("expected kind agent, got %q", capResp.Kind)
	}
	if !strings.Contains(capResp.Text, "explain mux") || !strings.Contains(capResp.Text, "unified BSP split tree") {
		t.Fatalf("unexpected agent transcript capture: %q", capResp.Text)
	}
	if capResp.Idle == nil || !*capResp.Idle {
		t.Fatalf("expected idle agent pane, got %v", capResp.Idle)
	}
}
