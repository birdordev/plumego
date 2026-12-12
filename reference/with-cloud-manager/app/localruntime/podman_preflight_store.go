package localruntime

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/internal/identity"
)

const podmanPreflightColumns = "p.id,p.state,p.expires_at,p.plan"
const podmanPreflightScope = "(p.tenant_id,p.project_id,p.connector_id)=($1,$2,$3)"
const podmanRequesterActive = `EXISTS (
	SELECT FROM cmp_memberships m JOIN cmp_principals a USING (tenant_id,principal_id)
	WHERE (m.tenant_id,m.project_id,m.principal_id,m.revision)=(p.tenant_id,p.project_id,p.requester,p.requester_revision)
	AND m.active AND a.active AND m.role='admin')`

func readPodmanTargets(ctx context.Context, tx *sql.Tx, scope identity.Scope, connector string) (PodmanTargets, error) {
	targets := make(PodmanTargets)
	var raw []byte
	err := tx.QueryRowContext(ctx, `SELECT CASE WHEN revoked_at IS NULL AND
		last_seen_at>statement_timestamp()-interval '90 seconds' AND podman_targets_at>statement_timestamp()-interval '45 seconds'
		THEN podman_targets ELSE '{}'::jsonb END FROM cmp_local_connectors
		WHERE (tenant_id,project_id,connector_id)=($1,$2,$3)`, scope.Tenant, scope.Project, connector).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrMissing
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(raw, &targets); err != nil {
		return nil, err
	}
	return targets, nil
}

func (s Store) podmanTargets(ctx context.Context, token string, scope identity.Scope, connector string) (PodmanTargets, error) {
	var result PodmanTargets
	err := s.read(ctx, token, scope, func(tx *sql.Tx, actor identity.Scope) error {
		if _, err := identity.NewStore(tx).AuthorizeProject(ctx, actor, identity.Manage); err != nil {
			return err
		}
		var err error
		result, err = readPodmanTargets(ctx, tx, scope, connector)
		return err
	})
	return result, err
}

func (s Store) requestPodmanPreflight(ctx context.Context, token string, scope identity.Scope, connector string, input PodmanPreflightInput) (PodmanPreflightState, error) {
	var result PodmanPreflightState
	if !input.valid() {
		return result, ErrInvalid
	}
	raw, err := json.Marshal(input)
	if err != nil {
		return result, err
	}
	err = dbutil.WithTransaction(ctx, s.db, nil, func(tx *sql.Tx) error {
		actor, err := identity.LockProjectAdmin(ctx, tx, token, scope)
		if err != nil {
			return err
		}
		member, err := identity.NewStore(tx).AuthorizeProject(ctx, actor, identity.Manage)
		if err != nil {
			return err
		}
		args := []any{scope.Tenant, scope.Project, connector, input.ID, actor.Principal, member.Revision, raw}
		var same bool
		result, err = scanPodmanPreflight(tx.QueryRowContext(ctx, `SELECT `+podmanPreflightColumns+`,
			(p.requester,p.requester_revision,p.input)=($5,$6,$7::jsonb)
			FROM cmp_local_podman_preflights p JOIN cmp_local_connectors c USING (tenant_id,project_id,connector_id)
			WHERE `+podmanPreflightScope+` AND p.id=$4 AND p.expires_at>statement_timestamp() AND c.revoked_at IS NULL`, args...), &same)
		if err == nil {
			if !same {
				return ErrConflict
			}
			return nil
		}
		if !errors.Is(err, ErrMissing) {
			return err
		}
		targets, err := readPodmanTargets(ctx, tx, scope, connector)
		if err != nil {
			return err
		}
		if !input.matches(targets) {
			return ErrConflict
		}
		result, err = scanPodmanPreflight(tx.QueryRowContext(ctx, `INSERT INTO cmp_local_podman_preflights AS p
			(tenant_id,project_id,connector_id,id,requester,requester_revision,input,state,expires_at)
			SELECT $1,$2,$3,$4,$5,$6,$7::jsonb,'pending',statement_timestamp()+interval '3 minutes'
			WHERE (SELECT count(*) FROM cmp_local_podman_preflights WHERE (tenant_id,project_id)=($1,$2)
				AND expires_at>statement_timestamp())<32
			ON CONFLICT DO NOTHING RETURNING `+podmanPreflightColumns, args...))
		if errors.Is(err, ErrMissing) {
			return ErrConflict
		}
		if err != nil {
			return err
		}
		return recordOperation(ctx, tx, actor, input.ID, "local_podman_preflight_requested")
	})
	return result, err
}

