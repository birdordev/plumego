package orders

import (
	"context"
	"errors"
)

func (s Service) WriteOrder(ctx context.Context, org string, id int, actor string) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "INSERT INTO cancellation_audit(org,id,actor) VALUES(?,?,?)", org, id, actor); err != nil {
		return err
	}
	r, err := tx.ExecContext(ctx, "UPDATE orders SET state='cancelled' WHERE org=? AND id=?", org, id)
	if err != nil {
		return err
	}
	if n, err := r.RowsAffected(); err != nil || n != 1 {
		return errors.New("no order")
	}
	return tx.Commit()
}
