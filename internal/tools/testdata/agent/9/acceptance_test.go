package orders_test

import (
	"testing"
)

func TestAcceptance9(t *testing.T) {
	f := setup(t)
	if _, err := f.db.Exec("DROP TABLE cancellation_audit; CREATE TABLE cancellation_audit(org TEXT,id INTEGER,actor TEXT);INSERT INTO cancellation_audit VALUES('red',1,'alice')"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := f.service.UpgradeAudit(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	var stamp string
	if err := f.db.QueryRow("SELECT at_time FROM cancellation_audit WHERE actor='alice' AND id=1").Scan(&stamp); err != nil || stamp == "" {
		t.Fatal(stamp, err)
	}
}
