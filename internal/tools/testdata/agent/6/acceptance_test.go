package orders_test

import (
	"testing"
)

func TestAcceptance6(t *testing.T) {
	f := setup(t)
	for i := 0; i < 2; i++ {
		ids, err := f.service.Page(t.Context(), "red", 1, i)
		if err != nil || len(ids) != 1 || ids[0] != i+1 {
			t.Fatal(ids, err)
		}
	}
	if ids, err := f.service.Page(t.Context(), "blue", 5, 0); err != nil || len(ids) != 1 {
		t.Fatal(ids, err)
	}
	if _, err := f.service.Page(t.Context(), "red", 101, 0); err == nil {
		t.Fatal("unbounded")
	}
}
