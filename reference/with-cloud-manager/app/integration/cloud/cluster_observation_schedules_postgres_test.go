package cloudtest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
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

			var throttle atomic.Bool
			fixture := &workloadFixture{watch: func(w http.ResponseWriter, _ *http.Request, _ string) {
				if throttle.Load() {
					w.Header().Set("Retry-After", "37")
					w.WriteHeader(http.StatusTooManyRequests)
					return
				}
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

			probe := workloadStatusProbe{app: app, cluster: cluster, token: actor}
			revision := int64(3)
			change := func(body string, status int) {
				t.Helper()
				scheduleResponse(t, app, http.MethodPatch, path, actor, strconv.Quote(strconv.FormatInt(revision, 10)), body, status)
				if status == http.StatusOK {
					revision++
				}
			}
			for _, state := range []string{"observing", "retrying"} {
				if state == "retrying" {
					throttle.Store(true)
					runClusterScheduleWith(t, db, plan, execute, "throttled", 1, controller.NewStore(db).RunWorkloadWatch)
					throttle.Store(false)
				}
				before := probe.read(t, "project", "", http.StatusOK)
				if before.State != state || before.Snapshot == nil || before.Snapshot.WatchRoundStartedAt == nil {
					t.Fatalf("unexpected state before pausing: %+v", before)
				}
				if state == "retrying" {
					pitrExec(t, db, `UPDATE cmp_inventory_schedules SET last_finished_at=last_finished_at+interval '1 microsecond'
						WHERE schedule_id=$1`, plan)
					status := probe.read(t, "project", "", http.StatusOK)
					if status.State != "observing" || status.Watch == nil || status.Watch.Failures != 0 || status.Watch.LastOutcome != "" {
						t.Fatalf("legacy failure advanced the observed watch status: %+v", status)
					}
				}
				change(pause, http.StatusOK)
				if status := probe.read(t, "project", "", http.StatusOK); status.State != "paused" {
					t.Fatalf("watch pause was not visible: %+v", status)
				}
				change(resume, http.StatusOK)
				pending := probe.read(t, "project", "", http.StatusOK)
				if pending.State != "pending" || pending.Snapshot == nil || pending.Snapshot.ID != before.Snapshot.ID ||
					!pending.Snapshot.ObservedAt.Equal(before.Snapshot.ObservedAt) || pending.Snapshot.WatchRoundStartedAt != nil ||
					pending.Watch == nil || pending.Watch.LastOutcome != "" || pending.Watch.LastFinishedAt != nil || pending.Watch.Failures != 0 {
					t.Fatalf("resumed watch credited a previous activation: %+v (watch=%+v snapshot=%+v)", pending, pending.Watch, pending.Snapshot)
				}
				runClusterScheduleWith(t, db, plan, execute, "success", 0, controller.NewStore(db).RunWorkloadWatch)
				current := probe.read(t, "project", "", http.StatusOK)
				if current.State != "observing" || current.Snapshot == nil || current.Snapshot.ID != before.Snapshot.ID ||
					current.Snapshot.WatchRoundStartedAt == nil || !current.Snapshot.WatchRoundStartedAt.After(*before.Snapshot.WatchRoundStartedAt) {
					t.Fatalf("first round of the resumed watch was not verified: %+v", current)
				}
			}
			if _, err := db.ExecContext(ctx, `INSERT INTO cmp_asset_ownership(tenant_id,scope_id,external_id,project_id,revision)
				SELECT tenant_id,scope_id,$1,'other',2 FROM cmp_inventory_scopes WHERE kind='kubernetes-cluster'`, cluster.id); err != nil {
				t.Fatal(err)
			}
			change(pause, http.StatusOK)
			change(resume, http.StatusForbidden)
		})
	}
}