func (s Store) getPodmanPreflight(ctx context.Context, token string, scope identity.Scope, connector, id string) (PodmanPreflightState, error) {
	var result PodmanPreflightState
	err := s.read(ctx, token, scope, func(tx *sql.Tx, actor identity.Scope) error {
		state, input, err := readOwnedPodmanPreflight(ctx, tx, actor, connector, id)
		if err != nil {
			return err
		}
		result = state
		if state.Status == "unavailable" || state.Status == "ineligible" {
			return nil
		}
		targets, err := readPodmanTargets(ctx, tx, scope, connector)
		if err != nil {
			return err
		}
		if !input.matches(targets) {
			result.Status, result.Plan = "ineligible", nil
			if len(targets) == 0 {
				result.Status = "unavailable"
			}
		}
		return nil
	})
	return result, err
}

func readOwnedPodmanPreflight(ctx context.Context, tx *sql.Tx, actor identity.Scope, connector, id string) (PodmanPreflightState, PodmanPreflightInput, error) {
	member, err := identity.NewStore(tx).AuthorizeProject(ctx, actor, identity.Manage)
	if err != nil {
		return PodmanPreflightState{}, PodmanPreflightInput{}, err
	}
	var raw []byte
	state, err := scanPodmanPreflight(tx.QueryRowContext(ctx, `SELECT `+podmanPreflightColumns+`,p.input
		FROM cmp_local_podman_preflights p JOIN cmp_local_connectors c USING (tenant_id,project_id,connector_id)
		WHERE `+podmanPreflightScope+` AND (p.id,p.requester,p.requester_revision)=($4,$5,$6)
		AND p.expires_at>statement_timestamp() AND c.revoked_at IS NULL`,
		actor.Tenant, actor.Project, connector, id, actor.Principal, member.Revision), &raw)
	var input PodmanPreflightInput
	if err == nil {
		err = json.Unmarshal(raw, &input)
	}
	return state, input, err
}

func (s Store) submitPodmanPreflight(ctx context.Context, token string, scope identity.Scope, connector, id, fingerprint string) (Operation, error) {
	var result Operation
	err := dbutil.WithTransaction(ctx, s.db, nil, func(tx *sql.Tx) error {
		actor, err := identity.LockProjectAdmin(ctx, tx, token, scope)
		if err != nil {
			return err
		}
		state, input, err := readOwnedPodmanPreflight(ctx, tx, actor, connector, id)
		if err != nil {
			return err
		}
		if state.Plan == nil || state.Plan.SHA256 != fingerprint || !input.matchesPlan(*state.Plan) {
			return ErrConflict
		}
		result, err = readOperation(ctx, tx, scope, connector, id)
		if err == nil {
			if result.Requester != actor.Principal || result.Plan != *state.Plan {
				return ErrConflict
			}
			return nil
		}
		if !errors.Is(err, ErrMissing) {
			return err
		}
		targets, err := readPodmanTargets(ctx, tx, scope, connector)
		if err != nil {
			return err
		}
		if !input.matches(targets) {
			return ErrConflict
		}
		result, _, err = insertLocalOperation(ctx, tx, actor, connector, OperationInput{ID: id, Plan: *state.Plan})
		return err
	})
	return result, err
}

func scanPodmanPreflight(row interface{ Scan(...any) error }, extra ...any) (PodmanPreflightState, error) {
	var result PodmanPreflightState
	var raw []byte
	err := row.Scan(append([]any{&result.ID, &result.Status, &result.ExpiresAt, &raw}, extra...)...)
	if errors.Is(err, sql.ErrNoRows) {
		return PodmanPreflightState{}, ErrMissing
	}
	if err == nil && raw != nil {
		err = json.Unmarshal(raw, &result.Plan)
	}
	return result, err
}

func PrunePodmanPreflights(ctx context.Context, tx *sql.Tx, tenant, project string) error {
	_, err := tx.ExecContext(ctx, `DELETE FROM cmp_local_podman_preflights p WHERE (p.tenant_id,p.project_id)=($1,$2)
		AND (p.expires_at<=statement_timestamp() OR NOT `+podmanRequesterActive+`)`, tenant, project)
	return err
}
