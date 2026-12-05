package commands

import (
	"net/http"
	"slices"
	"testing"
	"time"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

func TestOperationReleaseRequiresInventoryScanObservationPairs(t *testing.T) {
	for _, scenario := range []string{"valid", "valid-unordered", "wrong-build", "wrong-scope", "wrong-http-status",
		"wrong-scan-generation", "wrong-time", "extra-line", "false-continuation", "lost-checkpoint", "missing-publication",
		"publication-before-fault", "publication-after-observation", "publication-on-failure", "incomplete-schedule-reference",
		"reused-generation", "reused-fence"} {
		t.Run(scenario, func(t *testing.T) {
			f := newReleaseGateFixture(t)
			f.policy.RequireAPIRevision = true
			f.headers = func(_ *http.Request, h http.Header) { h.Set(models.BuildRevisionHeader, f.policy.Revision) }
			files := fixtureInventoryPreservation(t, &f, "")
			f.policy.InventoryPreservation.RequireScanObservations = true
			for i, fault := range files.Faults {
				files.Faults[i].RawResult = fixtureInventoryScanLogPair(t, f, fault, i, scenario)
			}
			if scenario == "valid-unordered" {
				slices.Reverse(files.Faults)
			}
			result, err := f.run(t, serveReleaseFixture(t, f, nil), withInventoryPreservationEvidence(t, files), nil)
			report := result.InventoryPreservation
			passed := scenario == "valid" || scenario == "valid-unordered"
			if (err == nil) != passed || result.Passed != passed || report == nil || report.Passed != passed ||
				(passed && report.VerifiedScanObservations != 18) || (!passed && report.Issue != "inventory_preservation_scan_observations_unverified") {
				t.Fatalf("release passed=%v preservation=%+v err=%v", result.Passed, report, err)
			}
		})
	}
}

func fixtureInventoryScanLogPair(t *testing.T, f releaseGateFixture, fault releaseInventoryPreservationFault, index int, scenario string) releaseArtifact {
	t.Helper()
	base := inventory.ScanObservation{Tenant: f.policy.Tenant, Provider: fault.Provider, Account: fault.Account, Region: fault.Region, Kind: fault.Kind,
		ScopeID: int64(index/3 + 1), CredentialRevision: 1, Continuation: true}
	failed, recovered := base, base
	failed.Fence, recovered.Fence = int64(2*index+1), int64(2*index+2)
	failed.ObservedAt, recovered.ObservedAt = fault.ObservedAt, fault.RecoveredAt
	recovered.Outcome = inventory.ScanCompleted
	recovered.Publication = &inventory.ScanPublication{CompletedAt: fault.RecoveredAt.Add(-time.Second)}
	if fault.Failure != preservationPermissionFailure {
		recovered.Publication.ScheduleID = base.ScopeID
		recovered.Publication.ScheduleFence = recovered.Fence
	}
	switch fault.Failure {
	case preservationPaginationFailure:
		failed.Outcome, failed.Generation, recovered.Generation = string(provider.Transient), 4, 4
	case preservationPermissionFailure:
		failed.Outcome, failed.Generation, recovered.Generation = string(provider.Unauthorized), 5, 6
		failed.CheckpointReset = true
	case preservationThrottleFailure:
		failed.Outcome, failed.Generation, recovered.Generation = string(provider.Throttled), 7, 7
		failed.HTTPStatus = http.StatusTooManyRequests
	}
	revision := f.policy.Revision
	switch scenario {
	case "wrong-build":
		revision = "old"
	case "wrong-scope":
		recovered.ScopeID++
	case "wrong-http-status":
		if fault.Failure == preservationThrottleFailure {
			failed.HTTPStatus = http.StatusBadRequest
		}
	case "wrong-scan-generation":
		if failed.CheckpointReset {
			recovered.Generation = failed.Generation
		}
	case "wrong-time":
		recovered.ObservedAt = failed.ObservedAt
	case "false-continuation":
		failed.Continuation = false
	case "lost-checkpoint":
		recovered.Continuation = false
	case "missing-publication":
		recovered.Publication = nil
	case "publication-before-fault":
		recovered.Publication.CompletedAt = failed.ObservedAt.Add(-time.Second)
	case "publication-after-observation":
		recovered.Publication.CompletedAt = recovered.ObservedAt.Add(time.Second)
	case "publication-on-failure":
		failed.Publication = &inventory.ScanPublication{CompletedAt: failed.ObservedAt}
	case "incomplete-schedule-reference":
		recovered.Publication.ScheduleID = 0
	case "reused-generation":
		if fault.Failure == preservationPermissionFailure {
			failed.Generation = 4
		}
	case "reused-fence":
		if fault.Failure == preservationPermissionFailure {
			failed.Fence--
		}
	}
	header := releaseInventoryScanLog{Message: inventory.InventoryScanObservationEvent, SchemaVersion: 1, Revision: revision}
	header.Scan = failed
	data := inventoryPreservationFixtureJSON(t, header)
	header.Scan = recovered
	data = append(data, inventoryPreservationFixtureJSON(t, header)...)
	if scenario == "extra-line" {
		data = append(data, inventoryPreservationFixtureJSON(t, header)...)
	}
	name := fault.RawResult.Path
	writeReleaseFixture(t, f.root, name, data)
	return releaseArtifact{Path: name, SHA256: releaseSHA256(data)}
}
