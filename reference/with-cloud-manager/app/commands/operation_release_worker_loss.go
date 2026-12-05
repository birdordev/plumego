package commands

import (
	"time"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/provider"
)

type releaseCapacityWorkerLossPlan struct {
	Name                      string `json:"name"`
	LostCase                  string `json:"lost_case"`
	SurvivorCase              string `json:"survivor_case"`
	RequireLedgerLeaseExpiry  bool   `json:"require_ledger_lease_expiry,omitempty"`
	MaximumSurvivorDispatchMS int64  `json:"maximum_survivor_dispatch_ms"`
	MaximumTakeoverLagMS      int64  `json:"maximum_takeover_lag_ms"`
	MaximumReconciliationMS   int64  `json:"maximum_reconciliation_ms"`
}

func validCapacityWorkerLossPlans(plans []releaseCapacityWorkerLossPlan) bool {
	if len(plans) == 0 || len(plans) > maximumReleaseCases/2 {
		return false
	}
	names := make(map[string]bool, len(plans))
	used := make(map[string]bool, len(plans)*2)
	for _, plan := range plans {
		if !releaseIdentifier(plan.Name) || names[plan.Name] || !releaseIdentifier(plan.LostCase) || !releaseIdentifier(plan.SurvivorCase) ||
			plan.LostCase == plan.SurvivorCase || used[plan.LostCase] || used[plan.SurvivorCase] || plan.MaximumSurvivorDispatchMS <= 0 ||
			plan.MaximumTakeoverLagMS <= 0 || plan.MaximumReconciliationMS <= 0 {
			return false
		}
		names[plan.Name] = true
		used[plan.LostCase], used[plan.SurvivorCase] = true, true
	}
	return true
}

type releaseCapacityWorkerLossEvidence struct {
	Version               int                                     `json:"version"`
	Tenant                string                                  `json:"tenant"`
	Project               string                                  `json:"project"`
	Environment           string                                  `json:"environment"`
	Revision              string                                  `json:"revision"`
	From                  time.Time                               `json:"from"`
	Until                 time.Time                               `json:"until"`
	AdmissionReportSHA256 string                                  `json:"admission_report_sha256"`
	Cases                 map[string]releaseCapacityWorkerLossRun `json:"cases"`
}

type releaseCapacityWorkerLossRun struct {
	LostOperation          string                     `json:"lost_operation"`
	SurvivorOperation      string                     `json:"survivor_operation"`
	OriginalEffectAt       time.Time                  `json:"original_effect_at"`
	KillRequestedAt        time.Time                  `json:"kill_requested_at"`
	WorkerAbsentAt         time.Time                  `json:"worker_absent_at"`
	SurvivorEffectAt       time.Time                  `json:"survivor_effect_at"`
	OriginalLeaseUntil     time.Time                  `json:"original_lease_until"`
	TakeoverAt             time.Time                  `json:"takeover_at"`
	SettledAt              time.Time                  `json:"settled_at"`
	OldLeaseAckRejected    bool                       `json:"old_lease_ack_rejected"`
	OriginalProviderWrites int                        `json:"original_provider_writes"`
	SurvivorProviderWrites int                        `json:"survivor_provider_writes"`
	RecoveryProviderWrites *int                       `json:"recovery_provider_writes"`
	Failures               releaseFailureCounters     `json:"failures"`
	LostDispatch           releaseRecoveryEventAnchor `json:"lost_dispatch"`
	LostObservation        releaseRecoveryEventAnchor `json:"lost_observation"`
	LostTerminal           releaseRecoveryEventAnchor `json:"lost_terminal"`
	SurvivorDispatch       releaseRecoveryEventAnchor `json:"survivor_dispatch"`
	SurvivorTerminal       releaseRecoveryEventAnchor `json:"survivor_terminal"`
}

type releaseCapacityWorkerLossResult struct {
	Name                      string `json:"name"`
	LostOperation             string `json:"lost_operation,omitempty"`
	SurvivorOperation         string `json:"survivor_operation,omitempty"`
	SurvivorDispatchMS        *int64 `json:"survivor_dispatch_ms,omitempty"`
	TakeoverLagMS             *int64 `json:"takeover_lag_ms,omitempty"`
	ReconciliationMS          *int64 `json:"reconciliation_ms,omitempty"`
	LedgerLeaseExpiryVerified bool   `json:"ledger_lease_expiry_verified,omitempty"`
	Issue                     string `json:"issue,omitempty"`
	Passed                    bool   `json:"passed"`
}

