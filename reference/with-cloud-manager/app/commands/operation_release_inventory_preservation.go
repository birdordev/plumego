package commands

import (
	"bytes"
	"crypto/sha256"
	"slices"
	"time"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

type releaseInventoryPreservationPolicy struct {
	ManifestSHA256          string `json:"manifest_sha256"`
	RequireScanObservations bool   `json:"require_scan_observations,omitempty"`
}

func (p *releaseInventoryPreservationPolicy) valid(requireAPIRevision bool) bool {
	return p == nil || (requireAPIRevision && validReleaseHex(p.ManifestSHA256, sha256.Size))
}

type releaseInventoryPreservationArchive struct {
	Manifest     releaseArtifact                     `json:"manifest"`
	Baseline     releaseArtifact                     `json:"baseline"`
	Verification releaseArtifact                     `json:"verification"`
	Faults       []releaseInventoryPreservationFault `json:"faults"`
}

type releaseInventoryPreservationFault struct {
	Provider    string          `json:"provider"`
	Account     string          `json:"account"`
	Region      string          `json:"region"`
	Kind        provider.Kind   `json:"kind"`
	Failure     string          `json:"failure"`
	ObservedAt  time.Time       `json:"observed_at"`
	RecoveredAt time.Time       `json:"recovered_at"`
	RawResult   releaseArtifact `json:"raw_result"`
}

func (f releaseInventoryPreservationFault) scope() releasePreflightScope {
	return releasePreflightScope{f.Provider, f.Account, f.Region, f.Kind}
}

const (
	preservationPaginationFailure = "pagination_interrupted"
	preservationPermissionFailure = "authorization_revoked"
	preservationThrottleFailure   = "rate_limited"
)

func (a *releaseInventoryPreservationArchive) matches(p *releaseInventoryPreservationPolicy) bool {
	if a == nil || p == nil {
		return a == nil && p == nil
	}
	var refs releaseProofRefs
	if a.Manifest.SHA256 != p.ManifestSHA256 || !refs.add(a.Manifest) || !refs.add(a.Baseline) || !refs.add(a.Verification) ||
		len(a.Faults) < 9 || len(a.Faults) > 3*inventory.MaxPreservationAssets {
		return false
	}
	for _, fault := range a.Faults {
		if !refs.add(fault.RawResult) {
			return false
		}
	}
	return true
}

type releaseInventoryPreservationResult struct {
	ManifestSHA256           string `json:"manifest_sha256"`
	VerifiedAssets           int    `json:"verified_assets"`
	VerifiedFaults           int    `json:"verified_faults"`
	VerifiedScanObservations int    `json:"verified_scan_observations,omitempty"`
	Issue                    string `json:"issue,omitempty"`
	Passed                   bool   `json:"passed"`
}

func verifyReleaseInventoryPreservation(archive releaseArchive, policy operationReleasePolicy, files releaseInventoryPreservationArchive) releaseInventoryPreservationResult {
	result := releaseInventoryPreservationResult{ManifestSHA256: files.Manifest.SHA256}
	m, manifestOK := archive.readVerifiedWithin(files.Manifest, maxInventoryPreservationManifest)
	b, baselineOK := archive.readVerifiedWithin(files.Baseline, maxInventoryPreservationReport)
	v, verificationOK := archive.readVerifiedWithin(files.Verification, maxInventoryPreservationReport)
	if !manifestOK || !baselineOK || !verificationOK {
		result.Issue = "inventory_preservation_archive_unverified"
		return result
	}
	manifest, valid := decodeInventoryPreservationManifest(m, policy.Tenant, policy.Project)
	scopes := inventoryPreservationScopes(manifest.Assets)
	if !valid || scopes == nil {
		result.Issue = "inventory_preservation_manifest_mismatch"
		return result
	}
	var baseline, verification inventoryPreservationReport
	binding := inventoryPreservationReport{Version: 1, Tenant: policy.Tenant, Project: policy.Project,
		BuildRevision: policy.Revision, ManifestSHA256: releaseSHA256(bytes.TrimSpace(m))}
	if !models.DecodeUniqueJSONObject(b, &baseline, true) || !baseline.validBaseline(binding, manifest.Assets) ||
		baseline.AsOf.Before(policy.From) || !models.DecodeUniqueJSONObject(v, &verification, true) ||
		!verification.matchesReleaseVerification(binding, manifest, baseline.AsOf, policy.Until, files.Baseline.SHA256) {
		result.Issue = "inventory_preservation_report_mismatch"
		return result
	}
	recovered, valid := preservationFaultWindows(files.Faults, scopes, baseline.AsOf, verification.AsOf)
	if !valid {
		result.Issue = "inventory_preservation_fault_coverage_mismatch"
		return result
	}
	var watermarks map[releasePreflightScope]preservationScopeWatermark
	if policy.InventoryPreservation.RequireScanObservations {
		watermarks = make(map[releasePreflightScope]preservationScopeWatermark, len(scopes))
	}
	for i, asset := range manifest.Assets {
		before, after := baseline.Findings[i], verification.Findings[i]
		if verifyPreservedAsset(before.PreservationObservation, after.PreservationObservation, baseline.AsOf, verification.AsOf) != "preserved" {
			result.Issue = "inventory_preservation_asset_unverified"
			return result
		}
		scope := preservationAssetScope(asset)
		if !after.PreviousStarted.After(recovered[scope]) {
			result.Issue = "inventory_preservation_scans_before_recovery"
			return result
		}
		if watermarks != nil && !recordPreservationWatermark(watermarks, scope, before.PreservationObservation, after.PreservationObservation) {
			result.Issue = "inventory_preservation_scope_watermark_unverified"
			return result
		}
		result.VerifiedAssets++
	}
	faults := files.Faults
	var priorCommits map[releasePreflightScope]inventory.ScanObservation
	if watermarks != nil {
		faults = slices.Clone(faults)
		slices.SortStableFunc(faults, func(a, b releaseInventoryPreservationFault) int { return a.ObservedAt.Compare(b.ObservedAt) })
		priorCommits = make(map[releasePreflightScope]inventory.ScanObservation, len(scopes))
	}
	for _, fault := range faults {
		if watermarks == nil {
			if !archive.verify(fault.RawResult) {
				result.Issue = "inventory_preservation_fault_archive_unverified"
				return result
			}
		} else {
			raw, ok := archive.readVerifiedWithin(fault.RawResult, maxInventoryPreservationFaultLog)
			if !ok {
				result.Issue = "inventory_preservation_fault_archive_unverified"
				return result
			}
			scope := fault.scope()
			committed, valid := verifyPreservationScanObservations(raw, policy.Revision, policy.Tenant, fault, watermarks[scope], priorCommits[scope])
			if !valid {
				result.Issue = "inventory_preservation_scan_observations_unverified"
				return result
			}
			priorCommits[scope] = committed
			result.VerifiedScanObservations += 2
		}
		result.VerifiedFaults++
	}
	result.Passed = true
	return result
}

func (r inventoryPreservationReport) matchesReleaseVerification(expected inventoryPreservationReport, m inventoryPreservationManifest,
	baselineAt, until time.Time, baselineDigest string,
) bool {
	if r.Version != expected.Version || r.Phase != "verification" || r.Tenant != expected.Tenant || r.Project != expected.Project ||
		r.BuildRevision != expected.BuildRevision || r.ManifestSHA256 != expected.ManifestSHA256 || !r.ThresholdMet ||
		r.BaselineSHA256 != baselineDigest || !r.AsOf.After(baselineAt) || r.AsOf.After(until) || len(r.Findings) != len(m.Assets) {
		return false
	}
	for i, finding := range r.Findings {
		if finding.Name != m.Assets[i].Name || finding.State != "preserved" || finding.Generation < 1 {
			return false
		}
	}
	return true
}

func preservationAssetScope(a inventory.PreservationAsset) releasePreflightScope {
	return releasePreflightScope{a.Provider, a.Account, a.Region, a.Kind}
}

func inventoryPreservationScopes(assets []inventory.PreservationAsset) map[releasePreflightScope]bool {
	providers := make(map[string]bool, 3)
	scopes := make(map[releasePreflightScope]bool)
	for _, asset := range assets {
		switch asset.Provider {
		case provider.TencentCVM, provider.AlibabaECS, provider.HuaweiECS:
		default:
			return nil
		}
		providers[asset.Provider], scopes[preservationAssetScope(asset)] = true, true
	}
	if len(providers) != 3 {
		return nil
	}
	return scopes
}

func preservationFaultWindows(faults []releaseInventoryPreservationFault, scopes map[releasePreflightScope]bool,
	baselineAt, verificationAt time.Time,
) (map[releasePreflightScope]time.Time, bool) {
	if len(faults) != 3*len(scopes) {
		return nil, false
	}
	byScope := make(map[releasePreflightScope][]releaseInventoryPreservationFault, len(scopes))
	for _, fault := range faults {
		scope := fault.scope()
		if !scopes[scope] || !fault.ObservedAt.After(baselineAt) || !fault.RecoveredAt.After(fault.ObservedAt) ||
			!fault.RecoveredAt.Before(verificationAt) {
			return nil, false
		}
		byScope[scope] = append(byScope[scope], fault)
	}
	recovered := make(map[releasePreflightScope]time.Time, len(scopes))
	for scope := range scopes {
		entries := byScope[scope]
		if len(entries) != 3 {
			return nil, false
		}
		slices.SortFunc(entries, func(a, b releaseInventoryPreservationFault) int { return a.ObservedAt.Compare(b.ObservedAt) })
		seen := make(map[string]bool, 3)
		for _, entry := range entries {
			switch entry.Failure {
			case preservationPaginationFailure, preservationPermissionFailure, preservationThrottleFailure:
			default:
				return nil, false
			}
			if seen[entry.Failure] || entry.ObservedAt.Before(recovered[scope]) {
				return nil, false
			}
			seen[entry.Failure], recovered[scope] = true, entry.RecoveredAt
		}
	}
	return recovered, true
}
