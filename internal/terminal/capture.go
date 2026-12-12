package terminal

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"image/color"
	"strings"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

// CaptureOptions configures how Session.CaptureScreen extracts terminal content.
type CaptureOptions struct {
	// ScrollbackLines includes up to N lines from scrollback history before the
	// live screen (ignored when AltScreen is active). Negative values include all.
	ScrollbackLines int
	// LastLines trims the final output to at most the last N lines when > 0.
	LastLines int
	// ANSI preserves SGR foreground/background colors and text attributes.
	ANSI bool
	// Raw preserves trailing spaces on each line and trailing blank lines.
	Raw bool
	// JoinWrapped joins consecutive soft-wrapped physical rows (like tmux capture-pane -J).
	JoinWrapped bool
	// LastCommand extracts only the last (or currently running) OSC 133 command output
	// when shell integration markers are available.
	LastCommand bool
}

// ScreenCapture holds a structured snapshot of a terminal pane's screen state.
type ScreenCapture struct {
	Width          int      `json:"width"`
	Height         int      `json:"height"`
	CursorX        int      `json:"cursorX"`
	CursorY        int      `json:"cursorY"`
	CursorVisible  bool     `json:"cursorVisible"`
	AltScreen      bool     `json:"altScreen"`
	BracketedPaste bool     `json:"bracketedPaste"`
	CWD            string   `json:"cwd,omitempty"`
	Title          string   `json:"title,omitempty"`
	ScrollbackLen  int      `json:"scrollbackLen"`
	FeedSeq        uint64   `json:"feedSeq,omitempty"`
	ShellState     string   `json:"shellState,omitempty"`
	CmdSeq         uint64   `json:"cmdSeq,omitempty"`
	LastExitCode   *int     `json:"lastExitCode,omitempty"`
	Lines          []string `json:"lines"`
	Text           string   `json:"text"`
	Hash           string   `json:"hash"`
}

// CaptureScreen extracts the current VT100 screen (plus optional scrollback)
// into a structured snapshot with a deterministic content hash.
// Must be called on the UI event loop (where Feed/DrainOutput run).
func (s *Session) CaptureScreen(opts CaptureOptions) ScreenCapture {
	if s == nil || s.VT == nil {
		return ScreenCapture{Lines: []string{}}
	}
	v := s.VT
	w, h := v.Width(), v.Height()
	pos := v.CursorPosition()
	oscSnap := s.osc133.snapshot()
	capOut := ScreenCapture{
		Width:          w,
		Height:         h,
		CursorX:        pos.X,
		CursorY:        pos.Y,
		CursorVisible:  !v.CursorHidden(),
		AltScreen:      s.AltScreen,
		BracketedPaste: s.BracketedPaste,
		CWD:            s.CWD,
		Title:          s.Title,
		FeedSeq:        s.CurrentFeedSeq(),
		ShellState:     oscSnap.State,
		CmdSeq:         oscSnap.CmdSeq,
	}
	if oscSnap.HasExitCode {
		ec := oscSnap.LastExitCode
		capOut.LastExitCode = &ec
	}

	sbLen := 0
	if !s.AltScreen {
		if sb := v.Scrollback(); sb != nil {
			sbLen = sb.Len()
		}
	}
	capOut.ScrollbackLen = sbLen

	var lines []string
	if opts.LastCommand {
		if lc, ok := s.lastCommandLines(opts); ok {
			lines = lc
		}
	}
	if lines == nil {
		sbStart := sbLen
		if !s.AltScreen && sbLen > 0 {
			if opts.ScrollbackLines < 0 {
				sbStart = 0
			} else if opts.ScrollbackLines > 0 {
				sbStart = max(0, sbLen-opts.ScrollbackLines)
			}
		}

		totalRows := (sbLen - sbStart) + max(0, h)
		lines = make([]string, 0, totalRows)
		prevWrapped := false

		for absRow := sbStart; absRow < sbLen; absRow++ {
			rendered, wrapped := renderCaptureRowWithWrap(w, opts.ANSI, opts.Raw, func(x int) *uv.Cell {
				return v.ScrollbackCellAt(x, absRow)
			})
			if opts.JoinWrapped && prevWrapped && len(lines) > 0 {
				lines[len(lines)-1] += rendered
			} else {
				lines = append(lines, rendered)
			}
			prevWrapped = wrapped
		}
		for scrRow := 0; scrRow < h; scrRow++ {
			rendered, wrapped := renderCaptureRowWithWrap(w, opts.ANSI, opts.Raw, func(x int) *uv.Cell {
				return v.CellAt(x, scrRow)
			})
			if opts.JoinWrapped && prevWrapped && len(lines) > 0 {
				lines[len(lines)-1] += rendered
			} else {
				lines = append(lines, rendered)
			}
			prevWrapped = wrapped
		}

		if !opts.Raw {
			for len(lines) > 0 && strings.TrimSpace(stripANSIForTrim(lines[len(lines)-1], opts.ANSI)) == "" {
				lines = lines[:len(lines)-1]
			}
		}
	}
	if opts.LastLines > 0 && len(lines) > opts.LastLines {
		lines = lines[len(lines)-opts.LastLines:]
	}

	capOut.Lines = lines
	capOut.Text = strings.Join(lines, "\n")
	capOut.Hash = HashScreenText(capOut.Text)
	return capOut
}

