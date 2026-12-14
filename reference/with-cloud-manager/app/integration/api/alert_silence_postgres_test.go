package apitest

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	cloudapp "with-cloud-manager/app"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/alerts"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/delivery"
)

func TestAcceptanceAlertNotificationSilence(t *testing.T) {
	db, ctx := dbtest.Open(t), t.Context()
	if err := cloudapp.MigrateCloudManagerSchema(ctx, db); err != nil {
		t.Fatal(err)
	}
	tokens := seedWorkspaceEditActors(t, db)
	receiver, events, secret := newMaintenanceWebhook(t)
	store := delivery.NewStore(db)
	dest, err := delivery.NewDestination(delivery.Config{ID: "silence", Tenant: "tenant", Project: "project",
		Endpoint: receiver.URL + "/alerts", Secret: secret, IncludeAlerts: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Register(ctx, dest); err != nil {
		t.Fatal(err)
	}
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO cmp_projects VALUES ('tenant','other')")
	exec("INSERT INTO cmp_memberships (tenant_id,project_id,principal_id,role) VALUES ('tenant','other','admin','admin')")
	create := func(subject string) string {
		t.Helper()
		var id string
		err := db.QueryRowContext(ctx, "INSERT INTO cmp_project_alerts (tenant_id,project_id,rule,subject_id,resource_kind,account_id,region,source_status) VALUES ('tenant','project','operation_delayed',$1,'instance','','','applying') RETURNING alert_id::text", subject).Scan(&id)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	target, expiry := create("muted"), create("expiry")
	create("same-rule")
	api, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := api.Prepare(); err != nil {
		t.Fatal(err)
	}
	send := func(project, id, actor, revision, payload string, want int) alerts.Alert {
		t.Helper()
		req := httptest.NewRequest(http.MethodPut, "/v1/tenants/tenant/projects/"+project+"/alerts/"+id+"/notification-silence", strings.NewReader(payload))
		req.Header.Set("Authorization", "Bearer "+tokens[actor])
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("If-Match", revision)
		w := httptest.NewRecorder()
		api.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("silence request got %d want %d: %s", w.Code, want, w.Body)
		}
		var item alerts.Alert
		if want == 200 {
			testsupport.DecodeProjectData(t, w, &item)
		}
		return item
	}
	pause, resume := "{\"seconds\":3600}", "{\"seconds\":0}"
	send("project", target, "viewer", "\"1\"", pause, 403)
	send("other", target, "admin", "\"1\"", pause, 412)
	send("project", target, "admin", "\"1\"", "{\"seconds\":604801}", 400)
	silenced := send("project", target, "admin", "\"1\"", pause, 200)
	if silenced.Status != "open" || silenced.SilencedUntil == nil || silenced.Revision != 2 {
		t.Fatalf("unexpected silenced alert: %+v", silenced)
	}
	send("project", target, "admin", "\"1\"", resume, 412)
	send("project", expiry, "admin", "\"1\"", pause, 200)

	wait, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	publisher, err := delivery.NewPublisher(wait, store, []delivery.Destination{dest}, receiver.Client())
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- publisher.RunLane(wait, delivery.PublisherLive) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	receive := func(subject string) {
		t.Helper()
		select {
		case event := <-events:
			if event.Subject != subject {
				t.Fatalf("got %q want %q", event.Subject, subject)
			}
		case <-wait.Done():
			t.Fatalf("no delivery for %q: %v", subject, wait.Err())
		}
	}
	receive("same-rule")
	var attempts int
	if err := db.QueryRowContext(ctx, "SELECT coalesce(sum(attempts),0) FROM cmp_operation_event_outbox WHERE alert_id IN ($1::uuid,$2::uuid)", target, expiry).Scan(&attempts); err != nil || attempts != 0 {
		t.Fatalf("muted events were claimed: attempts=%d error=%v", attempts, err)
	}
	exec("UPDATE cmp_project_alerts SET notification_silenced_until=statement_timestamp()-interval '1 second' WHERE alert_id=$1::uuid", expiry)
	receive("expiry")
	if resumed := send("project", target, "admin", "\"2\"", resume, 200); resumed.SilencedUntil != nil {
		t.Fatalf("resume retained silence: %+v", resumed)
	}
	receive("muted")
	var audited int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM cmp_project_audit WHERE subject_id=$1 AND action IN ('notification_silenced','notification_resumed')", target).Scan(&audited); err != nil || audited != 2 {
		t.Fatalf("missing silence audit: count=%d error=%v", audited, err)
	}
}
