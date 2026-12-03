package inventory

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/provider"
)

func TestBareMetalOfflineRequiresCompletedGeneration(t *testing.T) {
	db := dbtest.Open(t)
	ctx := t.Context()
	for _, migrate := range []func(context.Context, *sql.DB) error{identity.Migrate, Migrate} {
		if err := migrate(ctx, db); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO cmp_tenants VALUES ('local');
		INSERT INTO cmp_projects VALUES ('local','project');
		INSERT INTO cmp_cloud_accounts(tenant_id,account_id,project_id,provider,remote_identity,credential_ref,mode)
		VALUES ('local','bmc','project','redfish','site-identity','test/device','read_only')`); err != nil {
		t.Fatal(err)
	}
	store := NewStore(db)
	const system = "cafe0035-a9d6-48aa-bd41-74c7bbf523e3"
	objects := []provider.Object{{ID: system, Name: "test-system", Status: "off"}}
	claim := func() Claim {
		t.Helper()
		c, err := store.Claim(ctx, Key{Tenant: "local", Account: "bmc", Region: "lab", Kind: provider.BareMetal}, time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	step := func(c Claim, cursor string) Claim {
		t.Helper()
		result, done, err := store.ScanPage(ctx, c, fakeDiscovery(func(context.Context, provider.Scope, string) (provider.Page, error) {
			return provider.Page{Objects: objects, Next: cursor}, nil
		}))
		if err != nil || done != (cursor == "") {
			t.Fatalf("scan page did not commit as expected: %v", err)
		}
		return result
	}
	check := func(c Claim, after *time.Time, want error) {
		t.Helper()
		err := dbutil.WithTransaction(ctx, db, nil, func(tx *sql.Tx) error {
			return CheckBareMetalOffline(ctx, tx, c.id, 1, system, after)
		})
		if !errors.Is(err, want) {
			t.Fatalf("generation %d offline evidence: %v, want %v", c.generation, err, want)
		}
	}

	before := claim()
	var request time.Time
	if err := db.QueryRowContext(ctx, "SELECT clock_timestamp()").Scan(&request); err != nil {
		t.Fatal(err)
	}
	if err := store.Yield(ctx, before); err != nil {
		t.Fatal(err)
	}
	resumed := claim()
	if resumed.generation != before.generation {
		t.Fatal("fixture did not resume the pre-request generation")
	}
	step(resumed, "")
	check(resumed, nil, nil)
	check(resumed, &request, identity.ErrAccountConflict)

	newer := step(claim(), "")
	check(newer, &request, nil)
	partial := step(claim(), "next")
	if _, _, err := store.ScanPage(ctx, partial, fakeDiscovery(func(context.Context, provider.Scope, string) (provider.Page, error) {
		return provider.Page{}, &provider.Failure{Kind: provider.ExpiredCursor}
	})); !provider.IsFailure(err, provider.ExpiredCursor) {
		t.Fatalf("fixture did not interrupt the latest generation: %v", err)
	}
	check(partial, &request, identity.ErrAccountConflict)

	verified := step(claim(), "")
	check(verified, &request, nil)
	if err := dbutil.WithTransaction(ctx, db, nil, func(tx *sql.Tx) error {
		return RecordObservedAssetStatus(ctx, tx, verified.id, system, "off")
	}); err != nil {
		t.Fatal(err)
	}
	check(verified, &request, identity.ErrAccountConflict)

	legacy := step(claim(), "")
	if _, err := db.ExecContext(ctx, "DELETE FROM cmp_bare_metal_scan_proofs WHERE scope_id=$1", legacy.id); err != nil {
		t.Fatal(err)
	}
	check(legacy, nil, identity.ErrAccountConflict)
	latest := step(claim(), "")
	check(latest, &request, nil)

	assertInterrupted := func(since time.Time, want bool) {
		t.Helper()
		err := dbutil.WithTransaction(ctx, db, nil, func(tx *sql.Tx) error {
			got, err := BareMetalOfflineInterrupted(ctx, tx, latest.id, system, since)
			if err == nil && got != want {
				t.Errorf("interrupted since %s: got %v, want %v", since, got, want)
			}
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	assertInterrupted(request, false)
	present := objects
	objects = nil
	step(claim(), "")
	objects = present
	check(step(claim(), ""), &request, nil)
	assertInterrupted(request, true)
	if err := db.QueryRowContext(ctx, "SELECT clock_timestamp()").Scan(&request); err != nil {
		t.Fatal(err)
	}
	assertInterrupted(request, false)
	if err := dbutil.WithTransaction(ctx, db, nil, func(tx *sql.Tx) error {
		return RecordObservedAssetStatus(ctx, tx, latest.id, system, "on")
	}); err != nil {
		t.Fatal(err)
	}
	check(step(claim(), ""), &request, nil)
	assertInterrupted(request, true)
}
