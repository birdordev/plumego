package operations

import (
	"database/sql"
	"errors"
	"strconv"
	"strings"
	"testing"

	dbutil "github.com/birdordev/plumego/store/db"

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

func TestBareMetalRecoveryIsolationMigration(t *testing.T) {
	db := dbtest.Open(t)
	ctx := t.Context()
	if _, err := db.ExecContext(ctx, `CREATE TABLE cmp_tenants (tenant_id text PRIMARY KEY);
		CREATE TABLE cmp_bare_metal_reclaims (reclaim_id text PRIMARY KEY,
			tenant_id text NOT NULL REFERENCES cmp_tenants, evidence_sha256 text);
		CREATE TABLE cmp_bare_metal_reclaim_recoveries (recovery_id text PRIMARY KEY,
			tenant_id text NOT NULL REFERENCES cmp_tenants, state text NOT NULL, isolation_sha256 text NOT NULL);
		INSERT INTO cmp_tenants VALUES ('tenant'),('other');
		INSERT INTO cmp_bare_metal_reclaims VALUES
			('old-cleanup','tenant',repeat('c',64)),('new-cleanup','tenant',NULL),
			('race-a','tenant',NULL),('race-b','tenant',NULL);
		INSERT INTO cmp_bare_metal_reclaim_recoveries VALUES
			('old-isolation-1','tenant','verified',repeat('a',64)),('old-isolation-2','tenant','verified',repeat('a',64)),
			('rejected-draft','tenant','rejected',repeat('b',64)),('new-proof','tenant','requested',repeat('b',64)),
			('reused-isolation','tenant','requested',repeat('a',64)),('reused-cleanup','tenant','requested',repeat('c',64)),
			('foreign','other','requested',repeat('a',64)),
			('race-a','tenant','requested',repeat('e',64)),('race-b','tenant','requested',repeat('d',64))`); err != nil {
		t.Fatal(err)
	}
	for _, version := range []string{BareMetalReclaimEvidenceMigration, BareMetalRecoveryIsolationMigration} {
		if err := dbschema.Apply(ctx, db, version); err != nil {
			t.Fatal(err)
		}
	}
	const verify = "UPDATE cmp_bare_metal_reclaim_recoveries SET state='verified' WHERE recovery_id=$1"
	const cleanup = "UPDATE cmp_bare_metal_reclaims SET evidence_sha256=$2 WHERE reclaim_id=$1"
	for _, id := range []string{"old-isolation-1", "old-isolation-2", "new-proof", "new-proof", "foreign"} {
		if _, err := db.ExecContext(ctx, verify, id); err != nil {
			t.Fatalf("verifying %s: %v", id, err)
		}
	}
	for _, id := range []string{"reused-isolation", "reused-cleanup"} {
		if _, err := db.ExecContext(ctx, verify, id); !reclaimArtifactConflict(err) {
			t.Fatalf("reused recovery evidence %s was not rejected: %v", id, err)
		}
	}
	if _, err := db.ExecContext(ctx, cleanup, "new-cleanup", strings.Repeat("a", 64)); !reclaimArtifactConflict(err) {
		t.Fatalf("verified isolation was reusable as cleanup: %v", err)
	}

	start := make(chan struct{})
	results := make(chan error, 2)
	for id, prefix := range map[string]string{"race-a": "d", "race-b": "e"} {
		go func() {
			<-start
			results <- dbutil.WithTransaction(ctx, db, nil, func(tx *sql.Tx) error {
				if _, err := tx.ExecContext(ctx, cleanup, id, strings.Repeat(prefix, 64)); err != nil {
					return err
				}
				_, err := tx.ExecContext(ctx, verify, id)
				return err
			})
		}()
	}
	close(start)
	first, second := <-results, <-results
	firstWon := first == nil && reclaimArtifactConflict(second)
	secondWon := second == nil && reclaimArtifactConflict(first)
	if !firstWon && !secondWon {
		t.Fatalf("crossed artifact claims should serialize and reject one approval: %v / %v", first, second)
	}
}
