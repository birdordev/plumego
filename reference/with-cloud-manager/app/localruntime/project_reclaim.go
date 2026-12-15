package localruntime

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"with-cloud-manager/app/delivery"
)

func (cfg collectorConfig) projectRetention() time.Duration {
	return time.Duration(cfg.ProjectRetentionSeconds) * time.Second
}

func prepareProjectReclaim(ctx context.Context, cfg collectorConfig, profile string, target projectReleaseTarget) (*OperationPlan, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if profile == "" || !target.valid() || target.Action != delivery.ProjectReclaim || time.Now().Before(target.Reclaim.ProtectUntil) {
		return nil, ErrConflict
	}
	actual, policy, err := delivery.DescribeProjectReclaim(ctx, profile, cfg.projectRetention())
	if err != nil || target.ProjectReleaseDescriptor != actual || policy != target.Reclaim {
		return nil, errors.Join(ErrConflict, err)
	}
	return projectReclaimPlan(target)
}

func projectReclaimPlan(target projectReleaseTarget) (*OperationPlan, error) {
	intent := delivery.ProjectReclaimIntent(target.ProjectReleaseDescriptor, target.Reclaim)
	raw, err := json.Marshal(projectReleaseManifest{Target: target, IntentSHA: intent.SHA256, PreviousState: "retired"})
	if err != nil {
		return nil, err
	}
	plan := projectReleasePlan(intent)
	plan.Manifest = string(raw)
	plan.SHA256 = plan.projectReleaseFingerprint()
	if !plan.valid() {
		return nil, ErrConflict
	}
	return &plan, nil
}

func projectReclaimOperation(ctx context.Context, cfg collectorConfig, op Operation, execute bool, gate operationGate) (string, bool, error) {
	manifest, valid := op.Plan.projectReleaseManifest()
	if !valid || cfg.ProjectRegistry == "" {
		return "", false, operationError("plan", ErrInvalid)
	}
	if execute && (!cfg.ProjectReleaseConsole || cfg.ProjectRetentionSeconds == 0 || gate == nil) {
		return "", false, operationError("authorization", ErrConflict)
	}
	if !execute && op.WriteAuthorizedAt == nil {
		return "", false, nil
	}
	return delivery.ExecuteProjectReclaim(ctx, cfg.ProjectRegistry, op.ID, manifest.Target.ProjectReleaseDescriptor,
		manifest.Target.Reclaim, manifest.IntentSHA, cfg.projectRetention(), execute, gate)
}