func verifyCapacityWorkerLoss(archive releaseArchive, policy operationReleasePolicy, files releaseCapacityArchive,
	admission operationAdmissionReport, verified map[string]releaseVerifiedOperation,
) ([]releaseCapacityWorkerLossResult, string) {
	if !policy.RequireWorkerRevision {
		return nil, "capacity_worker_loss_worker_revision_required"
	}
	window := policy.Capacity
	raw, ok := archive.readVerified(*files.WorkerLoss)
	var evidence releaseCapacityWorkerLossEvidence
	if !ok || !models.DecodeUniqueJSONObject(raw, &evidence, true) || evidence.Version != 1 ||
		evidence.Tenant != policy.Tenant || evidence.Project != policy.Project || evidence.Environment != policy.Environment || evidence.Revision != policy.Revision ||
		!evidence.From.Equal(window.From) || !evidence.Until.Equal(window.Until) || evidence.AdmissionReportSHA256 != files.AdmissionReport.SHA256 ||
		len(evidence.Cases) != len(window.WorkerLoss) {
		return nil, "capacity_worker_loss_archive_unverified"
	}
	receiptTimes := make(map[string]time.Time)
	for _, sample := range admission.Samples {
		for _, id := range sample.OperationIDs {
			receiptTimes[id] = sample.observedAt()
		}
	}
	approved := make(map[string]operationReleaseCase, len(policy.Cases))
	for _, entry := range policy.Cases {
		approved[entry.Name] = entry
	}
	result := make([]releaseCapacityWorkerLossResult, 0, len(window.WorkerLoss))
	failure := ""
	for _, plan := range window.WorkerLoss {
		run, found := evidence.Cases[plan.Name]
		if !found {
			return nil, "capacity_worker_loss_archive_unverified"
		}
		lost, survivor := verified[plan.LostCase], verified[plan.SurvivorCase]
		checked := releaseCapacityWorkerLossResult{Name: plan.Name, LostOperation: lost.operation.ID, SurvivorOperation: survivor.operation.ID}
		if !capacityWorkerLossOperationsMatch(plan, approved, lost, survivor, run) {
			checked.Issue = "capacity_worker_loss_operation_unverified"
		} else {
			checked.verify(window, policy.Until, plan, run, lost, survivor, receiptTimes)
		}
		if !checked.Passed && failure == "" {
			failure = checked.Issue
		}
		result = append(result, checked)
	}
	return result, failure
}

func capacityWorkerLossOperationsMatch(plan releaseCapacityWorkerLossPlan, approved map[string]operationReleaseCase,
	lost, survivor releaseVerifiedOperation, run releaseCapacityWorkerLossRun,
) bool {
	original, continuing := approved[plan.LostCase], approved[plan.SurvivorCase]
	return original.RequireReceiptLossReadback && original.ExpectedStatus == "succeeded" && continuing.ExpectedStatus == "succeeded" &&
		original.Provider == continuing.Provider && original.Account == continuing.Account && original.Region == continuing.Region &&
		(continuing.Action == "start" || continuing.Action == "stop") &&
		lost.operation.Status == "succeeded" && survivor.operation.Status == "succeeded" &&
		lost.operation.ID != "" && survivor.operation.ID != "" && lost.operation.ID == run.LostOperation && survivor.operation.ID == run.SurvivorOperation &&
		lost.operation.ResourceKind == provider.Instance && survivor.operation.ResourceKind == provider.Instance &&
		lost.operation.AssetID != "" && survivor.operation.AssetID != "" && lost.operation.AssetID != survivor.operation.AssetID
}

