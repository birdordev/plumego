package orders_test

import (
	"database/sql"
	"errors"
	"sample/internal/orders"
	"testing"
)

func TestAcceptance16(t *testing.T) {
	f := setup(t)
	if err := f.service.Submit(t.Context(), "red", 7); err != nil {
		t.Fatal(err)
	}
	if err := f.service.Deliver(t.Context(), func(string, int) error { return errors.New("offline") }); err == nil {
		t.Fatal("ignored")
	}
	var seq int
	var dbName, path string
	if err := f.db.QueryRow("PRAGMA database_list").Scan(&seq, &dbName, &path); err != nil {
		t.Fatal(err)
	}
	if err := f.db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := orders.Service{DB: db}
	calls := 0
	for range 2 {
		if err := s.Deliver(t.Context(), func(org string, id int) error {
			calls++
			if org != "red" || id != 7 {
				t.Fatal(org, id)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 1 {
		t.Fatal(calls)
	}
	if _, err := db.Exec("CREATE TRIGGER reject BEFORE INSERT ON outbox BEGIN SELECT RAISE(ABORT,'reject'); END"); err != nil {
		t.Fatal(err)
	}
	if s.Submit(t.Context(), "red", 8) == nil {
		t.Fatal("accepted")
	}
	var n int
	if err := db.QueryRow("SELECT count(*) FROM orders WHERE id=8").Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
}
