package localruntime

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"with-cloud-manager/app/delivery"
	"with-cloud-manager/internal/identity"
)

const FirewallPreflightMigration = "0417_local_firewall_preflight"

type firewallTarget struct {
	Name       string `json:"name"`
	Version    string `json:"version"`
	Generation string `json:"generation"`
}

func (t firewallTarget) key() string {
	return digest([]byte("firewall\x00" + t.Name + "\x00" + t.Version))
}

func (t firewallTarget) valid() bool {
	return validLabel.MatchString(t.Name) && validLabel.MatchString(t.Version) && validSHA(t.Generation)
}

type firewallTargets map[string]firewallTarget

func (t firewallTargets) empty() bool { return len(t) == 0 }

func (t firewallTargets) valid() bool {
	if t == nil || len(t) > 8 {
		return false
	}
	for key, item := range t {
		if !item.valid() || key != item.key() {
			return false
		}
	}
	return true
}

type firewallPreflightInput struct {
	ID         string `json:"id"`
	Profile    string `json:"profile"`
	Generation string `json:"generation"`
}

func (i firewallPreflightInput) preflightID() string { return i.ID }

func (i firewallPreflightInput) valid() bool {
	return workspaceJobID.MatchString(i.ID) && validSHA(i.Profile) && validSHA(i.Generation)
}

func (i firewallPreflightInput) matches(targets firewallTargets) bool {
	target, ok := targets[i.Profile]
	return ok && target.Generation == i.Generation
}

func (i firewallPreflightInput) matchesPlan(plan OperationPlan) bool {
	m, ok := plan.firewallManifest()
	return ok && plan.valid() && m.Target.key() == i.Profile && m.Target.Generation == i.Generation
}

func (i firewallPreflightInput) matchesCatalogPlan(targets firewallTargets, plan OperationPlan) bool {
	m, ok := plan.firewallManifest()
	return ok && m.Target.key() == i.Profile && m.Target.Generation == i.Generation && targets[i.Profile] == m.Target
}

func firewallPreflights() connectorPreflights[firewallTargets, firewallPreflightInput] {
	return connectorPreflights[firewallTargets, firewallPreflightInput]{
		table: "cmp_local_firewall_preflights", catalog: "firewall_targets", events: "local_firewall_preflight_",
	}
}

func checkFirewallCatalog(ctx context.Context, tx *sql.Tx, scope identity.Scope, connector string, plan OperationPlan) error {
	m, ok := plan.firewallManifest()
	if !ok {
		return ErrConflict
	}
	targets, err := firewallPreflights().readCatalog(ctx, tx, scope, connector)
	if err != nil {
		return err
	}
	if targets[m.Target.key()] != m.Target {
		return ErrConflict
	}
	return nil
}

func PruneFirewallPreflights(ctx context.Context, tx *sql.Tx, tenant, project string) error {
	return firewallPreflights().prune(ctx, tx, tenant, project)
}

func (a agent) pollFirewallPreflights(ctx context.Context) error {
	token, err := a.token()
	if err != nil {
		return err
	}
	targets, paths, catalogErr := firewallCatalog(ctx, a.config.FirewallChanges)
	return pollConnectorPreflight(a, ctx, token, "firewall", targets, catalogErr,
		func(ctx context.Context, work firewallPreflightInput) (*OperationPlan, error) {
			ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
			defer cancel()
			return prepareFirewallPreflight(ctx, paths[work.Profile], targets[work.Profile])
		})
}

func firewallCatalog(ctx context.Context, profiles []string) (firewallTargets, map[string]string, error) {
	targets := make(firewallTargets, len(profiles))
	paths := make(map[string]string, len(profiles))
	var catalogErr error
	for _, path := range profiles {
		if err := ctx.Err(); err != nil {
			return make(firewallTargets), nil, errors.Join(catalogErr, err)
		}
		profile, generation, err := delivery.FirewallApprovalGeneration(path)
		if err != nil {
			catalogErr = errors.Join(catalogErr, err)
			continue
		}
		target := firewallTarget{Name: profile.Name, Version: profile.Version, Generation: generation}
		key := target.key()
		if _, duplicate := targets[key]; duplicate || !target.valid() {
			return make(firewallTargets), nil, errors.Join(catalogErr, ErrConflict)
		}
		targets[key], paths[key] = target, path
	}
	return targets, paths, catalogErr
}

func prepareFirewallPreflight(ctx context.Context, path string, target firewallTarget) (*OperationPlan, error) {
	if path == "" || !target.valid() {
		return nil, ErrConflict
	}
	intent, generation, summary, err := delivery.PreviewFirewallApproval(ctx, path)
	if err != nil {
		return nil, err
	}
	if (firewallTarget{Name: intent.Name, Version: intent.Version, Generation: generation}) != target {
		return nil, ErrConflict
	}
	manifest, err := json.Marshal(firewallManifest{Target: target, IntentSHA: intent.SHA256, Summary: summary})
	if err != nil {
		return nil, err
	}
	plan := OperationPlan{Kind: firewallChangeKind, Target: target.Name, Version: target.Version, Action: "apply",
		ArtifactSHA256: intent.RulesSHA256, BaselineSHA256: intent.BaselineSHA256, Manifest: string(manifest)}
	plan.SHA256 = plan.firewallFingerprint()
	if !plan.valid() {
		return nil, ErrConflict
	}
	return &plan, nil
}
