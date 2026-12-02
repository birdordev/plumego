package cloudtest

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"sync/atomic"
	"testing"

	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/inventory"
)

func TestAcceptanceHybridInventoryReadBudget(t *testing.T) {
	for _, vendor := range hybridInventoryVendors() {
		t.Run(vendor.name, func(t *testing.T) {
			db := dbtest.Open(t)
			seedInventoryProviderProject(t, db)
			task := registerHybridInventorySchedule(t, db, vendor.name, vendor.region, vendor.identity)
			execFreshness(t, db, `INSERT INTO cmp_cloud_read_budgets
				(provider,remote_identity,api_class,min_interval_ms,next_at)
				VALUES ($1,$2,'identity',40,clock_timestamp()+interval '1 minute')`, vendor.name, vendor.identity)
			execFreshness(t, db, `INSERT INTO cmp_inventory_read_budgets
				(provider,tenant_id,account_id,region,api_class,schedule_kind,min_interval_ms)
				VALUES ($1,'tenant','hybrid',$2,'inventory','instance',60000)`, vendor.name, vendor.region)
			execFreshness(t, db, `UPDATE cmp_inventory_schedules SET lease_until=NULL,next_at=clock_timestamp(),failures=2,last_outcome='failure'`)
			fixture := &hybridInventoryFixture{t: t}
			fixture.pageStatus.Store(http.StatusOK)
			var identities, pages atomic.Int32
			var lastIdentityReservation atomic.Int64
			transport := inventorySampleTransport(func(req *http.Request) (*http.Response, error) {
				if isHybridIdentityRequest(req) {
					var assigned int64
					if err := db.QueryRowContext(req.Context(), `SELECT (extract(epoch FROM next_at)*1000000)::bigint
						FROM cmp_cloud_read_budgets WHERE provider=$1 AND api_class='identity'`, vendor.name).Scan(&assigned); err != nil {
						return nil, err
					}
					if assigned <= lastIdentityReservation.Swap(assigned) {
						t.Error("identity request was sent without an independent reservation")
					}
					identities.Add(1)
				} else {
					pages.Add(1)
				}
				return fixture.RoundTrip(req)
			})
			profiles := map[string]string{task.CredentialRef: vendor.writeProfile(t)}
			execute := cloud.InventoryScheduleExecutor(db, profiles, transport)
			stop, wait := runManagedSchedule(t, db, execute)
			waitHybridBudgetDeferral(t, db, true)
			if identities.Load() != 0 || pages.Load() != 0 {
				t.Fatal("identity budget deferred after an outbound request")
			}

			execFreshness(t, db, `UPDATE cmp_cloud_read_budgets SET next_at='-infinity';
				UPDATE cmp_inventory_schedules SET next_at=clock_timestamp()`)
			waitHybridBudgetDeferral(t, db, false)
			stop()
			wait()
			var checkpoint bool
			err := db.QueryRowContext(t.Context(), `SELECT running AND pages=1 AND cursor='next-asset'
				AND lease_until<=clock_timestamp() FROM cmp_inventory_scopes`).Scan(&checkpoint)
			if err != nil || !checkpoint || identities.Load() != vendor.identityCalls || pages.Load() != 1 {
				t.Fatalf("first page was not held correctly: checkpoint=%t identities=%d pages=%d error=%v",
					checkpoint, identities.Load(), pages.Load(), err)
			}

			execFreshness(t, db, `UPDATE cmp_inventory_read_budgets SET next_at='-infinity';
				UPDATE cmp_inventory_schedules SET next_at=clock_timestamp()`)
			stop, wait = runManagedSchedule(t, db, execute)
			pitrWait(t, "resumed hybrid inventory", func(ctx context.Context) (bool, error) {
				var complete bool
				err := db.QueryRowContext(ctx, `SELECT last_outcome='success' AND failures=0 AND lease_until IS NULL
					FROM cmp_inventory_schedules`).Scan(&complete)
				return complete, err
			})
			stop()
			wait()
			if identities.Load() != 2*vendor.identityCalls || pages.Load() != 2 || fixture.firstPages.Load() != 1 {
				t.Fatalf("replacement controller did not resume the committed cursor: identities=%d pages=%d first=%d",
					identities.Load(), pages.Load(), fixture.firstPages.Load())
			}
			assertHybridInventoryState(t, readHybridInventoryState(t, db, task.Key), "", false)
		})
	}
}

func waitHybridBudgetDeferral(t *testing.T, db *sql.DB, identity bool) {
	t.Helper()
	pitrWait(t, "hybrid inventory quota deferral", func(ctx context.Context) (bool, error) {
		var deferred bool
		err := db.QueryRowContext(ctx, `SELECT COALESCE(
			s.next_at>statement_timestamp() AND s.lease_until IS NULL AND s.failures=2 AND s.last_outcome='failure'
			AND s.next_at=CASE WHEN $1::boolean THEN (SELECT next_at FROM cmp_cloud_read_budgets WHERE api_class='identity')
			ELSE (SELECT next_at FROM cmp_inventory_read_budgets WHERE api_class='inventory') END
			AND d.lease_until IS NULL AND d.cooldown_until IS NULL,false)
			FROM cmp_inventory_schedules AS s LEFT JOIN cmp_inventory_account_dispatch AS d USING (tenant_id,account_id)`,
			identity).Scan(&deferred)
		return deferred, err
	})
}

func TestAcceptanceHybridInventoryBudgetRejectsRotatedCredential(t *testing.T) {
	for _, vendor := range hybridInventoryVendors() {
		t.Run(vendor.name, func(t *testing.T) {
			db := dbtest.Open(t)
			seedInventoryProviderProject(t, db)
			task := registerHybridInventorySchedule(t, db, vendor.name, vendor.region, vendor.identity)
			fixture := &hybridInventoryFixture{t: t}
			var calls atomic.Int32
			transport := inventorySampleTransport(func(req *http.Request) (*http.Response, error) {
				if calls.Add(1) == 1 {
					if !isHybridIdentityRequest(req) {
						t.Error("expected a credential call before the listing")
					}
					if _, err := db.ExecContext(req.Context(), `UPDATE cmp_cloud_accounts SET credential_revision=2
						WHERE tenant_id='tenant' AND account_id='hybrid'`); err != nil {
						return nil, err
					}
				}
				return fixture.RoundTrip(req)
			})
			execute := cloud.InventoryScheduleExecutor(db, map[string]string{task.CredentialRef: vendor.writeProfile(t)}, transport)
			want := inventory.ErrStale
			if vendor.name == "openstack" {
				// Keystone 完成后，仓储在领取盘点范围时发现凭据已经换代。
				want = inventory.ErrUnavailable
			}
			if _, err := execute(t.Context(), task); !errors.Is(err, want) || calls.Load() != 1 {
				t.Fatalf("old credential continued after rotation: requests=%d error=%v", calls.Load(), err)
			}
		})
	}
}

func isHybridIdentityRequest(req *http.Request) bool {
	return req.URL.Host == "sts.us-east-1.amazonaws.com" || req.URL.Host == "keystone.example.invalid"
}
