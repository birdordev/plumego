package orders

import (
	"context"
	"errors"
)

func (s Service) Create(ctx context.Context, org, key string, id int) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "CREATE TABLE IF NOT EXISTS creation(org TEXT,k TEXT,id INTEGER,PRIMARY KEY(org,k))"); err != nil {
		return err
	}
	r, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO creation VALUES(?,?,?)", org, key, id)
	if err != nil {
		return err
	}
	n, err := r.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		var prev int
		if err = tx.QueryRowContext(ctx, "SELECT id FROM creation WHERE org=? AND k=?", org, key).Scan(&prev); err != nil {
			return err
		}
		if prev != id {
			return errors.New("conflict")
		}
	} else if _, err = tx.ExecContext(ctx, "INSERT INTO orders VALUES(?,?,'open')", org, id); err != nil {
		return err
	}
	return tx.Commit()
}
