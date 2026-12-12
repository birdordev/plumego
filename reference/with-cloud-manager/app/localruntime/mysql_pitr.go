package localruntime

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"with-cloud-manager/app/delivery"
)

const mysqlPITRKind = "site-mysql-pitr"
const mysqlPITRNotDispatched = "mysql_pitr_not_dispatched"

func PlanMySQLPITR(ctx context.Context, profile string) (OperationPlan, error) {
	plan, err := delivery.PlanMySQLPITR(ctx, profile)
	if err != nil {
		return OperationPlan{}, err
	}
	return mysqlPITROperationPlan(plan)
}

func mysqlPITROperationPlan(plan delivery.MySQLPITRApproval) (OperationPlan, error) {
	raw, err := json.Marshal(plan)
	if err != nil {
		return OperationPlan{}, err
	}
	return OperationPlan{Kind: mysqlPITRKind, Target: plan.Name, Action: "restore", Resource: plan.Target,
		ArtifactSHA256: plan.DumpSHA256, Manifest: string(raw), SHA256: digest(raw)}, nil
}

func (p OperationPlan) mysqlPITRPlan() (delivery.MySQLPITRApproval, bool) {
	var plan delivery.MySQLPITRApproval
	if len(p.Manifest) > 2048 || json.Unmarshal([]byte(p.Manifest), &plan) != nil || !plan.Valid() ||
		p.Target != plan.Name || p.Resource != plan.Target || p.ArtifactSHA256 != plan.DumpSHA256 {
		return plan, false
	}
	raw, err := json.Marshal(plan)
	return plan, err == nil && string(raw) == p.Manifest && digest(raw) == p.SHA256
}

func (op Operation) checkMySQLPITREvidence(receipt OperationReceipt, now time.Time) (*delivery.PITREvidence, bool) {
	if op.Plan.Kind != mysqlPITRKind || op.WriteAuthorizedAt == nil || receipt.MySQLPITR == nil {
		return nil, false
	}
	plan, valid := op.Plan.mysqlPITRPlan()
	report := *receipt.MySQLPITR
	report.ReadBackAt, report.LastCommitAt = report.ReadBackAt.UTC(), report.LastCommitAt.UTC()
	expected, ok := plan.Evidence(op.ID, op.Plan.SHA256, report.SealSHA256, report.ReadBackAt)
	const skew = 30 * time.Second
	if !valid || !ok || expected != report || report.ObjectivesMet != (receipt.State == "restored") ||
		report.ReadBackAt.Before(op.WriteAuthorizedAt.Add(-skew)) || report.ReadBackAt.After(now.Add(skew)) {
		return nil, false
	}
	return &report, true
}

func mysqlPITROperation(ctx context.Context, cfg collectorConfig, op Operation, execute bool, authorize operationGate) (string, bool, *delivery.PITREvidence, error) {
	plan, valid := op.Plan.mysqlPITRPlan()
	if !valid {
		return "", false, nil, operationError("plan", ErrInvalid)
	}
	if !execute && op.WriteAuthorizedAt == nil {
		return mysqlPITRNotDispatched, false, nil, nil
	}
	var failures error
	for _, profile := range cfg.MySQLPITR {
		report, dispatched, err := delivery.ExecuteMySQLPITR(ctx, profile, op.ID, op.Plan.SHA256, plan, execute, authorize)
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
