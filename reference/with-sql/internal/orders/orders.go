// Package orders scopes order access to authenticated organization members.
package orders

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"html"
	"net/http"
	"strconv"

	"github.com/birdordev/plumego/contract"
	"github.com/birdordev/plumego/core"
	"github.com/birdordev/plumego/router"
)

type Service struct {
	DB *sql.DB
	// Identify returns the principal authenticated by the application.
	Identify func(*http.Request) (string, bool)
}

func Migrate(ctx context.Context, db *sql.DB) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, stmt := range []string{
		"CREATE TABLE IF NOT EXISTS order_members (org TEXT, actor TEXT, role TEXT NOT NULL CHECK(role IN ('operator','viewer')), PRIMARY KEY(org,actor))",
		"CREATE TABLE IF NOT EXISTS orders (org TEXT, id INTEGER, state TEXT NOT NULL CHECK(state IN ('open','completed','cancelled')), PRIMARY KEY(org,id))",
		"CREATE TABLE IF NOT EXISTS cancellation_audit (org TEXT, id INTEGER, actor TEXT NOT NULL, at_time TEXT DEFAULT CURRENT_TIMESTAMP, PRIMARY KEY(org,id))",
		"CREATE TABLE IF NOT EXISTS cancellation_outbox (org TEXT NOT NULL, id INTEGER NOT NULL, attempts INTEGER NOT NULL DEFAULT 0, delivered INTEGER NOT NULL DEFAULT 0, PRIMARY KEY(org,id))",
		"CREATE INDEX IF NOT EXISTS pending_cancellations ON cancellation_outbox(delivered,org,id)",
		`CREATE TABLE IF NOT EXISTS cancellation_failures (
			org TEXT NOT NULL, id INTEGER NOT NULL, failures INTEGER NOT NULL,
			stage TEXT NOT NULL CHECK(stage IN ('receipt','ack')), retry_at_ms INTEGER NOT NULL,
			PRIMARY KEY(org,id))`,
		`CREATE TRIGGER IF NOT EXISTS clear_delivery_failure AFTER UPDATE OF delivered ON cancellation_outbox
			WHEN NEW.delivered=1 BEGIN
			DELETE FROM cancellation_failures WHERE org=NEW.org AND id=NEW.id;
			END`,
		"CREATE TABLE IF NOT EXISTS cancellation_receipts (org TEXT NOT NULL, id INTEGER NOT NULL, received_at TEXT DEFAULT CURRENT_TIMESTAMP, PRIMARY KEY(org,id))",
	} {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s Service) Register(app *core.App) error {
	if s.DB == nil || s.Identify == nil {
		return errors.New("orders require storage and authentication")
	}
	if err := app.Get("/orgs/:org/orders/:id", http.HandlerFunc(s.serve)); err != nil {
		return err
	}
	return app.Get("/orgs/:org/admin/orders/:id", http.HandlerFunc(s.admin))
}

func fail(w http.ResponseWriter, r *http.Request, kind contract.ErrorType) {
	_ = contract.WriteError(w, r, contract.NewErrorBuilder().Type(kind).Message("order request failed").Build())
}

func (s Service) serve(w http.ResponseWriter, r *http.Request) { s.handle(w, r, false, nil) }
func (s Service) admin(w http.ResponseWriter, r *http.Request) { s.handle(w, r, true, nil) }

func (s Service) handle(w http.ResponseWriter, r *http.Request, admin bool, cancel func(context.Context, *sql.Tx, string, int64, string) error) {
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
	var role, state string
	err = tx.QueryRowContext(ctx, "SELECT m.role,o.state FROM orders o JOIN order_members m ON m.org=o.org WHERE o.org=? AND o.id=? AND m.actor=?", org, id, actor).Scan(&role, &state)
	if errors.Is(err, sql.ErrNoRows) {
		fail(w, r, contract.TypeNotFound)
		return
	}
	if err != nil {
		fail(w, r, contract.TypeInternal)
		return
	}
	if cancel != nil {
		if role != "operator" {
			fail(w, r, contract.TypeForbidden)
			return
		}
		if state == "completed" {
			fail(w, r, contract.TypeConflict)
			return
		}
		if state == "open" {
			if err := cancel(ctx, tx, org, id, actor); err != nil {
				fail(w, r, contract.TypeInternal)
				return
			}
			state = "cancelled"
		}
	}
	if err := tx.Commit(); err != nil {
		fail(w, r, contract.TypeInternal)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if admin {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprintf(w, "<!doctype html><title>订单</title><p>%s / %d / %s</p>", html.EscapeString(org), id, html.EscapeString(state))
		return
	}
	_ = contract.WriteResponse(w, r, http.StatusOK, map[string]any{"id": id, "state": state}, nil)
}
