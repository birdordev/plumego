package localruntime

import (
	"context"
	"database/sql"
	"errors"

	"with-cloud-manager/app/delivery"
	"with-cloud-manager/internal/identity"
)

const PITRPreflightMigration = "0413_local_pitr_preflights"
const pitrSegment = "pitr"
const maxPITRProfilesPerEngine = 8

type pitrTargets map[string]delivery.PITRConsoleTarget
type pitrPreflightInput certificatePreflightInput

func pitrPreflights() connectorPreflights[pitrTargets, pitrPreflightInput] {
	return connectorPreflights[pitrTargets, pitrPreflightInput]{
		table: "cmp_local_pitr_preflights", catalog: "pitr_targets", events: "local_pitr_preflight_", renewable: true,
	}
}

func (targets pitrTargets) empty() bool { return len(targets) == 0 }

func (targets pitrTargets) valid() bool {
	if targets == nil || len(targets) > 2*maxPITRProfilesPerEngine {
		return false
	}
	for key, target := range targets {
		if !target.Valid() || key != target.ConsoleKey() {
			return false
		}
	}
	return true
}

func (i pitrPreflightInput) preflightID() string { return i.ID }
func (i pitrPreflightInput) valid() bool         { return certificatePreflightInput(i).valid() }

func (i pitrPreflightInput) matches(targets pitrTargets) bool {
	return targets[i.Profile].Generation == i.Generation
}

func (i pitrPreflightInput) matchesPlan(p OperationPlan) bool {
	target, ok := p.pitrCatalogTarget()
	return ok && p.valid() && i.Profile == target.ConsoleKey() && i.Generation == target.Generation
}

func (i pitrPreflightInput) matchesCatalogPlan(targets pitrTargets, p OperationPlan) bool {
	target, ok := p.pitrCatalogTarget()
	return ok && i.Generation == target.Generation && targets[i.Profile].Matches(target)
}

func (p OperationPlan) pitrCatalogTarget() (delivery.PITRConsoleTarget, bool) {
	switch p.Kind {
	case postgresPITRKind:
		plan, ok := p.postgresPITRPlan()
		return plan.ConsoleTarget(), ok && plan.CatalogGeneration != ""
	case mysqlPITRKind:
		plan, ok := p.mysqlPITRPlan()
		return plan.ConsoleTarget(), ok && plan.CatalogGeneration != ""
	default:
		return delivery.PITRConsoleTarget{}, false
	}
}

func checkPITRCatalog(ctx context.Context, tx *sql.Tx, scope identity.Scope, connector string, target delivery.PITRConsoleTarget) error {
	targets, err := pitrPreflights().readCatalog(ctx, tx, scope, connector)
	if err != nil {
		return err
	}
	if !targets[target.ConsoleKey()].Matches(target) {
		return ErrConflict
	}
	return nil
}

func PrunePITRPreflights(ctx context.Context, tx *sql.Tx, tenant, project string) error {
	return pitrPreflights().prune(ctx, tx, tenant, project)
}

func describePITRProfiles(ctx context.Context, cfg collectorConfig) (pitrTargets, map[string]string, error) {
	targets, paths := make(pitrTargets), make(map[string]string)
	var catalogErr error
	for _, source := range []struct {
		paths    []string
		describe func(string) (*delivery.PITRConsoleTarget, error)
	}{{cfg.PostgresPITR, delivery.DescribePostgresPITRTarget}, {cfg.MySQLPITR, delivery.DescribeMySQLPITRTarget}} {
		for _, path := range source.paths {
			if err := ctx.Err(); err != nil {
				return pitrTargets{}, nil, errors.Join(catalogErr, err)
			}
			target, err := source.describe(path)
			if err != nil {
				catalogErr = errors.Join(catalogErr, err)
				continue
			}
			if target == nil {
				continue
			}
			key := target.ConsoleKey()
			if _, exists := targets[key]; exists {
				return pitrTargets{}, nil, errors.Join(catalogErr, ErrConflict)
			}
			targets[key], paths[key] = *target, path
		}
	}
	if !targets.valid() {
		return pitrTargets{}, nil, errors.Join(catalogErr, ErrInvalid)
	}
	return targets, paths, catalogErr
}

func preparePITRPreflight(ctx context.Context, work pitrPreflightInput, engine, path string) (*OperationPlan, error) {
	if path == "" {
		return nil, ErrMissing
	}
	var plan OperationPlan
	var err error
	switch engine {
	case delivery.PostgresPITREngine:
		summary, planErr := delivery.PlanConsolePostgresPITR(ctx, path)
		if planErr != nil {
			return nil, planErr
		}
		plan, err = postgresPITROperationPlan(summary)
	case delivery.MySQLPITREngine:
		summary, planErr := delivery.PlanConsoleMySQLPITR(ctx, path)
		if planErr != nil {
			return nil, planErr
		}
		plan, err = mysqlPITROperationPlan(summary)
	default:
		return nil, ErrInvalid
	}
	if err != nil {
		return nil, err
	}
	if !work.matchesPlan(plan) {
		return nil, ErrConflict
	}
	return &plan, nil
}
