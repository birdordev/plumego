package localruntime

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"with-cloud-manager/app/delivery"
)

const postgresPITRKind = "site-postgres-pitr"
const postgresPITRNotDispatched = "postgres_pitr_not_dispatched"

func PlanPostgresPITR(ctx context.Context, profile string) (OperationPlan, error) {
	plan, err := delivery.PlanPostgresPITR(ctx, profile)
	if err != nil {
		return OperationPlan{}, err
	}
	return postgresPITROperationPlan(plan)
}

func postgresPITROperationPlan(plan delivery.PostgresPITRApproval) (OperationPlan, error) {
	raw, err := json.Marshal(plan)
	if err != nil {
		return OperationPlan{}, err
	}
	return OperationPlan{Kind: postgresPITRKind, Target: plan.Name, Action: "restore", Resource: plan.Target,
		ArtifactSHA256: plan.ManifestSHA256, Manifest: string(raw), SHA256: digest(raw)}, nil
}

func (p OperationPlan) postgresPITRPlan() (delivery.PostgresPITRApproval, bool) {
	var plan delivery.PostgresPITRApproval
	if len(p.Manifest) > 2048 || json.Unmarshal([]byte(p.Manifest), &plan) != nil || !plan.Valid() ||
		p.Target != plan.Name || p.Resource != plan.Target || p.ArtifactSHA256 != plan.ManifestSHA256 {
		return plan, false
	}
	raw, err := json.Marshal(plan)
	return plan, err == nil && string(raw) == p.Manifest && digest(raw) == p.SHA256
}

func (op Operation) checkPostgresPITREvidence(receipt OperationReceipt, now time.Time) (*delivery.PITREvidence, bool) {
	if op.Plan.Kind != postgresPITRKind || op.WriteAuthorizedAt == nil || receipt.PostgresPITR == nil {
		return nil, false
	}
	plan, valid := op.Plan.postgresPITRPlan()
	report := *receipt.PostgresPITR
	report.ReadBackAt, report.LastCommitAt = report.ReadBackAt.UTC(), report.LastCommitAt.UTC()
	expected, ok := plan.Evidence(op.ID, op.Plan.SHA256, report.SealSHA256, report.LastCommitAt, report.ReadBackAt)
	const skew = 30 * time.Second
	if !valid || !ok || expected != report || report.ObjectivesMet != (receipt.State == "restored") ||
		report.ReadBackAt.Before(op.WriteAuthorizedAt.Add(-skew)) || report.ReadBackAt.After(now.Add(skew)) {
		return nil, false
	}
	return &report, true
}

func postgresPITROperation(ctx context.Context, cfg collectorConfig, op Operation, execute bool, authorize operationGate) (string, bool, *delivery.PITREvidence, error) {
	plan, valid := op.Plan.postgresPITRPlan()
	if !valid {
		return "", false, nil, operationError("plan", ErrInvalid)
	}
	if !execute && op.WriteAuthorizedAt == nil {
		return postgresPITRNotDispatched, false, nil, nil
	}
	var failures error
	for _, profile := range cfg.PostgresPITR {
		report, dispatched, err := delivery.ExecutePostgresPITR(ctx, profile, op.ID, op.Plan.SHA256, plan, execute, authorize)
		if err == nil {
			if report.ObjectivesMet {
				return "restored", dispatched, &report, nil
			}
			return recoveryObjectivesMissed, dispatched, &report, nil
		}
		if dispatched {
			return "", true, nil, operationError("pitr_restore", err)
		}
		failures = errors.Join(failures, err)
	}
	return "", false, nil, operationError("pitr_precondition", errors.Join(ErrConflict, failures))
}
