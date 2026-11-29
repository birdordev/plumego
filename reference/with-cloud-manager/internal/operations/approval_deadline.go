package operations

import (
	"context"
	"database/sql"
	"errors"

	"github.com/birdordev/plumego/x/messaging/mq"
)

const ApprovalDeadlineMigration = "0195_operation_approval_deadlines"
const approvalExpired = "approval_expired"

var ErrApprovalExpired = errors.New("operation approval deadline expired")

func checkApprovalDeadline(ctx context.Context, tx *sql.Tx, id string) error {
	var expired bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM cmp_operation_approval_deadlines
		WHERE operation_id=$1 AND expires_at<=clock_timestamp())`, id).Scan(&expired)
	if err == nil && expired {
		return ErrApprovalExpired
	}
	return err
}

func isApprovalDeadlineError(err error) bool {
	var state interface{ SQLState() string }
	return errors.As(err, &state) && state.SQLState() == "PT410"
}

func ExpireProjectApprovals(ctx context.Context, tx *sql.Tx, tenant, project string) error {
	ids, err := lockExpiredApprovals(ctx, tx, tenant, project)
	if err != nil {
		return err
	}
	for _, id := range ids {
		err := writeTransition(ctx, tx, id, "awaiting_approval", "failed", approvalExpired, "")
		if errors.Is(err, mq.ErrLeaseLost) {
			continue
		}
		if err != nil {
			return err
		}
		if err := auditPreDispatchEnd(ctx, tx, id, tenant, approvalExpired, ""); err != nil {
			return err
		}
	}
	return nil
}

func lockExpiredApprovals(ctx context.Context, tx *sql.Tx, tenant, project string) (ids []string, retErr error) {
	const batchSize = 50
	rows, err := tx.QueryContext(ctx, `SELECT d.operation_id
		FROM cmp_operation_approval_deadlines AS d JOIN cmp_instance_operations AS o USING (operation_id)
		WHERE (d.tenant_id,d.project_id)=($1,$2) AND d.pending AND d.expires_at<=statement_timestamp()
		  AND o.status='awaiting_approval' AND EXISTS (SELECT 1 FROM cmp_operation_recovery_fence AS f
			WHERE f.singleton AND (f.cutoff_at IS NULL OR o.created_at>f.cutoff_at))
		ORDER BY d.expires_at,d.operation_id LIMIT $3 FOR UPDATE OF o SKIP LOCKED`, tenant, project, batchSize)
	if err != nil {
		return nil, err
	}
	defer func() { retErr = errors.Join(retErr, rows.Close()) }()
	ids = make([]string, 0, batchSize)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}
