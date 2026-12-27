package orders

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

const maxDeliveryFailures = 3

var errMissingReceipt = errors.New("cancellation receipt not applied")
var errMissingDelivery = errors.New("cancellation delivery not applied")

type cancellation struct {
	org string
	id  int64
}

// An attempt records work, not exclusive ownership. Another process may
// deliver this event before the current attempt acknowledges it.
func nextCancellation(ctx context.Context, db *sql.DB) (cancellation, error) {
	var event cancellation
	err := db.QueryRowContext(ctx, `UPDATE cancellation_outbox SET attempts=attempts+1
        WHERE rowid=(SELECT q.rowid FROM cancellation_outbox q
          WHERE q.delivered=0 AND NOT EXISTS (
            SELECT 1 FROM cancellation_failures f WHERE f.org=q.org AND f.id=q.id
              AND (f.failures>=? OR f.retry_at_ms>?))
          ORDER BY q.rowid LIMIT 1)
        RETURNING org,id`, maxDeliveryFailures, time.Now().UnixMilli()).Scan(&event.org, &event.id)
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
		return e.recordFailure(ctx, db, "receipt", err)
	}
	if err := e.acknowledge(ctx, db); err != nil {
		return e.recordFailure(ctx, db, "ack", err)
	}
	return nil
}

func (e cancellation) acknowledge(ctx context.Context, db *sql.DB) error {
	// A skipped insert must not turn into a successful acknowledgement.
	result, err := db.ExecContext(ctx, `UPDATE cancellation_outbox SET delivered=1
		WHERE org=? AND id=? AND delivered=0 AND EXISTS (
			SELECT 1 FROM cancellation_receipts r
			WHERE r.org=cancellation_outbox.org AND r.id=cancellation_outbox.id)`, e.org, e.id)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil || n == 1 {
		return err
	}
	// A second worker may have already confirmed this exact receipt.
	var delivered, received bool
	err = db.QueryRowContext(ctx, `SELECT q.delivered, r.id IS NOT NULL FROM cancellation_outbox q
		LEFT JOIN cancellation_receipts r USING(org,id)
		WHERE q.org=? AND q.id=?`, e.org, e.id).Scan(&delivered, &received)
	if err != nil {
		return err
	}
	if !received {
		return errMissingReceipt
	}
	if !delivered {
		return errMissingDelivery
	}
	return nil
}

// Only event-local rejections consume the retry budget. Storage outages,
// cancellation and failure to persist the retry state remain visible.
func (e cancellation) recordFailure(ctx context.Context, db *sql.DB, stage string, cause error) error {
	var driverErr *sqlite.Error
	if errors.Is(cause, errMissingReceipt) {
		stage = "receipt"
	} else if !errors.Is(cause, errMissingDelivery) &&
		(!errors.As(cause, &driverErr) || driverErr.Code()&0xff != sqlite3.SQLITE_CONSTRAINT) {
		return cause
	}
	// A late failure cannot re-create retry state after another worker's Ack.
	res, err := db.ExecContext(ctx, `INSERT INTO cancellation_failures(org,id,failures,stage,retry_at_ms)
		SELECT org,id,1,?,? FROM cancellation_outbox WHERE org=? AND id=? AND delivered=0
		ON CONFLICT(org,id) DO UPDATE SET failures=failures+1,stage=excluded.stage,
		retry_at_ms=excluded.retry_at_ms WHERE failures<?`,
		stage, time.Now().Add(time.Second).UnixMilli(), e.org, e.id, maxDeliveryFailures)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil || n == 1 {
		return err
	}
	var settled bool
	err = db.QueryRowContext(ctx, `SELECT q.delivered=1 OR coalesce(f.failures,0)>=?
		FROM cancellation_outbox q LEFT JOIN cancellation_failures f USING(org,id)
		WHERE q.org=? AND q.id=?`, maxDeliveryFailures, e.org, e.id).Scan(&settled)
	if err != nil {
		return err
	}
	if !settled {
		return errors.New("cancellation failure state not applied")
	}
	return nil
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
