package localruntime

import (
	"context"
	"database/sql"
	"slices"
	"strings"
	"time"

	"with-cloud-manager/app/delivery"
)

const RetirementPreflightMigration = "0407_local_retirement_preflights"
const maxRetirementTargets = 16

type RetirementTargets map[string]delivery.GatewayRetirementTarget

type RetirementPreflightInput struct {
	ID      string `json:"id"`
	Profile string `json:"profile"`
	delivery.GatewayRetirementSelection
}

func retirementPreflights() connectorPreflights[RetirementTargets, RetirementPreflightInput] {
	return connectorPreflights[RetirementTargets, RetirementPreflightInput]{
		table: "cmp_local_retirement_preflights", catalog: "retirement_targets", events: "local_retirement_preflight_",
	}
}

func (targets RetirementTargets) empty() bool { return len(targets) == 0 }

func (targets RetirementTargets) valid() bool {
	if targets == nil || len(targets) > maxRetirementTargets {
		return false
	}
	for key, target := range targets {
		if key != target.Key() || !target.Valid() {
			return false
		}
	}
	return true
}

func (i RetirementPreflightInput) preflightID() string { return i.ID }

func (i RetirementPreflightInput) valid() bool {
	name, version, ok := strings.Cut(i.Profile, "/")
	return ok && validLabel.MatchString(name) && validLabel.MatchString(version) &&
		workspaceJobID.MatchString(i.ID) && i.Valid()
}

func (i RetirementPreflightInput) matches(targets RetirementTargets) bool {
	return i.ProtectUntil.After(time.Now()) && targets[i.Profile].Matches(i.GatewayRetirementSelection)
}

func (i RetirementPreflightInput) matchesPlan(p OperationPlan) bool {
	if p.Kind != "site-gateway" || p.Action != "retire" || p.Target+"/"+p.Version != i.Profile || !p.valid() {
		return false
	}
	manifest, err := delivery.ParseGatewayRetirementManifest(p.Manifest)
	return err == nil && manifest.CatalogGeneration == i.Generation && manifest.RecoveryPoint == i.RecoveryPoint &&
		manifest.RecoverySHA == i.RecoverySHA && manifest.ProtectUntil.Equal(i.ProtectUntil)
}

func PruneRetirementPreflights(ctx context.Context, tx *sql.Tx, tenant, project string) error {
	return retirementPreflights().prune(ctx, tx, tenant, project)
}

func (i RetirementPreflightInput) matchesCatalogPlan(targets RetirementTargets, p OperationPlan) bool {
	manifest, err := delivery.ParseGatewayRetirementManifest(p.Manifest)
	return err == nil && i.matches(targets) && matchesRetirementTarget(targets[i.Profile], manifest)
}

func matchesRetirementTarget(target delivery.GatewayRetirementTarget, manifest delivery.GatewayRetirementManifest) bool {
	return target.Application == manifest.Application && target.Release == manifest.Release && target.ReclaimRuntime == manifest.Reclaim &&
		slices.Equal(target.Domains, manifest.Domains) && target.Matches(delivery.GatewayRetirementSelection{
		Generation: manifest.CatalogGeneration, RecoveryPoint: manifest.RecoveryPoint,
		RecoverySHA: manifest.RecoverySHA, ProtectUntil: manifest.ProtectUntil,
	})
}
