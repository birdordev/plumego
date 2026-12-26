package httputil

import (
	"strings"
	"testing"
)

func BenchmarkLogString(b *testing.B) {
	for _, tc := range []struct{ name, value string }{
		{"Path", "/v1/products/12345"},
		{"Agent", strings.Repeat("Example/1.0 ", 12)},
		{"Unicode", "/caf\u00e9/\u03b1"},
		{"Controls", "a\rb\nc\t"},
		{"Large", strings.Repeat("x", 64<<10)},
	} {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				LogString(tc.value)
			}
		})
	}
}

func TestLogString(t *testing.T) {
	limit := strings.Repeat("a", maxLogFieldBytes)
	for _, tc := range []struct{ name, input, want string }{
		{"exact", limit, limit},
		{"large", limit + "a", "[oversized]"},
		{"escape expansion", limit[1:] + "\n", "[oversized]"},
		{"invalid expansion", limit[1:] + "\xff", "[oversized]"},
		{"invalid UTF-8", "a\xffb", "a\ufffdb"},
		{"controls", "a\r\nb\x00\x1b\x7f\u0085\u2028\u2029", "a\\r\\nb      "},
		{"direction", "\u061c\u200e\u200f\u202e\u2066\u2069", "      "},
		{"international", "caf\u00e9\u200d\u03b1", "caf\u00e9\u200d\u03b1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := LogString(tc.input); got != tc.want {
				t.Fatalf("got %.60q (%d bytes), want %.60q (%d bytes)", got, len(got), tc.want, len(tc.want))
			}
		})
	}
}
