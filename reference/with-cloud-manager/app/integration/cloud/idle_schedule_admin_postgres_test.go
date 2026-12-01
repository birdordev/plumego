package cloudtest

import (
	"bytes"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/internal/controller"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

func TestAcceptanceManagedIdleSchedules(t *testing.T) {
	db, app, _ := setupAccountInventory(t)
	ctx := t.Context()
	server := httptest.NewTLSServer(app)
	t.Cleanup(server.Close)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct{ account, region, instance string }{
		{"tc", "ap-guangzhou", "ins-idle"},
		{"ali", "cn-hangzhou", "i-idle"},
		{"hw", "cn-north-4", "f2111133-7788-49ab-8ee8-aa111111111a"},
	} {
		t.Run(tc.account, func(t *testing.T) {
			verifyModeFixture(t, db, tc.account)
			exec(`INSERT INTO cmp_inventory_scopes(tenant_id,account_id,region,kind,credential_revision,lease_until)
				VALUES ('tenant',$1,$2,'instance',1,statement_timestamp())`, tc.account, tc.region)
			exec(`INSERT INTO cmp_inventory_objects(scope_id,external_id,name,status,seen_generation)
				SELECT scope_id,$2,'fixture instance','running',1 FROM cmp_inventory_scopes WHERE account_id=$1`, tc.account, tc.instance)
			root := accountSourcePath + "/" + tc.account + "/inventory-schedules"
			body := fmt.Sprintf(`{"kind":"instance-idle","region":%q,"target_id":%q,"interval_seconds":86400,"enabled":true}`, tc.region, tc.instance)
			scheduleResponse(t, app, "POST", root, inventoryViewerToken, "", body, 403)
			scheduleResponse(t, app, "POST", root, inventoryAdminToken, "", strings.Replace(body, tc.instance, "unknown-target", 1), 403)
			scheduleResponse(t, app, "POST", root, inventoryAdminToken, "", strings.Replace(body, "86400", "86401", 1), 400)
			var output bytes.Buffer
			if err := commands.RunCloudAccountsClient(ctx, []string{"schedule-add", "tenant", "source", tc.account},
				server.URL, inventoryAdminToken, strings.NewReader(body), &output, server.Client().Transport); err != nil ||
				!strings.Contains(output.String(), `"kind":"instance-idle"`) {
				t.Fatalf("register idle collection through CLI: %v %s", err, output.String())
			}
			page := accountPageData[controller.Schedule](t, scheduleResponse(t, app, "GET", root, inventoryAdminToken, "", "", 200))
			if len(page.Items) != 1 || page.Items[0].Kind != controller.IdleScheduleKind || page.Items[0].TargetID != tc.instance ||
				page.Items[0].Revision != 1 || !page.Items[0].Enabled || page.Items[0].Interval != 86400 {
				t.Fatalf("unexpected idle plan: %+v", page)
			}
			path := root + "/" + page.Items[0].ID
			scheduleResponse(t, app, "PATCH", path, inventoryAdminToken, `"1"`, `{"interval_seconds":3599,"enabled":false}`, 400)
			const runNow = `{"interval_seconds":3600,"enabled":true,"run_now":true}`
			queued := decodeSchedule(t, scheduleResponse(t, app, "PATCH", path, inventoryAdminToken, `"1"`, runNow, 200))
			if queued.Revision != 2 || queued.Interval != 3600 || queued.NextAt.After(time.Now()) {
				t.Fatalf("immediate idle schedule: %+v", queued)
			}
			exec(`UPDATE cmp_inventory_schedules SET lease_until=clock_timestamp()+interval '2 minutes' WHERE schedule_id=$1`, queued.ID)
			key := inventory.Key{Tenant: "tenant", Account: tc.account, Region: tc.region, Kind: provider.Instance}
			if err := controller.NewStore(db).ConfigureIdle(ctx, key, tc.instance, 2*time.Hour); err != nil {
				t.Fatal(err)
			}
			const disabled = `{"interval_seconds":7200,"enabled":false}`
			scheduleResponse(t, app, "PATCH", path, inventoryAdminToken, `"2"`, disabled, 412)
			if tc.account == "tc" {
				exec(`INSERT INTO cmp_asset_ownership(tenant_id,scope_id,external_id,project_id,revision)
					SELECT 'tenant',scope_id,$1,'dest',2 FROM cmp_inventory_scopes WHERE account_id='tc'`, tc.instance)
				scheduleResponse(t, app, "PATCH", path, inventoryAdminToken, `"3"`, runNow, 403)
				scheduleResponse(t, app, "POST", root, inventoryAdminToken, "", body, 403)
				scheduleResponse(t, app, "GET", accountDestPath+"/tc/inventory-schedules", inventoryAdminToken, "", "", 403)
			}
			paused := decodeSchedule(t, scheduleResponse(t, app, "PATCH", path, inventoryAdminToken, `"3"`, disabled, 200))
			var fenced bool
			err := db.QueryRowContext(ctx, `SELECT fence=2 AND lease_until IS NULL FROM cmp_inventory_schedules WHERE schedule_id=$1`, paused.ID).Scan(&fenced)
			if err != nil || !fenced || paused.Enabled || paused.Revision != 4 {
				t.Fatalf("paused idle plan must invalidate the active lease: %+v fenced=%t err=%v", paused, fenced, err)
			}
			var audited int
			err = db.QueryRowContext(ctx, `SELECT count(*) FROM cmp_project_audit
				WHERE account_id=$1 AND actor_id='admin' AND resource_kind='instance-idle' AND subject_id=$2`, tc.account, paused.ID).Scan(&audited)
			if err != nil || audited != 3 {
				t.Fatalf("unexpected idle plan audit count %d: %v", audited, err)
			}
		})
	}
	exec(`DELETE FROM cmp_memberships WHERE (tenant_id,project_id,principal_id)=('tenant','source','admin')`)
	scheduleResponse(t, app, "GET", accountSourcePath+"/tc/inventory-schedules", inventoryAdminToken, "", "", 403)
}
