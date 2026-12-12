package terminal

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/vt"
)

func TestOSC133StateMachineAndLastCommandCapture(t *testing.T) {
	var finishedCodes []int
	s := &Session{
		VT:     vt.NewEmulator(40, 10),
		Width:  40,
		Height: 10,
		onCommandFinished: func(code int, hasCode bool) {
			if hasCode {
				finishedCodes = append(finishedCodes, code)
			}
		},
	}
	s.VT.SetScrollbackSize(200)
	s.registerHandlers()

	// Prompt A -> Input B -> idle
	s.Feed([]byte("\x1b]133;A\x1b\\$ \x1b]133;B\x1b\\echo hi\r\n"))
	if !s.IsShellIdle() {
		t.Fatalf("expected shell idle after OSC 133 A/B, state=%+v", s.OSC133State())
	}

	// Command C -> running -> not idle
	s.Feed([]byte("\x1b]133;C\x1b\\hello world\r\nline two\r\n"))
	if s.IsShellIdle() {
		t.Fatalf("expected shell busy during OSC 133 C, state=%+v", s.OSC133State())
	}
	runningCap := s.CaptureScreen(CaptureOptions{LastCommand: true})
	if !strings.Contains(runningCap.Text, "hello world") || !strings.Contains(runningCap.Text, "line two") {
		t.Fatalf("expected running last-cmd output, got %q", runningCap.Text)
	}

	// Command D;42 -> prompt idle + exit code 42
	s.Feed([]byte("\x1b]133;D;42\x1b\\\x1b]133;A\x1b\\$ \x1b]133;B\x1b\\"))
	if !s.IsShellIdle() {
		t.Fatalf("expected shell idle after OSC 133 D, state=%+v", s.OSC133State())
	}
	snap := s.OSC133State()
	if !snap.Supported || !snap.HasExitCode || snap.LastExitCode != 42 || snap.CmdSeq != 1 {
		t.Fatalf("unexpected OSC 133 snapshot: %+v", snap)
	}
	if len(finishedCodes) != 1 || finishedCodes[0] != 42 {
		t.Fatalf("unexpected finished callback codes: %v", finishedCodes)
	}

	lastCap := s.CaptureScreen(CaptureOptions{LastCommand: true})
	if lastCap.Text != "hello world\nline two" {
		t.Fatalf("expected clean last command output without prompt, got %q", lastCap.Text)
	}
	if lastCap.LastExitCode == nil || *lastCap.LastExitCode != 42 || lastCap.CmdSeq != 1 {
		t.Fatalf("unexpected capture metadata: %+v", lastCap)
	}
}

func TestCaptureJoinWrapped(t *testing.T) {
	s := &Session{
		VT:     vt.NewEmulator(10, 5),
		Width:  10,
		Height: 5,
	}
	s.VT.SetScrollbackSize(50)
	s.registerHandlers()

	// 16 chars will wrap across two 10-col rows: "abcdefghij" + "klmnop"
	s.Feed([]byte("abcdefghijklmnop\r\nnext"))
	plain := s.CaptureScreen(CaptureOptions{})
	if len(plain.Lines) != 3 || plain.Lines[0] != "abcdefghij" || plain.Lines[1] != "klmnop" {
		t.Fatalf("expected wrapped lines without JoinWrapped, got %#v", plain.Lines)
	}

	joined := s.CaptureScreen(CaptureOptions{JoinWrapped: true})
	if len(joined.Lines) != 2 || joined.Lines[0] != "abcdefghijklmnop" || joined.Lines[1] != "next" {
		t.Fatalf("expected joined wrapped line, got %#v", joined.Lines)
	}
}

func TestShellInitScript(t *testing.T) {
	for _, sh := range []string{"zsh", "bash", "fish"} {
		script, err := ShellInitScript(sh)
		if err != nil {
			t.Fatalf("ShellInitScript(%s) failed: %v", sh, err)
		}
		if !strings.Contains(script, "133;A") || !strings.Contains(script, "133;C") || !strings.Contains(script, "133;D") {
			t.Fatalf("ShellInitScript(%s) missing OSC 133 markers", sh)
		}
	}
	if _, err := ShellInitScript("unknown"); err == nil {
		t.Fatal("expected error for unknown shell")
	}
}

func TestOSC133LastCommandJoinWrappedAndFullScrollback(t *testing.T) {
	// 1. JoinWrapped on completed OSC 133 last-cmd output.
	s := &Session{
		VT:             vt.NewEmulator(10, 6),
		Width:          10,
		Height:         6,
		scrollbackSize: 20,
	}
	s.VT.SetScrollbackSize(20)
	s.registerHandlers()

	s.Feed([]byte("\x1b]133;A\x1b\\$ \x1b]133;B\x07\r\n\x1b]133;C\x1b\\abcdefghijklmno\r\n\x1b]133;D;0\x1b\\\x1b]133;A\x1b\\$ "))
	joined := s.CaptureScreen(CaptureOptions{LastCommand: true, JoinWrapped: true})
	if joined.Text != "abcdefghijklmno" {
		t.Fatalf("expected joined last-cmd line %q, got %q", "abcdefghijklmno", joined.Text)
	}

	// 2. Scrollback already at full capacity must still capture last-cmd output.
	s2 := &Session{
		VT:             vt.NewEmulator(30, 5),
		Width:          30,
		Height:         5,
		scrollbackSize: 5,
	}
	s2.VT.SetScrollbackSize(5)
	s2.registerHandlers()

	for i := 0; i < 20; i++ {
		s2.Feed([]byte("fill line\r\n"))
	}
	s2.Feed([]byte("\x1b]133;C\x1b\\after-full-1\r\nafter-full-2\r\n\x1b]133;D;0\x1b\\"))
	capFull := s2.CaptureScreen(CaptureOptions{LastCommand: true})
	if !strings.Contains(capFull.Text, "after-full-1") || !strings.Contains(capFull.Text, "after-full-2") {
		t.Fatalf("expected non-empty last-cmd capture when scrollback is full, got %q", capFull.Text)
	}
}
