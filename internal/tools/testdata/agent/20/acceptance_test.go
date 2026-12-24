package orders_test

import (
	"encoding/json"
	"testing"
)

func TestAcceptance20(t *testing.T) {
	f := setup(t)
	if err := f.service.RegisterCancellation(f.app); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ method, suffix, state string }{{"GET", "", "open"}, {"POST", "/cancel", "cancelled"}, {"GET", "", "cancelled"}} {
		rec := f.request(tc.method, "/orgs/red/orders/1"+tc.suffix, "alice")
		var v struct {
			Data struct {
				ID            int
				State, Status string
			}
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil || v.Data.ID != 1 || v.Data.State != tc.state || v.Data.Status != tc.state {
			t.Fatal(rec.Body, err)
		}
	}
}
