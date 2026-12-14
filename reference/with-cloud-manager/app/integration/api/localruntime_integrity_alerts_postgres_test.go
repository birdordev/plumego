//go:build linux || darwin

package apitest

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	dbutil "github.com/birdordev/plumego/store/db"
	"github.com/birdordev/plumego/x/messaging/webhook"

	cloudapp "with-cloud-manager/app"
	sitedelivery "with-cloud-manager/app/delivery"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/alerts"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/delivery"
)

func TestAcceptanceSiteIntegrityAlerts(t *testing.T) {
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
	const project = "/v1/tenants/tenant/projects/project"
	const resultPath = editConnector + "/site-integrity"
	send := func(method, path, principal, body string, status int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+tokens[principal])
		req.Header.Set("Content-Type", "application/json")
		res := httptest.NewRecorder()
		app.ServeHTTP(res, req)
		if res.Code != status {
			t.Fatalf("%s %s as %s: %d want %d: %s", method, path, principal, res.Code, status, res.Body)
		}
		return res
	}
	send("POST", strings.TrimSuffix(editConnector, "/site"), "admin", `{"id":"site","agent":"agent"}`, http.StatusCreated)
	send("PUT", project+"/alert-notification-groups/security", "admin",
		`{"after":0,"enabled":true,"rules":["site_integrity_drift","site_integrity_unverified"]}`, http.StatusOK)
	secret := strings.Repeat("fixture-key-", 4)
	events := make(chan string, 4)
	receiver := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		signed, err := webhook.VerifyHMAC(r, webhook.HMACConfig{Secret: []byte(secret), Header: "X-Webhook-Signature", Prefix: "v1=",
			SignedFormat: webhook.PayloadTimestampBody, Replay: webhook.HMACReplayConfig{TimestampHeader: "X-Webhook-Timestamp"}})
		var event struct{ Rule, Type string }
		if err != nil || json.Unmarshal(signed.Body, &event) != nil || event.Type != r.Header.Get("X-Webhook-Event") {
			t.Error("invalid signed integrity notification")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		select {
		case events <- event.Rule + "/" + event.Type:
		default:
			t.Error("received duplicate integrity notifications")
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer receiver.Close()
	destination, err := delivery.NewDestination(delivery.Config{ID: "integrity-notify", Tenant: "tenant", Project: "project",
		Endpoint: receiver.URL + "/alerts", Secret: secret, IncludeAlerts: true, AlertGroup: "security"})
	if err != nil {
		t.Fatal(err)
	}
	store := delivery.NewStore(db)
	if err := store.Register(t.Context(), destination); err != nil {
		t.Fatal(err)
	}

	published := make(chan struct{}, 8)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil || strings.Contains(string(body), "private-site") || strings.Contains(string(body), "changed.html") {
			t.Errorf("invalid or excessive integrity report: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		r.Body = io.NopCloser(strings.NewReader(string(body)))
		app.ServeHTTP(w, r)
		if r.URL.Path == resultPath {
			published <- struct{}{}
		}
	}))
	defer server.Close()

	base := t.TempDir()
	siteDir, state := filepath.Join(base, "private-site"), filepath.Join(base, "private-state")
	for _, dir := range []string{siteDir, state, filepath.Join(siteDir, "public")} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	tokenFile, profile, config := filepath.Join(state, "token"), filepath.Join(state, "profile.json"), filepath.Join(state, "agent.json")
	for path, data := range map[string]string{
		tokenFile: tokens["agent"],
		profile:   workspaceJSON(t, map[string]any{"root": siteDir, "baseline": filepath.Join(state, "baseline.json"), "directories": []string{"public"}}),
		config:    workspaceJSON(t, map[string]any{"token_file": tokenFile, "site_integrity_sources": []map[string]string{{"name": "front", "profile": profile}}}),
	} {
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := sitedelivery.CaptureSiteIntegrity(t.Context(), profile); err != nil {
		t.Fatal(err)
	}
	observe := func() {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		done := make(chan error, 1)
		go func() {
			done <- localruntime.Run(ctx, []string{"watch", "tenant", "project", "site", config},
				server.URL, "", nil, io.Discard, server.Client().Transport)
		}()
		select {
		case <-published:
		case err := <-done:
			t.Fatalf("agent stopped before observing integrity: %v", err)
		case <-ctx.Done():
			t.Fatal("integrity observation not received")
		}
		cancel()
		if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	}
	check := func(rule string, resolved bool) {
		t.Helper()
		var page alerts.Page
		testsupport.DecodeProjectData(t, send("GET", project+"/alerts?status=all&rule="+rule, "admin", "", http.StatusOK), &page)
		if len(page.Items) != 1 || (page.Items[0].ResolvedAt != nil) != resolved || page.Items[0].SubjectID != "site/front" {
			t.Fatalf("wrong alerts for %s: %+v", rule, page)
		}
	}
	changed := filepath.Join(siteDir, "public", "changed.html")
	if err := os.WriteFile(changed, []byte("change"), 0600); err != nil {
		t.Fatal(err)
	}
	stale := workspaceJSON(t, map[string]any{"name": "front", "observed_at": time.Now().Add(-time.Second), "drifted": false, "incomplete": false})
	send("PUT", resultPath, "viewer", stale, http.StatusForbidden)
	observe()
	observe()
	send("PUT", resultPath, "agent", stale, http.StatusOK)
	check("site_integrity_drift", false)
	link := filepath.Join(siteDir, "public", "link")
	if err := os.Symlink(changed, link); err != nil {
		t.Fatal(err)
	}
	observe()
	check("site_integrity_drift", false)
	check("site_integrity_unverified", false)
	for _, path := range []string{link, changed} {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	observe()
	check("site_integrity_drift", true)
	check("site_integrity_unverified", true)

	var count int
	if err := db.QueryRowContext(t.Context(), "SELECT count(*) FROM cmp_operation_event_outbox WHERE sink_id='integrity-notify'").Scan(&count); err != nil || count != 4 {
		t.Fatalf("notification group did not deduplicate and resolve the two findings: %d %v", count, err)
	}
	deliveryCtx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	publisher, err := delivery.NewPublisher(deliveryCtx, store, []delivery.Destination{destination}, receiver.Client())
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- publisher.RunLane(deliveryCtx, delivery.PublisherLive) }()
	seen := make(map[string]int)
	for range 4 {
		select {
		case event := <-events:
			seen[event]++
		case err := <-done:
			t.Fatalf("integrity publisher stopped early: %v", err)
		case <-deliveryCtx.Done():
			t.Fatalf("missing integrity notifications: %v", seen)
		}
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	for _, rule := range []string{"site_integrity_drift", "site_integrity_unverified"} {
		if seen[rule+"/project.alert.opened"] != 1 || seen[rule+"/project.alert.resolved"] != 1 {
			t.Fatalf("incorrect integrity notifications: %v", seen)
		}
	}
	if err := os.WriteFile(changed, []byte("new drift before revocation"), 0600); err != nil {
		t.Fatal(err)
	}
	observe()
	send("DELETE", editConnector, "admin", "", http.StatusOK)
	if err := dbutil.WithTransaction(t.Context(), db, nil, func(tx *sql.Tx) error {
		return localruntime.EvaluateSiteIntegrityAlerts(t.Context(), tx, "tenant", "project")
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(t.Context(), `SELECT count(*) FROM cmp_project_alerts
		WHERE (tenant_id,project_id,subject_id,rule)=('tenant','project','site/front','site_integrity_drift')
		AND resolution_reason='monitoring_ended' AND resolved_at IS NOT NULL`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("revocation did not end monitoring: %d %v", count, err)
	}
}
