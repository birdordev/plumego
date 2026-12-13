package apitest

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/birdordev/plumego/x/messaging/webhook"

	cloudapp "with-cloud-manager/app"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/app/routers"
	alertservice "with-cloud-manager/app/services/alerts"
	"with-cloud-manager/internal/alerts"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/delivery"
)

const maintenanceRule = "firewall_scan_detected"
const maintenanceProject = "/v1/tenants/tenant/projects/project"
const maintenanceRoute = maintenanceProject + "/alert-maintenance-windows"

func TestAcceptanceAlertMaintenance(t *testing.T) {
	t.Parallel()
	db, ctx := dbtest.Open(t), t.Context()
	if err := cloudapp.MigrateCloudManagerSchema(ctx, db); err != nil {
		t.Fatal(err)
	}
	tokens := seedWorkspaceEditActors(t, db)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	count := func(query string, want int, args ...any) {
		t.Helper()
		var got int
		if err := db.QueryRowContext(ctx, query, args...).Scan(&got); err != nil || got != want {
			t.Fatalf("query %s args %v counted %d, want %d: %v", query, args, got, want, err)
		}
	}
	exec(`INSERT INTO cmp_projects VALUES ('tenant','other');
		INSERT INTO cmp_memberships (tenant_id,project_id,principal_id,role) VALUES ('tenant','other','admin','admin');
		UPDATE cmp_project_alert_checks SET next_at=statement_timestamp()+interval '1 hour' WHERE project_id='other';`)
	api, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := api.Prepare(); err != nil {
		t.Fatal(err)
	}
	send := func(method, path, actor, body string, status int, out any) {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if actor != "" {
			req.Header.Set("Authorization", "Bearer "+tokens[actor])
		}
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		w := httptest.NewRecorder()
		api.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("%s %s as %s: got %d want %d: %s", method, path, actor, w.Code, status, w.Body)
		}
		if out != nil {
			testsupport.DecodeProjectData(t, w, out)
		}
	}
	send("POST", maintenanceProject+"/local-connectors", "admin", `{"id":"site","agent":"agent"}`, 201, nil)
	send("PUT", maintenanceProject+"/alert-notification-groups/responders", "admin",
		`{"after":0,"enabled":true,"rules":["firewall_scan_detected"]}`, 200, nil)
	receiver, events, secret := newMaintenanceWebhook(t)
	store := delivery.NewStore(db)
	destination, err := delivery.NewDestination(delivery.Config{ID: "maintenance-hook", Tenant: "tenant", Project: "project",
		Endpoint: receiver.URL + "/alerts", Secret: secret, IncludeAlerts: true, AlertGroup: "responders"})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Register(ctx, destination); err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO cmp_operation_event_sinks (sink_id,tenant_id,project_id,endpoint_hash,include_alerts) VALUES
		('maintenance-legacy','tenant','project',decode(repeat('00',32),'hex'),true),
		('maintenance-other','tenant','other',decode(repeat('11',32),'hex'),true)`)

	now := time.Now().UTC().Truncate(time.Second)
	report := func(scope string, detected bool, seconds int) {
		t.Helper()
		through := now.Add(time.Duration(seconds-45) * time.Second)
		payload := workspaceJSON(t, map[string]any{"scope": scope, "from": through.Add(-time.Minute), "until": through,
			"detected": detected, "incomplete": false})
		send("PUT", maintenanceProject+"/local-connectors/site/firewall-scan", "agent", payload, http.StatusOK, nil)
	}
	window := func(id string, after, before time.Duration, rules ...string) string {
		t.Helper()
		return workspaceJSON(t, alerts.ScheduleMaintenance{ID: id, Rules: rules,
			StartsAt: now.Add(after), EndsAt: now.Add(before)})
	}
	checkEvents := func(sink, subject string, want int) {
		t.Helper()
		count(`SELECT count(*) FROM cmp_operation_event_outbox o JOIN cmp_project_alerts a USING(alert_id)
			WHERE o.sink_id=$1 AND a.subject_id=$2`, want, sink, subject)
	}
	send("GET", maintenanceRoute, "", "", 401, nil)
	send("GET", maintenanceRoute, "viewer", "", 403, nil)
	send("POST", maintenanceRoute, "reviewer", window("denied", -time.Minute, time.Hour, maintenanceRule), 403, nil)
	send("POST", maintenanceRoute, "admin", window("duplicate-rules", 0, time.Hour, maintenanceRule, maintenanceRule), 400, nil)
	send("POST", maintenanceRoute, "admin", window("past-end", -time.Minute, -time.Second, maintenanceRule), 400, nil)
	send("POST", maintenanceRoute, "admin", window("same-microsecond", time.Minute, time.Minute+time.Nanosecond, maintenanceRule), 400, nil)
	send("POST", maintenanceRoute, "admin", window("too-long", 0, 8*24*time.Hour, "*"), 400, nil)
	send("POST", maintenanceRoute, "admin", window("scheduled", time.Hour, 2*time.Hour, maintenanceRule), 201, nil)

	report("before-window", true, 0)
	var saved alerts.MaintenanceWindow
	payload := window("primary", -2*time.Minute, time.Hour, maintenanceRule)
	send("POST", maintenanceRoute, "admin", payload, 201, &saved)
	if saved.ID != "primary" || saved.Status != "active" || len(saved.Rules) != 1 || saved.Rules[0] != maintenanceRule {
		t.Fatalf("unexpected created maintenance window: %+v", saved)
	}
	send("POST", maintenanceRoute, "admin", payload, 409, nil)
	send("POST", maintenanceRoute, "admin", window("overlap", -2*time.Minute, time.Hour, maintenanceRule), 201, nil)
	var listed alerts.MaintenanceWindows
	send("GET", strings.Replace(maintenanceRoute, "/project/", "/other/", 1), "admin", "", 200, &listed)
	if len(listed.Items) != 0 {
		t.Fatalf("foreign project listed maintenance windows: %+v", listed)
	}
	send("POST", strings.Replace(maintenanceRoute, "/project/", "/other/", 1)+"/primary/cancel", "admin", "", 409, nil)
	send("POST", maintenanceRoute+"/primary/cancel", "viewer", "", 403, nil)
	send("GET", maintenanceRoute, "admin", "", 200, &listed)
	if len(listed.Items) != 3 {
		t.Fatalf("unexpected project windows: %+v", listed)
	}

	for _, scope := range []string{"short", "persistent", "resolved-after"} {
		report(scope, true, 1)
	}
	report("short", false, 2)
	report("before-window", false, 2)
	exec(`INSERT INTO cmp_project_alerts (tenant_id,project_id,rule,subject_id,resource_kind,account_id,region,source_status)
		VALUES ('tenant','other','firewall_scan_detected','site/other','site-firewall','','','detected'),
		       ('tenant','project','operation_delayed','different-rule','instance','','','applying')`)
	var active alerts.Page
	send("GET", maintenanceProject+"/alerts?rule="+maintenanceRule, "viewer", "", 200, &active)
	if len(active.Items) != 2 {
		t.Fatalf("maintenance hid active alerts: %+v", active)
	}
	count("SELECT count(*) FROM cmp_deferred_alert_notifications", 2)
	checkEvents("maintenance-hook", "site/before-window", 2)
	checkEvents("maintenance-hook", "site/short", 0)
	checkEvents("maintenance-legacy", "site/short", 0)
	checkEvents("maintenance-legacy", "different-rule", 1)
	checkEvents("maintenance-other", "site/other", 1)

	send("POST", maintenanceRoute+"/primary/cancel", "admin", "", 200, &saved)
	if saved.CancelledAt == nil || saved.Status != "cancelled" {
		t.Fatalf("invalid cancellation response: %+v", saved)
	}
	send("POST", maintenanceRoute+"/primary/cancel", "admin", "", 200, nil)
	count(`SELECT count(*) FROM cmp_project_audit WHERE subject_id='primary' AND action='maintenance_cancelled'`, 1)
	alertsController := alerts.NewStore(db).WithProjectEvaluation(alertservice.EvaluateProjectAlerts)
	evaluate := func(expectError bool) {
		t.Helper()
		exec(`UPDATE cmp_project_alert_checks SET next_at=statement_timestamp() WHERE (tenant_id,project_id)=('tenant','project')`)
		if worked, err := alertsController.EvaluateNext(ctx); expectError && err == nil || !expectError && (!worked || err != nil) {
			t.Fatalf("controller worked=%t error=%v, expected failure=%t", worked, err, expectError)
		}
	}
	evaluate(false)
	count("SELECT count(*) FROM cmp_deferred_alert_notifications", 2)
	checkEvents("maintenance-hook", "site/persistent", 0)

	exec(`UPDATE cmp_project_alert_windows SET ends_at=statement_timestamp()-interval '1 minute' WHERE window_id='overlap'`)
	report("resolved-after", false, 3)
	checkEvents("maintenance-hook", "site/resolved-after", 2)
	exec(`ALTER TABLE cmp_operation_event_outbox ADD CONSTRAINT fixture_reject_maintenance_release
		CHECK ((convert_from(body,'UTF8')::jsonb->>'subject_id') IS DISTINCT FROM 'site/persistent') NOT VALID`)
	evaluate(true)
	count("SELECT count(*) FROM cmp_deferred_alert_notifications", 1)
	checkEvents("maintenance-hook", "site/persistent", 0)
	exec("ALTER TABLE cmp_operation_event_outbox DROP CONSTRAINT fixture_reject_maintenance_release")
	evaluate(false)
	evaluate(false)
	count("SELECT count(*) FROM cmp_deferred_alert_notifications", 0)
	checkEvents("maintenance-hook", "site/persistent", 1)
	checkEvents("maintenance-legacy", "site/persistent", 1)
	report("persistent", false, 4)
	checkEvents("maintenance-hook", "site/persistent", 2)
	checkEvents("maintenance-hook", "site/short", 0)
	count(`SELECT count(*) FROM cmp_project_audit WHERE category='alert' AND action IN ('opened','resolved')
		AND subject_id IN (SELECT alert_id::text FROM cmp_project_alerts WHERE subject_id='site/short')`, 2)
	assertMaintenanceDelivery(t, store, destination, receiver.Client(), events)
}

type maintenanceDeliveryEvent struct {
	Type    string `json:"type"`
	Subject string `json:"subject_id"`
}

func newMaintenanceWebhook(t *testing.T) (*httptest.Server, <-chan maintenanceDeliveryEvent, string) {
	t.Helper()
	secret := strings.Repeat("maintenance-fixture-", 3)
	events := make(chan maintenanceDeliveryEvent, 6)
	receiver := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		signed, err := webhook.VerifyHMAC(r, webhook.HMACConfig{Secret: []byte(secret), Header: "X-Webhook-Signature", Prefix: "v1=",
			SignedFormat: webhook.PayloadTimestampBody, Replay: webhook.HMACReplayConfig{TimestampHeader: "X-Webhook-Timestamp"}})
		var event maintenanceDeliveryEvent
		if err != nil || json.Unmarshal(signed.Body, &event) != nil || r.Header.Get("X-Webhook-Event") != event.Type {
			t.Error("invalid signed alert event")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		select {
		case events <- event:
		default:
			t.Error("unexpected duplicate maintenance delivery")
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(receiver.Close)
	return receiver, events, secret
}

func assertMaintenanceDelivery(t *testing.T, store delivery.Store, destination delivery.Destination, client *http.Client, events <-chan maintenanceDeliveryEvent) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	publisher, err := delivery.NewPublisher(ctx, store, []delivery.Destination{destination}, client)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- publisher.RunLane(ctx, delivery.PublisherLive) }()
	seen := make(map[maintenanceDeliveryEvent]bool)
	for range 6 {
		select {
		case event := <-events:
			if seen[event] {
				t.Fatalf("duplicate delivery: %+v", event)
			}
			if event.Type == "project.alert.resolved" && !seen[maintenanceDeliveryEvent{Type: "project.alert.opened", Subject: event.Subject}] {
				t.Fatalf("recovery delivered before opening event: %+v", event)
			}
			seen[event] = true
		case err := <-done:
			t.Fatalf("publisher stopped early: %v", err)
		case <-ctx.Done():
			t.Fatalf("missing maintenance deliveries: %v", seen)
		}
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	for _, subject := range []string{"site/before-window", "site/resolved-after", "site/persistent"} {
		for _, event := range []string{"project.alert.opened", "project.alert.resolved"} {
			if !seen[maintenanceDeliveryEvent{Type: event, Subject: subject}] {
				t.Fatalf("missing %s for %s", event, subject)
			}
		}
	}
}
