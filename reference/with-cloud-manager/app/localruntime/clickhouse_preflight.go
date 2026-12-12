package localruntime

import (
	"context"
	"database/sql"
	"errors"

	"with-cloud-manager/app/delivery"
	"with-cloud-manager/internal/identity"
)

const ClickHousePreflightMigration = "0414_local_clickhouse_preflights"
const clickHouseSegment = "clickhouse"
const maxClickHouseRecoveryProfiles = 8

type clickHouseTargets map[string]delivery.ClickHouseRecoveryTarget
type clickHousePreflightInput certificatePreflightInput

func clickHousePreflights() connectorPreflights[clickHouseTargets, clickHousePreflightInput] {
	return connectorPreflights[clickHouseTargets, clickHousePreflightInput]{
		table: "cmp_local_clickhouse_preflights", catalog: "clickhouse_targets", events: "local_clickhouse_preflight_", renewable: true,
	}
}

func (targets clickHouseTargets) empty() bool { return len(targets) == 0 }

func (targets clickHouseTargets) valid() bool {
	if targets == nil || len(targets) > 2*maxClickHouseRecoveryProfiles {
		return false
	}
	for key, target := range targets {
		if !target.Valid() || key != target.ConsoleKey() {
			return false
		}
	}
	return true
}

func (i clickHousePreflightInput) preflightID() string { return i.ID }
func (i clickHousePreflightInput) valid() bool         { return certificatePreflightInput(i).valid() }

func (i clickHousePreflightInput) matches(targets clickHouseTargets) bool {
	return targets[i.Profile].Generation == i.Generation
}

func (i clickHousePreflightInput) matchesPlan(plan OperationPlan) bool {
	target, bound := plan.clickHouseCatalogTarget()
	return bound && plan.valid() && i.Profile == target.ConsoleKey() && i.Generation == target.Generation
}

func (i clickHousePreflightInput) matchesCatalogPlan(targets clickHouseTargets, plan OperationPlan) bool {
	target, bound := plan.clickHouseCatalogTarget()
	return bound && i.Generation == target.Generation && targets[i.Profile] == target
}

func (p OperationPlan) clickHouseCatalogTarget() (delivery.ClickHouseRecoveryTarget, bool) {
	switch p.Kind {
	case chRestoreKind:
		plan, valid := p.chRestorePlan()
		return plan.ConsoleTarget(), valid && plan.CatalogGeneration != ""
	case keeperApprovalKind:
		plan, valid := p.keeperPlan()
		return plan.ConsoleTarget(), valid && plan.CatalogGeneration != ""
	default:
		return delivery.ClickHouseRecoveryTarget{}, false
	}
}

func checkClickHouseCatalog(ctx context.Context, tx *sql.Tx, scope identity.Scope, connector string, target delivery.ClickHouseRecoveryTarget) error {
	targets, err := clickHousePreflights().readCatalog(ctx, tx, scope, connector)
	if err != nil {
		return err
	}
	if targets[target.ConsoleKey()] != target {
		return ErrConflict
	}
	return nil
}

func PruneClickHousePreflights(ctx context.Context, tx *sql.Tx, tenant, project string) error {
	return clickHousePreflights().prune(ctx, tx, tenant, project)
}

func describeClickHouseProfiles(ctx context.Context, cfg collectorConfig) (clickHouseTargets, map[string]string, error) {
	targets, paths := make(clickHouseTargets), make(map[string]string)
	var catalogErr error
	for _, group := range []struct {
		paths    []string
		describe func(string) (*delivery.ClickHouseRecoveryTarget, error)
	}{{cfg.ClickHouseRestores, delivery.DescribeClickHouseRestore}, {cfg.KeeperApprovals, delivery.DescribeClickHouseKeeper}} {
		for _, file := range group.paths {
			if err := ctx.Err(); err != nil {
				return clickHouseTargets{}, nil, errors.Join(catalogErr, err)
			}
			target, err := group.describe(file)
			if err != nil {
				catalogErr = errors.Join(catalogErr, err)
				continue
			}
			if target == nil {
				continue
			}
			key := target.ConsoleKey()
			if _, exists := targets[key]; exists {
				return clickHouseTargets{}, nil, errors.Join(catalogErr, ErrConflict)
			}
			targets[key], paths[key] = *target, file
		}
	}
	if !targets.valid() {
		return clickHouseTargets{}, nil, errors.Join(catalogErr, ErrInvalid)
	}
	return targets, paths, catalogErr
}

func prepareClickHousePreflight(ctx context.Context, work clickHousePreflightInput, mode, file string) (*OperationPlan, error) {
	if file == "" {
		return nil, ErrMissing
	}
	var plan OperationPlan
	var err error
	switch mode {
	case delivery.ClickHouseArchiveRecovery:
		summary, prepareErr := delivery.PrepareConsoleClickHouseRestore(ctx, file)
		if prepareErr != nil {
			return nil, prepareErr
		}
		plan, err = clickHouseRestoreOperationPlan(summary)
	case delivery.ClickHouseKeeperRecovery:
		summary, prepareErr := delivery.PrepareConsoleClickHouseKeeper(ctx, file)
		if prepareErr != nil {
			return nil, prepareErr
		}
		plan, err = keeperOperationPlan(summary)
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
