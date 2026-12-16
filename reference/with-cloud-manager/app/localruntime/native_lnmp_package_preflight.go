package localruntime

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"with-cloud-manager/app/delivery"
	"with-cloud-manager/internal/identity"
)

const NativeLNMPPackagePreflightMigration = "0473_local_native_lnmp_package_preflights"
const nativeLNMPPackageSegment = "lnmp-package"

type nativeLNMPPackageTargets map[string]delivery.NativeLNMPPackageTarget
type nativeLNMPPackagePreflightInput certificatePreflightInput

func nativeLNMPPackagePreflights() connectorPreflights[nativeLNMPPackageTargets, nativeLNMPPackagePreflightInput] {
	return connectorPreflights[nativeLNMPPackageTargets, nativeLNMPPackagePreflightInput]{
		table: "cmp_local_lnmp_package_preflights", catalog: "lnmp_package_targets", events: "local_lnmp_package_preflight_", renewable: true,
	}
}

func (t nativeLNMPPackageTargets) empty() bool { return len(t) == 0 }

func (t nativeLNMPPackageTargets) valid() bool {
	if t == nil || len(t) > 1 {
		return false
	}
	for key, target := range t {
		if !validSHA(key) || key != target.HostSHA256 || !validSHA(target.Generation) {
			return false
		}
	}
	return true
}

func (i nativeLNMPPackagePreflightInput) preflightID() string { return i.ID }
func (i nativeLNMPPackagePreflightInput) valid() bool         { return certificatePreflightInput(i).valid() }
func (i nativeLNMPPackagePreflightInput) matches(t nativeLNMPPackageTargets) bool {
	return t[i.Profile].Generation == i.Generation
}
func (i nativeLNMPPackagePreflightInput) matchesPlan(plan OperationPlan) bool {
	_, valid := plan.nativeLNMPPackagePlan()
	return valid && plan.ArtifactSHA256 == i.Profile && plan.Generation == i.Generation
}
func (i nativeLNMPPackagePreflightInput) matchesCatalogPlan(t nativeLNMPPackageTargets, plan OperationPlan) bool {
	return i.matches(t) && i.matchesPlan(plan)
}

func checkNativeLNMPPackageCatalog(ctx context.Context, tx *sql.Tx, scope identity.Scope, connector string, plan OperationPlan) error {
	targets, err := nativeLNMPPackagePreflights().readCatalog(ctx, tx, scope, connector)
	if err != nil {
		return err
	}
	if targets[plan.ArtifactSHA256].Generation != plan.Generation {
		return ErrConflict
	}
	return nil
}

func PruneNativeLNMPPackagePreflights(ctx context.Context, tx *sql.Tx, tenant, project string) error {
	return nativeLNMPPackagePreflights().prune(ctx, tx, tenant, project)
}

func describeNativeLNMPPackageCatalog(ctx context.Context, cfg collectorConfig) (nativeLNMPPackageTargets, map[string]string, error) {
	targets := make(nativeLNMPPackageTargets)
	paths := make(map[string]string)
	if cfg.NativeLNMPPackageProfile == "" {
		return targets, paths, nil
	}
	if err := ctx.Err(); err != nil {
		return targets, paths, err
	}
	target, err := delivery.DescribeNativeLNMPPackageTarget(cfg.NativeLNMPPackageProfile)
	if err != nil {
		return targets, paths, err
	}
	targets[target.HostSHA256], paths[target.HostSHA256] = target, cfg.NativeLNMPPackageProfile
	return targets, paths, nil
}

func (a agent) pollNativeLNMPPackagePreflights(ctx context.Context) error {
	token, err := a.token()
	if err != nil {
		return err
	}
	targets, paths, catalogErr := describeNativeLNMPPackageCatalog(ctx, a.config)
	var refreshErr error
	err = pollLeasedConnectorPreflight(a, ctx, token, nativeLNMPPackageSegment, targets, catalogErr,
		func(ctx context.Context, work nativeLNMPPackagePreflightInput, lease string) (*OperationPlan, error) {
			plan, catalogErr, err := runPreflightWithHeartbeat(ctx,
				func(ctx context.Context) (*OperationPlan, error) {
					return prepareNativeLNMPPackagePreflight(ctx, paths[work.Profile], work)
				},
				func(ctx context.Context) (error, error) {
					return refreshConnectorPreflight(a, ctx, nativeLNMPPackageSegment, work, lease, describeNativeLNMPPackageCatalog)
				})
			refreshErr = catalogErr
			return plan, err
		})
	return errors.Join(err, refreshErr)
}

func prepareNativeLNMPPackagePreflight(ctx context.Context, path string, work nativeLNMPPackagePreflightInput) (*OperationPlan, error) {
	if path == "" {
		return nil, ErrMissing
	}
	summary, err := delivery.PlanNativeLNMPPackages(ctx, path)
	if err != nil {
		return nil, err
	}
	target, err := summary.Target()
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(summary)
	if err != nil {
		return nil, err
	}
	plan := OperationPlan{Kind: nativeLNMPPackageKind, Target: "lnmp", Action: "install", SHA256: summary.SHA256,
		ArtifactSHA256: target.HostSHA256, Generation: target.Generation, Manifest: string(raw)}
	if !work.matchesPlan(plan) {
		return nil, ErrConflict
	}
	return &plan, nil
}
