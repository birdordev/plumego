package localruntime

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"time"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/internal/identity"
)

const RegistryPolicyMigration = "0427_local_registry_policy"
const maxPausedRegistries = 32
const maxRegistryPolicyRevision = 1<<53 - 1

type registrySetting struct {
	Name  string `json:"name"`
	Ready bool   `json:"ready"`
	RegistryObservation
}

type registryPolicy struct {
	Revision   int64             `json:"revision"`
	Paused     []string          `json:"paused"`
	Profiles   []registrySetting `json:"profiles"`
	Status     string            `json:"status"`
	ObservedAt *time.Time        `json:"observed_at,omitempty"`
}

type registryPolicyChange struct {
	Registry string `json:"registry"`
	Paused   *bool  `json:"paused"`
	Revision *int64 `json:"revision"`
}

func (s Store) registrySettings(ctx context.Context, token string, scope identity.Scope, id string) (registryPolicy, error) {
	var result registryPolicy
	err := s.read(ctx, token, scope, func(tx *sql.Tx, _ identity.Scope) error {
		var err error
		result, err = readRegistrySettings(ctx, tx, scope, id, false)
		return err
	})
	return result, err
}

func readRegistrySettings(ctx context.Context, tx *sql.Tx, scope identity.Scope, id string, lock bool) (registryPolicy, error) {
	query := `SELECT ` + fields + `,registry_policy_revision,paused_registries,resources FROM cmp_local_connectors` +
		scopeCondition + ` AND connector_id=$3`
	if lock {
		query += ` FOR NO KEY UPDATE`
	}
	result := registryPolicy{Paused: []string{}, Profiles: []registrySetting{}}
	var paused, resources []byte
	connector, err := scanConnector(tx.QueryRowContext(ctx, query, scope.Tenant, scope.Project, id), &result.Revision, &paused, &resources)
	if err != nil {
		return registryPolicy{}, err
	}
	if err := json.Unmarshal(paused, &result.Paused); err != nil {
		return registryPolicy{}, err
	}
	var items []Resource
	if resources != nil {
		if err := json.Unmarshal(resources, &items); err != nil {
			return registryPolicy{}, err
		}
	}
	for _, item := range items {
		if item.Kind != registryProfileKind {
			continue
		}
		if !validRegistryObservation(item) {
			return registryPolicy{}, errObservation
		}
		result.Profiles = append(result.Profiles, registrySetting{
			Name: item.Name, Ready: item.State == "running", RegistryObservation: *item.Registry,
		})
	}
	result.Status, result.ObservedAt = connector.Status, connector.ObservedAt
	return result, nil
}

func (s Store) changeRegistryPolicy(ctx context.Context, token string, scope identity.Scope, id string, change registryPolicyChange) (registryPolicy, error) {
	authority := canonicalRegistryAuthority(change.Registry)
	if change.Paused == nil || change.Revision == nil || *change.Revision < 0 || *change.Revision > maxRegistryPolicyRevision ||
		authority == "" || registryAuthority(authority+"/image") != authority || len(authority) > 259 {
		return registryPolicy{}, ErrInvalid
	}
	var result registryPolicy
	err := dbutil.WithTransaction(ctx, s.db, nil, func(tx *sql.Tx) error {
		actor, err := identity.LockProjectAdmin(ctx, tx, token, scope)
		if err != nil {
			return err
		}
		result, err = readRegistrySettings(ctx, tx, scope, id, true)
		if err != nil {
			return err
		}
		if result.Status == "revoked" || result.Revision != *change.Revision {
			return ErrConflict
		}
		position := slices.Index(result.Paused, authority)
		if *change.Paused == (position >= 0) {
			return nil
		}
		if result.Revision >= maxRegistryPolicyRevision {
			return ErrConflict
		}
		event := "local_registry_pulls_resumed"
		if *change.Paused {
			if len(result.Paused) >= maxPausedRegistries || !slices.ContainsFunc(result.Profiles, func(profile registrySetting) bool {
				return canonicalRegistryAuthority(profile.Authority) == authority
			}) {
				return ErrConflict
			}
			result.Paused = append(result.Paused, authority)
			slices.Sort(result.Paused)
			event = "local_registry_pulls_paused"
		} else {
			result.Paused = slices.Delete(result.Paused, position, position+1)
		}
		encoded, err := json.Marshal(result.Paused)
		if err != nil {
			return err
		}
		err = tx.QueryRowContext(ctx, `UPDATE cmp_local_connectors SET paused_registries=$4::jsonb,
			registry_policy_revision=registry_policy_revision+1`+scopeCondition+
			` AND connector_id=$3 RETURNING registry_policy_revision`, scope.Tenant, scope.Project, id, string(encoded)).Scan(&result.Revision)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO cmp_project_audit
			(tenant_id,project_id,category,action,subject_id,resource_kind,account_id,actor_id,outcome,occurred_at)
			VALUES ($1,$2,'project_access',$3,$4,'container_registry','',$5,'accepted',clock_timestamp())`,
			actor.Tenant, actor.Project, event, id+"/"+authority, actor.Principal)
		return err
	})
	return result, err
}

func checkRegistryPullPolicy(ctx context.Context, tx *sql.Tx, scope identity.Scope, connector string, plan OperationPlan) error {
	authorities, err := plan.privatePullRegistries()
	if err != nil || len(authorities) == 0 {
		return err
	}
	var paused []byte
	if err := tx.QueryRowContext(ctx, `SELECT paused_registries FROM cmp_local_connectors`+scopeCondition+
		` AND connector_id=$3`, scope.Tenant, scope.Project, connector).Scan(&paused); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrMissing
		}
		return err
	}
	var denied []string
	if err := json.Unmarshal(paused, &denied); err != nil {
		return err
	}
	for _, authority := range authorities {
		if slices.Contains(denied, canonicalRegistryAuthority(authority)) {
			return ErrConflict
		}
	}
	return nil
}

func (p OperationPlan) privatePullRegistries() ([]string, error) {
	if p.Action == "pull-image" && p.engineResourceCatalogBound() {
		state, ok := p.engineResourceBaseline()
		if !ok {
			return nil, ErrConflict
		}
		if state.Registry != "" {
			return []string{state.Registry}, nil
		}
	}
	if !p.composeCatalogBound() || !composeActionMayPull(p.Action) {
		return nil, nil
	}
	catalog, valid := p.composeCatalogManifest()
	if !valid {
		return nil, ErrConflict
	}
	var hosts []string
	for _, image := range catalog.Images {
		if slices.Contains(catalog.PullImages, image.Service) {
			hosts = append(hosts, registryAuthority(image.Reference))
		}
	}
	return hosts, nil
}
