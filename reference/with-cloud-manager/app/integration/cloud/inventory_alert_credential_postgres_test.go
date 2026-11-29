package cloudtest

import (
	"context"
	"database/sql"
	"testing"

	"with-cloud-manager/internal/alerts"
	"with-cloud-manager/internal/controller"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

func TestAcceptanceInventoryStaleAlertsRequireCurrentCredentials(t *testing.T) {
	db, _ := prepareFreshnessReport(t)
	ctx := t.Context()
	execFreshness(t, db, `UPDATE cmp_inventory_schedules SET next_at=statement_timestamp()+interval '1 hour';
		UPDATE cmp_inventory_schedules SET scheduled_at=statement_timestamp()-interval '1 hour'
		WHERE tenant_id='lab' AND enabled AND kind='instance';
		UPDATE cmp_project_alert_checks SET next_at=statement_timestamp()+interval '1 hour'`)
	keys := []inventory.Key{
		{Tenant: "lab", Account: "tc", Region: "ap-test", Kind: provider.Instance},
		{Tenant: "lab", Account: "ali", Region: "cn-test", Kind: provider.Instance},
		{Tenant: "lab", Account: "hw", Region: "cn-test", Kind: provider.Instance},
	}
	inv := inventory.NewStore(db)
	for _, key := range keys {
		finishFreshnessScan(t, inv, startFreshnessScan(t, inv, key))
	}
	var workloadID, bucketID int64
	register := func(region, kind, target string, id *int64) {
		t.Helper()
		if err := db.QueryRowContext(ctx, `INSERT INTO cmp_inventory_schedules
			(tenant_id,account_id,region,kind,target_id,interval_seconds,scheduled_at,next_at)
			VALUES ('lab','tc',$1,$2,$3,300,statement_timestamp()-interval '1 hour',statement_timestamp()+interval '1 hour')
			RETURNING schedule_id`, region, kind, target).Scan(id); err != nil {
			t.Fatal(err)
		}
	}
	register("ap-test", controller.WorkloadScheduleKind, "cls-fixture", &workloadID)
	register(provider.ObjectBucketGlobalScope, controller.BucketVersioningScheduleKind, "", &bucketID)
	scheduler := controller.NewStore(db)
	workload := func(context.Context, controller.Task) (controller.Publish, error) {
		return func(context.Context, *sql.Tx) error { return nil }, nil
	}
	bucket := func(next string) controller.Execute {
		return func(ctx context.Context, task controller.Task) (controller.Publish, error) {
			return scheduler.PrepareBucketSettingSweep(ctx, task, func(context.Context, string) (inventory.BucketSettingBatch, error) {
				return inventory.BucketSettingBatch{Next: next, Publish: func(context.Context, *sql.Tx) (int, error) { return 0, nil }}, nil
			})
		}
	}
	runClusterSchedule(t, db, workloadID, workload, "success", 0)
	runClusterSchedule(t, db, bucketID, bucket(""), "success", 0)
	scanAlerts := func(want int) {
		t.Helper()
		execFreshness(t, db, `UPDATE cmp_project_alert_checks SET next_at=statement_timestamp() WHERE (tenant_id,project_id)=('lab','compute')`)
		if worked, err := alerts.NewStore(db).EvaluateNext(ctx); err != nil || !worked {
			t.Fatalf("alert evaluation failed: %t %v", worked, err)
		}
		var active int
		if err := db.QueryRowContext(ctx, `SELECT count(*) FROM cmp_project_alerts
			WHERE (tenant_id,project_id,rule)=('lab','compute','scan_stale') AND resolved_at IS NULL`).Scan(&active); err != nil || active != want {
			t.Fatalf("wanted %d active stale alerts, got %d: %v", want, active, err)
		}
	}
	scanAlerts(0)
	execFreshness(t, db, `UPDATE cmp_cloud_accounts SET credential_revision=credential_revision+1
		WHERE tenant_id='lab' AND account_id IN ('tc','ali','hw')`)
	scanAlerts(5)
	for _, key := range keys {
		finishFreshnessScan(t, inv, startFreshnessScan(t, inv, key))
	}
	scanAlerts(2)
	// 回滚后的旧进程可以继续写旧时间字段，现有告警仍须等待新代次证据。
	execFreshness(t, db, `UPDATE cmp_inventory_schedules SET last_success_at=clock_timestamp() WHERE schedule_id IN ($1,$2)`, workloadID, bucketID)
	scanAlerts(2)
	runClusterSchedule(t, db, workloadID, workload, "success", 0)
	scanAlerts(1)
	runClusterSchedule(t, db, bucketID, bucket("next-batch"), "success", 0)
	scanAlerts(1)
	runClusterSchedule(t, db, bucketID, bucket(""), "success", 0)
	scanAlerts(0)
}
