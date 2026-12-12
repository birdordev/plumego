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

func (s Store) claimPodmanPreflight(ctx context.Context, token string, scope identity.Scope, connector string, targets PodmanTargets) (podmanPreflightClaim, error) {
	var result podmanPreflightClaim
	if !targets.valid() {
		return result, ErrInvalid
	}
	raw, err := json.Marshal(targets)
	if err != nil {
		return result, err
	}
	err = s.withAgent(ctx, token, scope, connector, func(tx *sql.Tx, _ identity.Scope) error {
		args := []any{scope.Tenant, scope.Project, connector, raw}
		if _, err := tx.ExecContext(ctx, `UPDATE cmp_local_connectors SET podman_targets=$4::jsonb,podman_targets_at=statement_timestamp()
			WHERE (tenant_id,project_id,connector_id)=($1,$2,$3)
			AND (podman_targets_at IS NULL OR podman_targets_at<statement_timestamp()-interval '15 seconds' OR podman_targets<>$4::jsonb)`, args...); err != nil {
			return err
		}
		lease := rand.Text()
		hash := sha256.Sum256([]byte(lease))
		var input []byte
		err := tx.QueryRowContext(ctx, `UPDATE cmp_local_podman_preflights p
			SET state='claimed',lease_hash=$5,lease_until=statement_timestamp()+interval '25 seconds'
			WHERE `+podmanPreflightScope+` AND p.id=(
				SELECT p.id FROM cmp_local_podman_preflights p WHERE `+podmanPreflightScope+`
				AND p.expires_at>statement_timestamp()+interval '20 seconds'
				AND (p.state='pending' OR p.state='claimed' AND p.lease_until<=statement_timestamp())
				AND jsonb_extract_path_text($4::jsonb,p.input->>'profile','generation')=p.input->>'generation'
				AND `+podmanRequesterActive+` ORDER BY p.expires_at,p.id LIMIT 1)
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

func (s Store) settlePodmanPreflight(ctx context.Context, token string, scope identity.Scope, connector, id string, receipt podmanPreflightReceipt) error {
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
		state, raw, err := readClaimedPodmanPreflight(ctx, tx, args)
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
			var current bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT FROM cmp_local_connectors
				WHERE (tenant_id,project_id,connector_id)=($1,$2,$3)
				AND jsonb_extract_path_text(podman_targets,$4::text,'generation')=$5)`,
				scope.Tenant, scope.Project, connector, raw.Profile, raw.Generation).Scan(&current); err != nil {
				return err
			}
			if !current {
				return ErrConflict
			}
		}
		var applied string
		err = tx.QueryRowContext(ctx, `UPDATE cmp_local_podman_preflights p SET state=$6,plan=$7::jsonb
			WHERE `+podmanPreflightScope+` AND p.id=$4 AND p.lease_hash=$5 AND p.lease_until>statement_timestamp()
			RETURNING id`, append(args, receipt.Status, plan)...).Scan(&applied)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrConflict
		}
		if err != nil {
			return err
		}
		return recordOperation(ctx, tx, actor, id, "local_podman_preflight_"+receipt.Status)
	})
}

func readClaimedPodmanPreflight(ctx context.Context, tx *sql.Tx, args []any) (PodmanPreflightState, PodmanPreflightInput, error) {
	var raw []byte
	state, err := scanPodmanPreflight(tx.QueryRowContext(ctx, `SELECT `+podmanPreflightColumns+`,p.input
		FROM cmp_local_podman_preflights p WHERE `+podmanPreflightScope+` AND p.id=$4 AND p.lease_hash=$5
		AND p.expires_at>statement_timestamp() AND `+podmanRequesterActive, args...), &raw)
	if errors.Is(err, ErrMissing) {
		return PodmanPreflightState{}, PodmanPreflightInput{}, ErrConflict
	}
	var input PodmanPreflightInput
	if err == nil {
		err = json.Unmarshal(raw, &input)
	}
	return state, input, err
}
