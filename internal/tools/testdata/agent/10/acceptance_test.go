package orders_test

import (
	"testing"
)

func TestAcceptance10(t *testing.T) {
	f := setup(t)
	if _, err := f.db.Exec("CREATE TRIGGER reject BEFORE UPDATE ON orders BEGIN SELECT RAISE(ABORT,'reject'); END"); err != nil {
		t.Fatal(err)
	}
	if f.service.WriteOrder(t.Context(), "red", 1, "alice") == nil {
		t.Fatal("write accepted")
	}
	var n int
	if err := f.db.QueryRow("SELECT count(*) FROM cancellation_audit").Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	if _, err := f.db.Exec("DROP TRIGGER reject"); err != nil {
		t.Fatal(err)
	}
	if err := f.service.WriteOrder(t.Context(), "red", 1, "alice"); err != nil {
		t.Fatal(err)
	}
	if err := f.db.QueryRow("SELECT count(*) FROM cancellation_audit").Scan(&n); err != nil || n != 1 {
		t.Fatal(n, err)
	}
}
