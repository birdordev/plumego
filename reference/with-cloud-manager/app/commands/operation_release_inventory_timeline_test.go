package commands

import (
	"net/url"
	"testing"
	"time"

	"with-cloud-manager/internal/inventory"
)

func TestReleaseInventoryUsesDatabaseObservationWindow(t *testing.T) {
	from := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	window := releaseCapacityPolicy{From: from, Until: from.Add(10 * time.Second)}
	finished := window.Until.Add(4 * time.Second)
	target := &url.URL{Scheme: "https", Host: "example.test"}
	monitor, err := prepareCapacityInventory(&AssetCapacityInventoryManifest{Scopes: []inventory.FreshnessScopeKey{
		{Provider: "alibaba-ecs", Account: "alibaba", Region: "cn-hangzhou", Kind: "instance"},
		{Provider: "huawei-ecs", Account: "huawei", Region: "cn-north-4", Kind: "instance"},
		{Provider: "tencent-cvm", Account: "tencent", Region: "ap-guangzhou", Kind: "instance"},
	}}, target, "tenant", "project", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name                   string
		baseline, during, tail time.Duration
		want                   bool
	}{
		{name: "accepted", baseline: -2, during: 2, tail: 12, want: true},
		{name: "during-ends-at-boundary", baseline: -2, during: 10, tail: 12},
		{name: "baseline-at-start", baseline: 0, during: 2, tail: 12},
		{name: "during-reuses-preload-observation", baseline: -2, during: -1, tail: 12},
		{name: "tail-still-in-window", baseline: -2, during: 2, tail: 9},
		{name: "observation-after-finished-report", baseline: -2, during: 2, tail: 15},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rounds := []assetCapacityInventoryRound{
				{Phase: "before", StartedAt: from.Add(-3 * time.Second), FinishedAt: from.Add(-time.Second)},
				{Phase: "during", StartedAt: from.Add(time.Second), FinishedAt: from.Add(3 * time.Second)},
				{Phase: "after", StartedAt: window.Until.Add(time.Second), FinishedAt: window.Until.Add(3 * time.Second)},
			}
			stamps := []time.Duration{tc.baseline, tc.during, tc.tail}
			for i := range rounds {
				rounds[i].Passed = true
				for j, probe := range monitor.probes {
					stamp := []time.Duration{-2, 2, 12}[i]
					if j == 1 {
						stamp = stamps[i]
					}
					rounds[i].Providers = append(rounds[i].Providers, assetCapacityInventorySample{Provider: probe.scope.Provider,
						Sample: &InventorySample{Type: "sample", inventorySampleScope: probe.scope, Number: i + 1,
							AsOf: from.Add(stamp * time.Second), Passed: true, Window: inventory.DefaultFreshnessWindow,
							ExpectedScopes: 1, ExpectedFingerprint: probe.options.fingerprint, ScopeFingerprint: probe.options.fingerprint,
							Summary: inventory.FreshnessSummary{Total: 1, Fresh: 1}, Dispatch: inventory.FreshnessDispatchSummary{Scheduled: 1}}})
				}
			}
			report := monitor.evidence
			report.ThresholdMet, report.Rounds = true, rounds
			if got := releaseInventoryReport(&report, monitor, window, finished); got != tc.want {
				t.Fatalf("release inventory gate = %t, want %t", got, tc.want)
			}
		})
	}
}
