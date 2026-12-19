package orders_test

import "testing"

func TestOrderCancellation(t *testing.T) {
	f := setup(t)
	if err := f.service.RegisterCancellation(f.app); err != nil {
		t.Fatal(err)
	}
	const path = "/orgs/red/orders/1/cancel"
	for actor, status := range map[string]int{"reader": 403, "bob": 404, "": 401} {
		if got := f.request("POST", path, actor); got.Code != status {
			t.Fatalf("%q: %d", actor, got.Code)
		}
	}
	if got := f.request("POST", "/orgs/red/orders/2/cancel", "alice"); got.Code != 409 {
		t.Fatal(got.Code)
	}
	if _, err := f.db.Exec("CREATE TRIGGER reject_audit BEFORE INSERT ON cancellation_audit BEGIN SELECT RAISE(ABORT,'injected'); END"); err != nil {
		t.Fatal(err)
	}
	if got := f.request("POST", path, "alice"); got.Code != 500 {
		t.Fatal(got.Code)
	}
	var state string
	if err := f.db.QueryRow("SELECT state FROM orders WHERE org='red' AND id=1").Scan(&state); err != nil || state != "open" {
		t.Fatal(state, err)
	}
	if _, err := f.db.Exec("DROP TRIGGER reject_audit"); err != nil {
		t.Fatal(err)
	}
	results := make(chan int, 8)
	for range cap(results) {
		go func() { results <- f.request("POST", path, "alice").Code }()
	}
	for range cap(results) {
		if status := <-results; status != 200 {
			t.Errorf("cancel status %d", status)
		}
	}
	var count int
	if err := f.db.QueryRow("SELECT count(*) FROM cancellation_audit WHERE org='red' AND actor='alice' AND id=1").Scan(&count); err != nil || count != 1 {
		t.Fatal(count, err)
	}
	if err := f.db.QueryRow("SELECT state FROM orders WHERE org='red' AND id=1").Scan(&state); err != nil || state != "cancelled" {
		t.Fatal(state, err)
	}
}
