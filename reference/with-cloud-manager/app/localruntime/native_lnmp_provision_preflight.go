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

const NativeLNMPProvisionPreflightMigration = "0475_local_native_lnmp_provision_preflights"
const nativeLNMPProvisionSegment = "lnmp-provision"
const maxNativeLNMPProvisions = 16

type nativeLNMPProvisionTargets map[string]delivery.NativeLNMPProvisionTarget
type nativeLNMPProvisionPreflightInput certificatePreflightInput

func nativeLNMPProvisionPreflights() connectorPreflights[nativeLNMPProvisionTargets, nativeLNMPProvisionPreflightInput] {
	return connectorPreflights[nativeLNMPProvisionTargets, nativeLNMPProvisionPreflightInput]{
		table: "cmp_local_lnmp_provision_preflights", catalog: "lnmp_provision_targets", events: "local_lnmp_provision_preflight_", renewable: true,
	}
}

func (t nativeLNMPProvisionTargets) empty() bool { return len(t) == 0 }

func (t nativeLNMPProvisionTargets) valid() bool {
	if t == nil || len(t) > maxNativeLNMPProvisions {
		return false
	}
	for key, target := range t {
		if key != target.Identity || !validSHA(key) || !validSHA(target.Generation) ||
			!validLabel.MatchString(target.Site) || !validLabel.MatchString(target.Version) {
			return false
		}
	}
	return true
}

func (i nativeLNMPProvisionPreflightInput) preflightID() string { return i.ID }
func (i nativeLNMPProvisionPreflightInput) valid() bool         { return certificatePreflightInput(i).valid() }
func (i nativeLNMPProvisionPreflightInput) matches(t nativeLNMPProvisionTargets) bool {
	return t[i.Profile].Generation == i.Generation
}
func (i nativeLNMPProvisionPreflightInput) matchesPlan(plan OperationPlan) bool {
	_, valid := plan.nativeLNMPProvisionPlan()
	return valid && plan.ArtifactSHA256 == i.Profile && plan.Generation == i.Generation
}
func (i nativeLNMPProvisionPreflightInput) matchesCatalogPlan(t nativeLNMPProvisionTargets, plan OperationPlan) bool {
	target := t[i.Profile]
	return i.matches(t) && i.matchesPlan(plan) && target.Site == plan.Target && target.Version == plan.Version
}

func checkNativeLNMPProvisionCatalog(ctx context.Context, tx *sql.Tx, scope identity.Scope, connector string, plan OperationPlan) error {
	targets, err := nativeLNMPProvisionPreflights().readCatalog(ctx, tx, scope, connector)
	if err != nil {
		return err
	}
	target := targets[plan.ArtifactSHA256]
	if target.Generation != plan.Generation || target.Site != plan.Target || target.Version != plan.Version {
		return ErrConflict
	}
	return nil
}

func PruneNativeLNMPProvisionPreflights(ctx context.Context, tx *sql.Tx, tenant, project string) error {
	return nativeLNMPProvisionPreflights().prune(ctx, tx, tenant, project)
}

func describeNativeLNMPProvisionCatalog(ctx context.Context, cfg collectorConfig) (nativeLNMPProvisionTargets, map[string]string, error) {
	targets := make(nativeLNMPProvisionTargets)
	paths := make(map[string]string)
	var catalogErr error
	for _, path := range cfg.NativeLNMPProvisions {
		if err := ctx.Err(); err != nil {
			return make(nativeLNMPProvisionTargets), nil, errors.Join(catalogErr, err)
		}
		target, err := delivery.DescribeNativeLNMPProvisionTarget(path)
		if err != nil {
			catalogErr = errors.Join(catalogErr, err)
			continue
		}
		key := target.Identity
		if _, duplicate := targets[key]; duplicate {
			return make(nativeLNMPProvisionTargets), nil, errors.Join(catalogErr, ErrConflict)
		}
		targets[key], paths[key] = target, path
	}
	return targets, paths, catalogErr
}

func (a agent) pollNativeLNMPProvisionPreflights(ctx context.Context) error {
	token, err := a.token()
	if err != nil {
		return err
	}
	targets, paths, catalogErr := describeNativeLNMPProvisionCatalog(ctx, a.config)
	var refreshErr error
	err = pollLeasedConnectorPreflight(a, ctx, token, nativeLNMPProvisionSegment, targets, catalogErr,
		func(ctx context.Context, work nativeLNMPProvisionPreflightInput, lease string) (*OperationPlan, error) {
			plan, catalogErr, err := runPreflightWithHeartbeat(ctx,
				func(ctx context.Context) (*OperationPlan, error) {
					return prepareNativeLNMPProvisionPreflight(ctx, paths[work.Profile], work)
				},
				func(ctx context.Context) (error, error) {
					return refreshConnectorPreflight(a, ctx, nativeLNMPProvisionSegment, work, lease, describeNativeLNMPProvisionCatalog)
				})
			refreshErr = catalogErr
			return plan, err
		})
	return errors.Join(err, refreshErr)
}

func prepareNativeLNMPProvisionPreflight(ctx context.Context, path string, work nativeLNMPProvisionPreflightInput) (*OperationPlan, error) {
	if path == "" {
		return nil, ErrMissing
	}
	summary, err := delivery.PlanNativeLNMPProvision(ctx, path)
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
	target, err := summary.Target()
	if err != nil {
		return nil, err
	}
	plan := OperationPlan{Kind: nativeLNMPProvisionKind, Target: summary.Site, Version: summary.Version, Action: "provision", SHA256: summary.SHA256,
		ArtifactSHA256: target.Identity, Generation: target.Generation, Manifest: string(raw)}
	if !work.matchesPlan(plan) {
		return nil, ErrConflict
	}
	return &plan, nil
}
