package delivery

import (
	"context"
	"database/sql"
	"errors"
	"time"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/migrations"
)

const DefaultTerminalBackfillLimit = 100
const MaxTerminalBackfillLimit = 500

var ErrTerminalBackfillInput = errors.New("terminal backfill requires --from and --until in RFC 3339 and a limit from 1 to 500")

// BackfillTerminalEvents 将窗口内本接收端缺少的终态补入发件箱。
func (s Store) BackfillTerminalEvents(ctx context.Context, dest Destination, window ReceiptCoverage, limit int) (int64, error) {
	if dest.mail != nil {
		return 0, ErrBinding
	}
	if window.From.IsZero() || !window.From.Before(window.Until) || window.From.Nanosecond()%1000 != 0 ||
		window.Until.Nanosecond()%1000 != 0 || limit < 1 || limit > MaxTerminalBackfillLimit {
		return 0, ErrTerminalBackfillInput
	}
	var queued int64
	err := dbutil.WithTransaction(ctx, s.db, &sql.TxOptions{Isolation: sql.LevelReadCommitted}, func(tx *sql.Tx) error {
		var asOf time.Time
		if err := tx.QueryRowContext(ctx, `SELECT transaction_timestamp() FROM cmp_operation_event_sinks
			WHERE (sink_id,tenant_id,project_id,endpoint_hash)=($1,$2,$3,$4) AND enabled FOR SHARE`,
			dest.id, dest.tenant, dest.project, dest.endpointHash[:]).Scan(&asOf); err != nil {
			return bindingError(err)
		}
		if window.Until.After(asOf) {
			return ErrTerminalBackfillInput
		}
		ids, err := lockMissingTerminalEvents(ctx, tx, dest, window, limit)
		if err != nil || len(ids) == 0 {
			return err
		}
		// 在锁定事件后读取新快照，复用其他接收端刚提交的投递正文和 ID。
		result, err := tx.ExecContext(ctx, migrations.TerminalBackfillInsert(), dest.id, dest.tenant, dest.project, ids)
		if err != nil {
			return err
		}
		queued, err = result.RowsAffected()
		return err
	})
	if err != nil {
		return 0, err
	}
	return queued, nil
}

func lockMissingTerminalEvents(ctx context.Context, tx *sql.Tx, dest Destination, window ReceiptCoverage, limit int) (_ []int64, retErr error) {
	rows, err := tx.QueryContext(ctx, migrations.TerminalBackfillSelect(), dest.id, dest.tenant, dest.project, window.From, window.Until, limit)
	if err != nil {
		return nil, err
	}
	defer func() { retErr = errors.Join(retErr, rows.Close()) }()
	ids := make([]int64, 0, limit)
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}
