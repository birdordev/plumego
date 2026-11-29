package cloudtest

import (
	"context"
	"database/sql"
	"errors"
	"sync/atomic"
	"testing"

	"with-cloud-manager/internal/provider"
)

func verifyBucketWriteReadBudget(t *testing.T, db *sql.DB, fixture *bucketFixture, id string, writes *atomic.Int32, approve func()) {
	t.Helper()
	reserve := func(ctx context.Context) error {
		if _, err := db.ExecContext(ctx, `INSERT INTO cmp_cloud_read_budgets
			(provider,remote_identity,api_class,min_interval_ms) VALUES ($1,$2,'control-read',60000)`,
			fixture.vendor, fixture.remoteIdentity()); err != nil {
			return err
		}
		var granted bool
		if err := db.QueryRowContext(ctx, `SELECT lease_valid AND retry_at IS NULL FROM cmp_reserve_cloud_read
			($1,'tenant','fixture-inventory',$2,'global','control-read',clock_timestamp()+interval '1 minute',NULL)`,
			fixture.vendor, fixture.remoteIdentity()).Scan(&granted); err != nil {
			return err
		}
		if !granted {
			return errors.New("another workflow could not reserve the fixture's shared read budget")
		}
		return nil
	}
	clearBudget := func() {
		t.Helper()
		pitrExec(t, db, "DELETE FROM cmp_cloud_read_budgets WHERE (provider,remote_identity,api_class)=($1,$2,'control-read')",
			fixture.vendor, fixture.remoteIdentity())
	}
	reads := fixture.firstReads.Load()
	fixture.changeDuringBucketRead(1, reserve)
	approve()
	pitrWait(t, "bucket preflight to release its lease without recording dispatch", func(ctx context.Context) (bool, error) {
		var deferred bool
		err := db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM cmp_instance_operations AS o
			JOIN cmp_operation_tasks AS t ON t.id=o.operation_id
			JOIN cmp_cloud_read_budgets AS b ON (b.provider,b.remote_identity,b.api_class)=($2,$3,'control-read')
			WHERE o.operation_id=$1 AND o.status='queued' AND t.status='queued'
			  AND t.available_at=b.next_at AND t.attempts=0 AND t.lease_owner IS NULL
			  AND NOT EXISTS (SELECT 1 FROM cmp_instance_operation_events AS e
			                  WHERE e.operation_id=o.operation_id AND e.status='applying'))`,
			id, fixture.vendor, fixture.remoteIdentity()).Scan(&deferred)
		return deferred, err
	})
	if writes.Load() != 0 || fixture.firstReads.Load()-reads != 1 || fixture.writeCredentials.Load() != 0 {
		t.Fatal("bucket preflight sent an unbudgeted request or recorded a write")
	}

	reads = fixture.firstReads.Load()
	fixture.changeDuringBucketRead(2, func(ctx context.Context) error {
		if fixture.vendor == provider.HuaweiECS && fixture.writeCredentials.Load() != 1 {
			return errors.New("OBS had not requested its write credential before the final list")
		}
		return reserve(ctx)
	})
	clearBudget()
	pitrExec(t, db, "UPDATE cmp_operation_tasks SET available_at=clock_timestamp() WHERE id=$1 AND status='queued'", id)
	pitrWait(t, "bucket PUT to complete with a full read budget", func(ctx context.Context) (bool, error) {
		var accepted bool
		err := db.QueryRowContext(ctx, `SELECT status='observing' FROM cmp_instance_operations WHERE operation_id=$1`, id).Scan(&accepted)
		return accepted, err
	})
	if writes.Load() != 1 || fixture.beforeList.Load() != nil || fixture.firstReads.Load()-reads != 2 {
		t.Fatalf("bucket sent requests beyond the budget before PUT: lists=%d, writes=%d", fixture.firstReads.Load()-reads, writes.Load())
	}
	clearBudget()
}
