package cloudtest

import (
	"context"
	"database/sql"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"

	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/controller"
	"with-cloud-manager/internal/inventory"
)

func verifyScheduledInventoryBudget(t *testing.T, db *sql.DB, key inventory.Key, provider, cursor, ref, path string,
	transport http.RoundTripper, firstPage, secondPage *atomic.Int32,
) {
	t.Helper()
	firstCount, secondCount := firstPage.Load(), secondPage.Load()
	var identityCalls atomic.Int32
	counted := inventorySampleTransport(func(req *http.Request) (*http.Response, error) {
		if req.Header.Get("X-TC-Action") == "GetCallerIdentity" || req.Header.Get("X-ACS-Action") == "GetCallerIdentity" ||
			req.URL.Path == "/v3/auth/tokens" {
			identityCalls.Add(1)
		}
		return transport.RoundTrip(req)
	})
	pitrExec(t, db, `INSERT INTO cmp_inventory_read_budgets
		(provider,tenant_id,account_id,region,api_class,schedule_kind,min_interval_ms,next_at)
		VALUES ($1,$2,$3,$4,'identity','instance',60000,clock_timestamp()+interval '1 minute'),
		       ($1,$2,$3,$4,'inventory','instance',60000,'-infinity')`, provider, key.Tenant, key.Account, key.Region)
	pitrExec(t, db, `UPDATE cmp_inventory_schedules
		SET next_at=clock_timestamp(),failures=2,last_outcome='failure'
		WHERE (tenant_id,account_id,kind)=($1,$2,'instance')`, key.Tenant, key.Account)
	start := func() func() {
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() {
			done <- controller.NewStore(db).Run(ctx, cloud.InventoryScheduleExecutor(db, map[string]string{ref: path}, counted))
		}()
		stop := sync.OnceFunc(func() {
			cancel()
			if err := <-done; err != nil {
				t.Error(err)
			}
		})
		t.Cleanup(stop)
		return stop
	}
	waitDeferred := func(class string) {
		t.Helper()
		pitrWait(t, class+" quota deferral", func(ctx context.Context) (bool, error) {
			var ok bool
			err := db.QueryRowContext(ctx, `SELECT s.next_at=b.next_at AND b.next_at>statement_timestamp()
				AND s.lease_until IS NULL AND s.failures=2 AND s.last_outcome='failure'
				AND d.lease_until IS NULL AND d.cooldown_until IS NULL
				FROM cmp_inventory_schedules AS s
				JOIN cmp_inventory_read_budgets AS b ON (s.tenant_id,s.account_id,s.region,s.kind)=(b.tenant_id,b.account_id,b.region,b.schedule_kind)
				JOIN cmp_inventory_account_dispatch AS d ON (s.tenant_id,s.account_id)=(d.tenant_id,d.account_id)
				WHERE (b.provider,b.tenant_id,b.account_id,b.api_class)=($1,$2,$3,$4)`, provider, key.Tenant, key.Account, class).Scan(&ok)
			return ok, err
		})
	}
	makeDue := func(class string) {
		t.Helper()
		pitrExec(t, db, `UPDATE cmp_inventory_read_budgets SET next_at='-infinity' WHERE provider=$1 AND api_class=$2`, provider, class)
	}
	reschedule := func() {
		t.Helper()
		pitrExec(t, db, `UPDATE cmp_inventory_schedules SET next_at=clock_timestamp()
			WHERE (tenant_id,account_id,kind)=($1,$2,'instance')`, key.Tenant, key.Account)
	}
	initial := start()
	waitDeferred("identity")
	if identityCalls.Load() != 0 || firstPage.Load() != firstCount || secondPage.Load() != secondCount {
		t.Fatal("a provider request escaped the identity budget")
	}
	makeDue("identity")
	reschedule()
	waitDeferred("inventory")
	initial()
	var checkpoint bool
	if err := db.QueryRowContext(t.Context(), `SELECT running AND pages=1 AND cursor=$4 AND lease_until<=clock_timestamp()
		FROM cmp_inventory_scopes WHERE (tenant_id,account_id,region,kind)=($1,$2,$3,'instance')`,
		key.Tenant, key.Account, key.Region, cursor).Scan(&checkpoint); err != nil || !checkpoint {
		t.Fatalf("deferral lost the first page checkpoint: %t %v", checkpoint, err)
	}
	if identityCalls.Load() != 1 || firstPage.Load() != firstCount+1 || secondPage.Load() != secondCount {
		t.Fatalf("unexpected outbound requests before budget resumed: identity=%d pages=%d/%d", identityCalls.Load(), firstPage.Load(), secondPage.Load())
	}
	makeDue("identity")
	makeDue("inventory")
	reschedule()
	resumed := start()
	defer resumed()
	pitrWait(t, "inventory completion by replacement controller", func(ctx context.Context) (bool, error) {
		var ok bool
		err := db.QueryRowContext(ctx, `SELECT last_outcome='success' AND failures=0 AND lease_until IS NULL
			FROM cmp_inventory_schedules WHERE (tenant_id,account_id,kind)=($1,$2,'instance')`, key.Tenant, key.Account).Scan(&ok)
		return ok, err
	})
	if identityCalls.Load() != 2 || firstPage.Load() != firstCount+1 || secondPage.Load() != secondCount+1 {
		t.Fatalf("replacement controller sent unexpected requests: identity=%d pages=%d/%d", identityCalls.Load(), firstPage.Load(), secondPage.Load())
	}
}
