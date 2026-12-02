package cloudtest

import (
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"with-cloud-manager/internal/controller"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

func prepareSiteBudgetTask(t *testing.T, db *sql.DB, vendor, region, remote string, kind provider.Kind) controller.Task {
	t.Helper()
	task := controller.Task{
		Provider: vendor, CredentialRef: "fixture/site-read", CredentialRevision: 1, ScheduleKind: string(kind),
		Key: inventory.Key{Tenant: "tenant", Account: "site", Region: region, Kind: kind},
	}
	execFreshness(t, db, `INSERT INTO cmp_cloud_accounts
		(tenant_id,account_id,project_id,provider,remote_identity,credential_ref,mode,credential_revision)
		VALUES ('tenant','site','project',$1,$2,$3,'read_only',1)`, vendor, remote, task.CredentialRef)
	err := db.QueryRowContext(t.Context(), `INSERT INTO cmp_inventory_schedules
		(tenant_id,account_id,region,kind,interval_seconds,fence,lease_until)
		VALUES ('tenant','site',$1,$2,300,1,now()+interval '3 minutes')
		RETURNING schedule_id,fence`, region, kind).Scan(&task.Lease.ID, &task.Lease.Fence)
	if err != nil {
		t.Fatal(err)
	}
	return task
}

func writeSiteBudgetProfile(t *testing.T, profile any) string {
	t.Helper()
	body, err := json.Marshal(profile)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "profile.json")
	if err := os.WriteFile(path, body, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func setSiteReadBudgets(t *testing.T, db *sql.DB, vendor, remote string) {
	t.Helper()
	execFreshness(t, db, `INSERT INTO cmp_cloud_read_budgets (provider,remote_identity,api_class,min_interval_ms,next_at)
		VALUES ($1,$2,'identity',20,clock_timestamp()+interval '1 hour')`, vendor, remote)
	execFreshness(t, db, `INSERT INTO cmp_inventory_read_budgets (provider,tenant_id,account_id,api_class,min_interval_ms)
		VALUES ($1,'tenant','site','inventory',20)`, vendor)
}

func assertSiteReadDeferred(t *testing.T, err error) {
	t.Helper()
	var deferred *provider.InventoryReadDeferred
	if !errors.As(err, &deferred) || !deferred.RetryAt.After(time.Now()) {
		t.Fatalf("expected a deferred vendor read with its retry time, got %v", err)
	}
}

func assertSiteInventoryUnchanged(t *testing.T, db *sql.DB, key inventory.Key, baseline time.Time, count int) {
	t.Helper()
	state := readHybridInventoryState(t, db, key)
	if !state.completed.Equal(baseline) || state.objects != count || state.missingOrRemoved != 0 {
		t.Fatalf("partial site scan changed published data: %+v", state)
	}
}
