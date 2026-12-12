package localruntime

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"with-cloud-manager/app/delivery"
)

const chRestoreKind = "site-clickhouse-restore"
const chRestoreNotDispatched = "clickhouse_restore_not_dispatched"

func PlanClickHouseRestore(ctx context.Context, profile string) (OperationPlan, error) {
	plan, err := delivery.PrepareClickHouseRestore(ctx, profile)
	if err != nil {
		return OperationPlan{}, err
	}
	raw, err := json.Marshal(plan)
	if err != nil {
		return OperationPlan{}, err
	}
	return OperationPlan{Kind: chRestoreKind, Target: plan.Name, Resource: plan.Destination, Action: "restore",
		Manifest: string(raw), SHA256: digest(raw), ArtifactSHA256: plan.ManifestSHA256}, nil
}

func (p OperationPlan) chRestorePlan() (delivery.ClickHouseRestoreApproval, bool) {
	var plan delivery.ClickHouseRestoreApproval
	if len(p.Manifest) > 3200 || json.Unmarshal([]byte(p.Manifest), &plan) != nil || !plan.Valid() ||
		p.Target != plan.Name || p.Resource != plan.Destination || p.ArtifactSHA256 != plan.ManifestSHA256 {
		return plan, false
	}
	raw, err := json.Marshal(plan)
	return plan, err == nil && string(raw) == p.Manifest && digest(raw) == p.SHA256
}

func (op Operation) checkClickHouseRestoreEvidence(receipt OperationReceipt, now time.Time) (*delivery.ClickHouseRestoreEvidence, bool) {
	if op.Plan.Kind != chRestoreKind || op.WriteAuthorizedAt == nil || receipt.ClickHouseRestore == nil {
		return nil, false
	}
	plan, valid := op.Plan.chRestorePlan()
	report := *receipt.ClickHouseRestore
	report.ReadBackAt = report.ReadBackAt.UTC()
	expected, ok := plan.Evidence(op.ID, op.Plan.SHA256, report.ReadBackAt)
	const skew = 30 * time.Second
	if !valid || !ok || expected != report || report.ObjectivesMet != (receipt.State == "restored") ||
		report.ReadBackAt.Before(op.WriteAuthorizedAt.Add(-skew)) || report.ReadBackAt.After(now.Add(skew)) {
		return nil, false
	}
	return &report, true
}

func clickHouseRestoreOperation(ctx context.Context, cfg collectorConfig, op Operation, execute bool, authorize operationGate) (string, bool, *delivery.ClickHouseRestoreEvidence, error) {
	plan, valid := op.Plan.chRestorePlan()
	if !valid {
		return "", false, nil, errObservation
	}
	if !execute && op.WriteAuthorizedAt == nil {
		return chRestoreNotDispatched, false, nil, nil
	}
	var failures error
	for _, profile := range cfg.ClickHouseRestores {
		report, dispatched, err := delivery.ExecuteClickHouseRestore(ctx, profile, op.ID, op.Plan.SHA256, plan, execute, authorize)
		if err == nil {
			if report.ObjectivesMet {
				return "restored", dispatched, &report, failures
			}
			return recoveryObjectivesMissed, dispatched, &report, failures
		}
		if errors.Is(err, delivery.ErrClickHouseRestoreProfileMismatch) {
			continue
		}
		failures = errors.Join(failures, err)
		if dispatched {
			return "", true, nil, failures
		}
	}
	if failures == nil {
		failures = delivery.ErrClickHouseRestoreProfileMismatch
	}
	return "", false, nil, failures
}

func clickHouseRestoreFailurePhases(err error) string {
	var phases []string
	stack := []error{err}
	for len(stack) > 0 {
		current := stack[0]
		stack = stack[1:]
		if joined, ok := current.(interface{ Unwrap() []error }); ok {
			stack = append(stack, joined.Unwrap()...)
			continue
		}
		name := "preflight"
		var failure *delivery.ClickHouseRestoreFailure
		if errors.As(current, &failure) {
			name = failure.Phase
		}
		if !slices.Contains(phases, name) {
			phases = append(phases, name)
		}
	}
	slices.Sort(phases)
	return strings.Join(phases, ",")
}
