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

func (f connectorPreflights[C, I]) claim(ctx context.Context, s Store, token string, scope identity.Scope, connector string, targets C) (connectorPreflightClaim[I], error) {
	var result connectorPreflightClaim[I]
	if !targets.valid() {
		return result, ErrInvalid
	}
	raw, err := json.Marshal(targets)
	if err != nil {
		return result, err
	}
	err = s.withAgent(ctx, token, scope, connector, func(tx *sql.Tx, _ identity.Scope) error {
		args := []any{scope.Tenant, scope.Project, connector, raw}
		if _, err := tx.ExecContext(ctx, `UPDATE cmp_local_connectors SET `+f.catalog+`=$4::jsonb,`+f.catalog+`_at=statement_timestamp()
			WHERE (tenant_id,project_id,connector_id)=($1,$2,$3)
			AND (`+f.catalog+`_at IS NULL OR `+f.catalog+`_at<statement_timestamp()-interval '15 seconds' OR `+f.catalog+`<>$4::jsonb)`, args...); err != nil {
			return err
		}
		lease := rand.Text()
		hash := sha256.Sum256([]byte(lease))
		var input []byte
		err := tx.QueryRowContext(ctx, `UPDATE `+f.table+` p
			SET state='claimed',lease_hash=$5,lease_until=statement_timestamp()+interval '25 seconds'
			WHERE `+preflightScope+` AND p.id=(
				SELECT p.id FROM `+f.table+` p WHERE `+preflightScope+`
				AND p.expires_at>statement_timestamp()+interval '20 seconds'
				AND (p.state='pending' OR p.state='claimed' AND p.lease_until<=statement_timestamp())
				AND jsonb_extract_path_text($4::jsonb,p.input->>'profile','generation')=p.input->>'generation'
				AND `+preflightRequesterActive+` ORDER BY p.expires_at,p.id LIMIT 1 FOR UPDATE SKIP LOCKED)
			RETURNING p.input`, append(args, hash[:])...).Scan(&input)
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
		}
		var applied string
		err = tx.QueryRowContext(ctx, `UPDATE `+f.table+` p SET state=$6,plan=$7::jsonb
			WHERE `+preflightScope+` AND p.id=$4 AND p.state='claimed' AND p.lease_hash=$5 AND p.lease_until>statement_timestamp()
			RETURNING id`, append(args, receipt.Status, plan)...).Scan(&applied)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrConflict
		}
		if err != nil {
			return err
		}
		return recordOperation(ctx, tx, actor, id, f.events+receipt.Status)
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
