package orders

import (
	"context"
	"database/sql"
	"errors"
)

// The worker is trusted to read the queue across tenants. No request supplies
// the delivery key. An order can be cancelled only once per organization.
func dispatchCancellation(ctx context.Context, db *sql.DB) error {
	var org string
	var id int64
	err := db.QueryRowContext(ctx, `UPDATE cancellation_outbox SET attempts=attempts+1
        WHERE rowid=(SELECT rowid FROM cancellation_outbox WHERE delivered=0 ORDER BY rowid LIMIT 1)
        RETURNING org,id`).Scan(&org, &id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}

	// Persist the consumer effect independently of the acknowledgement. A
	// crash here permits redelivery without issuing another receipt.
	if _, err := db.ExecContext(ctx, `INSERT INTO cancellation_receipts(org,id)
        VALUES(?,?) ON CONFLICT(org,id) DO NOTHING`, org, id); err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, "UPDATE cancellation_outbox SET delivered=1 WHERE org=? AND id=? AND delivered=0", org, id)
	return err
}
