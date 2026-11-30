package pgstandby

import (
	"context"
	"database/sql"
	"errors"
)

var ErrPrimaryRequired = errors.New("PostgreSQL primary is required")

// RequirePrimary 在同一事务的首条快照查询之前通过 SHOW 验证数据库角色。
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
