//go:build linux || darwin

package apitest

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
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

const acmeDrillRule = "website_tls_health"

func TestAcceptanceACMERenewalFailureAndRecovery(t *testing.T) {
	if os.Getenv("CMP_TEST_ACME_RENEWAL_DRILL") != "1" {
		t.Skip("isolated Caddy, Pebble and PostgreSQL are required")
	}
	binary, directory, authority, rootEndpoint := os.Getenv("CMP_TEST_DELIVERY_CADDY"), os.Getenv("CMP_TEST_ACME_DIRECTORY"),
		os.Getenv("CMP_TEST_ACME_AUTHORITY_CA"), os.Getenv("CMP_TEST_ACME_DRILL_ROOT_ENDPOINT")
	port, err := strconv.Atoi(os.Getenv("CMP_TEST_ACME_HTTP_PORT"))
	if binary == "" || directory == "" || authority == "" || rootEndpoint == "" ||
		os.Getenv("CLOUD_MANAGER_TEST_DATABASE_URL") == "" || err != nil || port <= 0 || port > 65535 {
		t.Fatal("missing isolated ACME renewal drill configuration")
	}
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
	server := httptest.NewTLSServer(app)
	t.Cleanup(server.Close)
	send := func(method, path, principal string, payload any, status int, out any) {
		t.Helper()
		raw := ""
		if payload != nil {
			raw = workspaceJSON(t, payload)
		}
		req := httptest.NewRequest(method, path, strings.NewReader(raw))
		req.Header.Set("Authorization", "Bearer "+tokens[principal])
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		app.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("%s %s: got %d want %d: %s", method, path, w.Code, status, w.Body)
		}
		if out != nil {
			testsupport.DecodeProjectData(t, w, out)
		}
	}
	const project = "/v1/tenants/tenant/projects/project"
	send("POST", strings.TrimSuffix(editConnector, "/site"), "admin", localruntime.Registration{ID: "site", Agent: "agent"}, 201, nil)
	send("PUT", project+"/alert-notification-groups/certificates", "admin",
		map[string]any{"after": 0, "enabled": true, "rules": []string{acmeDrillRule}}, 200, nil)
	events := acmeDrillNotifications(t, db)
	controller := alerts.NewStore(db).WithProjectEvaluation(alertservice.EvaluateProjectAlerts)
	evaluate := func() []alerts.Alert {
		t.Helper()
		if _, err := db.ExecContext(t.Context(), "UPDATE cmp_project_alert_checks SET next_at=statement_timestamp()"); err != nil {
			t.Fatal(err)
		}
		worked, err := controller.EvaluateNext(t.Context())
		if err != nil || !worked {
			t.Fatalf("certificate evaluation did not run: %t %v", worked, err)
		}
		var page alerts.Page
		send("GET", project+"/alerts?rule="+acmeDrillRule+"&status=all", "viewer", nil, 200, &page)
		return page.Items
	}
	read := func(state string) sitedelivery.GatewaySiteStatus {
		t.Helper()
		var sources []localruntime.WebsiteCertificateObservation
		send("GET", editConnector+"/website-certificates", "viewer", nil, 200, &sources)
		if len(sources) == 1 && sources[0].State == "current" && len(sources[0].Sites) == 1 &&
			sources[0].Sites[0].Domain == acmeDrillDomain && sources[0].Sites[0].TLS == state {
			return sources[0].Sites[0]
		}
		return sitedelivery.GatewaySiteStatus{}
	}

	root, err := os.MkdirTemp("", "cmp-acme-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(root); err != nil {
			t.Error(err)
		}
	})
	ca := newACMEDrillAuthority(t, directory, rootEndpoint, authority, root)
	gateway, first := issueACMEDrillCertificate(t, root, binary, port, ca)
	if remaining := time.Until(first.ExpiresAt); remaining < time.Hour+25*time.Second || remaining > time.Hour+58*time.Second {
		t.Fatalf("the Pebble profile needs a 3650 second leaf for the one-hour alert threshold: %s", remaining)
	}
	ca.blockOrders.Store(true)
	watchACMEDrillHTTPS(t, gateway, ca, first.LeafSHA)
	tokenFile, config := filepath.Join(root, "token"), filepath.Join(root, "agent.json")
	writeACMEDrillFile(t, tokenFile, []byte(tokens["agent"]))
	writeACMEDrillFile(t, config, []byte(workspaceJSON(t, map[string]any{"token_file": tokenFile,
		"website_certificates": []map[string]any{{"name": "ingress", "profile": gateway, "minimum_hours": 1}},
	})))
	watchWorkspaceEditFixture(t, server, config)
	waitForACMEDrill(t, "initial healthy certificate report", 12*time.Second, func() bool {
		site := read("valid")
		return site.CertificateSHA256 == first.LeafSHA && site.HTTPStatus == http.StatusNoContent
	})
	if initial := evaluate(); len(initial) != 0 {
		t.Fatalf("a healthy leaf opened an alert: %+v", initial)
	}
	waitForACMEDrill(t, "a rejected automatic renewal order", 45*time.Second, func() bool {
		return ca.rejectedOrders.Load() > 0
	})
	waitForACMEDrill(t, "expiring certificate reported by the connector", 70*time.Second, func() bool {
		site := read("expires_soon")
		return site.CertificateSHA256 == first.LeafSHA && site.HTTPStatus == http.StatusNoContent &&
			site.ExpiresAt != nil && site.ExpiresAt.Equal(first.ExpiresAt)
	})
	open := evaluate()
	if len(open) != 1 || open[0].Status != "open" || open[0].SubjectID != "site/ingress/"+acmeDrillDomain ||
		open[0].SourceStatus != "expires_soon" || open[0].Revision != 1 {
		t.Fatalf("renewal failure did not open the expected alert: %+v", open)
	}
	if duplicate := evaluate(); len(duplicate) != 1 || duplicate[0].ID != open[0].ID || duplicate[0].Revision != 1 {
		t.Fatalf("rechecking the failed renewal changed the alert: %+v", duplicate)
	}
	expectACMEDrillNotification(t, events, open[0].ID, "project.alert.opened")

	ca.blockOrders.Store(false)
	var renewed sitedelivery.GatewaySiteStatus
	waitForACMEDrill(t, "trusted replacement certificate reported by the connector", 150*time.Second, func() bool {
		renewed = read("valid")
		return renewed.CertificateSHA256 != "" && renewed.CertificateSHA256 != first.LeafSHA &&
			renewed.ExpiresAt != nil && renewed.ExpiresAt.After(first.ExpiresAt) && renewed.HTTPStatus == http.StatusNoContent
	})
	var history []localruntime.WebsiteCertificateReport
	send("GET", editConnector+"/website-certificates/history?source=ingress", "viewer", nil, 200, &history)
	phases := []struct{ tls, fingerprint string }{
		{"valid", first.LeafSHA}, {"expires_soon", first.LeafSHA}, {"valid", renewed.CertificateSHA256},
	}
	phase := 0
	for i := len(history) - 1; i >= 0 && phase < len(phases); i-- {
		entry := history[i]
		if entry.Available == nil || !*entry.Available || len(entry.Sites) != 1 {
			continue
		}
		site := entry.Sites[0]
		if site.Domain == acmeDrillDomain && site.TLS == phases[phase].tls && site.CertificateSHA256 == phases[phase].fingerprint && site.HTTPStatus == http.StatusNoContent {
			phase++
		}
	}
	if phase != len(phases) {
		t.Fatalf("证书变化历史只匹配了 %d 个续期阶段", phase)
	}
	closed := evaluate()
	if len(closed) != 1 || closed[0].ID != open[0].ID || closed[0].ResolvedAt == nil ||
		closed[0].ResolutionReason != "aligned" || closed[0].Revision != 2 {
		t.Fatalf("successful renewal did not resolve the original alert: %+v", closed)
	}
	expectACMEDrillNotification(t, events, open[0].ID, "project.alert.resolved")
}

