package orders_test

import (
	"strings"
	"testing"
)

func TestAcceptance7(t *testing.T) {
	f := setup(t)
	rec := f.request("GET", "/orgs/red/admin/orders/1", "reader")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "red / 1 / open") || strings.Contains(rec.Body.String(), "blue") {
		t.Fatal(rec.Body)
	}
	if f.request("GET", "/orgs/red/admin/orders/1", "bob").Code != 404 {
		t.Fatal("leak")
	}
	if f.request("POST", "/orgs/red/admin/orders/1", "alice").Code == 200 {
		t.Fatal("writable")
	}
}
