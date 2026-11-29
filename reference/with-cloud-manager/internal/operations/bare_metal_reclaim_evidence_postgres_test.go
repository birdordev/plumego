package operations

import (
	"errors"
	"strconv"
	"strings"
	"testing"

	"with-cloud-manager/internal/dbschema"
	"with-cloud-manager/internal/dbtest"
)

func TestBareMetalReclaimEvidenceMigration(t *testing.T) {
	db := dbtest.Open(t)
	ctx := t.Context()
	const competing = 8
	if _, err := db.ExecContext(ctx, `CREATE TABLE cmp_tenants (tenant_id text PRIMARY KEY);
		CREATE TABLE cmp_bare_metal_reclaims (reclaim_id text PRIMARY KEY,
		    tenant_id text NOT NULL REFERENCES cmp_tenants, evidence_sha256 text);
		INSERT INTO cmp_tenants VALUES ('tenant'),('other');
		INSERT INTO cmp_bare_metal_reclaims VALUES
		    ('historical-1','tenant',repeat('a',64)),('historical-2','tenant',repeat('a',64)),
		    ('next','tenant',NULL),('other','other',NULL)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO cmp_bare_metal_reclaims
		SELECT 'race-'||i,'tenant',NULL FROM generate_series(0,$1) AS i`, competing-1); err != nil {
		t.Fatal(err)
	}
	if err := dbschema.Apply(ctx, db, BareMetalReclaimEvidenceMigration); err != nil {
		t.Fatal(err)
	}
	var historical int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM cmp_bare_metal_reclaims WHERE evidence_sha256=repeat('a',64)`).Scan(&historical); err != nil || historical != 2 {
		t.Fatalf("migration changed historical reclaims: %d %v", historical, err)
	}
	isConflict := func(err error) bool {
		var guard interface{ SQLState() string }
		return errors.As(err, &guard) && guard.SQLState() == "PT409"
	}
	const update = "UPDATE cmp_bare_metal_reclaims SET evidence_sha256=$2 WHERE reclaim_id=$1"
	oldEvidence := strings.Repeat("a", 64)
	if _, err := db.ExecContext(ctx, update, "next", oldEvidence); !isConflict(err) {
		t.Fatalf("historical proof was reusable: %v", err)
	}
	for _, id := range []string{"historical-2", "other"} {
		if _, err := db.ExecContext(ctx, update, id, oldEvidence); err != nil {
			t.Fatalf("same reclaim or independent tenant failed: %v", err)
		}
	}
	newEvidence := strings.Repeat("b", 64)
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx, update, "next", newEvidence); err != nil {
		_ = tx.Rollback()
		t.Fatal(err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	results := make(chan error, competing)
	for i := range competing {
		go func() {
			<-start
			_, err := db.ExecContext(ctx, update, "race-"+strconv.Itoa(i), newEvidence)
			results <- err
		}()
	}
	close(start)
	accepted := 0
	for range competing {
		switch err := <-results; {
		case err == nil:
			accepted++
		case !isConflict(err):
			t.Errorf("unexpected concurrent receipt error: %v", err)
		}
	}
	if accepted != 1 {
		t.Fatalf("concurrent receipts accepted %d uses, want 1", accepted)
	}
}
