package localruntime

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"with-cloud-manager/app/delivery"
	"with-cloud-manager/internal/dbschema"
	"with-cloud-manager/internal/identity"
)

const GatewayReleasePreflightMigration = "0451_local_gateway_release_preflight"
const gatewayReleaseSegment = "gateway-release"
const maxGatewayReleaseProfiles = 16

func MigrateGatewayReleasePreflight(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, GatewayReleasePreflightMigration)
}

type gatewayReleaseTarget struct {
	Name       string `json:"name"`
	Version    string `json:"version"`
	Generation string `json:"generation"`
}

func (t gatewayReleaseTarget) key() string {
	return digest([]byte("gateway-release\x00" + t.Name + "\x00" + t.Version))
}

func (t gatewayReleaseTarget) valid() bool {
	return validLabel.MatchString(t.Name) && validLabel.MatchString(t.Version) && validSHA(t.Generation)
}

type gatewayReleaseTargets map[string]gatewayReleaseTarget

func (t gatewayReleaseTargets) empty() bool { return len(t) == 0 }

func (t gatewayReleaseTargets) valid() bool {
	if t == nil || len(t) > maxGatewayReleaseProfiles {
		return false
	}
	for key, item := range t {
		if !item.valid() || key != item.key() {
			return false
		}
	}
	return true
}

type gatewayReleaseInput struct {
	ID         string `json:"id"`
	Profile    string `json:"profile"`
	Generation string `json:"generation"`
}

func (i gatewayReleaseInput) preflightID() string { return i.ID }

func (i gatewayReleaseInput) valid() bool {
	return workspaceJobID.MatchString(i.ID) && validSHA(i.Profile) && validSHA(i.Generation)
}

func (i gatewayReleaseInput) matches(targets gatewayReleaseTargets) bool {
	target, ok := targets[i.Profile]
	return ok && target.Generation == i.Generation
}

func (i gatewayReleaseInput) matchesPlan(plan OperationPlan) bool {
	m, ok := plan.gatewayReleaseManifest()
	return ok && plan.valid() && m.Target.key() == i.Profile && m.Target.Generation == i.Generation
}

func (i gatewayReleaseInput) matchesCatalogPlan(targets gatewayReleaseTargets, plan OperationPlan) bool {
	m, ok := plan.gatewayReleaseManifest()
	return ok && i.matchesPlan(plan) && targets[i.Profile] == m.Target
}

func gatewayReleasePreflights() connectorPreflights[gatewayReleaseTargets, gatewayReleaseInput] {
	return connectorPreflights[gatewayReleaseTargets, gatewayReleaseInput]{
		table: "cmp_local_gateway_release_preflights", catalog: "gateway_release_targets", events: "local_gateway_release_preflight_",
	}
}

func checkGatewayReleaseCatalog(ctx context.Context, tx *sql.Tx, scope identity.Scope, connector string, plan OperationPlan) error {
	m, ok := plan.gatewayReleaseManifest()
	if !ok {
		return ErrConflict
	}
	targets, err := gatewayReleasePreflights().readCatalog(ctx, tx, scope, connector)
	if err != nil {
		return err
	}
	if targets[m.Target.key()] != m.Target {
		return ErrConflict
	}
	return nil
}

func PruneGatewayReleasePreflights(ctx context.Context, tx *sql.Tx, tenant, project string) error {
	return gatewayReleasePreflights().prune(ctx, tx, tenant, project)
}

func (a agent) pollGatewayReleasePreflights(ctx context.Context) error {
	token, err := a.token()
	if err != nil {
		return err
	}
	targets, loaded, catalogErr := loadGatewayReleaseCatalog(ctx, a.config.GatewayReleaseProfiles)
	return pollConnectorPreflight(a, ctx, token, gatewayReleaseSegment, targets, catalogErr,
		func(ctx context.Context, work gatewayReleaseInput) (*OperationPlan, error) {
			ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
			defer cancel()
			return prepareGatewayRelease(ctx, loaded[work.Profile], targets[work.Profile])
		})
}

func loadGatewayReleaseCatalog(ctx context.Context, profiles []string) (gatewayReleaseTargets, map[string]*delivery.Gateway, error) {
	targets := make(gatewayReleaseTargets, len(profiles))
	loaded := make(map[string]*delivery.Gateway, len(profiles))
	var catalogErr error
	for _, path := range profiles {
		if err := ctx.Err(); err != nil {
			return make(gatewayReleaseTargets), nil, errors.Join(catalogErr, err)
		}
		gateway, err := delivery.LoadGateway(path)
		if err != nil {
			catalogErr = errors.Join(catalogErr, err)
			continue
		}
		intent, err := gateway.ReleaseCandidate()
		if err != nil {
			catalogErr = errors.Join(catalogErr, err)
			continue
		}
		target := gatewayReleaseTarget{Name: intent.Name, Version: intent.Version, Generation: intent.ArtifactSHA256}
		key := target.key()
		if _, duplicate := targets[key]; duplicate || !target.valid() {
			return make(gatewayReleaseTargets), nil, errors.Join(catalogErr, ErrConflict)
		}
		targets[key], loaded[key] = target, gateway
	}
	return targets, loaded, catalogErr
}

func prepareGatewayRelease(ctx context.Context, gateway *delivery.Gateway, target gatewayReleaseTarget) (*OperationPlan, error) {
	if gateway == nil || !target.valid() {
		return nil, ErrConflict
	}
	intent, changes, origins, err := gateway.PlanRelease(ctx)
	if errors.Is(err, delivery.ErrGatewayReleaseIneligible) {
		return nil, ErrConflict
	}
	if err != nil {
		return nil, err
	}
	if target != (gatewayReleaseTarget{Name: intent.Name, Version: intent.Version, Generation: intent.ArtifactSHA256}) {
		return nil, ErrConflict
	}
	raw, err := json.Marshal(gatewayReleaseManifest{Target: target, Changes: changes, ProjectOrigins: origins})
	if err != nil {
		return nil, err
	}
	plan := OperationPlan{Kind: "site-gateway", Target: intent.Name, Version: intent.Version, Action: "apply",
		ArtifactSHA256: intent.ArtifactSHA256, BaselineSHA256: intent.BaselineSHA256, Manifest: string(raw)}
	plan.SHA256 = plan.gatewayReleaseFingerprint()
	if !plan.valid() {
		return nil, ErrConflict
	}
	return &plan, nil
}