func (r *releaseCapacityWorkerLossResult) verify(window *releaseCapacityPolicy, releaseUntil time.Time, plan releaseCapacityWorkerLossPlan,
	run releaseCapacityWorkerLossRun, lost, survivor releaseVerifiedOperation, receiptTimes map[string]time.Time,
) {
	lostReceipt, survivorReceipt := receiptTimes[r.LostOperation], receiptTimes[r.SurvivorOperation]
	ledger := lost.receiptLossEvent.PowerEvidence
	switch {
	case lostReceipt.Before(lost.operation.CreatedAt) || !lostReceipt.Before(run.KillRequestedAt) ||
		survivorReceipt.Before(survivor.operation.CreatedAt) || !survivorReceipt.Before(window.Until):
		r.Issue = "capacity_worker_loss_admission_unverified"
	case !run.LostDispatch.matches(r.LostOperation, lost.dispatchEvent) || !run.LostObservation.matches(r.LostOperation, lost.receiptLossEvent) ||
		!run.LostTerminal.matches(r.LostOperation, lost.terminalEvent) || !run.SurvivorDispatch.matches(r.SurvivorOperation, survivor.dispatchEvent) ||
		!run.SurvivorTerminal.matches(r.SurvivorOperation, survivor.terminalEvent):
		r.Issue = "capacity_worker_loss_event_mismatch"
	case !run.validTimeline(window, releaseUntil, lost, survivor):
		r.Issue = "capacity_worker_loss_timeline_invalid"
	case plan.RequireLedgerLeaseExpiry && (ledger == nil || ledger.ExpiredDispatchLeaseUntil == nil ||
		!ledger.ExpiredDispatchLeaseUntil.Equal(run.OriginalLeaseUntil)):
		r.Issue = "capacity_worker_loss_lease_evidence_unverified"
	case !run.effectsVerified():
		r.Issue = "capacity_worker_loss_effects_unverified"
	default:
		r.LedgerLeaseExpiryVerified = plan.RequireLedgerLeaseExpiry
		r.SurvivorDispatchMS = new(ceilDurationMS(run.SurvivorEffectAt.Sub(run.WorkerAbsentAt)))
		r.TakeoverLagMS = new(ceilDurationMS(run.TakeoverAt.Sub(run.OriginalLeaseUntil)))
		r.ReconciliationMS = new(ceilDurationMS(run.SettledAt.Sub(run.TakeoverAt)))
		switch {
		case *r.SurvivorDispatchMS > plan.MaximumSurvivorDispatchMS:
			r.Issue = "capacity_worker_loss_survivor_threshold_exceeded"
		case *r.TakeoverLagMS > plan.MaximumTakeoverLagMS:
			r.Issue = "capacity_worker_loss_takeover_threshold_exceeded"
		case *r.ReconciliationMS > plan.MaximumReconciliationMS:
			r.Issue = "capacity_worker_loss_reconciliation_threshold_exceeded"
		}
	}
	r.Passed = r.Issue == ""
}

func (r releaseCapacityWorkerLossRun) validTimeline(window *releaseCapacityPolicy, releaseUntil time.Time,
	lost, survivor releaseVerifiedOperation,
) bool {
	return !lost.operation.CreatedAt.Before(window.From) && !r.OriginalEffectAt.Before(lost.dispatchEvent.RecordedAt) &&
		!r.KillRequestedAt.Before(r.OriginalEffectAt) && !r.WorkerAbsentAt.Before(r.KillRequestedAt) &&
		!survivor.operation.CreatedAt.Before(r.WorkerAbsentAt) && !r.SurvivorEffectAt.Before(survivor.dispatchEvent.RecordedAt) &&
		!survivor.terminalEvent.RecordedAt.Before(r.SurvivorEffectAt) && r.SurvivorEffectAt.Before(window.Until) &&
		r.SurvivorEffectAt.Before(r.OriginalLeaseUntil) && !lost.receiptLossEvent.RecordedAt.Before(r.OriginalLeaseUntil) &&
		!r.TakeoverAt.Before(lost.receiptLossEvent.RecordedAt) && !lost.terminalEvent.RecordedAt.Before(r.TakeoverAt) &&
		!r.SettledAt.Before(lost.terminalEvent.RecordedAt) && !r.SettledAt.After(releaseUntil)
}

func (r releaseCapacityWorkerLossRun) effectsVerified() bool {
	if !r.OldLeaseAckRejected || r.OriginalProviderWrites != 1 || r.SurvivorProviderWrites != 1 || r.RecoveryProviderWrites == nil || *r.RecoveryProviderWrites != 0 {
		return false
	}
	for _, counter := range r.Failures.counters() {
		if counter.value == nil || *counter.value != 0 {
			return false
		}
	}
	return true
}
