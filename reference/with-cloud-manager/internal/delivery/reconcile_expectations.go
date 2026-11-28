package delivery

type ExpectedTerminalEffect struct {
	OperationID string `json:"operation_id"`
	Status      string `json:"status"`
}

type ExpectedTerminalEffectCheck struct {
	ExpectedTerminalEffect
	State        string `json:"state"`
	SourceStatus string `json:"source_status,omitempty"`
}

func validExpectedTerminalEffects(effects []ExpectedTerminalEffect) bool {
	if len(effects) == 0 || len(effects) > MaxReconcileReceipts {
		return false
	}
	seen := make(map[string]bool, len(effects))
	for _, effect := range effects {
		if !identifier.MatchString(effect.OperationID) || !finalOutcome(effect.Status) || seen[effect.OperationID] {
			return false
		}
		seen[effect.OperationID] = true
	}
	return true
}

func verifiedReceiptState(state string) bool {
	return state == "matched" || state == "regenerated"
}

func (r *Reconciliation) reconcileExpected(expected []ExpectedTerminalEffect) {
	if len(expected) == 0 {
		return
	}
	observed := make(map[string]ReconciliationItem, len(r.Items))
	for _, item := range r.Items {
		if _, present := observed[item.OperationID]; !present || verifiedReceiptState(item.State) {
			observed[item.OperationID] = item
		}
	}
	r.ExpectedEffects = make([]ExpectedTerminalEffectCheck, 0, len(expected))
	for _, effect := range expected {
		item, present := observed[effect.OperationID]
		check := ExpectedTerminalEffectCheck{ExpectedTerminalEffect: effect, SourceStatus: item.SourceStatus}
		switch {
		case !present:
			check.State = "receipt_missing"
		case !verifiedReceiptState(item.State):
			check.State = "receipt_unverified"
		case item.SourceStatus != effect.Status:
			check.State = "status_mismatch"
		default:
			check.State = "verified"
		}
		r.ExpectedEffects = append(r.ExpectedEffects, check)
		r.Clean = r.Clean && check.State == "verified"
	}
}
