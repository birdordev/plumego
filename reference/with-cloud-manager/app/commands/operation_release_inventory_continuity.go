package commands

import (
	"context"
	"time"

	"with-cloud-manager/internal/inventory"
)

type releaseInventoryContinuityCase struct {
	Provider        string     `json:"provider"`
	AsOf            *time.Time `json:"as_of,omitempty"`
	ArchivedBinding string     `json:"archived_binding_fingerprint"`
	CurrentBinding  string     `json:"current_binding_fingerprint,omitempty"`
	Issue           string     `json:"issue,omitempty"`
}

func verifyReleaseInventoryContinuity(ctx context.Context, monitor *assetCapacityInventoryMonitor,
	archived *assetCapacityInventoryEvidence,
) []releaseInventoryContinuityCase {
	final := archived.Rounds[len(archived.Rounds)-1]
	checks := make([]releaseInventoryContinuityCase, 0, len(monitor.probes))
	for i, probe := range monitor.probes {
		saved := final.Providers[i].Sample
		check := releaseInventoryContinuityCase{Provider: probe.scope.Provider, ArchivedBinding: saved.ScopeBindingFingerprint}
		current, err := readInventorySample(ctx, probe.plan, monitor.token, monitor.transport, probe.options, probe.scope, saved.AsOf, saved.Number+1)
		if err == nil {
			asOf := current.AsOf.UTC()
			check.AsOf, check.CurrentBinding = &asOf, current.ScopeBindingFingerprint
		}
		switch {
		case err != nil || !inventory.ValidFreshnessScopeBindingFingerprint(current.ScopeBindingFingerprint):
			check.Issue = "inventory_live_unverified"
		case current.ScopeFingerprint != probe.options.fingerprint || current.Summary.Total != probe.options.expected:
			check.Issue = "inventory_scope_changed"
		case current.ScopeBindingFingerprint != saved.ScopeBindingFingerprint:
			check.Issue = "inventory_binding_changed"
		case !current.Passed || !current.completesRepeat():
			check.Issue = "inventory_live_threshold_not_met"
		}
		checks = append(checks, check)
	}
	return checks
}
