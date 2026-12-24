package orders_test

import (
	"database/sql"
	"errors"
	"sample/internal/orders"
	"testing"
)

func TestAcceptance17(t *testing.T) {
	f := setup(t)
	if err := f.service.Receive(t.Context(), "red", "k", func(*sql.Tx) error { return errors.New("abort") }); err == nil {
		t.Fatal("ignored")
	}
	calls := 0
	apply := func(*sql.Tx) error { calls++; return nil }
	if err := f.service.Receive(t.Context(), "red", "k", apply); err != nil || calls != 1 {
		t.Fatal(err, calls)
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
	for _, org := range []string{"red", "blue", "blue"} {
		if err := s.Receive(t.Context(), org, "k", apply); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 2 {
		t.Fatal(calls)
	}
}
