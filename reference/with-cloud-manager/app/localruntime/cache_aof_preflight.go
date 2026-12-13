package localruntime

import (
	"context"
	"database/sql"
	"errors"

	"with-cloud-manager/app/delivery"
	"with-cloud-manager/internal/identity"
)

const CacheAOFPreflightMigration = "0415_local_cache_aof_preflights"
const cacheAOFSegment = "cache-aof"
const maxCacheAOFRecoveryProfiles = 8

type cacheAOFTargets map[string]delivery.CacheAOFRecoveryTarget
type cacheAOFPreflightInput certificatePreflightInput

func cacheAOFPreflights() connectorPreflights[cacheAOFTargets, cacheAOFPreflightInput] {
	return connectorPreflights[cacheAOFTargets, cacheAOFPreflightInput]{
		table: "cmp_local_cache_aof_preflights", catalog: "cache_aof_targets", events: "local_cache_aof_preflight_", renewable: true,
	}
}

func (targets cacheAOFTargets) empty() bool { return len(targets) == 0 }

func (targets cacheAOFTargets) valid() bool {
	if targets == nil || len(targets) > maxCacheAOFRecoveryProfiles {
		return false
	}
	for key, target := range targets {
		if !target.Valid() || key != target.ConsoleKey() {
			return false
		}
	}
	return true
}

func (i cacheAOFPreflightInput) preflightID() string { return i.ID }
func (i cacheAOFPreflightInput) valid() bool         { return certificatePreflightInput(i).valid() }

func (i cacheAOFPreflightInput) matches(targets cacheAOFTargets) bool {
	return targets[i.Profile].Generation == i.Generation
}

func (i cacheAOFPreflightInput) matchesPlan(plan OperationPlan) bool {
	target, bound := plan.cacheAOFCatalogTarget()
	return bound && plan.valid() && i.Profile == target.ConsoleKey() && i.Generation == target.Generation
}

func (i cacheAOFPreflightInput) matchesCatalogPlan(targets cacheAOFTargets, plan OperationPlan) bool {
	target, bound := plan.cacheAOFCatalogTarget()
	return bound && i.Generation == target.Generation && targets[i.Profile] == target
}

func (p OperationPlan) cacheAOFCatalogTarget() (delivery.CacheAOFRecoveryTarget, bool) {
	if p.Kind != cacheAOFRestoreKind {
		return delivery.CacheAOFRecoveryTarget{}, false
	}
	plan, valid := p.cacheAOFPlan()
	return plan.ConsoleTarget(), valid && plan.CatalogGeneration != ""
}

func checkCacheAOFCatalog(ctx context.Context, tx *sql.Tx, scope identity.Scope, connector string, target delivery.CacheAOFRecoveryTarget) error {
	targets, err := cacheAOFPreflights().readCatalog(ctx, tx, scope, connector)
	if err != nil {
		return err
	}
	if targets[target.ConsoleKey()] != target {
		return ErrConflict
	}
	return nil
}

func PruneCacheAOFPreflights(ctx context.Context, tx *sql.Tx, tenant, project string) error {
	return cacheAOFPreflights().prune(ctx, tx, tenant, project)
}

func describeCacheAOFProfiles(ctx context.Context, cfg collectorConfig) (cacheAOFTargets, map[string]string, error) {
	targets, paths := make(cacheAOFTargets), make(map[string]string)
	var catalogErr error
	for _, file := range cfg.CacheAOFRestores {
		if err := ctx.Err(); err != nil {
			return cacheAOFTargets{}, nil, errors.Join(catalogErr, err)
		}
		target, err := delivery.DescribeCacheAOFRecovery(file)
		if err != nil {
			catalogErr = errors.Join(catalogErr, err)
			continue
		}
		if target == nil {
			continue
		}
		key := target.ConsoleKey()
		if _, exists := targets[key]; exists {
			return cacheAOFTargets{}, nil, errors.Join(catalogErr, ErrConflict)
		}
		targets[key], paths[key] = *target, file
	}
	if !targets.valid() {
		return cacheAOFTargets{}, nil, errors.Join(catalogErr, ErrInvalid)
	}
	return targets, paths, catalogErr
}

func prepareCacheAOFPreflight(ctx context.Context, work cacheAOFPreflightInput, file string) (*OperationPlan, error) {
	if file == "" {
		return nil, ErrMissing
	}
	summary, err := delivery.PrepareConsoleCacheAOFRestore(ctx, file)
	if err != nil {
		return nil, err
	}
	plan, err := cacheAOFOperationPlan(summary)
	if err != nil {
		return nil, err
	}
	if !work.matchesPlan(plan) {
		return nil, ErrConflict
	}
	return &plan, nil
}
