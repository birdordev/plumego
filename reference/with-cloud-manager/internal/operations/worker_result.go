package operations

import (
	"context"
	"database/sql"

	"github.com/birdordev/plumego/x/messaging/mq"

	"with-cloud-manager/internal/pgretry"
)

type workerResult struct {
	status, reason, requestID string
}

// recordWorkerResult 只重试已取得的结果，不重复执行厂商请求。
func (s Store) recordWorkerResult(ctx context.Context, task mq.Task, result workerResult, write func(context.Context, *sql.Tx) error) error {
	ctx, cancel := context.WithTimeout(ctx, accountingTimeout)
	defer cancel()
	checkCommitted := false
	return pgretry.Retry(ctx, func(ctx context.Context) error {
		err := s.withLease(ctx, task, func(tx *sql.Tx) error {
			if checkCommitted {
				// COMMIT 的响应可能丢失。原租约下已有相同结果时直接采用账本记录。
				var recorded bool
				err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT FROM cmp_instance_operations
					WHERE (operation_id,tenant_id,status,outcome_reason)=($1,$2,$3,$4)
					  AND ($5='' OR provider_request_id=$5))`,
					task.ID, task.TenantID, result.status, result.reason, result.requestID).Scan(&recorded)
				if err != nil || recorded {
					return err
				}
			}
			return write(ctx, tx)
		})
		checkCommitted = true
		return err
	})
}
