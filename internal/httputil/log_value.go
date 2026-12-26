package httputil

import (
	"strings"
	"unicode"
)

const maxLogFieldBytes = 4 << 10

// LogString keeps request metadata bounded and on one line even with a plain text logger.
func LogString(value string) string {
	// Discard the whole field so a partial identifier cannot look valid.
	if len(value) > maxLogFieldBytes {
		return "[oversized]"
	}
	value = strings.ReplaceAll(value, "\r", "\\r")
	value = strings.ReplaceAll(value, "\n", "\\n")
	for i := 0; i < len(value); i++ {
		if value[i] < ' ' || value[i] >= 0x7f {
			value = strings.Map(logRune, value)
			break
		}
	}
	// Escapes and invalid UTF-8 replacement can expand the input.
	if len(value) > maxLogFieldBytes {
		return "[oversized]"
	}
	return value
}

func logRune(r rune) rune {
	if unicode.IsControl(r) || r == '\u2028' || r == '\u2029' || (r >= 0x061c && unicode.Is(unicode.Bidi_Control, r)) {
		return ' '
	}
	return r
}
