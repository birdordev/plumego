package localruntime

import (
	"context"
	"database/sql"
	"errors"

	"with-cloud-manager/app/delivery"
	"with-cloud-manager/internal/identity"
)

const SiteRecoveryPreflightMigration = "0460_local_site_recovery_preflights"
const siteRecoverySegment = "site-recovery"
const maxSiteRecoveryProfiles = 8

type siteRecoveryTargets map[string]delivery.SiteRecoveryDrillTarget
type siteRecoveryPreflightInput certificatePreflightInput

func siteRecoveryPreflights() connectorPreflights[siteRecoveryTargets, siteRecoveryPreflightInput] {
	return connectorPreflights[siteRecoveryTargets, siteRecoveryPreflightInput]{
		table: "cmp_local_site_recovery_preflights", catalog: "site_recovery_targets", events: "local_site_recovery_preflight_", renewable: true,
	}
}

func (targets siteRecoveryTargets) empty() bool { return len(targets) == 0 }

func (targets siteRecoveryTargets) valid() bool {
	if targets == nil || len(targets) > maxSiteRecoveryProfiles {
		return false
	}
	for key, target := range targets {
		if !target.Valid() || key != target.ConsoleKey() {
			return false
		}
	}
	return true
}

func (i siteRecoveryPreflightInput) preflightID() string { return i.ID }
func (i siteRecoveryPreflightInput) valid() bool         { return certificatePreflightInput(i).valid() }

func (i siteRecoveryPreflightInput) matches(targets siteRecoveryTargets) bool {
	return targets[i.Profile].Generation == i.Generation
}

func (i siteRecoveryPreflightInput) matchesPlan(plan OperationPlan) bool {
	target, bound := plan.siteRecoveryCatalogTarget()
	return bound && plan.valid() && i.Profile == target.ConsoleKey() && i.Generation == target.Generation
}

func (i siteRecoveryPreflightInput) matchesCatalogPlan(targets siteRecoveryTargets, plan OperationPlan) bool {
	target, bound := plan.siteRecoveryCatalogTarget()
	return bound && i.matchesPlan(plan) && targets[i.Profile] == target
}

func (p OperationPlan) siteRecoveryCatalogTarget() (delivery.SiteRecoveryDrillTarget, bool) {
	if p.Kind != SiteRecoveryDrillKind {
		return delivery.SiteRecoveryDrillTarget{}, false
	}
	summary, valid := p.recoveryDrillSummary()
	plan := delivery.SiteRecoveryDrillPlan{RestoreIntent: delivery.RestoreIntent{Name: p.Target, Version: p.Version}, Summary: summary}
	return plan.ConsoleTarget(), valid && summary.CatalogGeneration != ""
}

func checkSiteRecoveryCatalog(ctx context.Context, tx *sql.Tx, scope identity.Scope, connector string, target delivery.SiteRecoveryDrillTarget) error {
	targets, err := siteRecoveryPreflights().readCatalog(ctx, tx, scope, connector)
	if err != nil {
		return err
	}
	if targets[target.ConsoleKey()] != target {
		return ErrConflict
	}
	return nil
}

func PruneSiteRecoveryPreflights(ctx context.Context, tx *sql.Tx, tenant, project string) error {
	return siteRecoveryPreflights().prune(ctx, tx, tenant, project)
}

func describeSiteRecoveryProfiles(ctx context.Context, cfg collectorConfig) (siteRecoveryTargets, map[string]string, error) {
	targets, paths := make(siteRecoveryTargets), make(map[string]string)
	var catalogErr error
	for _, file := range cfg.SiteRecoveryDrills {
		if err := ctx.Err(); err != nil {
			return siteRecoveryTargets{}, nil, errors.Join(catalogErr, err)
		}
		target, err := delivery.DescribeSiteRecoveryDrill(file)
		if err != nil {
			catalogErr = errors.Join(catalogErr, err)
			continue
		}
		if target == nil {
			continue
		}
		key := target.ConsoleKey()
		if _, exists := targets[key]; exists {
			return siteRecoveryTargets{}, nil, errors.Join(catalogErr, ErrConflict)
		}
		targets[key], paths[key] = *target, file
	}
	if !targets.valid() {
		return siteRecoveryTargets{}, nil, errors.Join(catalogErr, ErrInvalid)
	}
	return targets, paths, catalogErr
}

func prepareSiteRecoveryPreflight(ctx context.Context, work siteRecoveryPreflightInput, file string) (*OperationPlan, error) {
	if file == "" {
		return nil, ErrMissing
	}
	drill, err := delivery.PlanSiteRecoveryDrill(ctx, file)
	if err != nil {
		return nil, err
	}
	plan, err := SiteRecoveryDrillOperationPlan(drill)
	if err != nil {
		return nil, err
	}
	if !work.matchesPlan(plan) {
		return nil, ErrConflict
	}
	return &plan, nil
}
