package orders_test

import (
	"testing"
)

func TestAcceptance9(t *testing.T) {
	f := setup(t)
	if _, err := f.db.Exec("DROP TABLE cancellation_audit; CREATE TABLE cancellation_audit(org TEXT,id INTEGER,actor TEXT);INSERT INTO cancellation_audit VALUES('red',1,'alice')"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec("CREATE TRIGGER block_update BEFORE UPDATE ON cancellation_audit BEGIN SELECT RAISE(ABORT, 'blocked'); END"); err != nil {
		t.Fatal(err)
	}
	if err := f.service.UpgradeAudit(t.Context()); err == nil {
		t.Fatal("ignored backfill failure")
	}
	var columns int
	if err := f.db.QueryRow("SELECT count(*) FROM pragma_table_info('cancellation_audit') WHERE name='at_time'").Scan(&columns); err != nil || columns != 0 {
		t.Fatal("partial migration", columns, err)
	}
	if _, err := f.db.Exec("DROP TRIGGER block_update"); err != nil {
		t.Fatal(err)
	}
	if err := f.service.UpgradeAudit(t.Context()); err != nil {
		t.Fatal(err)
	}
	var stamp string
	if err := f.db.QueryRow("SELECT at_time FROM cancellation_audit WHERE actor='alice' AND id=1").Scan(&stamp); err != nil || stamp == "" {
		t.Fatal(stamp, err)
	}
	if _, err := f.db.Exec("UPDATE cancellation_audit SET at_time='2001-01-01'; INSERT INTO cancellation_audit(org,id,actor) VALUES('blue',1,'bob')"); err != nil {
		t.Fatal(err)
	}
	if err := f.service.UpgradeAudit(t.Context()); err != nil {
		t.Fatal(err)
	}
	var preserved, added string
	if err := f.db.QueryRow("SELECT a.at_time,b.at_time FROM cancellation_audit a JOIN cancellation_audit b ON a.id=b.id WHERE a.org='red' AND b.org='blue'").Scan(&preserved, &added); err != nil || preserved != "2001-01-01" || added == "" {
		t.Fatal(preserved, added, err)
	}
}
