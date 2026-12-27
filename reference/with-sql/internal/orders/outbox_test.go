package orders

import (
	"database/sql"
	"database/sql/driver"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/birdordev/plumego/core"
	"modernc.org/sqlite"
)

func openOrders(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	if err := Migrate(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	return db
}

func sendOrderRequest(t *testing.T, db *sql.DB, method, path string, want int) {
	t.Helper()
	app := core.New(core.DefaultConfig(), core.AppDependencies{})
	service := Service{DB: db, Identify: func(*http.Request) (string, bool) { return "alice", true }}
	if err := service.Register(app); err != nil {
		t.Fatal(err)
	}
	if err := service.RegisterCancellation(app); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	app.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
	if rec.Code != want {
		t.Fatalf("%s %s got %d", method, path, rec.Code)
	}
}

// This process stops without running defers. TEMP triggers are connection-local
// fault injection points and never perform the business write.
func TestCancellationCrashChild(t *testing.T) {
	stage := os.Getenv("PLUMEGO_ORDER_CRASH")
	if stage == "" {
		t.Skip("subprocess only")
	}
	if err := sqlite.RegisterScalarFunction("crash_now", 0, func(*sqlite.FunctionContext, []driver.Value) (driver.Value, error) {
		os.Exit(73)
		return nil, nil
	}); err != nil {
		t.Fatal(err)
	}
	db := openOrders(t, os.Getenv("PLUMEGO_ORDER_TEST_DB"))
	trigger := func(when string) {
		if _, err := db.Exec("CREATE TEMP TRIGGER crash " + when + " BEGIN SELECT crash_now(); END"); err != nil {
			t.Fatal(err)
		}
	}
	switch stage {
	case "before-commit":
		trigger("AFTER INSERT ON cancellation_outbox")
	case "after-commit":
	case "before-ack":
		trigger("BEFORE UPDATE OF delivered ON cancellation_outbox")
		t.Fatal(dispatchCancellation(t.Context(), db))
	default:
		t.Fatal(stage)
	}
	sendOrderRequest(t, db, "POST", "/orgs/red/orders/1/cancel", 200)
	if stage == "after-commit" {
		os.Exit(73)
	}
	t.Fatal("fault not reached")
}

type orderSnapshot struct {
	state                                        string
	audits, events, attempts, delivered, effects int
}

func checkCancellation(t *testing.T, db *sql.DB, org string, want orderSnapshot) {
	t.Helper()
	var got orderSnapshot
	err := db.QueryRow(`SELECT o.state,count(a.id),count(q.id),coalesce(q.attempts,0),coalesce(q.delivered,0),count(r.id)
        FROM orders o LEFT JOIN cancellation_audit a USING(org,id)
        LEFT JOIN cancellation_outbox q USING(org,id) LEFT JOIN cancellation_receipts r USING(org,id)
        WHERE o.org=? AND o.id=1 GROUP BY o.org,o.id`, org).Scan(&got.state, &got.audits, &got.events, &got.attempts, &got.delivered, &got.effects)
	if err != nil || got != want {
		t.Fatalf("%s: %+v want %+v: %v", org, got, want, err)
	}
}

func TestOrderDeliveryRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "orders.db")
	db := openOrders(t, path)
	if _, err := db.Exec("INSERT INTO order_members VALUES ('red','alice','operator'),('blue','bob','operator'); INSERT INTO orders VALUES ('red',1,'open'),('blue',1,'open')"); err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		stage string
		want  orderSnapshot
	}{
		{"before-commit", orderSnapshot{state: "open"}},
		{"after-commit", orderSnapshot{"cancelled", 1, 1, 0, 0, 0}},
		{"before-ack", orderSnapshot{"cancelled", 1, 1, 1, 0, 1}},
	} {
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestCancellationCrashChild$")
		cmd.Env = append(os.Environ(), "PLUMEGO_ORDER_TEST_DB="+path, "PLUMEGO_ORDER_CRASH="+step.stage)
		out, err := cmd.CombinedOutput()
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 73 {
			t.Fatalf("%s: %v %s", step.stage, err, out)
		}
		db = openOrders(t, path)
		checkCancellation(t, db, "red", step.want)
	}
	sendOrderRequest(t, db, "GET", "/orgs/blue/orders/1", 404)
	sendOrderRequest(t, db, "POST", "/orgs/blue/orders/1/cancel", 404)
	sendOrderRequest(t, db, "POST", "/orgs/red/orders/1/cancel", 200)
	for range 2 {
		if err := dispatchCancellation(t.Context(), db); err != nil {
			t.Fatal(err)
		}
	}
	checkCancellation(t, db, "red", orderSnapshot{"cancelled", 1, 1, 2, 1, 1})
	checkCancellation(t, db, "blue", orderSnapshot{state: "open"})
}
