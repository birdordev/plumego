package main

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/birdordev/plumego/core"
	"with-sql/internal/orders"
)

// Connect the order audit and outbox in the test database only. Both inserts
// participate in the cancellation transaction, including trigger failures.
func TestOrderOutboxRecovery(t *testing.T) {
	path := filepath.Join(t.TempDir(), "outbox.db")
	ctx := t.Context()
	open := func() repository {
		db, err := sql.Open("sqlite", path)
		if err != nil {
			t.Fatal(err)
		}
		db.SetMaxOpenConns(1)
		t.Cleanup(func() {
			if err := db.Close(); err != nil {
				t.Error(err)
			}
		})
		return repository{db}
	}
	repo := open()
	if err := repo.migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if err := orders.Migrate(ctx, repo.db); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.db.ExecContext(ctx, `
 INSERT INTO orders VALUES ('red',1,'open');
 INSERT INTO order_members VALUES ('red','alice','operator');
 CREATE TRIGGER order_event AFTER INSERT ON cancellation_audit BEGIN
 INSERT INTO outbox(item_id,kind) VALUES(NEW.id,'order.cancelled.'||NEW.org);
 END;
 CREATE TRIGGER fault AFTER INSERT ON outbox BEGIN SELECT RAISE(ABORT,'before commit'); END;`); err != nil {
		t.Fatal(err)
	}
	app := core.New(core.DefaultConfig(), core.AppDependencies{})
	service := orders.Service{DB: repo.db, Identify: func(*http.Request) (string, bool) { return "alice", true }}
	if err := service.RegisterCancellation(app); err != nil {
		t.Fatal(err)
	}
	cancelOrder := func(want int) {
		t.Helper()
		rec := httptest.NewRecorder()
		app.ServeHTTP(rec, httptest.NewRequest("POST", "/orgs/red/orders/1/cancel", nil))
		if rec.Code != want {
			t.Fatalf("cancel: %d want %d", rec.Code, want)
		}
	}
	check := func(state string, pending, delivered int) {
		t.Helper()
		var got string
		var queue, effects int
		err := repo.db.QueryRowContext(ctx, `SELECT state,(SELECT count(*) FROM outbox),(SELECT count(*) FROM delivered_events) FROM orders WHERE org='red' AND id=1`).Scan(&got, &queue, &effects)
		if err != nil || got != state || queue != pending || effects != delivered {
			t.Fatalf("state %s queue %d effects %d: %v", got, queue, effects, err)
		}
	}
	restart := func() {
		if err := repo.db.Close(); err != nil {
			t.Fatal(err)
		}
		repo = open()
	}
	cancelOrder(500)
	check("open", 0, 0)
	if _, err := repo.db.ExecContext(ctx, "DROP TRIGGER fault"); err != nil {
		t.Fatal(err)
	}
	cancelOrder(200)
	cancelOrder(200)
	restart()
	check("cancelled", 1, 0)
	lost := errors.New("ack lost")
	var first outboxEvent
	_, err := repo.sendNext(ctx, func(ctx context.Context, e outboxEvent) error {
		first = e
		if err := repo.recordDelivery(ctx, e); err != nil {
			return err
		}
		return lost
	})
	if !errors.Is(err, lost) {
		t.Fatal(err)
	}
	restart()
	check("cancelled", 1, 1)
	sent, err := repo.sendNext(ctx, func(ctx context.Context, e outboxEvent) error {
		if e != first || e.Kind != "order.cancelled.red" || e.ItemID != 1 {
			t.Fatalf("retry: %+v", e)
		}
		return repo.recordDelivery(ctx, e)
	})
	if err != nil || !sent {
		t.Fatalf("retry: %t %v", sent, err)
	}
	check("cancelled", 0, 1)
}
