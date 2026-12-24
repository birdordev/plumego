package orders_test

import (
	"testing"
)

func TestAcceptance15(t *testing.T) {
	f := setup(t)
	if _, err := f.db.Exec("CREATE TABLE sessions(id TEXT PRIMARY KEY,org TEXT,actor TEXT,revoked INTEGER);INSERT INTO sessions VALUES('one','red','alice',0)"); err != nil {
		t.Fatal(err)
	}
	if a, e := f.service.Session(t.Context(), "one", "red"); e != nil || a != "alice" {
		t.Fatal(a, e)
	}
	if a, e := f.service.Session(t.Context(), "one", "blue"); e == nil || a != "" {
		t.Fatal("cross org")
	}
	if _, err := f.db.Exec("UPDATE sessions SET revoked=1"); err != nil {
		t.Fatal(err)
	}
	if a, e := f.service.Session(t.Context(), "one", "red"); e == nil || a != "" {
		t.Fatal("revoked")
	}
}
