package pgstandby

import (
	"context"
	"database/sql"
	"errors"

	dbutil "github.com/birdordev/plumego/store/db"
)

var ErrPrimaryRequired = errors.New("PostgreSQL primary is required")

// WithPrimaryRead 在同一只读、可重复读事务中确认主库角色并获取数据。
func WithPrimaryRead(ctx context.Context, db *sql.DB, read func(*sql.Tx) error) error {
	return dbutil.WithTransaction(ctx, db, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead}, func(tx *sql.Tx) error {
		// SHOW 在首条快照查询之前完成角色确认。
		var standby string
		if err := tx.QueryRowContext(ctx, "SHOW in_hot_standby").Scan(&standby); err != nil {
			return err
		}
		if standby != "off" {
			return ErrPrimaryRequired
		}
		return read(tx)
	})
}
