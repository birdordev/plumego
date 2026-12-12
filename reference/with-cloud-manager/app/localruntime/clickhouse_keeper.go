package localruntime

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"with-cloud-manager/app/delivery"
)

const keeperApprovalKind = "site-clickhouse-keeper"
const keeperNotDispatched = "clickhouse_keeper_not_dispatched"

func PlanClickHouseKeeper(ctx context.Context, profile string) (OperationPlan, error) {
	plan, err := delivery.PrepareKeeperApproval(ctx, profile)
	if err != nil {
		return OperationPlan{}, err
	}
	return keeperOperationPlan(plan)
}

func keeperOperationPlan(plan delivery.KeeperApproval) (OperationPlan, error) {
	raw, err := json.Marshal(plan)
	if err != nil {
		return OperationPlan{}, err
	}
	return OperationPlan{Kind: keeperApprovalKind, Target: plan.Name, Resource: plan.Table, Action: "restore",
		Manifest: string(raw), SHA256: digest(raw), ArtifactSHA256: plan.TopologySHA256}, nil
}

func (p OperationPlan) keeperPlan() (delivery.KeeperApproval, bool) {
	var plan delivery.KeeperApproval
	if len(p.Manifest) > 3200 || json.Unmarshal([]byte(p.Manifest), &plan) != nil || !plan.Valid() ||
		p.Target != plan.Name || p.Resource != plan.Table || p.ArtifactSHA256 != plan.TopologySHA256 {
		return plan, false
	}
	raw, err := json.Marshal(plan)
	return plan, err == nil && string(raw) == p.Manifest && digest(raw) == p.SHA256
}

func (op Operation) checkKeeperEvidence(receipt OperationReceipt, now time.Time) (*delivery.KeeperEvidence, bool) {
	if op.Plan.Kind != keeperApprovalKind || op.WriteAuthorizedAt == nil || receipt.Keeper == nil {
		return nil, false
	}
	plan, valid := op.Plan.keeperPlan()
	report := *receipt.Keeper
	report.ReadBackAt = report.ReadBackAt.UTC()
	expected, ok := plan.Evidence(op.ID, op.Plan.SHA256, report.ReadBackAt)
	const skew = 30 * time.Second
	if !valid || !ok || expected != report || report.ObjectivesMet != (receipt.State == "restored") ||
		report.ReadBackAt.Before(op.WriteAuthorizedAt.Add(-skew)) || report.ReadBackAt.After(now.Add(skew)) {
		return nil, false
	}
	return &report, true
}

func keeperApprovalOperation(ctx context.Context, cfg collectorConfig, op Operation, execute bool, authorize operationGate) (string, bool, *delivery.KeeperEvidence, error) {
	plan, valid := op.Plan.keeperPlan()
	if !valid {
		return "", false, nil, errObservation
	}
	if !execute && op.WriteAuthorizedAt == nil {
		return keeperNotDispatched, false, nil, nil
	}
	var failures error
	for _, profile := range cfg.KeeperApprovals {
		report, dispatched, err := delivery.ExecuteKeeperApproval(ctx, profile, op.ID, op.Plan.SHA256, plan, execute, authorize)
		if report.Format != 0 {
			failures = errors.Join(failures, err)
			if report.ObjectivesMet {
				return "restored", dispatched, &report, failures
			}
			return recoveryObjectivesMissed, dispatched, &report, failures
		}
		if !errors.Is(err, delivery.ErrKeeperApprovalProfileMismatch) {
			failures = errors.Join(failures, err)
		}
		if dispatched {
			return "", true, nil, failures
		}
	}
	if failures == nil {
		failures = delivery.ErrKeeperApprovalProfileMismatch
	}
	return "", false, nil, failures
}
