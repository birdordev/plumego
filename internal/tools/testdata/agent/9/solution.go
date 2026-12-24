package orders

import (
	"context"
)

func (s Service) UpgradeAudit(ctx context.Context) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var n int
	if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM pragma_table_info('cancellation_audit') WHERE name='at_time'").Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		if _, err = tx.ExecContext(ctx, "ALTER TABLE cancellation_audit ADD COLUMN at_time TEXT"); err != nil {
			return err
		}
	}
	if _, err = tx.ExecContext(ctx, "UPDATE cancellation_audit SET at_time=CURRENT_TIMESTAMP WHERE at_time IS NULL"); err != nil {
		return err
	}
	return tx.Commit()
}
