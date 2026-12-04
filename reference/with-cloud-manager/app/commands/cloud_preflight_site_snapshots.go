package commands

import (
	"context"

	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/provider"
)

type siteSnapshotPreflight struct {
	Kind           provider.Kind `json:"kind"`
	MinimumObjects *int          `json:"minimum_objects"`
}

type siteSnapshotPreflightResult struct {
	Kind    provider.Kind `json:"kind"`
	Objects *int          `json:"objects,omitempty"`
	Issue   string        `json:"issue,omitempty"`
}

func (c cloudPreflightCase) hasSiteSnapshotProbes() bool {
	return c.Kubernetes != nil && len(c.Kubernetes.InventoryProbes) != 0
}

func validSiteSnapshotProbes(probes []siteSnapshotPreflight) bool {
	seen := make(map[provider.Kind]bool)
	for _, probe := range probes {
		limit := cloud.KubernetesSiteSnapshotLimit(probe.Kind)
		if limit == 0 || seen[probe.Kind] || probe.MinimumObjects == nil || *probe.MinimumObjects < 0 || *probe.MinimumObjects > limit {
			return false
		}
		seen[probe.Kind] = true
	}
	return true
}

func probeSiteSnapshots(ctx context.Context, profile cloud.KubernetesSiteProfile, scope provider.Scope, probes []siteSnapshotPreflight,
	beforeRead func(context.Context, bool) error,
) ([]siteSnapshotPreflightResult, string) {
	results := make([]siteSnapshotPreflightResult, 0, len(probes))
	for _, probe := range probes {
		count, err := cloud.ProbeKubernetesSiteSnapshot(ctx, profile, scope, probe.Kind, beforeRead)
		result := siteSnapshotPreflightResult{Kind: probe.Kind}
		switch {
		case err != nil:
			result.Issue = preflightIssue(err)
		case count < *probe.MinimumObjects:
			result.Issue = "minimum_inventory_objects_not_met"
			result.Objects = &count
		default:
			result.Objects = &count
		}
		results = append(results, result)
		if result.Issue != "" {
			return results, result.Issue
		}
	}
	return results, ""
}

func siteSnapshotProbesVerified(expected []siteSnapshotPreflight, actual []siteSnapshotPreflightResult) bool {
	if len(expected) != len(actual) {
		return false
	}
	for i, probe := range expected {
		result := actual[i]
		if result.Kind != probe.Kind || result.Issue != "" || result.Objects == nil ||
			*result.Objects < *probe.MinimumObjects || *result.Objects > cloud.KubernetesSiteSnapshotLimit(probe.Kind) {
			return false
		}
	}
	return true
}
