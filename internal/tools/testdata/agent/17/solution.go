package orders

import (
	"context"
	"database/sql"
)

func (s Service) Receive(ctx context.Context, org, key string, apply func(*sql.Tx) error) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "CREATE TABLE IF NOT EXISTS receipts(org TEXT,k TEXT,PRIMARY KEY(org,k))"); err != nil {
		return err
	}
	r, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO receipts VALUES(?,?)", org, key)
	if err != nil {
		return err
	}
	n, err := r.RowsAffected()
	if err != nil {
		return err
	}
	if n == 1 {
		if err = apply(tx); err != nil {
			return err
		}
	}
	return tx.Commit()
}
