package orders_test

import (
	"bytes"
	"testing"
)

func TestAcceptance13(t *testing.T) {
	f := setup(t)
	var b bytes.Buffer
	if err := f.service.Export(t.Context(), &b, "red", "bob"); err == nil || b.Len() != 0 {
		t.Fatal("leak")
	}
	if err := f.service.Export(t.Context(), &b, "red", "reader"); err != nil || b.String() != "id,state\n1,open\n2,completed\n" {
		t.Fatal(b.String(), err)
	}
}
