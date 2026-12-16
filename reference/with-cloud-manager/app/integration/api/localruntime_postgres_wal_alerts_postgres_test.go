package apitest

import (
	"context"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/delivery"
	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/app/routers"
	alertservice "with-cloud-manager/app/services/alerts"
	"with-cloud-manager/internal/alerts"
	"with-cloud-manager/internal/dbtest"
	dispatch "with-cloud-manager/internal/delivery"
)

func TestAcceptancePostgresWALAlerts(t *testing.T) {
	const rule = "local_postgres_wal_archive_unhealthy"
	const destination = "postgres-wal-test"
	db, ctx := dbtest.Open(t), t.Context()
	actors := seedDiagnostics(t, db)
	api, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := api.Prepare(); err != nil {
		t.Fatal(err)
	}
	send := diagnosticSender(t, api, actors)
	send("POST", diagnosticsConnectorList, "admin", `{"id":"site","agent":"agent"}`, 201, nil)
	send("POST", diagnosticsConnectorList, "admin", `{"id":"other","agent":"agent2"}`, 201, nil)
	send("PUT", "/v1/tenants/tenant/projects/project/alert-notification-groups/postgres-wal", "admin",
		workspaceJSON(t, map[string]any{"after": 0, "enabled": true, "rules": []string{rule}}), 200, nil)
	hook, reject, events, secret := failedAlertWebhook(t)
	reject.Store(false)
	sink, err := dispatch.NewDestination(dispatch.Config{ID: destination, Tenant: "tenant", Project: "project",
		Endpoint: hook.URL, Secret: secret, IncludeAlerts: true, AlertGroup: "postgres-wal"})
	if err != nil {
		t.Fatal(err)
	}
	store := dispatch.NewStore(db)
	if err := store.Register(ctx, sink); err != nil {
		t.Fatal(err)
	}
	publisher, err := dispatch.NewPublisher(ctx, store, []dispatch.Destination{sink}, hook.Client())
	if err != nil {
		t.Fatal(err)
	}
	publishing, stop := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- publisher.RunLane(publishing, dispatch.PublisherLive) }()
	defer func() {
		stop()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()

	controller := alerts.NewStore(db).WithProjectEvaluation(alertservice.EvaluateProjectAlerts)
	evaluate := func(total int, subject, status, trigger, resolution string) {
		t.Helper()
		diagnosticExec(t, db, `UPDATE cmp_project_alert_checks SET next_at=statement_timestamp()+CASE WHEN project_id='project'
			THEN interval '-1 second' ELSE interval '1 hour' END WHERE tenant_id='tenant'`)
		if worked, err := controller.EvaluateNext(ctx); err != nil || !worked {
			t.Fatalf("PostgreSQL WAL evaluation worked=%t err=%v", worked, err)
		}
		var page alerts.Page
		send("GET", "/v1/tenants/tenant/projects/project/alerts?rule="+rule+"&status=all", "viewer", "", 200, &page)
		if len(page.Items) != total {
			t.Fatalf("expected %d PostgreSQL WAL alerts, got %+v", total, page.Items)
		}
		if total > 0 {
			item := page.Items[0]
			if item.Status != status || item.SourceStatus != trigger || item.ResolutionReason != resolution ||
				item.SubjectID != "site/"+subject || item.ResourceKind != "postgres-wal-archive" {
				t.Fatalf("unexpected latest PostgreSQL WAL alert: %+v", item)
			}
		}
	}
	sequence := int64(0)
	report := func(items ...localruntime.Resource) {
		t.Helper()
		sequence++
		if items == nil {
			items = []localruntime.Resource{}
		}
		send("PUT", diagnosticsSite+"/observation", "agent",
			workspaceJSON(t, localruntime.Report{Sequence: sequence, Resources: &items}), 200, nil)
	}

	received := make(map[string]bool)
	checkDelivered := func(total int) {
		t.Helper()
		waitDeliveryRows(t, db, "delivered_at", "project.alert.opened", total, destination)
		waitDeliveryRows(t, db, "delivered_at", "project.alert.resolved", total, destination)
		for len(received) < 2*total {
			select {
			case event := <-events:
				if received[event.ID] {
					t.Fatalf("duplicate signed notification for %s", event.ID)
				}
				received[event.ID] = true
			case <-time.After(time.Second):
				t.Fatal("signed PostgreSQL WAL alert did not arrive")
			}
		}
	}
	now := time.Now().UTC().Truncate(time.Second)
	oldSuccess, failure, recovery, expired := now.Add(-70*time.Second), now.Add(-60*time.Second), now.Add(-10*time.Second), now.Add(-5*time.Minute)
	healthy := postgresWALAlertResource("orders", &delivery.PostgresWALHealth{State: "healthy", CheckedAt: recovery, LastArchivedAt: &recovery})
	unhealthy := postgresWALAlertResource("orders", &delivery.PostgresWALHealth{State: "failed", CheckedAt: failure, LastFailedAt: &failure})
	report(postgresWALAlertResource("orders", &delivery.PostgresWALHealth{State: "awaiting_archive", CheckedAt: oldSuccess}))
	evaluate(0, "", "", "", "")
	report(unhealthy)
	evaluate(1, "orders", "open", "failed", "")
	evaluate(1, "orders", "open", "failed", "")
	report(postgresWALAlertResource("orders", &delivery.PostgresWALHealth{State: "healthy", CheckedAt: oldSuccess, LastArchivedAt: &oldSuccess}))
	evaluate(1, "orders", "open", "failed", "")
	report(healthy)
	diagnosticExec(t, db, `UPDATE cmp_local_connectors SET observed_at=statement_timestamp()-interval '5 minutes',
		last_seen_at=statement_timestamp()-interval '5 minutes' WHERE connector_id='site'`)
	evaluate(1, "orders", "open", "failed", "")
	report(healthy)
	evaluate(1, "orders", "resolved", "failed", "aligned")
	report(unhealthy)
	evaluate(1, "orders", "resolved", "failed", "aligned")
	report(postgresWALAlertResource("orders", &delivery.PostgresWALHealth{State: "failed", CheckedAt: expired, LastFailedAt: &expired}))
	evaluate(1, "orders", "resolved", "failed", "aligned")

	// A previously in-budget queue can age past the threshold between checks.
	oldest := now.Add(-65 * time.Second)
	report(postgresWALAlertResource("billing", &delivery.PostgresWALHealth{State: "backlog", CheckedAt: recovery,
		LastArchivedAt: &oldSuccess, OldestPending: &oldest, PendingFiles: 3}))
	evaluate(2, "billing", "open", "lagging", "")
	report()
	evaluate(2, "billing", "resolved", "lagging", "monitoring_ended")
	checkDelivered(2)
	for i, tt := range []struct {
		name, trigger string
		health        *delivery.PostgresWALHealth
	}{
		{"offline-source", "unavailable", nil},
		{"disabled-source", "disabled", &delivery.PostgresWALHealth{State: "disabled", CheckedAt: recovery}},
		{"unverified-source", "archive_unverified", &delivery.PostgresWALHealth{State: "archive_unverified", CheckedAt: recovery, LastArchivedAt: &oldSuccess}},
		{"stale-source", "stale", &delivery.PostgresWALHealth{State: "healthy", CheckedAt: expired, LastArchivedAt: &expired}},
	} {
		total := i + 3
		report(postgresWALAlertResource(tt.name, tt.health))
		evaluate(total, tt.name, "open", tt.trigger, "")
		report()
		evaluate(total, tt.name, "resolved", tt.trigger, "monitoring_ended")
		checkDelivered(total)
	}

	var timeline localruntime.DiagnosticTimelinePage
	send("GET", diagnosticsRoute+"?source=alert", "viewer", "", 200, &timeline)
	var matching int
	for _, event := range timeline.Items {
		if event.Context == rule && strings.HasPrefix(event.Subject, "site/") {
			matching++
		}
	}
	if matching != 12 {
		t.Fatalf("PostgreSQL WAL alert transitions missing from diagnostics: %+v", timeline.Items)
	}
	send("GET", diagnosticsConnectorList+"/other/diagnostics?source=alert", "viewer", "", 200, &timeline)
	if len(timeline.Items) != 0 {
		t.Fatalf("PostgreSQL WAL events escaped their connector: %+v", timeline.Items)
	}
	send("GET", strings.Replace(diagnosticsRoute, "/projects/project/", "/projects/restricted/", 1),
		"viewer", "", 403, nil)
}

func postgresWALAlertResource(name string, report *delivery.PostgresWALHealth) localruntime.Resource {
	observation := &localruntime.PostgresWALObservation{Status: "unavailable", MaxBacklogAgeSeconds: 60, Report: report}
	state := "unknown"
	if report != nil {
		observation.Status = "observed"
		switch report.State {
		case "healthy", "backlog":
			state = "running"
		case "disabled":
			state = "stopped"
		default:
			state = "degraded"
		}
	}
	return localruntime.Resource{ID: "postgres-wal-archive/" + name, Name: name, Kind: "postgres-wal-archive",
		State: state, PostgresWAL: observation}
}
