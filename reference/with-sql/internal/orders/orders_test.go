package orders_test

import (
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/birdordev/plumego/core"
	_ "modernc.org/sqlite"
	"with-sql/internal/orders"
)

type actorKey struct{}

type fixture struct {
	db      *sql.DB
	app     *core.App
	service orders.Service
}

func setup(t *testing.T) fixture {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "orders.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	db.SetMaxOpenConns(1)
	for range 2 {
		if err := orders.Migrate(t.Context(), db); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec("INSERT INTO order_members VALUES ('red','alice','operator'),('red','reader','viewer'),('blue','bob','operator'); INSERT INTO orders VALUES ('red',1,'open'),('red',2,'completed'),('blue',1,'completed')"); err != nil {
		t.Fatal(err)
	}
	app := core.New(core.DefaultConfig(), core.AppDependencies{})
	service := orders.Service{DB: db, Identify: func(r *http.Request) (string, bool) {
		// 仅测试夹具注入模拟用户，生产装配使用已认证的主体。
		actor, ok := r.Context().Value(actorKey{}).(string)
		return actor, ok
	}}
	if err := service.Register(app); err != nil {
		t.Fatal(err)
	}
	return fixture{db, app, service}
}

func (f fixture) request(method, path, actor string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	req = req.WithContext(context.WithValue(req.Context(), actorKey{}, actor))
	rec := httptest.NewRecorder()
	f.app.ServeHTTP(rec, req)
	return rec
}

func TestOrderQuery(t *testing.T) {
	f := setup(t)
	for _, tc := range []struct {
		actor, path string
		status      int
		body        string
	}{
		{"alice", "orders/1", 200, "open"}, {"alice", "orders/9", 404, "error"}, {"alice", "orders/invalid", 400, "error"},
		{"bob", "orders/1", 404, "error"}, {"", "orders/1", 401, "error"}, {"reader", "admin/orders/1", 200, "open"},
	} {
		rec := f.request("GET", "/orgs/red/"+tc.path, tc.actor)
		if rec.Code != tc.status || !strings.Contains(rec.Body.String(), tc.body) {
			t.Errorf("%+v: %d %s", tc, rec.Code, rec.Body)
		}
	}
	if _, err := f.db.Exec("DELETE FROM order_members WHERE actor='alice'"); err != nil {
		t.Fatal(err)
	}
	if got := f.request("GET", "/orgs/red/orders/1", "alice"); got.Code != 404 {
		t.Fatal(got.Code)
	}
}

func TestCancelledOrderQuery(t *testing.T) {
	f := setup(t)
	ctx, cancel := context.WithCancel(context.WithValue(t.Context(), actorKey{}, "alice"))
	cancel()
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/orgs/red/orders/1", nil)
	rec := httptest.NewRecorder()
	f.app.ServeHTTP(rec, req)
	if rec.Code == http.StatusOK || strings.Contains(rec.Body.String(), "open") {
		t.Fatalf("cancelled query exposed order: %d %s", rec.Code, rec.Body)
	}
	if got := f.request("GET", "/orgs/red/orders/1", "alice"); got.Code != http.StatusOK {
		t.Fatalf("database unavailable after cancellation: %d", got.Code)
	}
}
