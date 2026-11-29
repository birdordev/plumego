package cloudtest

import (
	"database/sql"
	"sync/atomic"
	"testing"
	"time"

	"with-cloud-manager/internal/provider"
)

func verifyInventoryAuthorizationRestart(t *testing.T, db *sql.DB, account string, denied *atomic.Bool,
	firstPage, secondPage *atomic.Int32, scan func() error) {
	t.Helper()
	type position struct {
		generation, revision int64
		completed            time.Time
		cursor               string
		running              bool
	}
	readPosition := func() position {
		t.Helper()
		var p position
		if err := db.QueryRowContext(t.Context(), `SELECT generation,credential_revision,completed_at,cursor,running
			FROM cmp_inventory_scopes WHERE (tenant_id,account_id,kind)=('tenant',$1,'instance')`, account).
			Scan(&p.generation, &p.revision, &p.completed, &p.cursor, &p.running); err != nil {
			t.Fatal(err)
		}
		return p
	}
	checkAssets := func() {
		t.Helper()
		var count, changed int
		if err := db.QueryRowContext(t.Context(), `SELECT count(*),
			count(*) FILTER (WHERE removed_at IS NOT NULL OR missing_generation IS NOT NULL)
			FROM cmp_inventory_objects JOIN cmp_inventory_scopes USING (scope_id)
			WHERE (tenant_id,account_id,kind)=('tenant',$1,'instance')`, account).Scan(&count, &changed); err != nil {
			t.Fatal(err)
		}
		if count != 2 || changed != 0 {
			t.Fatalf("authorization failure changed inventory: count=%d missing_or_removed=%d", count, changed)
		}
	}
	baseline := readPosition()
	beforeFirst, beforeSecond := firstPage.Load(), secondPage.Load()
	denied.Store(true)
	if err := scan(); !provider.IsFailure(err, provider.Unauthorized) || denied.Load() {
		t.Fatalf("expected authorization failure on continuation: %v", err)
	}
	interrupted := readPosition()
	if !interrupted.completed.Equal(baseline.completed) || interrupted.running || interrupted.cursor != "" ||
		interrupted.generation != baseline.generation+1 || interrupted.revision != baseline.revision {
		t.Fatalf("authorization failure retained a reusable checkpoint or changed completed evidence: %+v, baseline=%+v", interrupted, baseline)
	}
	checkAssets()
	if err := scan(); err != nil {
		t.Fatal(err)
	}
	restored := readPosition()
	if restored.generation != interrupted.generation+1 || restored.revision != baseline.revision ||
		!restored.completed.After(baseline.completed) || restored.running || restored.cursor != "" ||
		firstPage.Load() != beforeFirst+2 || secondPage.Load() != beforeSecond+2 {
		t.Fatalf("recovery did not complete a new full scan: %+v, first=%d second=%d", restored, firstPage.Load(), secondPage.Load())
	}
	checkAssets()
}
