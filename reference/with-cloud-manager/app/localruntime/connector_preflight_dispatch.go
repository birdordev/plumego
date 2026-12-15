package localruntime

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"

	"with-cloud-manager/internal/identity"
)

func (f connectorPreflights[C, I]) publishCatalog(ctx context.Context, tx *sql.Tx, scope identity.Scope, connector string, raw []byte) error {
	_, err := tx.ExecContext(ctx, `UPDATE cmp_local_connectors SET `+f.catalog+`=$4::jsonb,`+f.catalog+`_at=statement_timestamp()
		WHERE (tenant_id,project_id,connector_id)=($1,$2,$3)
		AND (`+f.catalog+`_at IS NULL OR `+f.catalog+`_at<statement_timestamp()-interval '15 seconds' OR `+f.catalog+`<>$4::jsonb)`,
		scope.Tenant, scope.Project, connector, raw)
	return err
}

func (f connectorPreflights[C, I]) claim(ctx context.Context, s Store, token string, scope identity.Scope, connector string, targets C) (connectorPreflightClaim[I], error) {
	var result connectorPreflightClaim[I]
	if !targets.valid() {
		return result, ErrInvalid
	}
	raw, err := json.Marshal(targets)
	if err != nil {
		return result, err
	}
	eligible := `jsonb_extract_path_text($4::jsonb,p.input->>'profile','generation')=p.input->>'generation'`
	var aliases []byte
	if f.claimAliases != nil {
		aliases, err = json.Marshal(f.claimAliases(targets))
		if err != nil {
			return result, err
		}
		eligible = `(` + eligible + ` OR ($6::jsonb->(p.input->>'profile')) ? (p.input->>'generation'))`
	}
	err = s.withAgent(ctx, token, scope, connector, func(tx *sql.Tx, _ identity.Scope) error {
		args := []any{scope.Tenant, scope.Project, connector, raw}
		if err := f.publishCatalog(ctx, tx, scope, connector, raw); err != nil {
			return err
		}
		lease := rand.Text()
		hash := sha256.Sum256([]byte(lease))
		args = append(args, hash[:])
		if aliases != nil {
			args = append(args, aliases)
		}
		var input []byte
		err := tx.QueryRowContext(ctx, `UPDATE `+f.table+` p
			SET state='claimed',lease_hash=$5,lease_until=LEAST(p.expires_at,statement_timestamp()+interval '25 seconds')
			WHERE `+preflightScope+` AND p.id=(
				SELECT p.id FROM `+f.table+` p WHERE `+preflightScope+`
				AND p.expires_at>statement_timestamp()+interval '20 seconds'
				AND (p.state='pending' OR p.state='claimed' AND p.lease_until<=statement_timestamp())
				AND `+eligible+`
				AND `+preflightRequesterActive+` ORDER BY p.expires_at,p.id LIMIT 1 FOR UPDATE SKIP LOCKED)
			RETURNING p.input`, args...).Scan(&input)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		result.Lease = lease
		return json.Unmarshal(input, &result.Work)
	})
	return result, err
}

func (f connectorPreflights[C, I]) settle(ctx context.Context, s Store, token string, scope identity.Scope, connector, id string, receipt connectorPreflightReceipt) error {
	if !receipt.valid() {
		return ErrInvalid
	}
	hash := sha256.Sum256([]byte(receipt.Lease))
	var plan []byte
	if receipt.Plan != nil {
		var err error
		plan, err = json.Marshal(receipt.Plan)
		if err != nil {
			return err
		}
	}
	return s.withAgent(ctx, token, scope, connector, func(tx *sql.Tx, actor identity.Scope) error {
		args := []any{scope.Tenant, scope.Project, connector, id, hash[:]}
		state, raw, err := f.readClaimed(ctx, tx, args)
		if err != nil {
			return err
		}
		if receipt.Plan != nil && !raw.matchesPlan(*receipt.Plan) {
			return ErrConflict
		}
		if state.Status != "claimed" {
			if state.Status == receipt.Status && (state.Plan == nil && receipt.Plan == nil ||
				state.Plan != nil && receipt.Plan != nil && *state.Plan == *receipt.Plan) {
				return nil
			}
			return ErrConflict
		}
		if receipt.Plan != nil {
			targets, err := f.readCatalog(ctx, tx, scope, connector)
			if err != nil {
				return err
			}
			if !raw.matchesCatalogPlan(targets, *receipt.Plan) {
				return ErrConflict
			}
			if manifest, ok := receipt.Plan.projectReleaseManifest(); ok {
				if err := checkProjectReleaseReferences(ctx, tx, scope, connector, manifest); err != nil {
					return err
				}
			}
		}
		var applied string
		err = tx.QueryRowContext(ctx, `UPDATE `+f.table+` p SET state=$6,plan=$7::jsonb,
			expires_at=CASE WHEN $8 AND $6='ready' THEN statement_timestamp()+interval '3 minutes' ELSE p.expires_at END
			WHERE `+preflightScope+` AND p.id=$4 AND p.state='claimed' AND p.lease_hash=$5 AND p.lease_until>statement_timestamp()
			RETURNING id`, append(args, receipt.Status, plan, f.renewable)...).Scan(&applied)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrConflict
		}
		if err != nil {
			return err
		}
		return recordOperation(ctx, tx, actor, connector, id, f.events+receipt.Status)
	})
}

func (f connectorPreflights[C, I]) renew(ctx context.Context, s Store, token string, scope identity.Scope, connector, id, lease string, targets C) error {
	if !f.renewable || !validConnectorPreflightLease(lease) || !targets.valid() {
		return ErrInvalid
	}
	raw, err := json.Marshal(targets)
	if err != nil {
		return err
	}
	hash := sha256.Sum256([]byte(lease))
	return s.withAgent(ctx, token, scope, connector, func(tx *sql.Tx, _ identity.Scope) error {
		args := []any{scope.Tenant, scope.Project, connector, id, hash[:]}
		state, input, err := f.readClaimed(ctx, tx, args)
		if err != nil {
			return err
		}
		if state.Status != "claimed" || !input.matches(targets) {
			return ErrConflict
		}
		if err := f.publishCatalog(ctx, tx, scope, connector, raw); err != nil {
			return err
		}
		var applied string
		err = tx.QueryRowContext(ctx, `UPDATE `+f.table+` p
			SET lease_until=LEAST(p.expires_at,statement_timestamp()+interval '25 seconds')
			WHERE `+preflightScope+` AND p.id=$4 AND p.state='claimed' AND p.lease_hash=$5
			AND p.lease_until>statement_timestamp() AND p.expires_at>statement_timestamp() AND `+preflightRequesterActive+`
			RETURNING id`, args...).Scan(&applied)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrConflict
		}
		return err
	})
}

func (f connectorPreflights[C, I]) readClaimed(ctx context.Context, tx *sql.Tx, args []any) (ConnectorPreflightState, I, error) {
	var raw []byte
	state, err := scanConnectorPreflight(tx.QueryRowContext(ctx, `SELECT `+preflightColumns+`,p.input
		FROM `+f.table+` p WHERE `+preflightScope+` AND p.id=$4 AND p.lease_hash=$5
		AND p.expires_at>statement_timestamp() AND `+preflightRequesterActive, args...), &raw)
	if errors.Is(err, ErrMissing) {
		var empty I
		return ConnectorPreflightState{}, empty, ErrConflict
	}
	var input I
	if err == nil {
		err = json.Unmarshal(raw, &input)
	}
	return state, input, err
}
