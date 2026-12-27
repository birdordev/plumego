package orders

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/birdordev/plumego/core"
	_ "modernc.org/sqlite"
)

func TestOrderDelivery(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "jobs.db")
	open := func() *sql.DB {
		db, err := sql.Open("sqlite", path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Close() })
		db.SetMaxOpenConns(1)
		if err = Migrate(ctx, db); err != nil {
			t.Fatal(err)
		}
		if err = MigrateJobs(ctx, db); err != nil {
			t.Fatal(err)
		}
		return db
	}
	db := open()
	exec := func(q string) {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO order_members VALUES('red','a','operator'),('red','b','viewer')")
	call := func(method, actor, path string, code int, body string) {
		t.Helper()
		s := Service{DB: db, Identify: func(*http.Request) (string, bool) { return actor, actor != "" }}
		app := core.New(core.DefaultConfig(), core.AppDependencies{})
		if err := s.RegisterJobs(app); err != nil {
			t.Fatal(err)
		}
		if err := s.RegisterCancellation(app); err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		app.ServeHTTP(w, httptest.NewRequest(method, path, nil))
		if w.Code != code || !strings.Contains(w.Body.String(), body) {
			t.Fatalf("%s %d %s", path, w.Code, w.Body.String())
		}
	}
	const job = "/orgs/red/orders/3/job"
	call("POST", "", job, 401, "")
	call("POST", "b", job, 403, "")
	call("POST", "a", "/orgs/blue/orders/3/job", 404, "")
	exec("CREATE TRIGGER broken BEFORE INSERT ON order_jobs BEGIN SELECT RAISE(ABORT,'fail'); END")
	call("POST", "a", job, 500, "")
	var count int
	if err := db.QueryRow("SELECT count(*) FROM orders").Scan(&count); err != nil || count != 0 {
		t.Fatal(err, count)
	}
	exec("DROP TRIGGER broken")
	call("POST", "a", job, 200, "queued")
	take := func(now int64) lease {
		l, err := claim(ctx, db, now)
		if err != nil {
			t.Fatal(err)
		}
		return l
	}
	finish := func(l lease, want error) {
		t.Helper()
		if err := l.finish(ctx, db); !errors.Is(err, want) {
			t.Fatalf("finish: %v, want %v", err, want)
		}
	}
	idle := func(now int64) {
		if _, err := claim(ctx, db, now); !errors.Is(err, sql.ErrNoRows) {
			t.Fatal(err)
		}
	}
	first := take(1)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db = open()
	idle(30)
	finish(first, errLeaseLost)
	second := take(time.Now().Unix())
	finish(first, errLeaseLost)
	call("GET", "b", job, 200, "running")
	finish(second, nil)
	call("POST", "a", job, 200, "accepted-3")
	idle(99)
	call("POST", "a", "/orgs/red/orders/4/job", 200, "queued")
	l := take(time.Now().Unix())
	call("POST", "a", "/orgs/red/orders/4/cancel", 200, "cancelled")
	finish(l, errLeaseLost)
	call("GET", "b", "/orgs/red/orders/4/job", 200, "cancelled")
	const dead = "/orgs/red/orders/5/job"
	call("POST", "a", dead, 200, "queued")
	take(200)
	take(230)
	take(260)
	idle(290)
	call("POST", "a", dead, 200, "dead")
	call("POST", "a", "/orgs/red/orders/6/job", 200, "queued")
	workerCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- RunWorker(workerCtx, db) }()
	for {
		var receipt string
		if err := db.QueryRowContext(workerCtx, "SELECT receipt FROM order_jobs WHERE org='red' AND id=6").Scan(&receipt); err != nil {
			t.Fatal(err)
		}
		if receipt == "accepted-6" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	exec("DELETE FROM order_members")
	call("GET", "a", job, 404, "")
}

func TestAcceptanceLostLease(t *testing.T) {
	ctx := t.Context()
	dbPath := filepath.Join(t.TempDir(), "claims.db")
	db := openOrders(t, dbPath)
	if err := MigrateJobs(ctx, db); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO order_jobs(org,id) VALUES ('red',1)"); err != nil {
		t.Fatal(err)
	}
	other := openOrders(t, dbPath)
	now := time.Now().Unix()
	a, err := claim(ctx, db, now)
	if err != nil {
		t.Fatal(err)
	}
	// At the exact expiry a new owner takes over. Even a stale clock
	// that still considers A valid cannot bypass the generation predicate.
	b, err := claim(ctx, other, now+30)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.finish(ctx, db); !errors.Is(err, errLeaseLost) {
		t.Fatalf("late completion: %v", err)
	}
	var state, receipt string
	if err := other.QueryRowContext(ctx, "SELECT status,receipt FROM order_jobs WHERE org='red' AND id=1").Scan(&state, &receipt); err != nil || state != "running" || receipt != "" {
		t.Fatal("new lease was modified", err)
	}
	if err := b.finish(ctx, other); err != nil {
		t.Fatal(err)
	}
	if err := a.finish(ctx, db); !errors.Is(err, errLeaseLost) {
		t.Fatal("old owner accepted after completion", err)
	}
}
