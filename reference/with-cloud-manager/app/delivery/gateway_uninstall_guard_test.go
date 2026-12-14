package delivery

import (
	"encoding/json"
	"errors"
	"testing"
)

func TestGatewayUninstallOriginGuardChecksNestedRoutes(t *testing.T) {
	for _, tc := range []struct {
		name, proxy string
		blocked     bool
		usesOrigin  bool
	}{
		{"ipv4 loopback", `{"handler":"reverse_proxy","upstreams":[{"dial":"127.0.0.2:18080"}]}`, true, true},
		{"ipv6 loopback", `{"handler":"reverse_proxy","upstreams":[{"dial":"[::1]:18080"}]}`, true, true},
		{"local hostname", `{"handler":"reverse_proxy","upstreams":[{"dial":"tcp/localhost.:18080"}]}`, true, true},
		{"unspecified host", `{"handler":"reverse_proxy","upstreams":[{"dial":":18080"}]}`, true, true},
		{"unverifiable host alias", `{"handler":"reverse_proxy","upstreams":[{"dial":"backend.internal:018080"}]}`, true, true},
		{"unrelated site", `{"handler":"reverse_proxy","upstreams":[{"dial":"localhost:18081"}]}`, false, false},
		{"socket site", `{"handler":"reverse_proxy","upstreams":[{"dial":"unix//srv/site/app.sock"}]}`, false, false},
		{"dynamic origin", `{"handler":"reverse_proxy","dynamic_upstreams":{"source":"srv"}}`, true, false},
		{"interpolated origin", `{"handler":"reverse_proxy","upstreams":[{"dial":"{http.vars.backend}:18080"}]}`, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var cfg map[string]any
			raw := `{"servers":{"public":{"routes":[{"handle":[{"handler":"subroute","routes":[{"handle":[` + tc.proxy + `]}]}]}]}}}`
			if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
				t.Fatal(err)
			}
			err := checkCaddyOrigin(cfg, 18080)
			if (err != nil) != tc.blocked || errors.Is(err, ErrGatewayOriginInUse) != tc.usesOrigin {
				t.Fatalf("unexpected guard decision: %v", err)
			}
		})
	}
}
