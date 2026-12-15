package localruntime

import (
	"context"
	"database/sql"
	"slices"

	"with-cloud-manager/app/delivery"
	"with-cloud-manager/internal/identity"
)

const NativeLNMPPreflightMigration = "0408_local_native_lnmp_preflights"
const maxNativeLNMPReleases = 16

type NativeLNMPTargets map[string]delivery.NativeLNMPConsoleTarget

type NativeLNMPPreflightInput struct {
	ID         string `json:"id"`
	Profile    string `json:"profile"`
	Generation string `json:"generation"`
	Action     string `json:"action"`
}

func nativeLNMPPreflights() connectorPreflights[NativeLNMPTargets, NativeLNMPPreflightInput] {
	return connectorPreflights[NativeLNMPTargets, NativeLNMPPreflightInput]{
		table: "cmp_local_native_lnmp_preflights", catalog: "native_lnmp_targets", events: "local_native_lnmp_preflight_",
	}
}

func (targets NativeLNMPTargets) empty() bool { return len(targets) == 0 }

func (targets NativeLNMPTargets) valid() bool {
	if targets == nil || len(targets) > maxNativeLNMPReleases {
		return false
	}
	for key, target := range targets {
		if key != target.Plan.ConsoleKey() || !target.Valid() {
			return false
		}
	}
	return true
}

func (i NativeLNMPPreflightInput) preflightID() string { return i.ID }

func (i NativeLNMPPreflightInput) valid() bool {
	return workspaceJobID.MatchString(i.ID) && validSHA(i.Profile) && validSHA(i.Generation) &&
		(i.Action == "deploy" || i.Action == "rollback")
}

func (i NativeLNMPPreflightInput) matches(targets NativeLNMPTargets) bool {
	target := targets[i.Profile]
	return target.Generation == i.Generation && slices.Contains(target.Actions, i.Action)
}

func (i NativeLNMPPreflightInput) matchesPlan(p OperationPlan) bool {
	manifest, ok := p.nativeLNMPCatalogPlan()
	return ok && p.valid() && p.Action == i.Action && manifest.ConsoleKey() == i.Profile && manifest.CatalogGeneration == i.Generation
}

func (i NativeLNMPPreflightInput) matchesCatalogPlan(targets NativeLNMPTargets, p OperationPlan) bool {
	manifest, ok := p.nativeLNMPCatalogPlan()
	return ok && p.Action == i.Action && matchesNativeLNMPTarget(targets[i.Profile], p, manifest)
}

func (p OperationPlan) nativeLNMPCatalogPlan() (delivery.NativeLNMPApprovalPlan, bool) {
	if p.Kind != nativeLNMPReleaseKind {
		return delivery.NativeLNMPApprovalPlan{}, false
	}
	manifest, err := delivery.ParseNativeLNMPApproval(p.Manifest, p.Version, p.Action)
	return manifest, err == nil && manifest.CatalogGeneration != ""
}

func matchesNativeLNMPTarget(target delivery.NativeLNMPConsoleTarget, p OperationPlan, manifest delivery.NativeLNMPApprovalPlan) bool {
	if manifest.CatalogGeneration != target.Generation || target.Site != p.Target || target.Version != p.Version ||
		!slices.Contains(target.Actions, p.Action) {
		return false
	}
	manifest.CatalogGeneration = ""
	return target.Plan == manifest
}

func checkNativeLNMPCatalog(ctx context.Context, tx *sql.Tx, scope identity.Scope, connector string, p OperationPlan, manifest delivery.NativeLNMPApprovalPlan) error {
	targets, err := nativeLNMPPreflights().readCatalog(ctx, tx, scope, connector)
	if err != nil {
		return err
	}
	target := targets[manifest.ConsoleKey()]
	if manifest.ConfigDiff == (delivery.NativeLNMPConfigDiff{}) {
		target.Plan.ConfigDiff = delivery.NativeLNMPConfigDiff{}
	}
	if !manifest.RequireReadinessEvidence {
		target.Plan.RequireReadinessEvidence = false
	}
	if !manifest.RequireWithdrawalEvidence {
		target.Plan.RequireWithdrawalEvidence = false
	}
	if !matchesNativeLNMPTarget(target, p, manifest) {
		return ErrConflict
	}
	return nil
}

func PruneNativeLNMPPreflights(ctx context.Context, tx *sql.Tx, tenant, project string) error {
	return nativeLNMPPreflights().prune(ctx, tx, tenant, project)
}
