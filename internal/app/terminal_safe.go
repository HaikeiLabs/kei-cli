package app

import (
	"fmt"
	"io"
	"strings"
	"unicode"
	"unicode/utf8"
)

// terminalSafe makes server-supplied text (names, descriptions, IDs, error
// bodies) safe to print inside one line: control characters, including an
// escape sequence's ESC and line breaks, and bidi controls become spaces.
func terminalSafe(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) {
			return ' '
		}
		return r
	}, s)
}

// terminalSafeWriter is what Main writes stdout and stderr through: the
// guarantee that nothing kei prints drives the terminal. It replaces every
// control character except line break and tab (ESC, BEL, carriage return,
// the C1 range including 8-bit CSI), every bidi control, and every byte that
// is not valid UTF-8 with a space. kei itself prints no escape sequences.
//
// It keeps line breaks because it cannot tell server text from the CLI's own
// lines; print sites that put server text inside a line use terminalSafe for
// that.
type terminalSafeWriter struct {
	w       io.Writer
	pending []byte // an incomplete UTF-8 sequence from the previous Write
}

func newTerminalSafeWriter(w io.Writer) *terminalSafeWriter {
	return &terminalSafeWriter{w: w}
}

// Unwrap returns the writer underneath, so writerIsTerminal still sees a
// terminal through the wrapper.
func (s *terminalSafeWriter) Unwrap() io.Writer { return s.w }

func (s *terminalSafeWriter) Write(p []byte) (int, error) {
	data := p
	if len(s.pending) > 0 {
		data = append(s.pending, p...)
		s.pending = nil
	}
	out := make([]byte, 0, len(data))
	for i := 0; i < len(data); {
		if !utf8.FullRune(data[i:]) {
			// Hold back a rune split across writes until the rest arrives.
			s.pending = append([]byte(nil), data[i:]...)
			break
		}
		r, size := utf8.DecodeRune(data[i:])
		switch {
		case r == utf8.RuneError && size == 1:
			out = append(out, ' ')
		case r == '\n' || r == '\t':
			out = append(out, byte(r))
		case unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r):
			out = append(out, ' ')
		default:
			out = append(out, data[i:i+size]...)
		}
		i += size
	}
	if _, err := s.w.Write(out); err != nil {
		return 0, err
	}
	return len(p), nil
}

// Flush writes a trailing incomplete UTF-8 sequence, as spaces.
func (s *terminalSafeWriter) Flush() {
	if len(s.pending) > 0 {
		_, _ = s.w.Write([]byte(strings.Repeat(" ", len(s.pending))))
		s.pending = nil
	}
}

// withTerminalSafeOutput runs a command with stdout and stderr wrapped in
// terminalSafeWriter, and flushes both afterwards.
func withTerminalSafeOutput(stdout, stderr io.Writer, run func(stdout, stderr io.Writer) int) int {
	safeOut, safeErr := newTerminalSafeWriter(stdout), newTerminalSafeWriter(stderr)
	defer safeOut.Flush()
	defer safeErr.Flush()
	return run(safeOut, safeErr)
}

// safeFprintf is fmt.Fprintf for a line that carries server text: every
// string, *string, []string, error and fmt.Stringer argument goes through
// terminalSafe, so a name or ID cannot break the line or forge another. The
// format, the CLI's own text, keeps its line breaks and tabs.
func safeFprintf(w io.Writer, format string, args ...any) (int, error) {
	return fmt.Fprintf(w, format, terminalSafeArgs(args)...)
}

// safeSprintf is fmt.Sprintf with safeFprintf's argument handling, for a
// table row assembled before it is printed.
func safeSprintf(format string, args ...any) string {
	return fmt.Sprintf(format, terminalSafeArgs(args)...)
}

// safeFprintln is fmt.Fprintln with safeFprintf's argument handling.
func safeFprintln(w io.Writer, args ...any) (int, error) {
	return fmt.Fprintln(w, terminalSafeArgs(args)...)
}

func terminalSafeArgs(args []any) []any {
	safe := make([]any, len(args))
	for i, arg := range args {
		switch v := arg.(type) {
		case string:
			safe[i] = terminalSafe(v)
		case *string:
			if v == nil {
				safe[i] = v
			} else {
				safe[i] = terminalSafe(*v)
			}
		case []string:
			items := make([]string, len(v))
			for j, item := range v {
				items[j] = terminalSafe(item)
			}
			safe[i] = items
		case error:
			safe[i] = terminalSafe(v.Error())
		case fmt.Stringer:
			safe[i] = terminalSafe(v.String())
		default:
			safe[i] = arg
		}
	}
	return safe
}
