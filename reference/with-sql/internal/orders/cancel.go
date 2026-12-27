package orders

import (
	"context"
	"database/sql"
	"errors"
	"net/http"

	"github.com/birdordev/plumego/core"
)

func (s Service) RegisterCancellation(app *core.App) error {
	if s.DB == nil || s.Identify == nil {
		return errors.New("orders require storage and authentication")
	}
	return app.Post("/orgs/:org/orders/:id/cancel", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { s.handle(w, r, false, cancel) }))
}

func cancel(ctx context.Context, tx *sql.Tx, org string, id int64, actor string) error {
	updated, err := tx.ExecContext(ctx, "UPDATE orders SET state='cancelled' WHERE org=? AND id=? AND state='open'", org, id)
	if err != nil {
		return err
	}
	n, err := updated.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return errors.New("order changed during cancellation")
	}
	_, err = tx.ExecContext(ctx, "INSERT INTO cancellation_audit(org,id,actor) VALUES(?,?,?)", org, id, actor)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, "INSERT INTO cancellation_outbox(org,id) VALUES(?,?)", org, id)
	return err
}
