package commands

import (
	"bytes"
	"context"
)

const maximumReleaseDispatchCohorts = 64

type releaseDispatchPolicy struct {
	Cohorts []releaseDispatchCohort `json:"cohorts"`
}

type releaseDispatchCohort struct {
	DispatchCohort
	MinimumClaims int    `json:"minimum_claims"`
	MaximumP95MS  *int64 `json:"maximum_p95_ms"`
}

func (p releaseDispatchPolicy) valid() bool {
	if len(p.Cohorts) == 0 || len(p.Cohorts) > maximumReleaseDispatchCohorts {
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
	InputSHA256 string                        `json:"input_sha256,omitempty"`
	Cohorts     []releaseDispatchCohortResult `json:"cohorts,omitempty"`
	Issue       string                        `json:"issue,omitempty"`
	Passed      bool                          `json:"passed"`
}

type releaseDispatchCohortResult struct {
	Policy   releaseDispatchCohort `json:"policy"`
	Observed DispatchWaitStats     `json:"observed"`
	Issues   []string              `json:"issues"`
}

func verifyReleaseDispatch(ctx context.Context, archive releaseArchive, window releaseCapacityPolicy, artifact releaseArtifact,
	inventory *AssetCapacityInventoryManifest, tenant string,
) *releaseDispatchResult {
	policy := window.InventoryDispatch
	result := &releaseDispatchResult{}
	if !releaseDispatchCoversProviders(policy.Cohorts, inventory, tenant) {
		result.Issue = "inventory_dispatch_scope_mismatch"
		return result
	}
	data, verified := archive.readVerified(artifact)
	if !verified {
		result.Issue = "inventory_dispatch_archive_unverified"
		return result
	}
	result.InputSHA256 = artifact.SHA256
	options := dispatchStatsOptions{from: window.From.UTC(), until: window.Until.UTC()}
	claims, _, err := readDispatchClaims(ctx, options, bytes.NewReader(data), nil)
	if err != nil {
		result.Issue = "inventory_dispatch_log_invalid"
		return result
	}
	waits := make(map[DispatchCohort][]int64, len(policy.Cohorts))
	for _, c := range policy.Cohorts {
		waits[c.DispatchCohort] = nil
	}
	for _, claim := range claims {
		if values, approved := waits[claim.DispatchCohort]; approved {
			waits[claim.DispatchCohort] = append(values, claim.ClaimedAt.Sub(claim.DueAt).Milliseconds())
		}
	}
	result.Passed = true
	result.Cohorts = make([]releaseDispatchCohortResult, 0, len(policy.Cohorts))
	for _, c := range policy.Cohorts {
		observed := summarizeDispatchWaits(waits[c.DispatchCohort])
		check := releaseDispatchCohortResult{Policy: c, Observed: observed, Issues: []string{}}
		if observed.Claims < c.MinimumClaims {
			check.Issues = append(check.Issues, "minimum_claims_not_met")
		}
		if observed.Claims > 0 && observed.P95 > *c.MaximumP95MS {
			check.Issues = append(check.Issues, "maximum_p95_exceeded")
		}
		result.Cohorts = append(result.Cohorts, check)
		result.Passed = result.Passed && len(check.Issues) == 0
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
