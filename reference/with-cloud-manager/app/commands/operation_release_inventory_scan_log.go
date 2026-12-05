package commands

import (
	"bytes"
	"net/http"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

const maxInventoryPreservationFaultLog = 16 << 10

type preservationScopeWatermark struct {
	scopeID                        int64
	firstGeneration, endGeneration int64
	firstRevision, endRevision     int64
}

func recordPreservationWatermark(watermarks map[releasePreflightScope]preservationScopeWatermark, scope releasePreflightScope,
	before, after inventory.PreservationObservation,
) bool {
	if before.ScopeID <= 0 || after.ScopeID != before.ScopeID {
		return false
	}
	watermark := preservationScopeWatermark{scopeID: before.ScopeID, firstGeneration: before.Generation, endGeneration: after.Generation,
		firstRevision: before.CredentialRevision, endRevision: after.CredentialRevision}
	if prior, found := watermarks[scope]; found && prior != watermark {
		return false
	}
	watermarks[scope] = watermark
	return true
}

type releaseInventoryScanLog struct {
	Time          string                    `json:"time"`
	Level         string                    `json:"level"`
	Message       string                    `json:"msg"`
	SchemaVersion int                       `json:"schema_version"`
	Revision      string                    `json:"controller_revision"`
	Scan          inventory.ScanObservation `json:"scan"`
}

func verifyPreservationScanObservations(data []byte, revision, tenant string, fault releaseInventoryPreservationFault,
	watermark preservationScopeWatermark, prior inventory.ScanObservation,
) (inventory.ScanObservation, bool) {
	failedLine, completedLine, found := bytes.Cut(bytes.TrimSpace(data), []byte("\n"))
	if !found || bytes.ContainsRune(completedLine, '\n') {
		return inventory.ScanObservation{}, false
	}
	failed, ok := readPreservationScanLog(failedLine, revision, tenant, fault, watermark)
	recovered, committed := readPreservationScanLog(completedLine, revision, tenant, fault, watermark)
	publication := recovered.Publication
	if !ok || !committed || !fault.ObservedAt.Equal(failed.ObservedAt) || !fault.RecoveredAt.Equal(recovered.ObservedAt) ||
		recovered.Outcome != inventory.ScanCompleted || recovered.CheckpointReset || recovered.HTTPStatus != 0 ||
		failed.Fence <= prior.Fence || failed.Generation <= prior.Generation || failed.CredentialRevision < prior.CredentialRevision ||
		recovered.Fence <= failed.Fence || recovered.CredentialRevision < failed.CredentialRevision ||
		watermark.endGeneration-recovered.Generation < 2 {
		return inventory.ScanObservation{}, false
	}
	if failed.Publication != nil || publication == nil || !publication.CompletedAt.After(failed.ObservedAt) ||
		publication.CompletedAt.After(recovered.ObservedAt) || publication.ScheduleID < 0 || publication.ScheduleFence < 0 ||
		(publication.ScheduleID == 0) != (publication.ScheduleFence == 0) {
		return inventory.ScanObservation{}, false
	}
	if failed.CheckpointReset {
		if recovered.Generation <= failed.Generation {
			return inventory.ScanObservation{}, false
		}
	} else if recovered.Generation != failed.Generation || recovered.CredentialRevision != failed.CredentialRevision ||
		(failed.Continuation && !recovered.Continuation) {
		return inventory.ScanObservation{}, false
	}
	switch fault.Failure {
	case preservationPaginationFailure:
		return recovered, failed.Continuation && ((failed.Outcome == string(provider.Transient) && !failed.CheckpointReset) ||
			((failed.Outcome == inventory.ScanCursorLoop || failed.Outcome == string(provider.ExpiredCursor)) && failed.CheckpointReset))
	case preservationPermissionFailure:
		return recovered, failed.Outcome == string(provider.Unauthorized) && failed.CheckpointReset
	case preservationThrottleFailure:
		return recovered, failed.Outcome == string(provider.Throttled) && !failed.CheckpointReset && failed.HTTPStatus == http.StatusTooManyRequests
	default:
		return inventory.ScanObservation{}, false
	}
}

func readPreservationScanLog(data []byte, revision, tenant string, fault releaseInventoryPreservationFault,
	watermark preservationScopeWatermark,
) (inventory.ScanObservation, bool) {
	var log releaseInventoryScanLog
	if !models.DecodeUniqueJSONObject(data, &log, true) || log.Message != inventory.InventoryScanObservationEvent ||
		log.SchemaVersion != 1 || log.Revision != revision {
		return inventory.ScanObservation{}, false
	}
	event := log.Scan
	scope := releasePreflightScope{event.Provider, event.Account, event.Region, event.Kind}
	return event, event.Tenant == tenant && scope == fault.scope() && event.ScopeID == watermark.scopeID && event.Fence > 0 &&
		event.Generation > watermark.firstGeneration && event.Generation <= watermark.endGeneration &&
		event.CredentialRevision >= watermark.firstRevision && event.CredentialRevision <= watermark.endRevision
}
