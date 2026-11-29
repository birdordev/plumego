package inventory

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"with-cloud-manager/internal/dbschema"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/provider"
)

func TestAcceptanceInventoryPageRejectsExpiredLeasesBehindLocks(t *testing.T) {
	for _, tc := range []struct {
		name, lockSQL string
		scheduled     bool
	}{
		{"scan lock", `SELECT scope_id FROM cmp_inventory_scopes WHERE scope_id=$1 FOR UPDATE`, false},
		{"scan asset lock", `SELECT scope_id FROM cmp_inventory_objects WHERE scope_id=$1 AND external_id='kept' FOR UPDATE`, false},
		{"schedule lock", `SELECT schedule_id FROM cmp_inventory_schedules WHERE schedule_id=$1 FOR UPDATE`, true},
		{"schedule asset lock", `SELECT scope_id FROM cmp_inventory_objects WHERE scope_id=$1 AND external_id='kept' FOR UPDATE`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			store, key := inventoryLeaseFixture(t, tc.scheduled)
			db, ctx := store.db, t.Context()
			claim, err := store.Claim(ctx, key, time.Minute)
			if err != nil {
				t.Fatal(err)
			}
			first := fakeDiscovery(func(context.Context, provider.Scope, string) (provider.Page, error) {
				return provider.Page{Objects: []provider.Object{{ID: "kept", Name: "before"}, {ID: "missing", Name: "missing"}}}, nil
			})
			if _, done, err := store.ScanPage(ctx, claim, first); err != nil || !done {
				t.Fatalf("initial snapshot did not finish: %t %v", done, err)
			}
			var completed time.Time
			if err := db.QueryRowContext(ctx, `SELECT completed_at FROM cmp_inventory_scopes WHERE scope_id=$1`, claim.id).Scan(&completed); err != nil {
				t.Fatal(err)
			}

			lockID := claim.id
			expireSQL := `UPDATE cmp_inventory_scopes SET lease_until=clock_timestamp()+interval '2 seconds'
				WHERE scope_id=$1 RETURNING lease_until`
			leaseID := claim.id
			if tc.scheduled {
				var schedule ScheduleLease
				err = db.QueryRowContext(ctx, `INSERT INTO cmp_inventory_schedules (tenant_id,account_id,region,kind,interval_seconds,fence,lease_until)
					VALUES ($1,$2,$3,$4,60,1,clock_timestamp()+interval '1 minute') RETURNING schedule_id,fence`,
					key.Tenant, key.Account, key.Region, key.Kind).Scan(&schedule.ID, &schedule.Fence)
				if err != nil {
					t.Fatal(err)
				}
				claim, err = store.ClaimScheduled(ctx, key, time.Minute, 1, schedule)
				if tc.name == "schedule lock" {
					lockID = schedule.ID
				}
				leaseID = schedule.ID
				expireSQL = `UPDATE cmp_inventory_schedules SET lease_until=clock_timestamp()+interval '2 seconds'
					WHERE schedule_id=$1 RETURNING lease_until`
			} else {
				claim, err = store.Claim(ctx, key, time.Minute)
			}
			if err != nil {
				t.Fatal(err)
			}
			claim, _, err = store.ScanPage(ctx, claim, fakeDiscovery(func(context.Context, provider.Scope, string) (provider.Page, error) {
				return provider.Page{Next: "last"}, nil
			}))
			if err != nil {
				t.Fatal(err)
			}
			var expiry time.Time
			if err := db.QueryRowContext(ctx, expireSQL, leaseID).Scan(&expiry); err != nil {
				t.Fatal(err)
			}
			assertLateInventoryPageRejected(t, store, claim, tc.lockSQL, lockID, expiry)
			var intact bool
			err = db.QueryRowContext(ctx, `SELECT s.running AND s.cursor='last' AND s.completed_at=$2
				AND count(o.external_id)=2 AND bool_and(o.missing_generation IS NULL AND o.removed_at IS NULL)
				AND bool_or(o.external_id='kept' AND o.name='before')
				FROM cmp_inventory_scopes AS s JOIN cmp_inventory_objects AS o USING (scope_id)
				WHERE s.scope_id=$1 GROUP BY s.scope_id`, claim.id, completed).Scan(&intact)
			if err != nil || !intact {
				t.Fatalf("late page changed the previous checkpoint or assets: %t %v", intact, err)
			}
		})
	}
}

func inventoryLeaseFixture(t *testing.T, scheduled bool) (Store, Key) {
	t.Helper()
	db, ctx := dbtest.Open(t), t.Context()
	for _, migrate := range []func(context.Context, *sql.DB) error{identity.Migrate, Migrate} {
		if err := migrate(ctx, db); err != nil {
			t.Fatal(err)
		}
	}
	if scheduled {
		for _, version := range []string{"0004_inventory_schedules", "0085_cluster_node_pool_schedules"} {
			if err := dbschema.Apply(ctx, db, version); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO cmp_tenants VALUES ('tenant');
		INSERT INTO cmp_projects VALUES ('tenant','project');
		INSERT INTO cmp_cloud_accounts (tenant_id,account_id,project_id,provider,remote_identity,credential_ref,mode)
		VALUES ('tenant','cloud','project','tencent-cvm','fixture-cloud','fixture/readonly','read_only')`); err != nil {
		t.Fatal(err)
	}
	return NewStore(db), Key{Tenant: "tenant", Account: "cloud", Region: "test-region", Kind: provider.Instance}
}

func assertLateInventoryPageRejected(t *testing.T, store Store, claim Claim, lockSQL string, lockID int64, expiry time.Time) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	ready, deliver := make(chan struct{}), make(chan struct{})
	result := make(chan error, 1)
	go func() {
		_, _, err := store.ScanPage(ctx, claim, fakeDiscovery(func(context.Context, provider.Scope, string) (provider.Page, error) {
			close(ready)
			select {
			case <-ctx.Done():
				return provider.Page{}, ctx.Err()
			case <-deliver:
				return provider.Page{Objects: []provider.Object{{ID: "kept", Name: "late"}, {ID: "phantom", Name: "phantom"}}}, nil
			}
		}))
		result <- err
	}()
	select {
	case <-ready:
	case err := <-result:
		t.Fatalf("scan did not start the provider request: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	lock, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lock.Rollback() }()
	var locked int64
	if err := lock.QueryRowContext(ctx, lockSQL, lockID).Scan(&locked); err != nil {
		t.Fatal(err)
	}
	var blocker int
	if err := lock.QueryRowContext(ctx, `SELECT pg_backend_pid()`).Scan(&blocker); err != nil {
		t.Fatal(err)
	}
	close(deliver)
	poll := time.NewTicker(10 * time.Millisecond)
	defer poll.Stop()
	for {
		var waiting bool
		if err := store.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM pg_stat_activity WHERE $1=ANY(pg_blocking_pids(pid)))`,
			blocker).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting {
			break
		}
		select {
		case err := <-result:
			t.Fatalf("page did not wait for the locked row: %v", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-poll.C:
		}
	}
	if _, err := lock.ExecContext(ctx, `SELECT pg_sleep_until($1)`, expiry); err != nil {
		t.Fatal(err)
	}
	if err := lock.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-result; !errors.Is(err, ErrStale) {
		t.Fatalf("page expired during lock wait but was still accepted: %v", err)
	}
}
