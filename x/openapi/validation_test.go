package openapi

import "testing"

func TestPointerArrayIndexBounds(t *testing.T) {
	items := []any{"first", "last"}
	if v, ok := resolveJSONPointer(items, "/1"); !ok || v != "last" {
		t.Fatal("valid index rejected")
	}
	for _, token := range []string{"", "-1", "+1", "01", "2", "2147483648", "9223372036854775808", "18446744073709551615", "18446744073709551616"} {
		if _, ok := resolveJSONPointer(items, "/"+token); ok {
			t.Errorf("accepted %q", token)
		}
	}
}
