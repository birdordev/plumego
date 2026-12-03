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
		if err := RequirePrimary(ctx, tx); err != nil {
			return err
		}
		return read(tx)
	})
}

// RequirePrimary 在调用方事务的首条快照查询前确认数据库角色。
func RequirePrimary(ctx context.Context, tx *sql.Tx) error {
	var standby string
	if err := tx.QueryRowContext(ctx, "SHOW in_hot_standby").Scan(&standby); err != nil {
		return err
	}
	if standby != "off" {
		return ErrPrimaryRequired
	}
	return nil
}
