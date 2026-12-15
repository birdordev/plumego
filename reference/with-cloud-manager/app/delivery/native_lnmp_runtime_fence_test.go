package delivery

import (
	"strings"
	"testing"
)

func TestNativeLNMPDirectApprovalBindsHostRuntimeAndBundle(t *testing.T) {
	bundle := []byte(`{"candidate":"fixture-v2"}`)
	host := strings.Repeat("a", 64)
	runtime := strings.Repeat("b", 64)
	approved := nativeLNMPDirectFingerprint(bundle, host, runtime)
	if !hexDigestPattern.MatchString(approved) || approved == sum(bundle) ||
		approved != nativeLNMPDirectFingerprint(bundle, host, runtime) {
		t.Fatal("direct approval must replace the legacy profile-only digest with a stable binding")
	}
	for _, tc := range []struct {
		name    string
		bundle  []byte
		host    string
		runtime string
	}{
		{"new bundle", []byte(`{"candidate":"fixture-v3"}`), host, runtime},
		{"different host", bundle, strings.Repeat("c", 64), runtime},
		{"new runtime baseline", bundle, host, strings.Repeat("d", 64)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if nativeLNMPDirectFingerprint(tc.bundle, tc.host, tc.runtime) == approved {
				t.Fatal("the previous direct approval is still valid after changing its binding")
			}
		})
	}
}
