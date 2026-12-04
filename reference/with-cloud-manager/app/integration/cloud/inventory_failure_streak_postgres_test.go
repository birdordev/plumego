package cloudtest

import (
	"context"
	"testing"
	"time"

	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/alerts"
	"with-cloud-manager/internal/controller"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

func TestAcceptanceInventoryFailureStreakUsesCurrentCredentials(t *testing.T) {
	db, app, _ := setupAccountInventory(t)
	ctx := t.Context()
	verifyModeFixture(t, db, "tc")
	root := accountSourcePath + "/tc/inventory-schedules"
	item := decodeSchedule(t, scheduleResponse(t, app, "POST", root, inventoryAdminToken, "", `{"region":"ap-test","kind":"instance","interval_seconds":600,"enabled":true}`, 201))
	id, err := controller.ParseScheduleID(item.ID)
	if err != nil {
		t.Fatal(err)
	}
	pitrExec(t, db, `UPDATE cmp_project_alert_checks SET next_at=clock_timestamp()+interval '1 hour'`)
	failure := func(context.Context, controller.Task) (controller.Publish, error) {
		return nil, &provider.Failure{Kind: provider.Unauthorized}
	}
	run := func(want int) {
		t.Helper()
		runClusterSchedule(t, db, id, failure, "failure", want)
		var delay int
		if err := db.QueryRowContext(ctx, `SELECT EXTRACT(epoch FROM next_at-last_finished_at)::integer
			FROM cmp_inventory_schedules WHERE schedule_id=$1`, id).Scan(&delay); err != nil || delay != 15<<(want-1) {
			t.Fatalf("failure %d received wrong retry delay: %d seconds, %v", want, delay, err)
		}
	}
	check := func(failures int, active bool) {
		t.Helper()
		page := accountPageData[controller.Schedule](t, scheduleResponse(t, app, "GET", root, inventoryAdminToken, "", "", 200))
		if len(page.Items) != 1 || page.Items[0].Failures != failures || (page.Items[0].LastFailureReason == "unauthorized") != (failures > 0) {
			t.Fatalf("plan failure streak did not match %d: %+v", failures, page)
		}
		pitrExec(t, db, `UPDATE cmp_project_alert_checks SET next_at=clock_timestamp() WHERE (tenant_id,project_id)=('tenant','source')`)
		if worked, err := alerts.NewStore(db).EvaluateNext(ctx); err != nil || !worked {
			t.Fatalf("alert evaluation: worked=%t %v", worked, err)
		}
		var found bool
		if err := db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM cmp_project_alerts
			WHERE (tenant_id,project_id,rule,subject_id)=('tenant','source','scan_failures',$1)
			AND resolved_at IS NULL)`, item.ID).Scan(&found); err != nil || found != active {
			t.Fatalf("failure streak %d resulted in active=%t, want %t: %v", failures, found, active, err)
		}
	}
	for attempt := 1; attempt <= 3; attempt++ {
		run(attempt)
	}
	check(3, true)
	pitrExec(t, db, `UPDATE cmp_cloud_accounts SET credential_revision=credential_revision+1 WHERE (tenant_id,account_id)=('tenant','tc')`)
	check(0, true)
	run(1)
	check(1, true)
	success := func(ctx context.Context, task controller.Task) (controller.Publish, error) {
		store := inventory.NewStore(db)
		claim, err := store.ClaimScheduled(ctx, task.Key, time.Minute, task.CredentialRevision, task.Lease)
		if err != nil {
			return nil, err
		}
		return nil, cloud.ScanInventoryPages(ctx, store, claim, freshnessDiscovery{})
	}
	runClusterSchedule(t, db, id, success, "success", 0)
	check(0, false)
	for attempt := 1; attempt <= 3; attempt++ {
		run(attempt)
		check(attempt, attempt == 3)
	}
	scheduleResponse(t, app, "PATCH", root+"/"+item.ID, inventoryAdminToken, `"1"`, `{"interval_seconds":600,"enabled":false}`, 200)
	scheduleResponse(t, app, "PATCH", root+"/"+item.ID, inventoryAdminToken, `"2"`, `{"interval_seconds":600,"enabled":true}`, 200)
	check(0, false)
	run(1)
	check(1, false)
	// 旧版进程可以更新显示用的失败结果，新的计数器只采用带独立代次证据的记录。
	pitrExec(t, db, `UPDATE cmp_inventory_schedules SET failures=3,last_finished_at=clock_timestamp(),last_failure_at=clock_timestamp()
		WHERE schedule_id=$1`, id)
	check(0, false)
	run(1)
	check(1, false)
}
