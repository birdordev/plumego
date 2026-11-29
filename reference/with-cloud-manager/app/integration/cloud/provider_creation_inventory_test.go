package cloudtest

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

func assertCreationFencesInventoryPage(t *testing.T, db *sql.DB, key inventory.Key, before []provider.Object, confirm func() provider.Object) {
	t.Helper()
	ctx := t.Context()
	store := inventory.NewStore(db)
	claim, err := store.Claim(ctx, key, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	const cursor = "page-before-resource-creation"
	claim, complete, err := store.ScanPage(ctx, claim, managedDiscovery(func(context.Context, string) (provider.Page, error) {
		return provider.Page{Next: cursor, Objects: before}, nil
	}))
	if err != nil || complete {
		t.Fatalf("could not save an inventory checkpoint: complete=%v err=%v", complete, err)
	}
	var returned bool
	_, complete, err = store.ScanPage(ctx, claim, managedDiscovery(func(_ context.Context, requested string) (provider.Page, error) {
		if requested != cursor {
			t.Fatalf("wrong in-flight cursor: %q", requested)
		}
		stale := confirm()
		returned = true
		return provider.Page{Objects: []provider.Object{stale}}, nil
	}))
	if !returned || complete || !errors.Is(err, inventory.ErrStale) {
		t.Fatalf("pre-creation inventory page was not fenced: returned=%v complete=%v err=%v", returned, complete, err)
	}
	var running bool
	var savedCursor string
	var pages int
	err = db.QueryRowContext(ctx, `SELECT running,cursor,pages FROM cmp_inventory_scopes
		WHERE (tenant_id,account_id,region,kind)=($1,$2,$3,$4)`, key.Tenant, key.Account, key.Region, key.Kind).
		Scan(&running, &savedCursor, &pages)
	if err != nil || running || savedCursor != "" || pages != 0 {
		t.Fatalf("creation left the old inventory checkpoint active: running=%v cursor=%q pages=%d err=%v", running, savedCursor, pages, err)
	}
}
