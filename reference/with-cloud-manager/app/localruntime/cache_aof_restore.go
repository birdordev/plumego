package localruntime

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"with-cloud-manager/app/delivery"
)

const cacheAOFRestoreKind = "site-cache-aof-restore"
const cacheAOFNotDispatched = "cache_aof_not_dispatched"

func PlanCacheAOFRestore(ctx context.Context, profile string) (OperationPlan, error) {
	plan, err := delivery.PrepareCacheAOFRestore(ctx, profile)
	if err != nil {
		return OperationPlan{}, err
	}
	return cacheAOFOperationPlan(plan)
}

func cacheAOFOperationPlan(plan delivery.CacheAOFApproval) (OperationPlan, error) {
	raw, err := json.Marshal(plan)
	if err != nil {
		return OperationPlan{}, err
	}
	op := OperationPlan{Kind: cacheAOFRestoreKind, Target: plan.Name, Resource: plan.Network, Action: "restore",
		Manifest: string(raw), SHA256: digest(raw), ArtifactSHA256: plan.ManifestSHA256}
	if !op.valid() {
		return OperationPlan{}, errors.New("cache AOF approval exceeds the operation plan limits")
	}
	return op, nil
}

func (p OperationPlan) cacheAOFPlan() (delivery.CacheAOFApproval, bool) {
	var plan delivery.CacheAOFApproval
	if len(p.Manifest) > 3200 || json.Unmarshal([]byte(p.Manifest), &plan) != nil || !plan.Valid() ||
		p.Target != plan.Name || p.Resource != plan.Network || p.ArtifactSHA256 != plan.ManifestSHA256 {
		return plan, false
	}
	raw, err := json.Marshal(plan)
	return plan, err == nil && string(raw) == p.Manifest && digest(raw) == p.SHA256
}

func (op Operation) checkCacheAOFEvidence(receipt OperationReceipt, now time.Time) (*delivery.CacheAOFRestoreEvidence, bool) {
	if op.Plan.Kind != cacheAOFRestoreKind || op.WriteAuthorizedAt == nil || receipt.CacheAOFRestore == nil {
		return nil, false
	}
	plan, valid := op.Plan.cacheAOFPlan()
	report := *receipt.CacheAOFRestore
	report.ReadBackAt = report.ReadBackAt.UTC()
	expected, ok := plan.Evidence(op.ID, op.Plan.SHA256, report.ObservationSHA256, report.ReadBackAt)
	const skew = 30 * time.Second
	if !valid || !ok || expected != report || report.ObjectivesMet != (receipt.State == "restored") ||
		report.ReadBackAt.Before(op.WriteAuthorizedAt.Add(-skew)) || report.ReadBackAt.After(now.Add(skew)) {
		return nil, false
	}
	return &report, true
}

func cacheAOFOperation(ctx context.Context, cfg collectorConfig, op Operation, execute bool, authorize operationGate) (string, bool, *delivery.CacheAOFRestoreEvidence, error) {
	plan, valid := op.Plan.cacheAOFPlan()
	if !valid {
		return "", false, nil, errObservation
	}
	if !execute && op.WriteAuthorizedAt == nil {
		return cacheAOFNotDispatched, false, nil, nil
	}
	var failures error
	for _, profile := range cfg.CacheAOFRestores {
		report, dispatched, err := delivery.ExecuteCacheAOFRestore(ctx, profile, op.ID, op.Plan.SHA256, plan, execute, authorize)
		if err == nil {
			if report.ObjectivesMet {
				return "restored", dispatched, &report, failures
			}
			return recoveryObjectivesMissed, dispatched, &report, failures
		}
		if errors.Is(err, delivery.ErrCacheAOFProfileMismatch) {
			continue
		}
		failures = errors.Join(failures, err)
		if dispatched {
			return "", true, nil, failures
		}
	}
	if failures == nil {
		failures = delivery.ErrCacheAOFProfileMismatch
	}
	return "", false, nil, failures
}
