package kubernetes

import (
	"encoding/json"
	"testing"

	"with-cloud-manager/internal/provider"
)

func TestDisruptionThreshold(t *testing.T) {
	for _, tc := range []struct {
		name, input, want string
		invalid           bool
	}{
		{"omitted", "", "", false},
		{"null", "null", "", false},
		{"zero", "0", "0", false},
		{"whole number", "2147483647", "2147483647", false},
		{"percentage", `"50%"`, "50%", false},
		{"quoted count", `"3"`, "", true},
		{"negative count", "-1", "", true},
		{"overflow", "2147483648", "", true},
		{"fractional count", "1.5", "", true},
		{"exponent", "1e2", "", true},
		{"wrong type", "[]", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := disruptionThreshold(json.RawMessage(tc.input))
			if got != tc.want || (err != nil) != tc.invalid || (err != nil && !provider.IsFailure(err, provider.InvalidResponse)) {
				t.Fatalf("阈值 = %q，错误 = %v，期望阈值 = %q", got, err, tc.want)
			}
		})
	}
}
