package localruntime

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/provider"
)

func (s Store) claimProjectLog(ctx context.Context, token string, scope identity.Scope, connector string) (projectLogClaim, error) {
	var claim projectLogClaim
	err := s.withAgent(ctx, token, scope, connector, func(tx *sql.Tx, _ identity.Scope) error {
		lease := rand.Text()
		record, err := scanProjectLog(tx.QueryRowContext(ctx, `WITH next AS (
			SELECT id FROM cmp_local_project_logs l WHERE`+projectLogKey+`
				AND expires_at>statement_timestamp() AND `+projectLogRequesterActive+`
				AND (status='pending' OR status='claimed' AND lease_until<=statement_timestamp())
				ORDER BY expires_at,id LIMIT 1 FOR UPDATE SKIP LOCKED)
			UPDATE cmp_local_project_logs AS l SET status='claimed',lease=$4,lease_until=statement_timestamp()+interval '25 seconds'
			FROM next WHERE`+projectLogKey+` AND l.id=next.id RETURNING `+projectLogColumns, scope.Tenant, scope.Project, connector, lease))
		if errors.Is(err, ErrMissing) {
			return nil
		}
		if err == nil {
			claim = projectLogClaim{Work: &record, Lease: lease}
		}
		return err
	})
	return claim, err
}

func (s Store) publishProjectLog(ctx context.Context, token string, scope identity.Scope, connector, id string, r projectLogReceipt) error {
	if !r.valid(time.Now()) {
		return ErrInvalid
	}
	var result *string
	if r.Status == "ready" {
		if r.Lines == nil {
			r.Lines = []provider.DiagnosticLine{}
		}
		raw, err := json.Marshal(r.Lines)
		if err != nil {
			return err
		}
		value := string(raw)
		result = &value
	}
	return s.withAgent(ctx, token, scope, connector, func(tx *sql.Tx, actor identity.Scope) error {
		args := []any{scope.Tenant, scope.Project, connector, id, r.Lease}
		record, err := scanProjectLog(tx.QueryRowContext(ctx, `SELECT `+projectLogColumns+` FROM cmp_local_project_logs l WHERE`+projectLogKey+
			` AND id=$4 AND lease=$5 AND expires_at>statement_timestamp() AND `+projectLogRequesterActive+` FOR UPDATE OF l`, args...))
		if errors.Is(err, ErrMissing) {
			return ErrConflict
		}
		if err != nil {
			return err
		}
		args = append(args, r.Status, result)
		if record.Status == "ready" || record.Status == "unavailable" {
			var replay bool
			err := tx.QueryRowContext(ctx, `SELECT status=$6 AND result IS NOT DISTINCT FROM $7::jsonb FROM cmp_local_project_logs l
				WHERE`+projectLogKey+` AND id=$4 AND lease=$5`, args...).Scan(&replay)
			if err == nil && !replay {
				return ErrConflict
			}
			return err
		}
		if r.Status == "ready" {
			current, err := currentProjectLog(ctx, tx, scope, connector, record.Name)
			if err != nil || current.Revision != record.Revision || current.Version != record.Version {
				return errors.Join(ErrConflict, err)
			}
		}
		updated, err := tx.ExecContext(ctx, `UPDATE cmp_local_project_logs l SET status=$6,result=$7::jsonb
			WHERE`+projectLogKey+` AND id=$4 AND lease=$5 AND status='claimed'
			AND lease_until>statement_timestamp() AND expires_at>statement_timestamp() AND `+projectLogRequesterActive, args...)
		if err != nil {
			return err
		}
		n, err := updated.RowsAffected()
		if err != nil || n != 1 {
			return errors.Join(ErrConflict, err)
		}
		return auditProjectLog(ctx, tx, actor, connector, record, "project_log_"+r.Status)
	})
}
