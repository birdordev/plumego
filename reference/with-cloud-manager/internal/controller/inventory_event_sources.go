package controller

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"regexp"

	"with-cloud-manager/internal/identity"
)

var eventPrincipalID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$`)

type InventoryEventSource struct {
	Principal string `json:"principal"`
	Active    bool   `json:"active"`
	Revision  int64  `json:"revision,string"`
}

type InventoryEventSourceInput struct {
	Active *bool `json:"active"`
}

func (s Store) ListInventoryEventSources(ctx context.Context, token string, scope identity.Scope, account string,
	query identity.AccountPageQuery) (identity.AccountPage[InventoryEventSource], error) {
	if query.Limit < 1 || query.Limit > 100 || (query.After != "" && !eventPrincipalID.MatchString(query.After)) {
		return identity.AccountPage[InventoryEventSource]{}, identity.ErrAccountInvalid
	}
	result := identity.AccountPage[InventoryEventSource]{Items: make([]InventoryEventSource, 0, query.Limit)}
	err := s.scheduleAccount(ctx, token, scope, account, false, func(tx *sql.Tx, actor identity.Scope, _ scheduleAccountBinding) (retErr error) {
		rows, err := tx.QueryContext(ctx, `SELECT principal_id,active,revision FROM cmp_inventory_event_sources
			WHERE (tenant_id,project_id,account_id)=($1,$2,$3) AND principal_id>$4 ORDER BY principal_id LIMIT $5`,
			actor.Tenant, actor.Project, account, query.After, query.Limit+1)
		if err != nil {
			return err
		}
		defer func() { retErr = errors.Join(retErr, rows.Close()) }()
		for rows.Next() {
			if len(result.Items) == query.Limit {
				result.Next = result.Items[query.Limit-1].Principal
				break
			}
			var source InventoryEventSource
			if err := rows.Scan(&source.Principal, &source.Active, &source.Revision); err != nil {
				return err
			}
			result.Items = append(result.Items, source)
		}
		return rows.Err()
	})
	return result, err
}

func (s Store) InventoryEventSource(ctx context.Context, token string, scope identity.Scope, account, principal string) (InventoryEventSource, error) {
	if !eventPrincipalID.MatchString(principal) {
		return InventoryEventSource{}, identity.ErrAccountInvalid
	}
	source := InventoryEventSource{Principal: principal}
	err := s.scheduleAccount(ctx, token, scope, account, false, func(tx *sql.Tx, actor identity.Scope, _ scheduleAccountBinding) error {
		found, err := readInventoryEventSource(ctx, tx, actor, account, &source, false)
		if err == nil && !found {
			return identity.ErrForbidden
		}
		return err
	})
	return source, err
}

func readInventoryEventSource(ctx context.Context, tx *sql.Tx, scope identity.Scope, account string,
	source *InventoryEventSource, lock bool) (bool, error) {
	query := `SELECT active,revision FROM cmp_inventory_event_sources
		WHERE (tenant_id,project_id,account_id,principal_id)=($1,$2,$3,$4)`
	if lock {
		query += " FOR SHARE"
	}
	err := tx.QueryRowContext(ctx, query, scope.Tenant, scope.Project, account, source.Principal).
		Scan(&source.Active, &source.Revision)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func (s Store) SetInventoryEventSource(ctx context.Context, token string, scope identity.Scope, account, principal string,
	expected int64, input InventoryEventSourceInput) (InventoryEventSource, error) {
	if !eventPrincipalID.MatchString(principal) || input.Active == nil || expected < 0 {
		return InventoryEventSource{}, identity.ErrAccountInvalid
	}
	source := InventoryEventSource{Principal: principal, Active: *input.Active}
	err := s.scheduleAccount(ctx, token, scope, account, true, func(tx *sql.Tx, actor identity.Scope, _ scheduleAccountBinding) error {
		if source.Active {
			member := identity.Scope{Tenant: actor.Tenant, Project: actor.Project, Principal: source.Principal}
			if err := requireInventoryEventMember(ctx, tx, member, true); err != nil {
				return err
			}
		}
		current := InventoryEventSource{Principal: principal}
		found, err := readInventoryEventSource(ctx, tx, actor, account, &current, false)
		if err != nil {
			return err
		}
		if current.Revision != expected {
			return identity.ErrAccountStale
		}
		if found && current.Active == source.Active {
			source = current
			return nil
		}
		if (!found && !source.Active) || expected == math.MaxInt64 {
			return identity.ErrAccountConflict
		}
		if err := writeInventoryEventSource(ctx, tx, actor, account, &source, expected); err != nil {
			return err
		}
		return recordInventoryEventSource(ctx, tx, actor, account, source)
	})
	return source, err
}

func requireInventoryEventMember(ctx context.Context, tx *sql.Tx, scope identity.Scope, lock bool) error {
	var member string
	query := `SELECT m.principal_id FROM cmp_memberships m JOIN cmp_principals p USING (tenant_id,principal_id)
		WHERE (m.tenant_id,m.project_id,m.principal_id)=($1,$2,$3) AND m.active AND p.active AND p.kind='service'`
	if lock {
		query += " FOR SHARE OF m,p"
	}
	err := tx.QueryRowContext(ctx, query, scope.Tenant, scope.Project, scope.Principal).Scan(&member)
	if errors.Is(err, sql.ErrNoRows) {
		return identity.ErrForbidden
	}
	return err
}

func writeInventoryEventSource(ctx context.Context, tx *sql.Tx, actor identity.Scope, account string,
	source *InventoryEventSource, expected int64) error {
	if expected == 0 {
		err := tx.QueryRowContext(ctx, `INSERT INTO cmp_inventory_event_sources(tenant_id,project_id,account_id,principal_id,active)
			VALUES ($1,$2,$3,$4,$5) ON CONFLICT DO NOTHING RETURNING revision`,
			actor.Tenant, actor.Project, account, source.Principal, source.Active).Scan(&source.Revision)
		return sourceRevisionError(err)
	}
	err := tx.QueryRowContext(ctx, `UPDATE cmp_inventory_event_sources SET active=$5,revision=revision+1
		WHERE (tenant_id,project_id,account_id,principal_id,revision)=($1,$2,$3,$4,$6) RETURNING revision`,
		actor.Tenant, actor.Project, account, source.Principal, source.Active, expected).Scan(&source.Revision)
	return sourceRevisionError(err)
}

func sourceRevisionError(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return identity.ErrAccountStale
	}
	return err
}

func recordInventoryEventSource(ctx context.Context, tx *sql.Tx, actor identity.Scope, account string, source InventoryEventSource) error {
	state := "disabled"
	if source.Active {
		state = "enabled"
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO cmp_project_audit
		(tenant_id,project_id,category,action,subject_id,resource_kind,account_id,actor_id,outcome,revision,occurred_at)
		VALUES ($1,$2,'account','inventory-event-source-set',$3,'inventory-event-source',$4,$5,$6,$7,statement_timestamp())`,
		actor.Tenant, actor.Project, source.Principal, account, actor.Principal, state, source.Revision)
	return err
}
