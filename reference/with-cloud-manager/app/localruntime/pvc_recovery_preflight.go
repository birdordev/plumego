package localruntime

import (
	"context"
	"database/sql"
	"errors"

	"with-cloud-manager/app/delivery"
	"with-cloud-manager/internal/identity"
)

const PVCRecoveryPreflightMigration = "0412_local_pvc_recovery_preflights"
const pvcRecoverySegment = "pvc-recovery"
const maxPVCRecoveryProfiles = 8

type pvcRecoveryTargets map[string]delivery.PVCRecoveryTarget
type pvcRecoveryPreflightInput certificatePreflightInput

func pvcRecoveryPreflights() connectorPreflights[pvcRecoveryTargets, pvcRecoveryPreflightInput] {
	return connectorPreflights[pvcRecoveryTargets, pvcRecoveryPreflightInput]{
		table: "cmp_local_pvc_recovery_preflights", catalog: "pvc_recovery_targets", events: "local_pvc_recovery_preflight_", renewable: true,
	}
}

func (targets pvcRecoveryTargets) empty() bool { return len(targets) == 0 }

func (targets pvcRecoveryTargets) valid() bool {
	if targets == nil || len(targets) > maxPVCRecoveryProfiles {
		return false
	}
	for key, target := range targets {
		if !target.Valid() || key != target.ConsoleKey() {
			return false
		}
	}
	return true
}

func (i pvcRecoveryPreflightInput) preflightID() string { return i.ID }
func (i pvcRecoveryPreflightInput) valid() bool         { return certificatePreflightInput(i).valid() }

func (i pvcRecoveryPreflightInput) matches(targets pvcRecoveryTargets) bool {
	return targets[i.Profile].Generation == i.Generation
}

func (i pvcRecoveryPreflightInput) matchesPlan(p OperationPlan) bool {
	target, ok := p.pvcRecoveryCatalogTarget()
	return ok && p.valid() && i.Profile == target.ConsoleKey() && i.Generation == target.Generation
}

func (i pvcRecoveryPreflightInput) matchesCatalogPlan(targets pvcRecoveryTargets, p OperationPlan) bool {
	summary, ok := p.pvcRecoveryPlan()
	target := summary.ConsoleTarget()
	return p.Kind == pvcRecoveryKind && ok && summary.ArchiveVerified && i.Generation == target.Generation && targets[i.Profile] == target
}

func (p OperationPlan) pvcRecoveryCatalogTarget() (delivery.PVCRecoveryTarget, bool) {
	if p.Kind != pvcRecoveryKind {
		return delivery.PVCRecoveryTarget{}, false
	}
	plan, ok := p.pvcRecoveryPlan()
	return plan.ConsoleTarget(), ok && plan.CatalogGeneration != ""
}

func checkPVCRecoveryCatalog(ctx context.Context, tx *sql.Tx, scope identity.Scope, connector string, target delivery.PVCRecoveryTarget) error {
	targets, err := pvcRecoveryPreflights().readCatalog(ctx, tx, scope, connector)
	if err != nil {
		return err
	}
	if targets[target.ConsoleKey()] != target {
		return ErrConflict
	}
	return nil
}

func PrunePVCRecoveryPreflights(ctx context.Context, tx *sql.Tx, tenant, project string) error {
	return pvcRecoveryPreflights().prune(ctx, tx, tenant, project)
}

func (a agent) pollPVCRecoveryPreflight(ctx context.Context) error {
	token, err := a.token()
	if err != nil {
		return err
	}
	targets, paths, catalogErr := describePVCRecoveryProfiles(ctx, a.config)
	var refreshErr error
	err = pollLeasedConnectorPreflight(a, ctx, token, pvcRecoverySegment, targets, catalogErr,
		func(ctx context.Context, work pvcRecoveryPreflightInput, lease string) (*OperationPlan, error) {
			plan, catalogErr, err := runPreflightWithHeartbeat(ctx,
				func(ctx context.Context) (*OperationPlan, error) {
					return preparePVCRecoveryPreflight(ctx, work, paths[work.Profile])
				},
				func(ctx context.Context) (error, error) {
					return refreshConnectorPreflight(a, ctx, pvcRecoverySegment, work, lease, describePVCRecoveryProfiles)
				},
			)
			refreshErr = catalogErr
			return plan, err
		})
	return errors.Join(err, refreshErr)
}

func describePVCRecoveryProfiles(ctx context.Context, cfg collectorConfig) (pvcRecoveryTargets, map[string]string, error) {
	targets, paths := make(pvcRecoveryTargets), make(map[string]string)
	var catalogErr error
	for _, path := range cfg.PVCRecoveries {
		if err := ctx.Err(); err != nil {
			return pvcRecoveryTargets{}, nil, errors.Join(catalogErr, err)
		}
		target, err := delivery.DescribePVCRecoveryTarget(path)
		if err != nil {
			catalogErr = errors.Join(catalogErr, err)
			continue
		}
		if target == nil {
			continue
		}
		key := target.ConsoleKey()
		if _, duplicate := paths[key]; duplicate {
			return pvcRecoveryTargets{}, nil, errors.Join(catalogErr, ErrConflict)
		}
		targets[key], paths[key] = *target, path
	}
	if !targets.valid() {
		return pvcRecoveryTargets{}, nil, errors.Join(catalogErr, ErrInvalid)
	}
	return targets, paths, catalogErr
}

func preparePVCRecoveryPreflight(ctx context.Context, work pvcRecoveryPreflightInput, path string) (*OperationPlan, error) {
	if path == "" {
		return nil, ErrMissing
	}
	summary, err := delivery.PlanConsolePVCRecovery(ctx, path)
	if err != nil {
		return nil, err
	}
	plan, err := pvcRecoveryOperationPlan(summary)
	if err != nil {
		return nil, err
	}
	if !work.matchesPlan(plan) {
		return nil, ErrConflict
	}
	return &plan, nil
}
