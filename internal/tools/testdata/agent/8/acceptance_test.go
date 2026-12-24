package orders_test

import (
	"testing"
)

func TestAcceptance8(t *testing.T) {
	f := setup(t)
	for _, org := range []string{"red", "red", "blue"} {
		if err := f.service.Create(t.Context(), org, "key", 7); err != nil {
			t.Fatal(err)
		}
	}
	if f.service.Create(t.Context(), "red", "key", 8) == nil {
		t.Fatal("key reused")
	}
	var n int
	if err := f.db.QueryRow("SELECT count(*) FROM orders WHERE id>=7").Scan(&n); err != nil || n != 2 {
		t.Fatal(n, err)
	}
}
