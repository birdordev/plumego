//go:build linux || darwin

package apitest

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/birdordev/plumego/x/messaging/webhook"

	cloudapp "with-cloud-manager/app"
	sitedelivery "with-cloud-manager/app/delivery"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/app/routers"
	alertservice "with-cloud-manager/app/services/alerts"
	"with-cloud-manager/internal/alerts"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/delivery"
)

func TestWebsiteCertificateAlertsAndRecovery(t *testing.T) {
	db := dbtest.Open(t)
	if err := cloudapp.MigrateCloudManagerSchema(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	tokens := seedWorkspaceEditActors(t, db)
	app, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := app.Prepare(); err != nil {
		t.Fatal(err)
	}
	send := func(method, path, principal string, body any, status int, out any) {
		t.Helper()
		req := httptest.NewRequest(method, path, nil)
		if body != nil {
			req = httptest.NewRequest(method, path, strings.NewReader(workspaceJSON(t, body)))
		}
		req.Header.Set("Authorization", "Bearer "+tokens[principal])
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		app.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("%s %s as %s: got %d want %d: %s", method, path, principal, w.Code, status, w.Body)
		}
		if out != nil {
			testsupport.DecodeProjectData(t, w, out)
		}
	}
	exec := func(query string) {
		t.Helper()
		if _, err := db.ExecContext(t.Context(), query); err != nil {
			t.Fatal(err)
		}
	}
	const rule = "website_tls_health"
	const project = "/v1/tenants/tenant/projects/project"
	const path = editConnector + "/website-certificates"
	const subject = "site/ingress/site.example.test"
	const sourceSubject = "site/ingress"
	send("POST", strings.TrimSuffix(editConnector, "/site"), "admin", localruntime.Registration{ID: "site", Agent: "agent"}, 201, nil)
	send("PUT", editConnector+"/observation", "agent", localruntime.Report{Sequence: 1}, 200, nil)
	send("PUT", project+"/alert-notification-groups/certificates", "admin",
		map[string]any{"after": 0, "enabled": true, "rules": []string{rule}}, 200, nil)

	secret := strings.Repeat("certificate-fixture-", 3)
	events := make(chan string, 8)
	receiver := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		signed, err := webhook.VerifyHMAC(r, webhook.HMACConfig{Secret: []byte(secret), Header: "X-Webhook-Signature", Prefix: "v1=",
			SignedFormat: webhook.PayloadTimestampBody, Replay: webhook.HMACReplayConfig{TimestampHeader: "X-Webhook-Timestamp"}})
		var event struct{ Rule, Type string }
		if err != nil || json.Unmarshal(signed.Body, &event) != nil || event.Rule != rule || r.Header.Get("X-Webhook-Event") != event.Type {
			t.Error("signed certificate event did not match its delivery")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		select {
		case events <- event.Type:
		default:
			t.Error("duplicated certificate notification")
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer receiver.Close()
	destination, err := delivery.NewDestination(delivery.Config{ID: "certificate-notify", Tenant: "tenant", Project: "project",
		Endpoint: receiver.URL + "/alerts", Secret: secret, IncludeAlerts: true, AlertGroup: "certificates"})
	if err != nil {
		t.Fatal(err)
	}
	store := delivery.NewStore(db)
	if err := store.Register(t.Context(), destination); err != nil {
		t.Fatal(err)
	}
	controller := alerts.NewStore(db).WithProjectEvaluation(alertservice.EvaluateProjectAlerts)
	evaluate := func() []alerts.Alert {
		t.Helper()
		exec(`UPDATE cmp_project_alert_checks SET next_at=statement_timestamp() WHERE (tenant_id,project_id)=('tenant','project')`)
		worked, err := controller.EvaluateNext(t.Context())
		if err != nil || !worked {
			t.Fatalf("project certificate evaluation did not run: %t %v", worked, err)
		}
		var page alerts.Page
		send("GET", project+"/alerts?rule="+rule+"&status=all", "viewer", nil, 200, &page)
		return page.Items
	}
	findAlert := func(items []alerts.Alert, subject string) alerts.Alert {
		t.Helper()
		for _, item := range items {
			if item.SubjectID == subject {
				return item
			}
		}
		t.Fatalf("certificate alert was missing for %s: %+v", subject, items)
		return alerts.Alert{}
	}
	now := time.Now().UTC().Truncate(time.Second).Add(-20 * time.Second)
	expiring, renewed := now.Add(time.Hour), now.Add(20*24*time.Hour)
	available, unavailable := true, false
	site := sitedelivery.GatewaySiteStatus{Domain: "site.example.test", TLS: "expires_soon", ExpiresAt: &expiring,
		CertificateSHA256: strings.Repeat("a", 64), HTTPStatus: http.StatusNoContent}
	report := localruntime.WebsiteCertificateReport{Source: "ingress", Gateway: "gateway", Version: "v1", Available: &available,
		ObservedAt: now, MinimumHours: 168, Sites: []sitedelivery.GatewaySiteStatus{site}}

	send("PUT", path, "viewer", report, 403, nil)
	malformed := report
	malformed.Sites = nil
	send("PUT", path, "agent", malformed, 400, nil)
	malformed.Sites = []sitedelivery.GatewaySiteStatus{site, site}
	send("PUT", path, "agent", malformed, 400, nil)
	send("PUT", path, "agent", report, 200, nil)
	list := evaluate()
	first := findAlert(list, subject)
	if len(list) != 1 || first.Status != "open" || first.SourceStatus != "expires_soon" {
		t.Fatalf("initial expiry alert mismatch: %+v", list)
	}
	send("PUT", path, "agent", report, 200, nil)
	if duplicate := evaluate(); len(duplicate) != 1 || duplicate[0].ID != first.ID || duplicate[0].Revision != 1 {
		t.Fatalf("repeated observation changed alert: %+v", duplicate)
	}

	failure := localruntime.WebsiteCertificateReport{Source: "ingress", ObservedAt: now.Add(time.Second),
		MinimumHours: 168, Available: &unavailable}
	send("PUT", path, "agent", failure, 200, nil)
	var observation []localruntime.WebsiteCertificateObservation
	send("GET", path, "viewer", nil, 200, &observation)
	if len(observation) != 1 || observation[0].State != "unavailable" || observation[0].CheckedAt == nil ||
		!observation[0].CheckedAt.Equal(now) || len(observation[0].Sites) != 1 ||
		observation[0].Sites[0].CertificateSHA256 != site.CertificateSHA256 {
		t.Fatalf("unavailable monitor did not preserve the last certificate: %+v", observation)
	}
	list = evaluate()
	if len(list) != 2 || findAlert(list, subject).ResolvedAt != nil || findAlert(list, sourceSubject).SourceStatus != "monitor_unavailable" {
		t.Fatalf("failed source falsely resolved the certificate alert: %+v", list)
	}

	site.TLS, site.ExpiresAt, site.CertificateSHA256 = "valid", &renewed, strings.Repeat("b", 64)
	report.Sites = []sitedelivery.GatewaySiteStatus{site}
	send("PUT", path, "agent", report, 200, nil)
	send("GET", path, "viewer", nil, 200, &observation)
	if observation[0].State != "unavailable" || observation[0].Sites[0].CertificateSHA256 == site.CertificateSHA256 {
		t.Fatalf("stale report replaced the failed source: %+v", observation)
	}
	report.ObservedAt = now.Add(2 * time.Second)
	send("PUT", path, "agent", report, 200, nil)
	list = evaluate()
	if len(list) != 2 || findAlert(list, subject).ResolutionReason != "aligned" || findAlert(list, sourceSubject).ResolutionReason != "aligned" {
		t.Fatalf("renewed leaf did not resolve the site and source alerts: %+v", list)
	}
	const timeline = editConnector + "/diagnostics?certificate_source=ingress"
	var historyPage localruntime.DiagnosticTimelinePage
	send("GET", timeline, "viewer", nil, 200, &historyPage)
	if len(historyPage.Items) != 7 || !diagnosticContains(historyPage, "certificate", "certificate_changed", "valid") ||
		!diagnosticContains(historyPage, "certificate", "certificate_unavailable", "") ||
		!diagnosticContains(historyPage, "certificate", "certificate_observed", "expires_soon") {
		t.Fatalf("incomplete TLS timeline: %+v", historyPage)
	}
	send("GET", timeline+"&source=alert", "viewer", nil, 200, &historyPage)
	if len(historyPage.Items) != 4 || !diagnosticContains(historyPage, "alert", "resolved", "aligned") {
		t.Fatalf("expected both source and domain alert transitions: %+v", historyPage)
	}
	send("GET", timeline+"-other", "viewer", nil, 200, &historyPage)
	if len(historyPage.Items) != 0 {
		t.Fatal("certificate source filter leaked unrelated history")
	}
	for _, extra := range []string{"&certificate_source=other", "&host_resource=host", "&traffic_site=site", "&source=host", "/example"} {
		send("GET", timeline+extra, "viewer", nil, 400, nil)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	publisher, err := delivery.NewPublisher(ctx, store, []delivery.Destination{destination}, receiver.Client())
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- publisher.RunLane(ctx, delivery.PublisherLive) }()
	seen := make(map[string]int)
	for range 4 {
		select {
		case event := <-events:
			seen[event]++
		case err := <-done:
			t.Fatalf("publisher stopped early: %v", err)
		case <-ctx.Done():
			t.Fatalf("certificate notifications did not arrive: %v", seen)
		}
	}
	cancel()
	if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if seen["project.alert.opened"] != 2 || seen["project.alert.resolved"] != 2 {
		t.Fatalf("deduplication or recovery notification mismatch: %v", seen)
	}

	report.ObservedAt, report.Sites[0].HTTPStatus = now.Add(3*time.Second), http.StatusBadGateway
	send("PUT", path, "agent", report, 200, nil)
	if current := findAlert(evaluate(), subject); current.SourceStatus != "https_unhealthy" || current.ResolvedAt != nil {
		t.Fatalf("HTTPS readiness failure was not distinguished: %+v", current)
	}
	report.ObservedAt = now.Add(4 * time.Second)
	report.Sites[0] = sitedelivery.GatewaySiteStatus{Domain: site.Domain, TLS: "unavailable"}
	send("PUT", path, "agent", report, 200, nil)
	current := findAlert(evaluate(), subject)
	if current.SourceStatus != "tls_unavailable" || current.ResolvedAt != nil || current.Revision != 2 {
		t.Fatalf("TLS failure did not update the same alert: %+v", current)
	}
	report.ObservedAt = now.Add(5 * time.Second)
	report.Sites = []sitedelivery.GatewaySiteStatus{}
	send("PUT", path, "agent", report, 200, nil)
	if removed := findAlert(evaluate(), subject); removed.ResolutionReason != "monitoring_ended" {
		t.Fatalf("site removed from complete configuration stayed open: %+v", removed)
	}
	report.ObservedAt = now.Add(6 * time.Second)
	report.Sites = []sitedelivery.GatewaySiteStatus{{Domain: site.Domain, TLS: "unavailable"}}
	send("PUT", path, "agent", report, 200, nil)
	if restored := findAlert(evaluate(), subject); restored.Status != "open" || restored.ID == current.ID {
		t.Fatalf("restored monitoring did not open a new TLS failure: %+v", restored)
	}
	exec(`UPDATE cmp_local_connectors SET last_seen_at=statement_timestamp()-interval '91 seconds' WHERE connector_id='site'`)
	send("GET", path, "viewer", nil, 200, &observation)
	if observation[0].State != "stale" || findAlert(evaluate(), subject).ResolvedAt != nil {
		t.Fatalf("connector loss was not distinguished: %+v", observation)
	}
	send("DELETE", editConnector, "admin", nil, 200, nil)
	list = evaluate()
	if findAlert(list, subject).ResolutionReason != "monitoring_ended" || findAlert(list, sourceSubject).ResolutionReason != "monitoring_ended" {
		t.Fatalf("connector revocation left active certificate alerts: %+v", list)
	}
}
