package commands

import (
	"bytes"
	"context"
	"slices"

	"with-cloud-manager/internal/inventory"
)

const maximumReleaseDispatchCohorts = 64

type releaseDispatchPolicy struct {
	Cohorts                       []releaseDispatchCohort `json:"cohorts"`
	RequireScopeCoverage          bool                    `json:"require_scope_coverage,omitempty"`
	RequireScopeBinding           bool                    `json:"require_scope_binding,omitempty"`
	RequireControllerRevision     bool                    `json:"require_controller_revision,omitempty"`
	RequireExportOverlap          bool                    `json:"require_export_overlap,omitempty"`
	RequireExportProviderCoverage bool                    `json:"require_export_provider_coverage,omitempty"`
	RequirePeerClaimOverlap       bool                    `json:"require_peer_claim_overlap,omitempty"`
}

type releaseDispatchCohort struct {
	DispatchCohort
	MinimumClaims int    `json:"minimum_claims"`
	MaximumP95MS  *int64 `json:"maximum_p95_ms"`
}

func (p releaseDispatchPolicy) valid() bool {
	if len(p.Cohorts) == 0 || len(p.Cohorts) > maximumReleaseDispatchCohorts || (p.RequireScopeBinding && !p.RequireScopeCoverage) ||
		(p.RequireExportOverlap && (!p.RequireControllerRevision || !p.RequireScopeBinding)) ||
		(p.RequireExportProviderCoverage && !p.RequireExportOverlap) || (p.RequirePeerClaimOverlap && !p.RequireControllerRevision) {
		return false
	}
	seen := make(map[DispatchCohort]bool, len(p.Cohorts))
	for _, c := range p.Cohorts {
		if !releaseIdentifier(c.Tenant) || !releaseIdentifier(c.Provider) || seen[c.DispatchCohort] ||
			c.MinimumClaims < 1 || c.MinimumClaims > maxDispatchStatsClaims || c.MaximumP95MS == nil || *c.MaximumP95MS < 0 {
			return false
		}
		seen[c.DispatchCohort] = true
	}
	return true
}

type releaseDispatchResult struct {
	InputSHA256        string                         `json:"input_sha256,omitempty"`
	ControllerRevision string                         `json:"controller_revision,omitempty"`
	Cohorts            []releaseDispatchCohortResult  `json:"cohorts,omitempty"`
	ExportOverlap      *releaseInventoryExportOverlap `json:"export_overlap,omitempty"`
	Issue              string                         `json:"issue,omitempty"`
	Passed             bool                           `json:"passed"`
}

type releaseDispatchCohortResult struct {
	Policy                     releaseDispatchCohort         `json:"policy"`
	Observed                   DispatchWaitStats             `json:"observed"`
	ExportOverlapClaims        *DispatchWaitStats            `json:"export_overlap_claims,omitempty"`
	ScopeCoverage              *releaseDispatchScopeCoverage `json:"scope_coverage,omitempty"`
	ScopeBinding               *releaseDispatchScopeBinding  `json:"scope_binding,omitempty"`
	UnverifiedControllerClaims int                           `json:"unverified_controller_claims,omitempty"`
	Issues                     []string                      `json:"issues"`
}

type releaseDispatchScopeCoverage struct {
	Expected int                           `json:"expected"`
	Covered  int                           `json:"covered"`
	Missing  []inventory.FreshnessScopeKey `json:"missing"`
}

