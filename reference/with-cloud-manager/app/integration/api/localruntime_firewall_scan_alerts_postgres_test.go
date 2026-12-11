//go:build linux || darwin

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
	"with-cloud-manager/internal/alerts"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/delivery"
)

func TestAcceptanceFirewallScanAlert(t *testing.T) {
	t.Parallel()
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
	send := func(method, path, principal, body string, status int, out any) {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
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
	const project = "/v1/tenants/tenant/projects/project"
	const rule = "firewall_scan_detected"
	send("POST", strings.TrimSuffix(editConnector, "/site"), "admin", `{"id":"site","agent":"agent"}`, 201, nil)
	send("PUT", project+"/alert-notification-groups/defenders", "admin", `{"after":0,"enabled":true,"rules":["firewall_scan_detected"]}`, 200, nil)
	secret := strings.Repeat("firewall-fixture-", 3)
	events := make(chan string, 3)
	receiver := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		signed, err := webhook.VerifyHMAC(r, webhook.HMACConfig{Secret: []byte(secret), Header: "X-Webhook-Signature", Prefix: "v1=",
			SignedFormat: webhook.PayloadTimestampBody, Replay: webhook.HMACReplayConfig{TimestampHeader: "X-Webhook-Timestamp"}})
		var event struct{ Rule, Type string }
		if err != nil || json.Unmarshal(signed.Body, &event) != nil || event.Rule != rule || r.Header.Get("X-Webhook-Event") != event.Type {
			t.Error("signed firewall alert did not match its delivery")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		select {
		case events <- event.Type:
		default:
			t.Error("too many notifications for one firewall alert")
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer receiver.Close()
	destination, err := delivery.NewDestination(delivery.Config{ID: "firewall-notify", Tenant: "tenant", Project: "project",
		Endpoint: receiver.URL + "/alerts", Secret: secret, IncludeAlerts: true, AlertGroup: "defenders"})
	if err != nil {
		t.Fatal(err)
	}
	store := delivery.NewStore(db)
	if err := store.Register(t.Context(), destination); err != nil {
		t.Fatal(err)
	}
	through := time.Now().UTC().Truncate(time.Second).Add(-10 * time.Second)
	encode := func(offset time.Duration, detected, incomplete bool) string {
		until := through.Add(offset)
		return workspaceJSON(t, map[string]any{"scope": "front-door", "from": until.Add(-time.Minute), "until": until,
			"detected": detected, "incomplete": incomplete})
	}
	path := editConnector + "/firewall-scan"
	first := encode(0, true, false)
	send("PUT", path, "viewer", first, 403, nil)
	send("PUT", path, "agent", strings.Replace(first, `"detected":true,`, "", 1), 400, nil)
	send("PUT", path, "agent", first, 200, nil)
	send("PUT", path, "agent", first, 200, nil)
	send("PUT", path, "agent", encode(time.Second, true, false), 200, nil)
	send("PUT", path, "agent", encode(2*time.Second, false, true), 200, nil)
	send("PUT", path, "agent", encode(time.Second, false, false), 200, nil)
	var page alerts.Page
	send("GET", project+"/alerts?rule="+rule, "admin", "", 200, &page)
	if len(page.Items) != 1 || page.Items[0].ResolvedAt != nil || page.Items[0].SubjectID != "site/front-door" {
		t.Fatalf("stale, repeated or incomplete observation changed the active alert: %+v", page)
	}
	send("PUT", path, "agent", encode(3*time.Second, false, false), 200, nil)
	send("PUT", path, "agent", first, 200, nil)
	send("GET", project+"/alerts?status=resolved&rule="+rule, "admin", "", 200, &page)
	if len(page.Items) != 1 || page.Items[0].ResolvedAt == nil || page.Items[0].ResolutionReason != "aligned" {
		t.Fatalf("fresh complete observation did not resolve the alert: %+v", page)
	}
	var pending int
	if err := db.QueryRowContext(t.Context(), "SELECT count(*) FROM cmp_operation_event_outbox WHERE sink_id='firewall-notify'").Scan(&pending); err != nil || pending != 2 {
		t.Fatalf("expected exactly two grouped alert notifications, observed %d: %v", pending, err)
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
	for range 2 {
		select {
		case event := <-events:
			seen[event]++
		case err := <-done:
			t.Fatalf("publisher stopped early: %v", err)
		case <-ctx.Done():
			t.Fatalf("missing firewall alert events: %v", seen)
		}
	}
	if seen["project.alert.opened"] != 1 || seen["project.alert.resolved"] != 1 {
		t.Fatalf("wrong firewall notifications: %v", seen)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
