package apitest

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	cloudapp "with-cloud-manager/app"
	"with-cloud-manager/app/delivery"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/dbtest"
)

func TestLiveNativeLNMPPackagePreflight(t *testing.T) {
	profile := os.Getenv("PLUMEGO_LNMP_PACKAGE_TEST_PROFILE")
	if profile == "" {
		t.Skip("set PLUMEGO_LNMP_PACKAGE_TEST_PROFILE inside a disposable Ubuntu APT fixture")
	}
	profileData, err := os.ReadFile(profile)
	if err != nil {
		t.Fatal(err)
	}
	before, err := delivery.PlanNativeLNMPPackages(t.Context(), profile)
	if err != nil || before.Installed {
		t.Fatalf("fixture must have pending package changes: %v", err)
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
	const rejectedID = "00000000-0000-4000-8000-000000000073"
	const successID = "00000000-0000-4000-8000-000000000074"
	const route = editConnector + "/lnmp-package"
	const operations = editConnector + "/operations/"
	root := t.TempDir()
	token, config, journal := filepath.Join(root, "token"), filepath.Join(root, "agent.json"), filepath.Join(root, "journal")
	profile = filepath.Join(root, "package.json")
	for name, data := range map[string][]byte{token: []byte(tokens["agent"]), profile: profileData,
		config: []byte(workspaceJSON(t, map[string]any{"token_file": token, "native_lnmp_package_profile": profile,
			"operation_workers": 1, "operation_journal": journal}))} {
		if err := os.WriteFile(name, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(journal, 0700); err != nil {
		t.Fatal(err)
	}
	var injectedDrift, lostReceipt atomic.Bool
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == operations+rejectedID+"/authorize" {
			response := httptest.NewRecorder()
			app.ServeHTTP(response, r)
			if response.Code == http.StatusOK && injectedDrift.CompareAndSwap(false, true) {
				if err := os.WriteFile(profile, []byte(`{"packages":{}}`), 0600); err != nil {
					t.Error(err)
					http.Error(w, "fixture write failed", http.StatusInternalServerError)
					return
				}
			}
			for key, values := range response.Header() {
				w.Header()[key] = values
			}
			w.WriteHeader(response.Code)
			if _, err := response.Body.WriteTo(w); err != nil {
				t.Error(err)
			}
			return
		}
		if r.Method == http.MethodPut && r.URL.Path == operations+successID+"/receipt" && lostReceipt.CompareAndSwap(false, true) {
			http.Error(w, "injected transport failure", http.StatusServiceUnavailable)
			return
		}
		app.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	send := func(method, path, actor string, value any, status int, result any) {
		t.Helper()
		var raw string
		if value != nil {
			raw = workspaceJSON(t, value)
		}
		req := httptest.NewRequest(method, path, strings.NewReader(raw))
		req.Header.Set("Authorization", "Bearer "+tokens[actor])
		req.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		app.ServeHTTP(response, req)
		if response.Code != status {
			t.Fatalf("%s %s as %s: got %d want %d: %s", method, path, actor, response.Code, status, response.Body)
		}
		if result != nil {
			testsupport.DecodeProjectData(t, response, result)
		}
	}
	send(http.MethodPost, strings.TrimSuffix(editConnector, "/site"), "admin", localruntime.Registration{ID: "site", Agent: "agent"}, 201, nil)
	watchWorkspaceEditFixture(t, server, config)
	target, err := before.Target()
	if err != nil {
		t.Fatal(err)
	}
	prepareAndApprove := func(id string) {
		t.Helper()
		awaitLiveConnectorWorkflow(t, "package catalog", func() bool {
			var catalog map[string]delivery.NativeLNMPPackageTarget
			send(http.MethodGet, route+"-targets", "admin", nil, 200, &catalog)
			return catalog[target.HostSHA256] == target
		})
		item := route + "-preflights/" + id
		send(http.MethodPost, route+"-preflights", "admin",
			map[string]string{"id": id, "profile": target.HostSHA256, "generation": target.Generation}, 201, nil)
		var preview localruntime.ConnectorPreflightState
		awaitLiveConnectorWorkflow(t, "package preflight", func() bool {
			send(http.MethodGet, item, "admin", nil, 200, &preview)
			if preview.Status == "unavailable" || preview.Status == "ineligible" {
				t.Fatalf("site refused package preflight: %s", preview.Status)
			}
			return preview.Status == "ready" && preview.Plan != nil
		})
		var summary delivery.NativeLNMPPackagePlan
		if err := json.Unmarshal([]byte(preview.Plan.Manifest), &summary); err != nil || !summary.Valid() || summary.SHA256 != before.SHA256 {
			t.Fatalf("unexpected APT preview: %v", err)
		}
		send(http.MethodPost, strings.TrimSuffix(operations, "/"), "admin", localruntime.OperationInput{ID: id, Plan: *preview.Plan}, 400, nil)
		send(http.MethodPost, item+"/submit", "admin", map[string]string{"sha256": preview.Plan.SHA256}, 201, nil)
		review := localruntime.OperationReview{SHA256: preview.Plan.SHA256, Action: "approve"}
		send(http.MethodPut, operations+id+"/review", "admin", review, 403, nil)
		send(http.MethodPut, operations+id+"/review", "reviewer", review, 200, nil)
	}
	prepareAndApprove(rejectedID)
	awaitLiveConnectorWorkflow(t, "rejection after profile drift at authorization", func() bool {
		var operation localruntime.Operation
		send(http.MethodGet, operations+rejectedID, "admin", nil, 200, &operation)
		return operation.Status == "rejected" && operation.Receipt != nil && operation.Receipt.State == "precondition_failed"
	})
	if !injectedDrift.Load() {
		t.Fatal("test did not inject drift after the approval gate")
	}
	if err := os.WriteFile(profile, profileData, 0600); err != nil {
		t.Fatal(err)
	}
	pending, err := delivery.PlanNativeLNMPPackages(t.Context(), profile)
	if err != nil || pending.SHA256 != before.SHA256 {
		t.Fatalf("drifted operation changed the package state: %v", err)
	}
	prepareAndApprove(successID)
	awaitLiveConnectorWorkflow(t, "lost installation receipt", lostReceipt.Load)
	if _, err := db.ExecContext(t.Context(), `UPDATE cmp_local_operations SET claim_until=clock_timestamp()-interval '1 second'
		WHERE tenant_id='tenant' AND project_id='project' AND connector_id='site' AND operation_id=$1`, successID); err != nil {
		t.Fatal(err)
	}
	awaitLiveConnectorWorkflow(t, "read-only installed-version reconciliation", func() bool {
		var operation localruntime.Operation
		send(http.MethodGet, operations+successID, "admin", nil, 200, &operation)
		return operation.Status == "succeeded" && operation.Receipt != nil && operation.Receipt.State == "installed"
	})
	if err := delivery.ObserveNativeLNMPPackagePlan(t.Context(), profile, before); err != nil {
		t.Fatalf("independent dpkg readback: %v", err)
	}
}
