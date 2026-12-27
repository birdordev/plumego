package orders

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/birdordev/plumego/contract"
	"github.com/birdordev/plumego/core"
	"github.com/birdordev/plumego/router"
)

func MigrateJobs(ctx context.Context, db *sql.DB) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.ExecContext(ctx, `
 CREATE TABLE IF NOT EXISTS order_jobs (
 org TEXT NOT NULL, id INTEGER NOT NULL, status TEXT NOT NULL DEFAULT 'queued',
 attempt INTEGER NOT NULL DEFAULT 0, expiry INTEGER NOT NULL DEFAULT 0,
 receipt TEXT NOT NULL DEFAULT '', PRIMARY KEY(org,id));
 CREATE TRIGGER IF NOT EXISTS cancel_order_job AFTER UPDATE OF state ON orders
 WHEN NEW.state='cancelled' BEGIN
 UPDATE order_jobs SET status='cancelled' WHERE org=NEW.org AND id=NEW.id AND status IN ('queued','running');
 END;`)
	if err != nil {
		return err
	}
	return tx.Commit()
}

func (s Service) RegisterJobs(app *core.App) error {
	if s.DB == nil || s.Identify == nil {
		return errors.New("orders require storage and authentication")
	}
	const path = "/orgs/:org/orders/:id/job"
	if err := app.Post(path, http.HandlerFunc(s.job)); err != nil {
		return err
	}
	return app.Get(path, http.HandlerFunc(s.job))
}

func (s Service) job(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.Identify(r)
	if !ok || actor == "" {
		fail(w, r, contract.TypeUnauthorized)
		return
	}
	org := router.Param(r, "org")
	id, err := strconv.ParseInt(router.Param(r, "id"), 10, 64)
	if err != nil || id < 1 {
		fail(w, r, contract.TypeBadRequest)
		return
	}
	ctx := r.Context()
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		fail(w, r, contract.TypeInternal)
		return
	}
	defer tx.Rollback()
	var role, status, receipt string
	var attempt int
	err = tx.QueryRowContext(ctx, "SELECT role FROM order_members WHERE org=? AND actor=?", org, actor).Scan(&role)
	if errors.Is(err, sql.ErrNoRows) {
		fail(w, r, contract.TypeNotFound)
		return
	}
	if err != nil {
		fail(w, r, contract.TypeInternal)
		return
	}
	if r.Method == http.MethodPost {
		if role != "operator" {
			fail(w, r, contract.TypeForbidden)
			return
		}
		_, err = tx.ExecContext(ctx, "INSERT INTO orders VALUES(?,?,'open') ON CONFLICT DO NOTHING", org, id)
		if err == nil {
			_, err = tx.ExecContext(ctx, "INSERT INTO order_jobs(org,id) SELECT org,id FROM orders WHERE org=? AND id=? AND state='open' ON CONFLICT DO NOTHING", org, id)
		}
		if err != nil {
			fail(w, r, contract.TypeInternal)
			return
		}
	}
	err = tx.QueryRowContext(ctx, "SELECT status,attempt,receipt FROM order_jobs WHERE org=? AND id=?", org, id).Scan(&status, &attempt, &receipt)
	if errors.Is(err, sql.ErrNoRows) {
		if r.Method == http.MethodPost {
			fail(w, r, contract.TypeConflict)
		} else {
			fail(w, r, contract.TypeNotFound)
		}
		return
	}
	if err != nil || tx.Commit() != nil {
		fail(w, r, contract.TypeInternal)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	_ = contract.WriteResponse(w, r, http.StatusOK, map[string]any{"status": status, "attempt": attempt, "receipt": receipt}, nil)
}

type lease struct {
	org         string
	id, attempt int64
}

func claim(ctx context.Context, db *sql.DB, now int64) (lease, error) {
	var l lease
	_, err := db.ExecContext(ctx, "UPDATE order_jobs SET status='dead' WHERE status='running' AND expiry<=? AND attempt>=3", now)
	if err != nil {
		return l, err
	}
	err = db.QueryRowContext(ctx, `UPDATE order_jobs SET status='running',attempt=attempt+1,expiry=?
 WHERE rowid=(SELECT rowid FROM order_jobs WHERE attempt<3 AND
 (status='queued' OR (status='running' AND expiry<=?)) ORDER BY rowid LIMIT 1)
 RETURNING org,id,attempt`, now+30, now).Scan(&l.org, &l.id, &l.attempt)
	return l, err
}

var errLeaseLost = errors.New("order job lease no longer current")

// The attempt is a generation, not a request fingerprint. The database checks
// the expiry at the write, including time spent waiting for a connection.
func (l lease) finish(ctx context.Context, db *sql.DB) error {
	result, err := db.ExecContext(ctx, `UPDATE order_jobs SET status='done',receipt='accepted-' || id
 WHERE org=? AND id=? AND status='running' AND attempt=? AND expiry>unixepoch()`, l.org, l.id, l.attempt)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return errLeaseLost
	}
	return nil
}

func RunWorker(ctx context.Context, db *sql.DB) error {
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			if err := dispatchCancellation(ctx, db); err != nil {
				return err
			}
			l, err := claim(ctx, db, time.Now().Unix())
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			if err != nil {
				return err
			}
			if err = l.finish(ctx, db); err != nil && !errors.Is(err, errLeaseLost) {
				return err
			}
		}
	}
}
