package orders

import (
	"context"
	"database/sql"
	"errors"
)

func (s Service) Submit(ctx context.Context, org string, id int) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "CREATE TABLE IF NOT EXISTS outbox(org TEXT,id INTEGER,PRIMARY KEY(org,id))"); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO orders VALUES(?,?,'open')", org, id); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO outbox VALUES(?,?)", org, id); err != nil {
		return err
	}
	return tx.Commit()
}
func (s Service) Deliver(ctx context.Context, send func(string, int) error) error {
	var org string
	var id int
	err := s.DB.QueryRowContext(ctx, "SELECT org,id FROM outbox ORDER BY rowid LIMIT 1").Scan(&org, &id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if err = send(org, id); err != nil {
		return err
	}
	_, err = s.DB.ExecContext(ctx, "DELETE FROM outbox WHERE org=? AND id=?", org, id)
	return err
}
