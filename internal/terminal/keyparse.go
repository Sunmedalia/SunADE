package terminal

import (
	"strings"
	"unicode"
	"unicode/utf8"

	uv "github.com/charmbracelet/ultraviolet"
)

// KeyAction represents one item in a send-keys sequence: either a named/modified
// keyboard event (IsKey=true) or literal text to deliver via SendInput.
type KeyAction struct {
	IsKey bool
	Key   uv.Key
	Text  string
}

// ParseSendArgs converts tmux-style send-keys positional arguments into an
// ordered slice of KeyActions. When literal is true, every argument is treated
// as raw text without interpreting key names like Enter or C-c.
func ParseSendArgs(args []string, literal bool) []KeyAction {
	if len(args) == 0 {
		return nil
	}
	if literal {
		return []KeyAction{{IsKey: false, Text: strings.Join(args, " ")}}
	}
	var out []KeyAction
	var textBuf strings.Builder
	flushText := func() {
		if textBuf.Len() > 0 {
			out = append(out, KeyAction{IsKey: false, Text: textBuf.String()})
			textBuf.Reset()
		}
	}
	for _, arg := range args {
		if k, ok := ParseKeySpec(arg); ok {
			flushText()
			out = append(out, KeyAction{IsKey: true, Key: k})
			continue
		}
		if textBuf.Len() > 0 {
			textBuf.WriteByte(' ')
		}
		textBuf.WriteString(arg)
	}
	flushText()
	return out
}

// ParseKeySpec parses tmux-style and modern key specifications such as:
//
//	Enter, Esc, Escape, Tab, BTab, Shift+Tab, BSpace, Backspace, Space,
//	Up, Down, Left, Right, Home, End, PgUp, PgDn, Insert, Delete, F1..F12,
//	C-c, Ctrl+C, ^C, M-x, Alt+x, C-Space, C-M-x, S-Up, Ctrl+Shift+Right.
//
// Plain single letters/words that are NOT special key names return (zero, false)
// so callers treat them as literal text.
func ParseKeySpec(token string) (uv.Key, bool) {
	if token == "" {
		return uv.Key{}, false
	}

	// Caret notation: ^C, ^[, ^?
	if len(token) == 2 && token[0] == '^' {
		ch := token[1]
		switch {
		case ch >= 'a' && ch <= 'z':
			return uv.Key{Code: rune(ch), Mod: uv.ModCtrl}, true
		case ch >= 'A' && ch <= 'Z':
			return uv.Key{Code: rune(ch - 'A' + 'a'), Mod: uv.ModCtrl}, true
		case ch == '[':
			return uv.Key{Code: uv.KeyEscape}, true
		case ch == '@':
			return uv.Key{Code: uv.KeySpace, Mod: uv.ModCtrl}, true
		}
	}

	var mod uv.KeyMod
	rest := token
	for {
		lower := strings.ToLower(rest)
		switch {
		case strings.HasPrefix(lower, "c-") && len(rest) > 2:
			mod |= uv.ModCtrl
			rest = rest[2:]
		case strings.HasPrefix(lower, "ctrl+") && len(rest) > 5:
			mod |= uv.ModCtrl
			rest = rest[5:]
		case strings.HasPrefix(lower, "ctrl-") && len(rest) > 5:
			mod |= uv.ModCtrl
			rest = rest[5:]
		case strings.HasPrefix(lower, "m-") && len(rest) > 2:
			mod |= uv.ModAlt
			rest = rest[2:]
		case strings.HasPrefix(lower, "alt+") && len(rest) > 4:
			mod |= uv.ModAlt
			rest = rest[4:]
		case strings.HasPrefix(lower, "alt-") && len(rest) > 4:
			mod |= uv.ModAlt
			rest = rest[4:]
		case strings.HasPrefix(lower, "s-") && len(rest) > 2:
			mod |= uv.ModShift
			rest = rest[2:]
		case strings.HasPrefix(lower, "shift+") && len(rest) > 6:
			mod |= uv.ModShift
			rest = rest[6:]
		case strings.HasPrefix(lower, "shift-") && len(rest) > 6:
			mod |= uv.ModShift
			rest = rest[6:]
		default:
			goto doneMods
		}
	}

doneMods:
	lower := strings.ToLower(rest)
	switch lower {
	case "enter", "cr", "return", "kpenter":
		return uv.Key{Code: uv.KeyEnter, Mod: mod}, true
	case "esc", "escape":
		return uv.Key{Code: uv.KeyEscape, Mod: mod}, true
	case "tab":
		return uv.Key{Code: uv.KeyTab, Mod: mod}, true
	case "btab", "backtab":
		return uv.Key{Code: uv.KeyTab, Mod: mod | uv.ModShift}, true
	case "bspace", "backspace", "bs":
		return uv.Key{Code: uv.KeyBackspace, Mod: mod}, true
	case "space", "spc":
		return uv.Key{Code: uv.KeySpace, Mod: mod}, true
	case "dc", "del", "delete":
		return uv.Key{Code: uv.KeyDelete, Mod: mod}, true
	case "ic", "ins", "insert":
		return uv.Key{Code: uv.KeyInsert, Mod: mod}, true
	case "up":
		return uv.Key{Code: uv.KeyUp, Mod: mod}, true
	case "down":
		return uv.Key{Code: uv.KeyDown, Mod: mod}, true
	case "left":
		return uv.Key{Code: uv.KeyLeft, Mod: mod}, true
	case "right":
		return uv.Key{Code: uv.KeyRight, Mod: mod}, true
	case "home":
		return uv.Key{Code: uv.KeyHome, Mod: mod}, true
	case "end":
		return uv.Key{Code: uv.KeyEnd, Mod: mod}, true
	case "pgup", "ppage", "pageup", "page-up":
		return uv.Key{Code: uv.KeyPgUp, Mod: mod}, true
	case "pgdn", "npage", "pagedown", "page-down":
		return uv.Key{Code: uv.KeyPgDown, Mod: mod}, true
	case "f1":
		return uv.Key{Code: uv.KeyF1, Mod: mod}, true
	case "f2":
		return uv.Key{Code: uv.KeyF2, Mod: mod}, true
	case "f3":
		return uv.Key{Code: uv.KeyF3, Mod: mod}, true
	case "f4":
		return uv.Key{Code: uv.KeyF4, Mod: mod}, true
	case "f5":
		return uv.Key{Code: uv.KeyF5, Mod: mod}, true
	case "f6":
		return uv.Key{Code: uv.KeyF6, Mod: mod}, true
	case "f7":
		return uv.Key{Code: uv.KeyF7, Mod: mod}, true
	case "f8":
		return uv.Key{Code: uv.KeyF8, Mod: mod}, true
	case "f9":
		return uv.Key{Code: uv.KeyF9, Mod: mod}, true
	case "f10":
		return uv.Key{Code: uv.KeyF10, Mod: mod}, true
	case "f11":
		return uv.Key{Code: uv.KeyF11, Mod: mod}, true
	case "f12":
		return uv.Key{Code: uv.KeyF12, Mod: mod}, true
	}

	// Modified single rune (e.g. C-c, M-x, C-S-a, M-1, C-[)
	if mod != 0 && utf8.RuneCountInString(rest) == 1 {
		r, _ := utf8.DecodeRuneInString(rest)
		if unicode.IsUpper(r) && mod&uv.ModCtrl != 0 && mod&uv.ModShift == 0 {
			r = unicode.ToLower(r)
		}
		return uv.Key{Code: r, Text: string(r), Mod: mod}, true
	}

	return uv.Key{}, false
}
