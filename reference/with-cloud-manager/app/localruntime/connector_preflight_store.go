package localruntime

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/internal/identity"
)

const preflightColumns = "p.id,p.state,p.expires_at,p.plan"
const preflightScope = "(p.tenant_id,p.project_id,p.connector_id)=($1,$2,$3)"
const preflightRequesterActive = `EXISTS (
	SELECT FROM cmp_memberships m JOIN cmp_principals a USING (tenant_id,principal_id)
	WHERE (m.tenant_id,m.project_id,m.principal_id,m.revision)=(p.tenant_id,p.project_id,p.requester,p.requester_revision)
	AND m.active AND a.active AND m.role='admin')`

func (f connectorPreflights[C, I]) readCatalog(ctx context.Context, tx *sql.Tx, scope identity.Scope, connector string) (C, error) {
	var targets C
	var raw []byte
	err := tx.QueryRowContext(ctx, `SELECT CASE WHEN revoked_at IS NULL AND
		last_seen_at>statement_timestamp()-interval '90 seconds' AND `+f.catalog+`_at>statement_timestamp()-interval '45 seconds'
		THEN `+f.catalog+` ELSE '{}'::jsonb END FROM cmp_local_connectors
		WHERE (tenant_id,project_id,connector_id)=($1,$2,$3)`, scope.Tenant, scope.Project, connector).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return targets, ErrMissing
	}
	if err != nil {
		return targets, err
	}
	if err := json.Unmarshal(raw, &targets); err != nil {
		return targets, err
	}
	return targets, nil
}

func (f connectorPreflights[C, I]) catalogFor(ctx context.Context, s Store, token string, scope identity.Scope, connector string) (C, error) {
	var result C
	err := s.read(ctx, token, scope, func(tx *sql.Tx, actor identity.Scope) error {
		if _, err := identity.NewStore(tx).AuthorizeProject(ctx, actor, identity.Manage); err != nil {
			return err
		}
		var err error
		result, err = f.readCatalog(ctx, tx, scope, connector)
		return err
	})
	return result, err
}

func (f connectorPreflights[C, I]) request(ctx context.Context, s Store, token string, scope identity.Scope, connector string, input I) (ConnectorPreflightState, error) {
	var result ConnectorPreflightState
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
		args := []any{scope.Tenant, scope.Project, connector, input.preflightID(), actor.Principal, member.Revision, raw}
		var same bool
		result, err = scanConnectorPreflight(tx.QueryRowContext(ctx, `SELECT `+preflightColumns+`,
			(p.requester,p.requester_revision,p.input)=($5,$6,$7::jsonb)
			FROM `+f.table+` p JOIN cmp_local_connectors c USING (tenant_id,project_id,connector_id)
			WHERE `+preflightScope+` AND p.id=$4 AND p.expires_at>statement_timestamp() AND c.revoked_at IS NULL`, args...), &same)
		if err == nil {
			if !same {
				return ErrConflict
			}
			return nil
		}
		if !errors.Is(err, ErrMissing) {
			return err
		}
		targets, err := f.readCatalog(ctx, tx, scope, connector)
		if err != nil {
			return err
		}
		if !input.matches(targets) {
			return ErrConflict
		}
		if f.checkInput != nil {
			if err := f.checkInput(ctx, tx, scope, connector, targets, input); err != nil {
				return err
			}
		}
		result, err = scanConnectorPreflight(tx.QueryRowContext(ctx, `INSERT INTO `+f.table+` AS p
			(tenant_id,project_id,connector_id,id,requester,requester_revision,input,state,expires_at)
			SELECT $1,$2,$3,$4,$5,$6,$7::jsonb,'pending',statement_timestamp()+make_interval(secs=>$8::int)
			WHERE (SELECT count(*) FROM `+f.table+` WHERE (tenant_id,project_id)=($1,$2)
				AND expires_at>statement_timestamp())<32
			ON CONFLICT DO NOTHING RETURNING `+preflightColumns, append(args, f.lifetimeSeconds())...))
		if errors.Is(err, ErrMissing) {
			return ErrConflict
		}
		if err != nil {
			return err
		}
		return recordOperation(ctx, tx, actor, connector, input.preflightID(), f.events+"requested")
	})
	return result, err
}

