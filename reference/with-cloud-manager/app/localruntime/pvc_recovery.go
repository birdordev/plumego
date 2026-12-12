package localruntime

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"with-cloud-manager/app/delivery"
)

const pvcRecoveryKind = "site-pvc-recovery"
const pvcRecoveryNotDispatched = "pvc_recovery_not_dispatched"

func PlanPVCRecovery(ctx context.Context, profile string) (OperationPlan, error) {
	plan, err := delivery.PlanPVCRecovery(ctx, profile)
	if err != nil {
		return OperationPlan{}, err
	}
	return pvcRecoveryOperationPlan(plan)
}

func pvcRecoveryOperationPlan(plan delivery.PVCRecoveryPlan) (OperationPlan, error) {
	raw, err := json.Marshal(plan)
	if err != nil {
		return OperationPlan{}, err
	}
	return OperationPlan{Kind: pvcRecoveryKind, Target: plan.Name, Action: "restore", Resource: plan.NewDirectory,
		ArtifactSHA256: plan.ManifestSHA256, Manifest: string(raw), SHA256: digest(raw)}, nil
}

func (p OperationPlan) pvcRecoveryPlan() (delivery.PVCRecoveryPlan, bool) {
	var plan delivery.PVCRecoveryPlan
	if len(p.Manifest) > 4096 || json.Unmarshal([]byte(p.Manifest), &plan) != nil || !plan.Valid() ||
		p.Target != plan.Name || p.Resource != plan.NewDirectory || p.ArtifactSHA256 != plan.ManifestSHA256 {
		return plan, false
	}
	raw, err := json.Marshal(plan)
	return plan, err == nil && string(raw) == p.Manifest && digest(raw) == p.SHA256
}

func (op Operation) checkPVCRecoveryEvidence(r OperationReceipt, now time.Time) (*delivery.PVCRecoveryReport, bool) {
	if op.Plan.Kind != pvcRecoveryKind || op.WriteAuthorizedAt == nil || r.PVCRecovery == nil {
		return nil, false
	}
	plan, valid := op.Plan.pvcRecoveryPlan()
	report := *r.PVCRecovery
	report.ReadBackAt = report.ReadBackAt.UTC()
	expected, ok := plan.Report(op.ID, op.Plan.SHA256, report.ReadBackAt)
	const skew = 30 * time.Second
	if !valid || !ok || report != expected || report.ObjectivesMet != (r.State == "restored") ||
		report.ReadBackAt.Before(op.WriteAuthorizedAt.Add(-skew)) || report.ReadBackAt.After(now.Add(skew)) {
		return nil, false
	}
	return &report, true
}

func pvcRecoveryOperation(ctx context.Context, cfg collectorConfig, op Operation, execute bool, authorize operationGate) (string, bool, *delivery.PVCRecoveryReport, error) {
	plan, valid := op.Plan.pvcRecoveryPlan()
	if !valid {
		return "", false, nil, operationError("plan", ErrInvalid)
	}
	if !execute && op.WriteAuthorizedAt == nil {
		return pvcRecoveryNotDispatched, false, nil, nil
	}
	var failures error
	for _, profile := range cfg.PVCRecoveries {
		report, dispatched, err := delivery.ExecutePVCRecovery(ctx, profile, op.ID, op.Plan.SHA256, plan, execute, authorize)
		if err == nil {
			if report.ObjectivesMet {
				return "restored", dispatched, &report, nil
			}
			return recoveryObjectivesMissed, dispatched, &report, nil
		}
		if dispatched {
			return "", true, nil, operationError("pvc_restore", err)
		}
		failures = errors.Join(failures, err)
	}
	return "", false, nil, operationError("pvc_precondition", errors.Join(ErrConflict, failures))
}
