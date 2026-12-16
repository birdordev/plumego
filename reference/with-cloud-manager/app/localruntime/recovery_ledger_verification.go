package localruntime

import "time"

// 读取历史回执时也按写入时的规则复核，避免把缺失或错配的证据当成达标。
func (op Operation) validStoredRecovery(r OperationReceipt, now time.Time) bool {
	if op.WriteAuthorizedAt == nil || op.Status != r.Status || !op.Plan.acceptsReceipt(r) {
		return false
	}
	var ok bool
	switch op.Plan.Kind {
	case SiteRecoveryDrillKind:
		_, ok = op.checkRecoveryEvidence(r, now)
	case pvcRecoveryKind:
		_, ok = op.checkPVCRecoveryEvidence(r, now)
	case postgresPITRKind:
		_, ok = op.checkPostgresPITREvidence(r, now)
	case mysqlPITRKind:
		_, ok = op.checkMySQLPITREvidence(r, now)
	case keeperApprovalKind:
		_, ok = op.checkKeeperEvidence(r, now)
	case chRestoreKind:
		_, ok = op.checkClickHouseRestoreEvidence(r, now)
	case cacheAOFRestoreKind:
		_, ok = op.checkCacheAOFEvidence(r, now)
	case projectReleaseKind:
		ok = r.ProjectDataRestore != nil && r.ProjectDataRestore.OperationID == op.ID
	}
	return ok
}

func (e recoveryLedgerEntry) verifiedOutcome() string {
	if e.Budget == nil {
		return "unbudgeted"
	}
	if e.Measurement != nil && e.Measurement.ObjectivesMet != nil {
		if *e.Measurement.ObjectivesMet {
			return "met"
		}
		return "missed"
	}
	switch e.Status {
	case "requested", "approved", "claimed", "uncertain":
		return "pending"
	default:
		return "unmeasured"
	}
}

func (e recoveryLedgerEntry) matchesOutcome(filter string) bool {
	if filter == "" {
		return true
	}
	if filter == "overdue" {
		return !e.OverdueAsOf.IsZero()
	}
	if filter == "reconciliation" {
		return e.Reconciliation
	}
	outcome := e.verifiedOutcome()
	if filter == outcome {
		return true
	}
	if outcome != "missed" {
		return false
	}
	rpo := e.Measurement.ObservedRPOMS > e.Budget.MaxRPOMS
	rto := e.Measurement.ObservedRTOMS > e.Budget.MaxRTOMS
	switch filter {
	case "missed_rpo":
		return rpo && !rto
	case "missed_rto":
		return rto && !rpo
	case "missed_both":
		return rto && rpo
	default:
		return false
	}
}
