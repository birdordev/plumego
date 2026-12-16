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

func TestAcceptanceMySQLArchiveAlerts(t *testing.T) {
	const rule = "local_mysql_binlog_archive_unhealthy"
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
	send("PUT", "/v1/tenants/tenant/projects/project/alert-notification-groups/mysql-archive", "admin",
		workspaceJSON(t, map[string]any{"after": 0, "enabled": true, "rules": []string{rule}}), 200, nil)
	hook, reject, events, secret := failedAlertWebhook(t)
	reject.Store(false)
	sink, err := dispatch.NewDestination(dispatch.Config{ID: "mysql-archive-test", Tenant: "tenant", Project: "project",
		Endpoint: hook.URL, Secret: secret, IncludeAlerts: true, AlertGroup: "mysql-archive"})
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
	subject := "site/orders"
	evaluate := func(count int, status, trigger, resolution string) {
		t.Helper()
		diagnosticExec(t, db, `UPDATE cmp_project_alert_checks SET next_at=statement_timestamp()+CASE WHEN project_id='project'
			THEN interval '-1 second' ELSE interval '1 hour' END WHERE tenant_id='tenant'`)
		if worked, err := controller.EvaluateNext(ctx); err != nil || !worked {
			t.Fatalf("MySQL archive evaluation worked=%t err=%v", worked, err)
		}
		var page alerts.Page
		send("GET", "/v1/tenants/tenant/projects/project/alerts?rule="+rule+"&status=all", "viewer", "", 200, &page)
		if len(page.Items) != count {
			t.Fatalf("unexpected MySQL archive alerts: %+v", page.Items)
		}
		if count > 0 {
			item := page.Items[0]
			if item.Status != status || item.SourceStatus != trigger || item.ResolutionReason != resolution ||
				item.SubjectID != subject || item.ResourceKind != "mysql-binlog-archive" {
				t.Fatalf("unexpected latest MySQL archive alert: %+v", item)
			}
		}
	}
	sequence := int64(0)
	report := func(resources *[]localruntime.Resource) {
		t.Helper()
		sequence++
		send("PUT", diagnosticsSite+"/observation", "agent",
			workspaceJSON(t, localruntime.Report{Sequence: sequence, Resources: resources}), 200, nil)
	}
	evaluate(0, "", "", "")

	now := time.Now().UTC().Truncate(time.Second)
	failed := delivery.MySQLArchiveHealth{Health: "failed", State: "failed", CheckedAt: now.Add(-time.Minute)}
	report(mysqlArchiveAlertResources("orders", "observed", 300, 120, &failed))
	evaluate(1, "open", "failed", "")
	evaluate(1, "open", "failed", "")

	oldCheck := now.Add(-2 * time.Minute)
	old := delivery.MySQLArchiveHealth{Health: "healthy", State: "caught_up", CheckedAt: oldCheck, LastCaughtUpAt: oldCheck}
	report(mysqlArchiveAlertResources("orders", "observed", 300, 120, &old))
	evaluate(1, "open", "failed", "")
	checkedAt := now.Add(-15 * time.Second)
	healthy := delivery.MySQLArchiveHealth{Health: "healthy", State: "caught_up", CheckedAt: checkedAt, LastCaughtUpAt: checkedAt}
	report(mysqlArchiveAlertResources("orders", "observed", 300, 120, &healthy))
	diagnosticExec(t, db, `UPDATE cmp_local_connectors SET observed_at=statement_timestamp()-interval '5 minutes',
		last_seen_at=statement_timestamp()-interval '5 minutes' WHERE connector_id='site'`)
	evaluate(1, "open", "failed", "")
	report(mysqlArchiveAlertResources("orders", "observed", 300, 120, &healthy))
	evaluate(1, "resolved", "failed", "aligned")
	report(mysqlArchiveAlertResources("orders", "observed", 300, 120, &failed))
	evaluate(1, "resolved", "failed", "aligned")

	report(mysqlArchiveAlertResources("orders", "observed", 1, 120, &healthy))
	evaluate(2, "open", "stale", "")
	report(&[]localruntime.Resource{})
	evaluate(2, "resolved", "stale", "monitoring_ended")

	subject = "site/billing"
	backlog := delivery.MySQLArchiveHealth{Health: "healthy", State: "backlog", CheckedAt: now.Add(-time.Second),
		BacklogSince: now.Add(-10 * time.Minute), PendingLogs: 11}
	report(mysqlArchiveAlertResources("billing", "observed", 300, 120, &backlog))
	evaluate(3, "open", "lagging", "")
	healthy.CheckedAt, healthy.LastCaughtUpAt = now, now
	report(mysqlArchiveAlertResources("billing", "observed", 300, 120, &healthy))
	evaluate(3, "resolved", "lagging", "aligned")

	var timeline localruntime.DiagnosticTimelinePage
	send("GET", diagnosticsRoute+"?source=alert", "viewer", "", 200, &timeline)
	var matching int
	for _, event := range timeline.Items {
		if event.Context == rule && strings.HasPrefix(event.Subject, "site/") {
			matching++
		}
	}
	if matching != 6 {
		t.Fatalf("MySQL archive alert transitions missing from diagnostics: %+v", timeline.Items)
	}
	send("GET", diagnosticsConnectorList+"/other/diagnostics?source=alert", "viewer", "", 200, &timeline)
	if len(timeline.Items) != 0 {
		t.Fatalf("MySQL archive events escaped their connector: %+v", timeline.Items)
	}
	waitDeliveryRows(t, db, "delivered_at", "project.alert.opened", 3, "mysql-archive-test")
	waitDeliveryRows(t, db, "delivered_at", "project.alert.resolved", 3, "mysql-archive-test")
	received := make(map[string]bool)
	for range 6 {
		select {
		case event := <-events:
			if received[event.ID] {
				t.Fatalf("duplicate notification for %s", event.ID)
			}
			received[event.ID] = true
		case <-time.After(time.Second):
			t.Fatal("signed MySQL archive alert did not arrive")
		}
	}
	for _, stage := range []struct {
		name, trigger string
		total         int
	}{
		{"first-run", "missing", 4},
		{"invalid-state", "unreadable", 5},
	} {
		subject = "site/" + stage.name
		report(mysqlArchiveAlertResources(stage.name, stage.trigger, 300, 120, nil))
		evaluate(stage.total, "open", stage.trigger, "")
		report(&[]localruntime.Resource{})
		evaluate(stage.total, "resolved", stage.trigger, "monitoring_ended")
	}
	waitDeliveryRows(t, db, "delivered_at", "project.alert.opened", 5, "mysql-archive-test")
	waitDeliveryRows(t, db, "delivered_at", "project.alert.resolved", 5, "mysql-archive-test")
}

func mysqlArchiveAlertResources(name, status string, maxStatusAge, maxBacklogAge int,
	report *delivery.MySQLArchiveHealth,
) *[]localruntime.Resource {
	state := "unknown"
	if report != nil {
		state = "degraded"
		if report.Health == "healthy" {
			state = "running"
		}
	}
	return &[]localruntime.Resource{{ID: "mysql-binlog-archive/" + name, Kind: "mysql-binlog-archive", Name: name, State: state,
		MySQLArchive: &localruntime.MySQLArchiveObservation{Status: status, Report: report,
			MaxStatusAgeSeconds: maxStatusAge, MaxBacklogAgeSeconds: maxBacklogAge}}}
}
