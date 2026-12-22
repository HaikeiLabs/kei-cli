package harness

import "bytes"

// jsoncToJSON turns JSONC (JSON with comments and trailing commas, which
// OpenCode accepts in any of its configs) into plain JSON, and reports
// whether it dropped a comment. Text inside strings is never touched, and
// plain JSON comes back byte for byte.
func jsoncToJSON(src []byte) (out []byte, hadComments bool) {
	out = make([]byte, 0, len(src))
	for i := 0; i < len(src); {
		switch {
		case src[i] == '"':
			end := stringEnd(src, i)
			out = append(out, src[i:end]...)
			i = end
		case bytes.HasPrefix(src[i:], []byte("//")):
			hadComments = true
			out = bytes.TrimRight(out, " \t")
			if n := bytes.IndexByte(src[i:], '\n'); n >= 0 {
				i += n
			} else {
				i = len(src)
			}
			i = skipEmptiedLine(src, i, out)
		case bytes.HasPrefix(src[i:], []byte("/*")):
			n := bytes.Index(src[i+2:], []byte("*/"))
			if n < 0 {
				// Unterminated: leave it for the JSON parser to reject.
				return append(out, src[i:]...), hadComments
			}
			hadComments = true
			out = bytes.TrimRight(out, " \t")
			i = skipEmptiedLine(src, i+2+n+2, out)
		default:
			out = append(out, src[i])
			i++
		}
	}
	return dropTrailingCommas(out), hadComments
}

// skipEmptiedLine returns the index after the newline at src[i] when removing
// a comment left its line empty, so no blank line stays behind.
func skipEmptiedLine(src []byte, i int, out []byte) int {
	if i < len(src) && src[i] == '\n' && (len(out) == 0 || out[len(out)-1] == '\n') {
		return i + 1
	}
	return i
}

// dropTrailingCommas removes each comma directly before a closing bracket.
func dropTrailingCommas(src []byte) []byte {
	out := make([]byte, 0, len(src))
	for i := 0; i < len(src); {
		if src[i] == '"' {
			end := stringEnd(src, i)
			out = append(out, src[i:end]...)
			i = end
			continue
		}
		if src[i] == ',' {
			rest := bytes.TrimLeft(src[i+1:], " \t\r\n")
			if len(rest) > 0 && (rest[0] == '}' || rest[0] == ']') {
				i++
				continue
			}
		}
		out = append(out, src[i])
		i++
	}
	return out
}

// stringEnd returns the index after the JSON string that starts at src[i].
func stringEnd(src []byte, i int) int {
	for j := i + 1; j < len(src); j++ {
		switch src[j] {
		case '\\':
			j++
		case '"':
			return j + 1
		}
	}
	return len(src)
}