func (f connectorPreflights[C, I]) get(ctx context.Context, s Store, token string, scope identity.Scope, connector, id string) (ConnectorPreflightState, error) {
	var result ConnectorPreflightState
	err := s.read(ctx, token, scope, func(tx *sql.Tx, actor identity.Scope) error {
		state, input, err := f.readOwned(ctx, tx, actor, connector, id)
		if err != nil {
			return err
		}
		result = state
		if state.Status == "unavailable" || state.Status == "ineligible" {
			return nil
		}
		targets, err := f.readCatalog(ctx, tx, scope, connector)
		if err != nil {
			return err
		}
		if !input.matches(targets) || state.Plan != nil && !input.matchesCatalogPlan(targets, *state.Plan) {
			result.Status, result.Plan = "ineligible", nil
			if targets.empty() {
				result.Status = "unavailable"
			}
			return nil
		}
		if state.Plan != nil && (state.Plan.projectReleaseBound() || state.Plan.runtimeInstallBound()) {
			if err := checkOperationVersion(ctx, tx, scope, connector, *state.Plan); err != nil {
				if !errors.Is(err, ErrConflict) {
					return err
				}
				result.Status, result.Plan = "ineligible", nil
			}
		}
		return nil
	})
	return result, err
}

func (f connectorPreflights[C, I]) readOwned(ctx context.Context, tx *sql.Tx, actor identity.Scope, connector, id string) (ConnectorPreflightState, I, error) {
	member, err := identity.NewStore(tx).AuthorizeProject(ctx, actor, identity.Manage)
	if err != nil {
		var empty I
		return ConnectorPreflightState{}, empty, err
	}
	var raw []byte
	state, err := scanConnectorPreflight(tx.QueryRowContext(ctx, `SELECT `+preflightColumns+`,p.input
		FROM `+f.table+` p JOIN cmp_local_connectors c USING (tenant_id,project_id,connector_id)
		WHERE `+preflightScope+` AND (p.id,p.requester,p.requester_revision)=($4,$5,$6)
		AND p.expires_at>statement_timestamp() AND c.revoked_at IS NULL`,
		actor.Tenant, actor.Project, connector, id, actor.Principal, member.Revision), &raw)
	var input I
	if err == nil {
		err = json.Unmarshal(raw, &input)
	}
	return state, input, err
}

func (f connectorPreflights[C, I]) submit(ctx context.Context, s Store, token string, scope identity.Scope, connector, id, fingerprint string) (Operation, error) {
	var result Operation
	err := dbutil.WithTransaction(ctx, s.db, nil, func(tx *sql.Tx) error {
		actor, err := identity.LockProjectAdmin(ctx, tx, token, scope)
		if err != nil {
			return err
		}
		state, input, err := f.readOwned(ctx, tx, actor, connector, id)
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
		targets, err := f.readCatalog(ctx, tx, scope, connector)
		if err != nil {
			return err
		}
		if !input.matchesCatalogPlan(targets, *state.Plan) {
			return ErrConflict
		}
		if manifest, ok := state.Plan.projectReleaseManifest(); ok {
			if err := checkProjectReleaseReferences(ctx, tx, scope, connector, manifest); err != nil {
				return err
			}
		}
		if state.Plan.retirementCatalogBound() {
			if err := checkGatewayProtectionDeadline(ctx, tx, *state.Plan); err != nil {
				return err
			}
		}
		if _, lnmp := state.Plan.nativeLNMPCatalogPlan(); lnmp || state.Plan.composeCatalogBound() || state.Plan.projectReleaseBound() || state.Plan.runtimeInstallBound() || state.Plan.Kind == siteCertificateBindingKind {
			if err := checkOperationVersion(ctx, tx, scope, connector, *state.Plan); err != nil {
				return err
			}
		}
		result, _, err = insertLocalOperation(ctx, tx, actor, connector, OperationInput{ID: id, Plan: *state.Plan})
		return err
	})
	return result, err
}

func scanConnectorPreflight(row interface{ Scan(...any) error }, extra ...any) (ConnectorPreflightState, error) {
	var result ConnectorPreflightState
	var raw []byte
	err := row.Scan(append([]any{&result.ID, &result.Status, &result.ExpiresAt, &raw}, extra...)...)
	if errors.Is(err, sql.ErrNoRows) {
		return ConnectorPreflightState{}, ErrMissing
	}
	if err == nil && raw != nil {
		err = json.Unmarshal(raw, &result.Plan)
	}
	return result, err
}

func (f connectorPreflights[C, I]) prune(ctx context.Context, tx *sql.Tx, tenant, project string) error {
	_, err := tx.ExecContext(ctx, `DELETE FROM `+f.table+` p WHERE (p.tenant_id,p.project_id)=($1,$2)
		AND (p.expires_at<=statement_timestamp() OR NOT `+preflightRequesterActive+`)`, tenant, project)
	return err
}

func PrunePodmanPreflights(ctx context.Context, tx *sql.Tx, tenant, project string) error {
	return podmanPreflights().prune(ctx, tx, tenant, project)
}
