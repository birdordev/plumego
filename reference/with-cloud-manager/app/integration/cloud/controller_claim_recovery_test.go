package cloudtest

import (
	"context"
	"database/sql"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"with-cloud-manager/internal/controller"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
)

func TestAcceptanceControllerResumesCommittedClaim(t *testing.T) {
	for _, tc := range []struct {
		name, kind, claimQuery, invalidateSQL string
	}{
		{name: "inventory", kind: "instance", claimQuery: "FROM leased AS l JOIN turned"},
		{name: "workload-watch", kind: controller.WorkloadWatchScheduleKind, claimQuery: "s.next_at,stamp.claimed_at"},
		{name: "revoked-credential", kind: "instance", claimQuery: "FROM leased AS l JOIN turned",
			invalidateSQL: "UPDATE cmp_cloud_accounts SET credential_revision=credential_revision+1"},
		{name: "different-row-version", kind: "instance", claimQuery: "FROM leased AS l JOIN turned",
			invalidateSQL: "UPDATE cmp_inventory_schedules SET interval_seconds=interval_seconds"},
		{name: "disabled-idle", kind: controller.IdleScheduleKind, claimQuery: "AND s.kind='instance-idle'",
			invalidateSQL: "UPDATE cmp_inventory_schedules SET enabled=false,lease_until=NULL,fence=fence+1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx, db := t.Context(), dbtest.Open(t)
			for _, migrate := range []func(context.Context, *sql.DB) error{identity.Migrate, inventory.Migrate, controller.Migrate} {
				if err := migrate(ctx, db); err != nil {
					t.Fatal(err)
				}
			}
			pitrExec(t, db, `INSERT INTO cmp_tenants VALUES ('tenant');
				INSERT INTO cmp_projects VALUES ('tenant','project');
				INSERT INTO cmp_cloud_accounts (tenant_id,account_id,project_id,provider,credential_ref,remote_identity,mode)
				VALUES ('tenant','cloud','project','tencent-cvm','fixture/reader','fixture-remote','read_only')`)
			var target string
			if tc.kind != "instance" {
				target = "fixture-target"
			}
			var id int64
			if err := db.QueryRowContext(ctx, `INSERT INTO cmp_inventory_schedules
				(tenant_id,account_id,region,kind,target_id,interval_seconds,next_at)
				VALUES ('tenant','cloud','ap-guangzhou',$1,$2,3600,clock_timestamp()+interval '1 hour') RETURNING schedule_id`, tc.kind, target).Scan(&id); err != nil {
				t.Fatal(err)
			}
			claimDB, fault := workerDBWithLostCommitReply(t, db)
			var inject atomic.Bool
			inject.Store(true)
			invalidated := tc.invalidateSQL != ""
			pollQuery := "WITH eligible AS MATERIALIZED"
			if tc.kind == controller.IdleScheduleKind {
				pollQuery = tc.claimQuery
			}
			polledAgain := make(chan struct{}, 1)
			fault.afterQuery = func(query string) {
				if strings.Contains(query, tc.claimQuery) && inject.Swap(false) {
					fault.armed.Store(true)
				}
				if invalidated && fault.replyLost.Load() && strings.Contains(query, pollQuery) {
					select {
					case polledAgain <- struct{}{}:
					default:
					}
				}
			}
			if invalidated {
				fault.onReplyLoss = func() {
					if _, err := db.ExecContext(ctx, tc.invalidateSQL); err != nil {
						t.Error(err)
					}
				}
			}
			var claims, executions atomic.Int32
			store := controller.NewStore(claimDB).WithDispatchObserver(func(event controller.DispatchObservation) {
				if event.ScheduleID != id || event.Fence != 1 || event.CredentialRevision != 1 || event.ClaimedAt.Before(event.DueAt) {
					t.Errorf("unexpected recovered claim: %+v", event)
				}
				claims.Add(1)
			})
			execute := func(_ context.Context, task controller.Task) (controller.Publish, error) {
				if task.Lease.ID != id || task.Lease.Fence != 1 || task.CredentialRevision != 1 {
					t.Errorf("unexpected recovered task: %+v", task.Lease)
				}
				executions.Add(1)
				return nil, nil
			}
			run := store.Run
			switch tc.kind {
			case controller.WorkloadWatchScheduleKind:
				run = store.RunWorkloadWatch
			case controller.IdleScheduleKind:
				run = store.RunIdleAnalysis
			}
			if !invalidated {
				runClusterScheduleWith(t, db, id, execute, "success", 0, run)
				if !fault.replyLost.Load() || claims.Load() != 1 || executions.Load() != 1 {
					t.Fatalf("expected one recovered claim and execution: loss=%t claims=%d executions=%d",
						fault.replyLost.Load(), claims.Load(), executions.Load())
				}
				return
			}
			pitrExec(t, db, `UPDATE cmp_inventory_schedules SET next_at=clock_timestamp()`)
			runCtx, stop := context.WithTimeout(ctx, 10*time.Second)
			defer stop()
			done := make(chan error, 1)
			go func() { done <- run(runCtx, execute) }()
			select {
			case <-polledAgain:
			case <-runCtx.Done():
				t.Error("controller did not continue polling after invalidating the claim")
			}
			stop()
			if err := <-done; err != nil {
				t.Error(err)
			}
			if !fault.replyLost.Load() || claims.Load() != 0 || executions.Load() != 0 {
				t.Fatalf("invalidated claim continued: loss=%t claims=%d executions=%d", fault.replyLost.Load(), claims.Load(), executions.Load())
			}
		})
	}
}
