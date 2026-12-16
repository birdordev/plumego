package localruntime

import (
	"encoding/json"
	"errors"
	"time"

	"with-cloud-manager/app/delivery"
)

type recoveryLedgerBudget struct {
	MaxRPOMS int64 `json:"max_rpo_ms,string"`
	MaxRTOMS int64 `json:"max_rto_ms,string"`
}

type recoveryMeasurement struct {
	ObservedRPOMS int64     `json:"observed_rpo_ms,string"`
	ObservedRTOMS int64     `json:"observed_rto_ms,string"`
	ReadBackAt    time.Time `json:"read_back_at"`
	ObjectivesMet *bool     `json:"objectives_met,omitempty"`
}

var errRecoveryLedgerEvidence = errors.New("invalid recovery evidence in project ledger")

func usesRecoveryBudget(kind string) bool {
	switch kind {
	case SiteRecoveryDrillKind, pvcRecoveryKind, postgresPITRKind, mysqlPITRKind, keeperApprovalKind, chRestoreKind, cacheAOFRestoreKind:
		return true
	default:
		return false
	}
}

func validRecoveryLedgerKind(kind string) bool {
	switch kind {
	case "site-postgres-restore", "site-postgres-stream-restore", "site-mysql-restore", "site-project-data-restore":
		return true
	default:
		return usesRecoveryBudget(kind)
	}
}

func (e *recoveryLedgerEntry) setMeasurements(manifest, fingerprint string, evidence []byte) error {
	if e.Kind == "site-project-data-restore" {
		return e.setProjectDataRestoreMeasurements(manifest, fingerprint, evidence)
	}
	if !usesRecoveryBudget(e.Kind) {
		return nil
	}
	var budget struct {
		recoveryPlanTimes
		RPO *int64 `json:"max_rpo_ms"`
		RTO *int64 `json:"max_rto_ms"`
	}
	if err := json.Unmarshal([]byte(manifest), &budget); err != nil {
		return errors.Join(errRecoveryLedgerEvidence, err)
	}
	if budget.RPO == nil || budget.RTO == nil || *budget.RPO < 0 || *budget.RTO <= 0 {
		return errRecoveryLedgerEvidence
	}
	e.Budget = &recoveryLedgerBudget{MaxRPOMS: *budget.RPO, MaxRTOMS: *budget.RTO}
	timeline := budget.timeline(e.Kind)
	if len(evidence) == 0 {
		return e.setTimeline(timeline, time.Time{})
	}
	var proof struct {
		OperationID     string    `json:"operation_id"`
		Fingerprint     string    `json:"plan_sha256"`
		RPO             *int64    `json:"observed_rpo_ms"`
		RTO             *int64    `json:"observed_rto_ms"`
		ReadBack        time.Time `json:"read_back_at"`
		Objectives      *bool     `json:"objectives_met"`
		RecoveryPointAt time.Time `json:"recovery_point_at"`
		LastCommitAt    time.Time `json:"last_commit_at"`
	}
	if err := json.Unmarshal(evidence, &proof); err != nil {
		return errors.Join(errRecoveryLedgerEvidence, err)
	}
	if proof.OperationID != e.ID || proof.Fingerprint != fingerprint || proof.ReadBack.IsZero() ||
		proof.RPO == nil || proof.RTO == nil || *proof.RPO < 0 || *proof.RTO <= 0 || proof.Objectives == nil {
		return errRecoveryLedgerEvidence
	}
	met := *proof.RPO <= e.Budget.MaxRPOMS && *proof.RTO <= e.Budget.MaxRTOMS
	if *proof.Objectives != met ||
		met && (e.Status != operationSucceeded || e.ReceiptState != "restored") ||
		!met && (e.Status != operationRejected || e.ReceiptState != recoveryObjectivesMissed) {
		return errRecoveryLedgerEvidence
	}
	e.Measurement = &recoveryMeasurement{ObservedRPOMS: *proof.RPO, ObservedRTOMS: *proof.RTO,
		ReadBackAt: proof.ReadBack.UTC(), ObjectivesMet: &met}
	switch e.Kind {
	case SiteRecoveryDrillKind:
		timeline.RecoveryPointAt = proof.RecoveryPointAt.UTC()
	case postgresPITRKind, mysqlPITRKind:
		timeline.LastCommitAt = proof.LastCommitAt.UTC()
	}
	return e.setTimeline(timeline, proof.ReadBack)
}

func (e *recoveryLedgerEntry) setProjectDataRestoreMeasurements(manifest, fingerprint string, evidence []byte) error {
	var m projectReleaseManifest
	if err := json.Unmarshal([]byte(manifest), &m); err != nil {
		return errors.Join(errRecoveryLedgerEvidence, err)
	}
	if m.DataRestore == nil || !m.DataRestore.Objectives.valid() {
		return errRecoveryLedgerEvidence
	}
	objectives := m.DataRestore.Objectives
	timeline := recoveryLedgerTimeline{RecoveryPointAt: m.DataRestore.Plan.SnapshotAt.UTC(), ReferenceAt: m.DataRestore.Plan.ReferenceAt.UTC()}
	if objectives != nil {
		e.Budget = &recoveryLedgerBudget{MaxRPOMS: *objectives.MaxRPOMS, MaxRTOMS: objectives.MaxRTOMS}
	}
	if len(evidence) == 0 && e.Status != operationSucceeded && e.ReceiptState != recoveryObjectivesMissed {
		return e.setTimeline(timeline, time.Time{})
	}
	var proof delivery.ProjectDataRestoreEvidence
	if err := json.Unmarshal(evidence, &proof); err != nil {
		return errors.Join(errRecoveryLedgerEvidence, err)
	}
	result := objectives.result(proof)
	met := result == projectDataRestored
	if e.ReceiptState != result || met && e.Status != operationSucceeded || !met && e.Status != operationRejected ||
		!proof.ValidFor(m.DataRestore.Plan, e.ID, fingerprint) {
		return errRecoveryLedgerEvidence
	}
	e.Measurement = &recoveryMeasurement{ObservedRPOMS: proof.ObservedRPOMS, ObservedRTOMS: proof.ObservedRTOMS,
		ReadBackAt: proof.ReadBackAt.UTC()}
	if objectives != nil {
		e.Measurement.ObjectivesMet = &met
	}
	timeline.StartedAt = proof.StartedAt.UTC()
	return e.setTimeline(timeline, proof.ReadBackAt)
}
