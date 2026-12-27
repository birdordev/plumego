package orders

import (
	"context"
	"database/sql"
	"errors"
)

type cancellation struct {
	org string
	id  int64
}

// An attempt records work, not exclusive ownership. Another process may
// deliver this event before the current attempt acknowledges it.
func nextCancellation(ctx context.Context, db *sql.DB) (cancellation, error) {
	var event cancellation
	err := db.QueryRowContext(ctx, `UPDATE cancellation_outbox SET attempts=attempts+1
        WHERE rowid=(SELECT rowid FROM cancellation_outbox WHERE delivered=0 ORDER BY rowid LIMIT 1)
        RETURNING org,id`).Scan(&event.org, &event.id)
	return event, err
}

// The receipt commits independently of the acknowledgement.
func (e cancellation) receive(ctx context.Context, db *sql.DB) error {
	_, err := db.ExecContext(ctx, `INSERT INTO cancellation_receipts(org,id)
        VALUES(?,?) ON CONFLICT(org,id) DO NOTHING`, e.org, e.id)
	return err
}

func (e cancellation) deliver(ctx context.Context, db *sql.DB) error {
	if err := e.receive(ctx, db); err != nil {
		return err
	}
	_, err := db.ExecContext(ctx, "UPDATE cancellation_outbox SET delivered=1 WHERE org=? AND id=? AND delivered=0", e.org, e.id)
	return err
}

func dispatchCancellation(ctx context.Context, db *sql.DB) error {
	event, err := nextCancellation(ctx, db)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return event.deliver(ctx, db)
}