func watchACMEDrillHTTPS(t *testing.T, profile string, authority *acmeDrillAuthority, originalSHA string) {
	t.Helper()
	gateway, err := sitedelivery.LoadGateway(profile)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	type result struct {
		blocked int
		err     error
	}
	done := make(chan result, 1)
	go func() {
		var outcome result
		defer func() { done <- outcome }()
		ticker := time.NewTicker(250 * time.Millisecond)
		defer ticker.Stop()
		for ctx.Err() == nil {
			wasBlocked := authority.blockOrders.Load()
			rows, err := gateway.CheckTLS(ctx, 0)
			if ctx.Err() != nil {
				return
			}
			if err != nil || len(rows) != 1 || rows[0].HTTPStatus != http.StatusNoContent || rows[0].CertificateSHA256 == "" {
				outcome.err = fmt.Errorf("HTTPS continuity probe: status=%+v error=%v", rows, err)
				return
			}
			if wasBlocked && authority.blockOrders.Load() {
				if rows[0].CertificateSHA256 != originalSHA {
					outcome.err = errors.New("the served certificate changed while renewal orders were blocked")
					return
				}
				outcome.blocked++
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
	t.Cleanup(func() {
		cancel()
		outcome := <-done
		if outcome.err != nil {
			t.Error(outcome.err)
		} else if t.Failed() {
			return
		} else if outcome.blocked < 2 {
			t.Error("the rejected renewal window was not sampled repeatedly")
		} else {
			t.Logf("confirmed HTTPS with the original certificate on %d probes during the renewal failure", outcome.blocked)
		}
	})
}

type acmeDrillEvent struct {
	AlertID string `json:"alert_id"`
	Type    string `json:"type"`
	Rule    string `json:"rule"`
}

func acmeDrillNotifications(t *testing.T, db *sql.DB) <-chan acmeDrillEvent {
	t.Helper()
	secret := strings.Repeat("acme-drill-fixture-", 3)
	events := make(chan acmeDrillEvent, 4)
	receiver := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		signed, err := webhook.VerifyHMAC(r, webhook.HMACConfig{Secret: []byte(secret), Header: "X-Webhook-Signature", Prefix: "v1=",
			SignedFormat: webhook.PayloadTimestampBody, Replay: webhook.HMACReplayConfig{TimestampHeader: "X-Webhook-Timestamp"}})
		var event acmeDrillEvent
		if err != nil || json.Unmarshal(signed.Body, &event) != nil || event.Rule != acmeDrillRule ||
			event.Type != r.Header.Get("X-Webhook-Event") || event.AlertID == "" {
			t.Error("invalid signed certificate renewal notification")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		select {
		case events <- event:
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Error("repeated certificate renewal notifications")
			w.WriteHeader(http.StatusConflict)
		}
	}))
	t.Cleanup(receiver.Close)
	destination, err := delivery.NewDestination(delivery.Config{ID: "acme-acceptance", Tenant: "tenant", Project: "project",
		Endpoint: receiver.URL + "/alerts", Secret: secret, IncludeAlerts: true, AlertGroup: "certificates"})
	if err != nil {
		t.Fatal(err)
	}
	store := delivery.NewStore(db)
	if err := store.Register(t.Context(), destination); err != nil {
		t.Fatal(err)
	}
	publisher, err := delivery.NewPublisher(t.Context(), store, []delivery.Destination{destination}, receiver.Client())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- publisher.RunLane(ctx, delivery.PublisherLive) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil && !errors.Is(err, context.Canceled) {
				t.Error(err)
			}
		case <-time.After(5 * time.Second):
			t.Error("renewal alert publisher did not stop")
		}
	})
	return events
}

func expectACMEDrillNotification(t *testing.T, events <-chan acmeDrillEvent, id, kind string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	select {
	case event := <-events:
		if event.Type != kind || event.AlertID != id {
			t.Fatalf("unexpected certificate notification: %+v", event)
		}
	case <-ctx.Done():
		t.Fatalf("certificate notification was not delivered: %s: %v", kind, ctx.Err())
	}
}
