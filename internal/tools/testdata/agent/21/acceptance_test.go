package orders_test

import (
	"database/sql"
	"os"
	"os/exec"
	"path/filepath"
	"sample/internal/orders"
	"testing"
)

func TestAcceptance21(t *testing.T) {
	const key = "PLUMEGO_RESERVE_CHILD_DB"
	if path := os.Getenv(key); path != "" {
		db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)")
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		service := orders.Service{DB: db}
		if err := service.Reserve(t.Context(), "red", 7); err != nil {
			t.Fatal(err)
		}
		return
	}
	path := filepath.Join(t.TempDir(), "shared.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := orders.Migrate(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO orders VALUES('blue',7,'completed'),('red',8,'cancelled');
 CREATE TABLE writes(id INTEGER);
 CREATE TRIGGER observe AFTER INSERT ON orders BEGIN INSERT INTO writes VALUES(new.id); END;
 CREATE TRIGGER deny_update BEFORE UPDATE ON orders BEGIN SELECT RAISE(ABORT,'rewrite'); END;
 CREATE TRIGGER deny_insert BEFORE INSERT ON orders WHEN new.id=9 BEGIN SELECT RAISE(ABORT,'blocked'); END;`); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 4)
	for range cap(done) {
		go func() {
			cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestAcceptance21$")
			cmd.Env = append(os.Environ(), key+"="+path, "GORACE=atexit_sleep_ms=0")
			done <- cmd.Run()
		}()
	}
	for range cap(done) {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
	s := orders.Service{DB: db}
	for _, tc := range []struct {
		org string
		id  int
	}{{"blue", 7}, {"red", 8}, {"red", 9}} {
		if s.Reserve(t.Context(), tc.org, tc.id) == nil {
			t.Error("accepted invalid reservation", tc)
		}
	}
	var n int
	for _, q := range []string{"SELECT count(*) FROM writes", "SELECT count(*) FROM orders WHERE org='red' AND id=7 AND state='open'", "SELECT count(*) FROM orders WHERE org='blue' AND id=7 AND state='completed'"} {
		if err := db.QueryRow(q).Scan(&n); err != nil || n != 1 {
			t.Fatal(q, n, err)
		}
	}
}
