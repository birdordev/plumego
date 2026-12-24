package orders_test

import (
	"testing"
)

func TestAcceptance12(t *testing.T) {
	f := setup(t)
	if err := f.service.RegisterCancellation(f.app); err != nil {
		t.Fatal(err)
	}
	if f.request("POST", "/orgs/red/orders/1/cancel", "reader").Code != 403 {
		t.Fatal("write")
	}
	var state string
	if err := f.db.QueryRow("SELECT state FROM orders WHERE org='red' AND id=1").Scan(&state); err != nil || state != "open" {
		t.Fatal(state, err)
	}
}