// HashScreenText returns a short 16-hex-char SHA-256 fingerprint of text.
func HashScreenText(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:8])
}

func stripANSIForTrim(s string, hasANSI bool) string {
	if !hasANSI {
		return s
	}
	return ansi.Strip(s)
}

func renderCaptureRow(width int, includeANSI, raw bool, cellAt func(x int) *uv.Cell) string {
	out, _ := renderCaptureRowWithWrap(width, includeANSI, raw, cellAt)
	return out
}

func renderCaptureRowWithWrap(width int, includeANSI, raw bool, cellAt func(x int) *uv.Cell) (string, bool) {
	if width <= 0 {
		return "", false
	}
	var b strings.Builder
	b.Grow(width)

	var prevStyle uv.Style
	hasStyle := false
	lastNonBlankEnd := 0

	for x := 0; x < width; {
		cell := cellAt(x)
		if cell == nil {
			if includeANSI && hasStyle {
				b.WriteString("\x1b[0m")
				prevStyle = uv.Style{}
				hasStyle = false
			}
			b.WriteByte(' ')
			x++
			continue
		}
		if cell.Width == 0 {
			// Continuation cell of a wide grapheme cluster; skip.
			x++
			continue
		}
		if includeANSI && cell.Style != prevStyle {
			sgr := formatCellStyleSGR(cell.Style)
			if sgr == "" {
				if hasStyle {
					b.WriteString("\x1b[0m")
					hasStyle = false
				}
			} else {
				b.WriteString("\x1b[0;")
				b.WriteString(sgr)
				b.WriteByte('m')
				hasStyle = true
			}
			prevStyle = cell.Style
		}
		content := cell.Content
		if content == "" {
			content = " "
		}
		b.WriteString(content)
		step := cell.Width
		if step <= 0 {
			step = 1
		}
		if content != " " {
			lastNonBlankEnd = x + step
		}
		x += step
	}

	if includeANSI && hasStyle {
		b.WriteString("\x1b[0m")
	}

	out := b.String()
	if !raw && !includeANSI {
		out = strings.TrimRight(out, " ")
	}
	return out, lastNonBlankEnd >= width
}

func formatCellStyleSGR(st uv.Style) string {
	var codes []string
	if st.Attrs&uv.AttrBold != 0 {
		codes = append(codes, "1")
	}
	if st.Attrs&uv.AttrFaint != 0 {
		codes = append(codes, "2")
	}
	if st.Attrs&uv.AttrItalic != 0 {
		codes = append(codes, "3")
	}
	if st.Underline != uv.UnderlineNone {
		codes = append(codes, "4")
	}
	if st.Attrs&uv.AttrReverse != 0 {
		codes = append(codes, "7")
	}
	if st.Attrs&uv.AttrStrikethrough != 0 {
		codes = append(codes, "9")
	}
	if fg := colorToSGR(st.Fg, true); fg != "" {
		codes = append(codes, fg)
	}
	if bg := colorToSGR(st.Bg, false); bg != "" {
		codes = append(codes, bg)
	}
	return strings.Join(codes, ";")
}

func colorToSGR(c color.Color, fg bool) string {
	if c == nil {
		return ""
	}
	switch v := c.(type) {
	case ansi.BasicColor:
		idx := int(v)
		if fg {
			if idx < 8 {
				return fmt.Sprintf("%d", 30+idx)
			}
			return fmt.Sprintf("%d", 90+(idx-8))
		}
		if idx < 8 {
			return fmt.Sprintf("%d", 40+idx)
		}
		return fmt.Sprintf("%d", 100+(idx-8))
	case ansi.IndexedColor:
		if fg {
			return fmt.Sprintf("38;5;%d", int(v))
		}
		return fmt.Sprintf("48;5;%d", int(v))
	default:
		r, g, b, a := c.RGBA()
		if a == 0 {
			return ""
		}
		if fg {
			return fmt.Sprintf("38;2;%d;%d;%d", r>>8, g>>8, b>>8)
		}
		return fmt.Sprintf("48;2;%d;%d;%d", r>>8, g>>8, b>>8)
	}
}