func verifyReleaseDispatch(ctx context.Context, archive releaseArchive, window releaseCapacityPolicy, artifact releaseArtifact,
	workload AssetCapacityManifest, tenant, revision string, expectedBindings map[string]string, exports *assetCapacityExportEvidence,
) *releaseDispatchResult {
	policy := window.InventoryDispatch
	manifest := workload.Inventory
	result := &releaseDispatchResult{}
	if policy.RequireControllerRevision {
		result.ControllerRevision = revision
	}
	if !releaseDispatchCoversProviders(policy.Cohorts, manifest, tenant) {
		result.Issue = "inventory_dispatch_scope_mismatch"
		return result
	}
	var peerTenant string
	var exportWindows []dispatchExportInterval
	var peerAccounts map[string]bool
	if policy.RequirePeerClaimOverlap {
		plan := workload.ExportPressure
		exportWindows = dispatchPeerExportIntervals(plan, exports)
		if len(exportWindows) == 0 {
			result.Issue = "inventory_dispatch_peer_export_overlap_unverified"
			return result
		}
		peerTenant = plan.PeerTenant
		if !slices.ContainsFunc(policy.Cohorts, func(cohort releaseDispatchCohort) bool { return cohort.Tenant == peerTenant }) {
			result.Issue = "inventory_dispatch_peer_cohort_missing"
			return result
		}
		peerAccounts = make(map[string]bool, len(plan.Peer.AllowedAccounts))
		for _, account := range plan.Peer.AllowedAccounts {
			peerAccounts[account] = true
		}
	}
	data, verified := archive.readVerified(artifact)
	if !verified {
		result.Issue = "inventory_dispatch_archive_unverified"
		return result
	}
	result.InputSHA256 = artifact.SHA256
	options := dispatchStatsOptions{from: window.From.UTC(), until: window.Until.UTC(), strictClaimFields: policy.RequireControllerRevision || policy.RequireScopeBinding}
	claims, _, err := readDispatchClaims(ctx, options, bytes.NewReader(data), nil)
	if err != nil {
		result.Issue = "inventory_dispatch_log_invalid"
		return result
	}
	waits := make(map[DispatchCohort][]int64, len(policy.Cohorts))
	peerWaits := make(map[DispatchCohort][]int64)
	unverified := make(map[DispatchCohort]int)
	for _, c := range policy.Cohorts {
		waits[c.DispatchCohort] = nil
	}
	var coverage map[inventory.FreshnessScopeKey]bool
	if policy.RequireScopeCoverage {
		coverage = make(map[inventory.FreshnessScopeKey]bool, len(manifest.Scopes))
		for _, scope := range manifest.Scopes {
			coverage[scope] = false
		}
	}
	bindings := dispatchBindingObservations{
		byScope:    make(map[inventory.FreshnessScopeKey]dispatchObservedBinding),
		unverified: make(map[string]int),
	}
	for _, claim := range claims {
		values, approved := waits[claim.DispatchCohort]
		if !approved {
			continue
		}
		checkScope := coverage != nil && claim.Tenant == tenant
		scope := inventory.FreshnessScopeKey{Provider: claim.Provider, Account: claim.Account, Region: claim.Region, Kind: claim.Kind}
		if checkScope {
			if _, known := coverage[scope]; !claim.HasRegion || !known {
				continue
			}
		}
		if policy.RequireControllerRevision && claim.ControllerRevision != revision {
			unverified[claim.DispatchCohort]++
			continue
		}
		if checkScope && policy.RequireScopeBinding && !bindings.record(scope, claim) {
			continue
		}
		if checkScope {
			coverage[scope] = true
		}
		wait := claim.ClaimedAt.Sub(claim.DueAt).Milliseconds()
		waits[claim.DispatchCohort] = append(values, wait)
		if claim.Tenant == peerTenant && peerAccounts[claim.Account] && slices.ContainsFunc(exportWindows, func(interval dispatchExportInterval) bool {
			return !claim.ClaimedAt.Before(interval.from) && claim.ClaimedAt.Before(interval.until)
		}) {
			peerWaits[claim.DispatchCohort] = append(peerWaits[claim.DispatchCohort], wait)
		}
	}
	result.Passed = true
	result.Cohorts = make([]releaseDispatchCohortResult, 0, len(policy.Cohorts))
	for _, c := range policy.Cohorts {
		observed := summarizeDispatchWaits(waits[c.DispatchCohort])
		check := releaseDispatchCohortResult{Policy: c, Observed: observed, UnverifiedControllerClaims: unverified[c.DispatchCohort], Issues: []string{}}
		if check.UnverifiedControllerClaims != 0 {
			check.Issues = append(check.Issues, "inventory_dispatch_controller_revision_unverified")
		}
		if coverage != nil && c.Tenant == tenant {
			check.ScopeCoverage = dispatchScopeCoverage(manifest.Scopes, coverage, c.Provider)
			if len(check.ScopeCoverage.Missing) != 0 {
				check.Issues = append(check.Issues, "inventory_dispatch_scopes_missing")
			}
			if policy.RequireScopeBinding {
				check.ScopeBinding = bindings.verify(manifest.Scopes, c.Provider, expectedBindings[c.Provider])
				if !check.ScopeBinding.Verified {
					check.Issues = append(check.Issues, "inventory_dispatch_binding_unverified")
				}
			}
		}
		if observed.Claims < c.MinimumClaims {
			check.Issues = append(check.Issues, "minimum_claims_not_met")
		}
		if observed.Claims > 0 && observed.P95 > *c.MaximumP95MS {
			check.Issues = append(check.Issues, "maximum_p95_exceeded")
		}
		if c.Tenant == peerTenant {
			overlap := summarizeDispatchWaits(peerWaits[c.DispatchCohort])
			check.ExportOverlapClaims = &overlap
			if overlap.Claims < c.MinimumClaims {
				check.Issues = append(check.Issues, "inventory_dispatch_peer_overlap_minimum_claims_not_met")
			}
			if overlap.Claims > 0 && overlap.P95 > *c.MaximumP95MS {
				check.Issues = append(check.Issues, "inventory_dispatch_peer_overlap_maximum_p95_exceeded")
			}
		}
		result.Cohorts = append(result.Cohorts, check)
		result.Passed = result.Passed && len(check.Issues) == 0
	}
	if policy.RequireExportOverlap && result.Passed {
		result.ExportOverlap = verifyInventoryExportOverlap(ctx, data, options, claims, coverage, tenant, revision, exports,
			policy.RequireExportProviderCoverage)
		result.Passed = result.ExportOverlap.Passed
		if !result.Passed {
			result.Issue = result.ExportOverlap.Issue
		}
	}
	return result
}

func dispatchScopeCoverage(scopes []inventory.FreshnessScopeKey, covered map[inventory.FreshnessScopeKey]bool, provider string) *releaseDispatchScopeCoverage {
	result := &releaseDispatchScopeCoverage{Missing: []inventory.FreshnessScopeKey{}}
	for _, scope := range scopes {
		if scope.Provider != provider {
			continue
		}
		result.Expected++
		if covered[scope] {
			result.Covered++
		} else {
			result.Missing = append(result.Missing, scope)
		}
	}
	return result
}

func releaseDispatchCoversProviders(cohorts []releaseDispatchCohort, inventory *AssetCapacityInventoryManifest, tenant string) bool {
	covered := make(map[string]bool, len(inventory.Scopes))
	for _, scope := range inventory.Scopes {
		covered[scope.Provider] = false
	}
	for _, c := range cohorts {
		if _, ok := covered[c.Provider]; !ok {
			return false
		}
		if c.Tenant == tenant {
			covered[c.Provider] = true
		}
	}
	for _, required := range covered {
		if !required {
			return false
		}
	}
	return true
}
