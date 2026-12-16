package localruntime

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"

	"with-cloud-manager/app/delivery"
	"with-cloud-manager/internal/identity"
)

const NativeLNMPDatabasePreflightMigration = "0474_local_native_lnmp_database_preflights"
const nativeLNMPDatabaseSegment = "lnmp-database"
const maxNativeLNMPDatabases = 16

type NativeLNMPDatabaseTarget struct {
	delivery.NativeLNMPDatabasePlan
	Generation string `json:"generation"`
}

type nativeLNMPDatabaseTargets map[string]NativeLNMPDatabaseTarget
type nativeLNMPDatabasePreflightInput certificatePreflightInput

func nativeLNMPDatabasePreflights() connectorPreflights[nativeLNMPDatabaseTargets, nativeLNMPDatabasePreflightInput] {
	return connectorPreflights[nativeLNMPDatabaseTargets, nativeLNMPDatabasePreflightInput]{
		table: "cmp_local_lnmp_database_preflights", catalog: "lnmp_database_targets", events: "local_lnmp_database_preflight_", renewable: true,
	}
}

func (t nativeLNMPDatabaseTargets) empty() bool { return len(t) == 0 }

func (t nativeLNMPDatabaseTargets) valid() bool {
	if t == nil || len(t) > maxNativeLNMPDatabases {
		return false
	}
	for key, target := range t {
		if key != target.TargetSHA256 || target.Generation != target.SHA256 || !target.Valid() {
			return false
		}
	}
	return true
}

func (i nativeLNMPDatabasePreflightInput) preflightID() string { return i.ID }
func (i nativeLNMPDatabasePreflightInput) valid() bool         { return certificatePreflightInput(i).valid() }
func (i nativeLNMPDatabasePreflightInput) matches(t nativeLNMPDatabaseTargets) bool {
	return t[i.Profile].Generation == i.Generation
}
func (i nativeLNMPDatabasePreflightInput) matchesPlan(plan OperationPlan) bool {
	summary, valid := plan.nativeLNMPDatabasePlan()
	return valid && summary.TargetSHA256 == i.Profile && summary.SHA256 == i.Generation
}
func (i nativeLNMPDatabasePreflightInput) matchesCatalogPlan(t nativeLNMPDatabaseTargets, plan OperationPlan) bool {
	return i.matches(t) && i.matchesPlan(plan)
}

func checkNativeLNMPDatabaseCatalog(ctx context.Context, tx *sql.Tx, scope identity.Scope, connector string, plan OperationPlan) error {
	targets, err := nativeLNMPDatabasePreflights().readCatalog(ctx, tx, scope, connector)
	if err != nil {
		return err
	}
	if targets[plan.ArtifactSHA256].Generation != plan.Generation {
		return ErrConflict
	}
	return nil
}

func PruneNativeLNMPDatabasePreflights(ctx context.Context, tx *sql.Tx, tenant, project string) error {
	return nativeLNMPDatabasePreflights().prune(ctx, tx, tenant, project)
}

func describeNativeLNMPDatabaseCatalog(ctx context.Context, cfg collectorConfig) (nativeLNMPDatabaseTargets, map[string]string, error) {
	targets := make(nativeLNMPDatabaseTargets)
	paths := make(map[string]string)
	var catalogErr error
	for _, path := range cfg.NativeLNMPDatabases {
		if err := ctx.Err(); err != nil {
			return make(nativeLNMPDatabaseTargets), nil, errors.Join(catalogErr, err)
		}
		target, err := delivery.DescribeNativeLNMPDatabase(path)
		if err != nil {
			catalogErr = errors.Join(catalogErr, err)
			continue
		}
		key := target.TargetSHA256
		if _, duplicate := targets[key]; duplicate {
			return make(nativeLNMPDatabaseTargets), nil, errors.Join(catalogErr, ErrConflict)
		}
		targets[key], paths[key] = NativeLNMPDatabaseTarget{NativeLNMPDatabasePlan: target, Generation: target.SHA256}, path
	}
	return targets, paths, catalogErr
}

func (a agent) pollNativeLNMPDatabasePreflights(ctx context.Context) error {
	token, err := a.token()
	if err != nil {
		return err
	}
	targets, paths, catalogErr := describeNativeLNMPDatabaseCatalog(ctx, a.config)
	var refreshErr error
	err = pollLeasedConnectorPreflight(a, ctx, token, nativeLNMPDatabaseSegment, targets, catalogErr,
		func(ctx context.Context, work nativeLNMPDatabasePreflightInput, lease string) (*OperationPlan, error) {
			plan, catalogErr, err := runPreflightWithHeartbeat(ctx,
				func(ctx context.Context) (*OperationPlan, error) {
					return prepareNativeLNMPDatabasePreflight(ctx, paths[work.Profile], work)
				},
				func(ctx context.Context) (error, error) {
					return refreshConnectorPreflight(a, ctx, nativeLNMPDatabaseSegment, work, lease, describeNativeLNMPDatabaseCatalog)
				})
			refreshErr = catalogErr
			return plan, err
		})
	return errors.Join(err, refreshErr)
}

func prepareNativeLNMPDatabasePreflight(ctx context.Context, path string, work nativeLNMPDatabasePreflightInput) (*OperationPlan, error) {
	if path == "" {
		return nil, ErrMissing
	}
	summary, err := delivery.PlanNativeLNMPDatabase(ctx, path)
	if errors.Is(err, os.ErrExist) {
		return nil, errors.Join(ErrConflict, err)
	}
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(summary)
	if err != nil {
		return nil, err
	}
	plan := OperationPlan{Kind: nativeLNMPDatabaseKind, Target: summary.Site, Action: "initialize", SHA256: summary.SHA256,
		ArtifactSHA256: summary.TargetSHA256, Generation: summary.SHA256, Manifest: string(raw)}
	if !work.matchesPlan(plan) {
		return nil, ErrConflict
	}
	return &plan, nil
}
