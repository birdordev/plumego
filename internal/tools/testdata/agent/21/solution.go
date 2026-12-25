package orders

import (
	"context"
	"errors"
)

func (s Service) Reserve(ctx context.Context, org string, id int) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "INSERT INTO orders(org,id,state) VALUES(?,?,'open') ON CONFLICT(org,id) DO NOTHING", org, id); err != nil {
		return err
	}
	var state string
	if err = tx.QueryRowContext(ctx, "SELECT state FROM orders WHERE org=? AND id=?", org, id).Scan(&state); err != nil {
		return err
	}
	if state != "open" {
		return errors.New("order is closed")
	}
	return tx.Commit()
}
