package app

import (
	"bytes"
	"os"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"
)

// hostile is server-supplied text that tries to drive the terminal: CSI and
// OSC escape sequences, BEL, an 8-bit CSI (U+009B), a right-to-left override
// and a line break that would start a forged line.
const hostile = "evil\x1b[2J\x1b]0;pwned\x07\u009b31m\u202e\nINJECTED: allow"

// assertTerminalSafe fails when out carries a control character other than
// a line break or tab, a bidi control, an invalid byte, or a forged line.
func assertTerminalSafe(t *testing.T, label, out string) {
	t.Helper()
	for i, r := range out {
		if r == utf8.RuneError {
			if _, size := utf8.DecodeRuneInString(out[i:]); size == 1 {
				t.Errorf("%s: invalid byte %#x at %d in %q", label, out[i], i, out)
				return
			}
		}
		if r == '\n' || r == '\t' {
			continue
		}
		if unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) {
			t.Errorf("%s: control character %U at %d in %q", label, r, i, out)
			return
		}
	}
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "INJECTED") {
			t.Errorf("%s: server text started a line of its own: %q", label, out)
			return
		}
	}
}

func TestTerminalSafeWriterStripsControls(t *testing.T) {
	var buf bytes.Buffer
	w := newTerminalSafeWriter(&buf)
	in := "name\t" + hostile + "\n"
	n, err := w.Write([]byte(in))
	if err != nil || n != len(in) {
		t.Fatalf("Write = %d, %v; want %d, nil", n, err, len(in))
	}
	w.Flush()
	got := buf.String()
	if !strings.HasPrefix(got, "name\tevil") || !strings.HasSuffix(got, "INJECTED: allow\n") {
		t.Fatalf("lost text or layout: %q", got)
	}
	// The writer keeps line breaks (it cannot tell them from the CLI's own),
	// so only the control-character half of the assertion applies here.
	for _, r := range got {
		if r != '\n' && r != '\t' && (unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r)) {
			t.Fatalf("control character %U survived: %q", r, got)
		}
	}
}

// TestTerminalSafeWriterSplitRune: a C1 control or bidi override split
// across two writes is still caught.
func TestTerminalSafeWriterSplitRune(t *testing.T) {
	for _, s := range []string{"a\u009bb", "a\u202eb"} {
		var buf bytes.Buffer
		w := newTerminalSafeWriter(&buf)
		for i := 0; i < len(s); i++ {
			if _, err := w.Write([]byte{s[i]}); err != nil {
				t.Fatal(err)
			}
		}
		w.Flush()
		if buf.String() != "a b" {
			t.Errorf("%q written a byte at a time = %q, want %q", s, buf.String(), "a b")
		}
	}
}

// TestTerminalSafeWriterLoneC1Byte: a raw 0x9b byte (8-bit CSI on some
// terminals) is not valid UTF-8 and is replaced.
func TestTerminalSafeWriterLoneC1Byte(t *testing.T) {
	var buf bytes.Buffer
	w := newTerminalSafeWriter(&buf)
	_, _ = w.Write([]byte("a\x9b31mb"))
	w.Flush()
	if buf.String() != "a 31mb" {
		t.Fatalf("got %q", buf.String())
	}
}

// TestTerminalSafeWriterKeepsTerminalCheck: kei bot credential refuses to
// print a credential to a terminal; wrapping stdout must not hide one.
func TestTerminalSafeWriterKeepsTerminalCheck(t *testing.T) {
	devNull, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer devNull.Close()
	if !writerIsTerminal(devNull) {
		t.Skip("os.DevNull is not a character device here")
	}
	if !writerIsTerminal(newTerminalSafeWriter(devNull)) {
		t.Fatal("writerIsTerminal(wrapped character device) = false; bot credential would print to a terminal")
	}
}

// TestMainOutputIsTerminalSafe: Main wraps stdout and stderr, so even text
// it does not sanitize itself reaches the terminal without controls.
func TestMainOutputIsTerminalSafe(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := Main("1.0.0\x1b[31m\u202e", "version", nil, &stdout, &stderr, strings.NewReader("")); code != 0 {
		t.Fatalf("exit = %d", code)
	}
	if strings.ContainsAny(stdout.String(), "\x1b\u202e") || !strings.HasPrefix(stdout.String(), "kei 1.0.0") {
		t.Fatalf("stdout = %q", stdout.String())
	}
}
