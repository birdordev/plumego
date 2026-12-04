package provider

import "testing"

func TestNamespaceQuotaUsageStates(t *testing.T) {
	for _, tc := range []struct {
		name, configured, hard, used, state string
	}{
		{"cpus", "1.5", "1500m", "1500m", QuotaAtLimit},
		{"binary units", "1Gi", "1024Mi", "1025Mi", QuotaOverLimit},
		{"decimal units", "1G", "1000M", "1Gi", QuotaOverLimit},
		{"large integers", "9007199254740993", "9007199254740993", "9007199254740992", QuotaWithinLimit},
		{"scientific exponent", "1E", "1e18", "0.5e18", QuotaWithinLimit},
		{"nano units", ".5e-8", "5n", "4n", QuotaWithinLimit},
		{"zero", "0", "0", "0", QuotaAtLimit},
		{"unknown usage", "7", "7", "", QuotaUnknownUsage},
		{"pending update", "12", "10", "8", QuotaPendingLimit},
		{"pending adoption", "1", "", "", QuotaPendingLimit},
		{"pending removal", "", "1", "1", QuotaPendingLimit},
		{"negative quantity", "1", "1", "-1", ""},
		{"exponent outside budget", "1e129", "1", "1", ""},
		{"invalid suffix", "1", "1g", "1", ""},
		{"empty resource row", "", "", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			entry := NamespaceQuotaUsage{Resource: "requests.cpu", Configured: tc.configured, Hard: tc.hard, Used: tc.used}
			if valid := entry.evaluate(); valid != (tc.state != "") || entry.State != tc.state {
				t.Fatalf("配额状态 = %q，校验结果 = %v，期望状态 = %q", entry.State, valid, tc.state)
			}
		})
	}
}
