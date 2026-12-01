package inventory

import (
	"context"
	"database/sql"
	"errors"
)

var ErrSnapshotExportBusy = errors.New("inventory snapshot export is busy")

// admitSnapshotExport 在当前只读事务内取得租户名额，事务结束时自动释放。
func admitSnapshotExport(ctx context.Context, tx *sql.Tx, tenant string) error {
	var acquired bool
	err := tx.QueryRowContext(ctx, `SELECT pg_try_advisory_xact_lock(hashtextextended(
		jsonb_build_array('cloud-manager inventory snapshot export v1',current_schema()::text,$1::text)::text,0))`, tenant).Scan(&acquired)
	if err == nil && !acquired {
		return ErrSnapshotExportBusy
	}
	return err
}
