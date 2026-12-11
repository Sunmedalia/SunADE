package terminal

import (
	"strings"
	"testing"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/vt"
)

func newTestVTOnlySession(w, h int) *Session {
	em := vt.NewEmulator(w, h)
	s := &Session{
		VT: em,
	}
	s.registerHandlers()
	return s
}

func TestCaptureScreenPlainWideANSIScrollbackAndHash(t *testing.T) {
	s := newTestVTOnlySession(40, 4)
	s.Feed([]byte("line-1\r\nline-2\r\nline-3\r\nline-4\r\n\x1b[32m你好👩‍💻 ok\x1b[0m\r\nprompt> "))

	plain := s.CaptureScreen(CaptureOptions{})
	if plain.Width != 40 || plain.Height != 4 {
		t.Fatalf("unexpected dims: %dx%d", plain.Width, plain.Height)
	}
	if !strings.Contains(plain.Text, "你好") || !strings.Contains(plain.Text, "prompt>") {
		t.Fatalf("plain capture missing expected lines: %q", plain.Text)
	}
	if strings.Contains(plain.Text, "\x1b[") {
		t.Fatalf("plain capture unexpectedly contained ANSI escapes: %q", plain.Text)
	}
	if plain.CursorX != 8 || plain.CursorY != 3 || !plain.CursorVisible {
		t.Fatalf("unexpected cursor state: (%d,%d) visible=%v", plain.CursorX, plain.CursorY, plain.CursorVisible)
	}
	if len(plain.Hash) != 16 {
		t.Fatalf("expected 16-char hash, got %q", plain.Hash)
	}

	// Scrollback capture recovers scrolled-off lines.
	withSB := s.CaptureScreen(CaptureOptions{ScrollbackLines: 10})
	if !strings.Contains(withSB.Text, "line-1") || !strings.Contains(withSB.Text, "prompt>") {
		t.Fatalf("scrollback capture missing history: %q", withSB.Text)
	}

	// LastLines truncates to the tail.
	tail := s.CaptureScreen(CaptureOptions{ScrollbackLines: 10, LastLines: 2})
	if len(tail.Lines) != 2 || !strings.Contains(tail.Lines[1], "prompt>") {
		t.Fatalf("unexpected LastLines=2 result: %#v", tail.Lines)
	}

	// ANSI mode preserves SGR escape sequences.
	colored := s.CaptureScreen(CaptureOptions{ANSI: true})
	if !strings.Contains(colored.Text, "\x1b[") {
		t.Fatalf("ANSI capture missing SGR codes: %q", colored.Text)
	}

	// Deterministic hash when unchanged, changes on new output.
	again := s.CaptureScreen(CaptureOptions{})
	if again.Hash != plain.Hash {
		t.Fatalf("hash not deterministic: %q != %q", again.Hash, plain.Hash)
	}
	s.Feed([]byte("ls"))
	changed := s.CaptureScreen(CaptureOptions{})
	if changed.Hash == plain.Hash {
		t.Fatalf("hash did not change after terminal output")
	}
}

func TestParseKeySpecAndSendArgs(t *testing.T) {
	cases := []struct {
		spec string
		code rune
		mod  uv.KeyMod
	}{
		{"Enter", uv.KeyEnter, 0},
		{"cr", uv.KeyEnter, 0},
		{"Esc", uv.KeyEscape, 0},
		{"BTab", uv.KeyTab, uv.ModShift},
		{"Shift+Tab", uv.KeyTab, uv.ModShift},
		{"C-c", 'c', uv.ModCtrl},
		{"Ctrl+C", 'c', uv.ModCtrl},
		{"^C", 'c', uv.ModCtrl},
		{"M-x", 'x', uv.ModAlt},
		{"Alt+Enter", uv.KeyEnter, uv.ModAlt},
		{"C-Space", uv.KeySpace, uv.ModCtrl},
		{"PgUp", uv.KeyPgUp, 0},
		{"F12", uv.KeyF12, 0},
		{"C-M-d", 'd', uv.ModCtrl | uv.ModAlt},
	}
	for _, tc := range cases {
		k, ok := ParseKeySpec(tc.spec)
		if !ok || k.Code != tc.code || k.Mod != tc.mod {
			t.Fatalf("ParseKeySpec(%q) = (%+v, %v), want code=%v mod=%v", tc.spec, k, ok, tc.code, tc.mod)
		}
	}

	if _, ok := ParseKeySpec("hello"); ok {
		t.Fatal("plain word 'hello' should not parse as a special key")
	}

	actions := ParseSendArgs([]string{"echo", "hello", "Enter", "C-c"}, false)
	if len(actions) != 3 || actions[0].IsKey || actions[0].Text != "echo hello" ||
		!actions[1].IsKey || actions[1].Key.Code != uv.KeyEnter ||
		!actions[2].IsKey || actions[2].Key.Code != 'c' || actions[2].Key.Mod != uv.ModCtrl {
		t.Fatalf("unexpected ParseSendArgs: %+v", actions)
	}

	lit := ParseSendArgs([]string{"Enter", "C-c"}, true)
	if len(lit) != 1 || lit[0].IsKey || lit[0].Text != "Enter C-c" {
		t.Fatalf("unexpected literal ParseSendArgs: %+v", lit)
	}
}
