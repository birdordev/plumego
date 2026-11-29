package inventory

import (
	"context"
	"errors"
	"testing"
	"time"

	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/provider"
)

func TestAcceptanceMissingObservationRespectsCommittedAssetState(t *testing.T) {
	db := dbtest.Open(t)
	db.SetMaxOpenConns(4)
	ctx := t.Context()
	if err := identity.Migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	if err := Migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO cmp_tenants VALUES ('lab');
		INSERT INTO cmp_projects VALUES ('lab','compute');
		INSERT INTO cmp_cloud_accounts (tenant_id,account_id,project_id,provider,remote_identity,credential_ref,mode)
		VALUES ('lab','cloud','compute','tencent-cvm','fixture-account','fixture/readonly','read_only')`); err != nil {
		t.Fatal(err)
	}
	store := NewStore(db)
	key := Key{Tenant: "lab", Account: "cloud", Region: "test-region", Kind: provider.Instance}
	scan := func(objects ...provider.Object) {
		t.Helper()
		claim, err := store.Claim(ctx, key, time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		if _, done, err := store.ScanPage(ctx, claim, fakeDiscovery(func(context.Context, provider.Scope, string) (provider.Page, error) {
			return provider.Page{Objects: objects}, nil
		})); err != nil || !done {
			t.Fatalf("scan did not finish: %t %v", done, err)
		}
	}
	scan(provider.Object{ID: "present", Name: "present"}, provider.Object{ID: "removed", Name: "removed"})
	scan()

	for _, tc := range []struct {
		id              string
		committedAbsent bool
	}{
		{id: "present"},
		{id: "removed", committedAbsent: true},
	} {
		t.Run(tc.id, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
			defer cancel()
			writer, err := db.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = writer.Rollback() }()
			var scopeID, generation int64
			var blocker int
			if err := writer.QueryRowContext(ctx, `SELECT scope_id,generation,pg_backend_pid()
				FROM cmp_inventory_scopes WHERE (tenant_id,account_id,region,kind)=($1,$2,$3,$4) FOR UPDATE`,
				key.Tenant, key.Account, key.Region, key.Kind).Scan(&scopeID, &generation, &blocker); err != nil {
				t.Fatal(err)
			}
			if tc.committedAbsent {
				_, err = writer.ExecContext(ctx, `UPDATE cmp_inventory_objects SET removed_at=statement_timestamp()
					WHERE (scope_id,external_id)=($1,$2)`, scopeID, tc.id)
			} else {
				err = upsert(ctx, writer, scopeID, generation, key.Kind, []provider.Object{{ID: tc.id, Name: "confirmed-present"}})
			}
			if err != nil {
				t.Fatal(err)
			}

			type outcome struct {
				removed bool
				err     error
			}
			result := make(chan outcome, 1)
			go func() {
				removed, err := store.ConfirmMissing(ctx, key, tc.id, fakeObserver(func(context.Context, provider.Scope, string) (provider.Object, error) {
					if tc.committedAbsent {
						return provider.Object{ID: tc.id, Name: "late-reply"}, nil
					}
					return provider.Object{}, &provider.Failure{Kind: provider.Absent}
				}))
				result <- outcome{removed: removed, err: err}
			}()
			poll := time.NewTicker(10 * time.Millisecond)
			defer poll.Stop()
			for {
				var waiting bool
				if err := db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM pg_stat_activity
					WHERE $1=ANY(pg_blocking_pids(pid)))`, blocker).Scan(&waiting); err != nil {
					t.Fatal(err)
				}
				if waiting {
					break
				}
				select {
				case early := <-result:
					t.Fatalf("confirmation did not wait for the concurrent writer: %+v", early)
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				case <-poll.C:
				}
			}
			if err := writer.Commit(); err != nil {
				t.Fatal(err)
			}
			confirmed := <-result
			if confirmed.removed || !errors.Is(confirmed.err, ErrStale) {
				t.Fatalf("a stale point observation overwrote the committed state: %+v", confirmed)
			}
			var removed bool
			var name string
			if err := db.QueryRowContext(ctx, `SELECT removed_at IS NOT NULL,name FROM cmp_inventory_objects
				WHERE (scope_id,external_id)=($1,$2)`, scopeID, tc.id).Scan(&removed, &name); err != nil {
				t.Fatal(err)
			}
			if removed != tc.committedAbsent || (!removed && name != "confirmed-present") {
				t.Fatalf("unexpected asset state: removed=%t name=%q", removed, name)
			}
		})
	}
}
