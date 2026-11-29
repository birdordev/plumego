package cloudtest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	cloudmanager "with-cloud-manager/app"
	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/controller"
	"with-cloud-manager/internal/dbtest"
)

func TestAcceptancePublicCloudClusterScheduleAdministration(t *testing.T) {
	for _, cluster := range publicCloudClusterFixtures() {
		t.Run(cluster.command, func(t *testing.T) {
			t.Parallel()
			ctx, db := t.Context(), dbtest.Open(t)
			if err := cloudmanager.MigrateCloudManager(ctx, db); err != nil {
				t.Fatal(err)
			}
			const actor, reviewer = "fixture-cluster-schedule-operator", "fixture-cluster-schedule-reviewer"
			seedSnapshotDeletion(t, db, &snapshotDeletionFixture{vendor: cluster.vendor, region: cluster.region,
				volume: "fixture-volume", id: "fixture-snapshot", class: "standard"}, cluster.remoteIdentity(), actor, reviewer)
			app, err := routers.NewAPI(db, "", nil)
			if err != nil {
				t.Fatal(err)
			}
			if err := app.Prepare(); err != nil {
				t.Fatal(err)
			}
			root := "/v1/tenants/tenant/projects/project/cloud-accounts/" + cluster.vendor + "/inventory-schedules"
			body := func(kind, region, target string, enabled bool) string {
				return fmt.Sprintf(`{"kind":%q,"region":%q,"target_id":%q,"interval_seconds":600,"enabled":%t}`, kind, region, target, enabled)
			}
			watchBody := body(controller.WorkloadWatchScheduleKind, cluster.region, cluster.id, true)
			scheduleResponse(t, app, http.MethodPost, root, actor, "", watchBody, http.StatusForbidden)
			if _, err := db.ExecContext(ctx, "UPDATE cmp_memberships SET role='admin' WHERE principal_id='operator'"); err != nil {
				t.Fatal(err)
			}
			scheduleResponse(t, app, http.MethodPost, root, actor, "", watchBody, http.StatusForbidden)

			fixture := &workloadFixture{watch: func(w http.ResponseWriter, _ *http.Request, _ string) {
				writeWorkloadFixture(t, w, map[string]any{"type": "BOOKMARK",
					"object": map[string]any{"metadata": map[string]string{"resourceVersion": "9"}}})
			}}
			scan, _, profile, _, _ := prepareWorkloadFixture(t, db, cluster, fixture)
			if err := scan(); err != nil {
				t.Fatal(err)
			}
			for _, invalid := range []string{
				body(controller.WorkloadWatchScheduleKind, cluster.region, "", true),
				body(controller.WorkloadWatchScheduleKind, "global", cluster.id, true),
				body("kubernetes-cluster", cluster.region, cluster.id, true),
			} {
				scheduleResponse(t, app, http.MethodPost, root, actor, "", invalid, http.StatusBadRequest)
			}
			scheduleResponse(t, app, http.MethodPost, root, actor, "",
				body(controller.WorkloadWatchScheduleKind, "wrong-region", cluster.id, true), http.StatusForbidden)
			scheduleResponse(t, app, http.MethodPost, strings.Replace(root, "/projects/project/", "/projects/other/", 1),
				actor, "", watchBody, http.StatusForbidden)
			for _, kind := range []string{controller.NodePoolScheduleKind, controller.WorkloadScheduleKind} {
				registered := decodeSchedule(t, scheduleResponse(t, app, http.MethodPost, root, actor, "",
					body(kind, cluster.region, cluster.id, false), http.StatusCreated))
				if string(registered.Kind) != kind || registered.TargetID != cluster.id || registered.Enabled {
					t.Fatalf("invalid targeted schedule: %+v", registered)
				}
			}
			server := httptest.NewTLSServer(app)
			t.Cleanup(server.Close)
			var output bytes.Buffer
			err = commands.RunCloudAccountsClient(ctx, []string{"schedule-add", "tenant", "project", cluster.vendor},
				server.URL, actor, strings.NewReader(watchBody), &output, server.Client().Transport)
			var watch controller.Schedule
			if err != nil || json.Unmarshal(output.Bytes(), &watch) != nil || watch.TargetID != cluster.id || !watch.Enabled {
				t.Fatalf("CLI did not register the watch: %v %q", err, output.String())
			}
			scheduleResponse(t, app, http.MethodPost, root, actor, "", watchBody, http.StatusConflict)
			page := accountPageData[controller.Schedule](t, scheduleResponse(t, app, http.MethodGet, root, actor, "", "", http.StatusOK))
			if len(page.Items) != 3 || page.Items[2].ID != watch.ID {
				t.Fatalf("targeted schedules were not listed: %+v", page)
			}
			path := root + "/" + watch.ID
			const pause = `{"enabled":false,"interval_seconds":600}`
			const resume = `{"enabled":true,"interval_seconds":120,"run_now":true}`
			if _, err := db.ExecContext(ctx, `UPDATE cmp_inventory_schedules SET fence=1,lease_until=clock_timestamp()+interval '1 minute'
				WHERE schedule_id=$1`, watch.ID); err != nil {
				t.Fatal(err)
			}
			scheduleResponse(t, app, http.MethodPatch, path, actor, `"1"`, pause, http.StatusOK)
			var fenced bool
			if err := db.QueryRowContext(ctx, "SELECT lease_until IS NULL AND fence>1 FROM cmp_inventory_schedules WHERE schedule_id=$1",
				watch.ID).Scan(&fenced); err != nil || !fenced {
				t.Fatalf("pausing did not fence the existing lease: %t %v", fenced, err)
			}
			scheduleResponse(t, app, http.MethodPatch, path, actor, `"1"`, resume, http.StatusPreconditionFailed)
			scheduleResponse(t, app, http.MethodPatch, path, actor, `"2"`, resume, http.StatusOK)
			plan, err := strconv.ParseInt(watch.ID, 10, 64)
			if err != nil {
				t.Fatal(err)
			}
			execute := cloud.InventoryScheduleExecutor(db, map[string]string{workloadRef: profile}, nil)
			runClusterScheduleWith(t, db, plan, execute, "success", 0, controller.NewStore(db).RunWorkloadWatch)
			checkStoredWorkloadCheckpoint(t, db, plan, "9", false)
			if _, err := db.ExecContext(ctx, `INSERT INTO cmp_asset_ownership(tenant_id,scope_id,external_id,project_id,revision)
				SELECT tenant_id,scope_id,$1,'other',2 FROM cmp_inventory_scopes WHERE kind='kubernetes-cluster'`, cluster.id); err != nil {
				t.Fatal(err)
			}
			scheduleResponse(t, app, http.MethodPatch, path, actor, `"3"`, pause, http.StatusOK)
			scheduleResponse(t, app, http.MethodPatch, path, actor, `"4"`, resume, http.StatusForbidden)
		})
	}
}
