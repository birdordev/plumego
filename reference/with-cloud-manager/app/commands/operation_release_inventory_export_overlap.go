package commands

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"time"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/inventory"
)

type releaseInventoryExportOverlap struct {
	Exports []releaseExportPublicationOverlap `json:"exports,omitempty"`
	Issue   string                            `json:"issue,omitempty"`
	Passed  bool                              `json:"passed"`
}

type releaseExportPublicationOverlap struct {
	Name             string   `json:"name"`
	Publications     int      `json:"publications"`
	MissingProviders []string `json:"missing_providers,omitempty"`
}

type scanPublicationInterval struct {
	completed, observed        time.Time
	scopeID, generation, fence int64
	provider                   string
}

type dispatchExportInterval struct {
	from, until time.Time
}

func dispatchPeerExportIntervals(plan *assetCapacityExportManifest, exports *assetCapacityExportEvidence) []dispatchExportInterval {
	if plan == nil || exports == nil || !exports.ThresholdMet || len(plan.Cases) != len(exports.Attempts) {
		return nil
	}
	var windows []dispatchExportInterval
	for i, primary := range exports.Attempts {
		if plan.Cases[i].Actor != exportPrimary || primary.Status != http.StatusOK {
			continue
		}
		for j, peer := range exports.Attempts {
			if plan.Cases[j].Actor != exportPeer || plan.Cases[j].Format != plan.Cases[i].Format || peer.Status != http.StatusOK {
				continue
			}
			from, until := primary.StartedAt, primary.FinishedAt
			if peer.StartedAt.After(from) {
				from = peer.StartedAt
			}
			if peer.FinishedAt.Before(until) {
				until = peer.FinishedAt
			}
			if from.Before(until) {
				windows = append(windows, dispatchExportInterval{from, until})
			}
		}
	}
	return windows
}

func verifyInventoryExportOverlap(ctx context.Context, data []byte, window dispatchStatsOptions,
	claims map[dispatchClaimKey]dispatchClaim, approved map[inventory.FreshnessScopeKey]bool,
	tenant, revision string, exports *assetCapacityExportEvidence, requireProviderCoverage bool,
) *releaseInventoryExportOverlap {
	result := &releaseInventoryExportOverlap{Issue: "inventory_dispatch_export_overlap_unverified"}
	if exports == nil || !exports.ThresholdMet {
		return result
	}
	publications, ok := archiveInventoryPublications(ctx, data, window, claims, approved, tenant, revision)
	if !ok {
		result.Issue = "inventory_dispatch_publication_log_invalid"
		return result
	}
	var requiredProviders []string
	if requireProviderCoverage {
		providers := make(map[string]bool)
		for scope := range approved {
			providers[scope.Provider] = true
		}
		requiredProviders = slices.Sorted(maps.Keys(providers))
	}
	result.Passed = true
	for _, attempt := range exports.Attempts {
		if attempt.Status != http.StatusOK {
			continue
		}
		overlap := releaseExportPublicationOverlap{Name: attempt.Name}
		covered := make(map[string]bool, len(requiredProviders))
		for _, publication := range publications {
			if !publication.completed.Before(attempt.StartedAt) && publication.observed.Before(attempt.FinishedAt) {
				overlap.Publications++
				if requireProviderCoverage {
					covered[publication.provider] = true
				}
			}
		}
		for _, provider := range requiredProviders {
			if !covered[provider] {
				overlap.MissingProviders = append(overlap.MissingProviders, provider)
			}
		}
		if len(overlap.MissingProviders) != 0 {
			result.Issue = "inventory_dispatch_export_provider_coverage_missing"
		}
		result.Exports = append(result.Exports, overlap)
		result.Passed = result.Passed && overlap.Publications > 0 && len(overlap.MissingProviders) == 0
	}
	result.Passed = result.Passed && len(result.Exports) > 0
	if result.Passed {
		result.Issue = ""
	}
	return result
}

func archiveInventoryPublications(ctx context.Context, data []byte, window dispatchStatsOptions,
	claims map[dispatchClaimKey]dispatchClaim, approved map[inventory.FreshnessScopeKey]bool,
	tenant, revision string,
) (map[dispatchClaimKey]scanPublicationInterval, bool) {
	records := make(map[dispatchClaimKey]scanPublicationInterval)
	scanner := bufio.NewScanner(bytes.NewReader(data))
	for scanner.Scan() {
		if ctx.Err() != nil {
			return nil, false
		}
		var header struct {
			Message string          `json:"msg"`
			Scan    json.RawMessage `json:"scan"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &header); err != nil {
			return nil, false
		}
		if header.Message != inventory.InventoryScanObservationEvent {
			continue
		}
		var log releaseInventoryScanLog
		if !models.DecodeUniqueJSONObject(scanner.Bytes(), &log, true) || log.SchemaVersion != 1 {
			return nil, false
		}
		event := log.Scan
		if log.Revision != revision || event.Tenant != tenant || event.Outcome != inventory.ScanCompleted ||
			event.Publication == nil || event.ObservedAt.Before(window.from) || !event.ObservedAt.Before(window.until) {
			continue
		}
		publication := event.Publication
		key := dispatchClaimKey{ScheduleID: publication.ScheduleID, Fence: publication.ScheduleFence}
		claim, found := claims[key]
		scope := inventory.FreshnessScopeKey{Provider: event.Provider, Account: event.Account, Region: event.Region, Kind: string(event.Kind)}
		if !found || !approved[scope] {
			continue
		}
		var scopeFields struct {
			Region *string `json:"region"`
		}
		if json.Unmarshal(header.Scan, &scopeFields) != nil || scopeFields.Region == nil ||
			claim.ControllerRevision != revision || !scanPublicationMatchesClaim(event, claim, window) {
			return nil, false
		}
		record := scanPublicationInterval{completed: publication.CompletedAt.UTC(), observed: event.ObservedAt.UTC(),
			scopeID: event.ScopeID, generation: event.Generation, fence: event.Fence, provider: event.Provider}
		if prior, exists := records[key]; exists && prior != record {
			return nil, false
		}
		records[key] = record
	}
	return records, scanner.Err() == nil && ctx.Err() == nil
}

func scanPublicationMatchesClaim(event inventory.ScanObservation, claim dispatchClaim, window dispatchStatsOptions) bool {
	completed := event.Publication.CompletedAt
	return event.Tenant == claim.Tenant && event.Account == claim.Account && event.Provider == claim.Provider &&
		claim.HasRegion && event.Region == claim.Region && string(event.Kind) == claim.Kind &&
		event.ScopeID > 0 && event.Fence > 0 && event.Generation > 0 && event.CredentialRevision == claim.CredentialRevision &&
		event.CredentialRevision > 0 && !event.CheckpointReset && event.HTTPStatus == 0 && !completed.IsZero() &&
		!completed.Before(window.from) && !completed.Before(claim.ClaimedAt) && !event.ObservedAt.Before(completed)
}
