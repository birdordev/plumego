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

func TestLiveNativeLNMPDatabaseConsole(t *testing.T) {
	profile := os.Getenv("PLUMEGO_LNMP_DATABASE_CONSOLE_PROFILE")
	if profile == "" {
		t.Skip("set PLUMEGO_LNMP_DATABASE_CONSOLE_PROFILE inside a disposable Linux MySQL fixture")
	}
	profileData, err := os.ReadFile(profile)
	if err != nil {
		t.Fatal(err)
	}
	before, err := delivery.PlanNativeLNMPDatabase(t.Context(), profile)
	if err != nil || !before.Valid() {
		t.Fatalf("fixture must target an empty database directory: %v", err)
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
	const rejectedID = "00000000-0000-4000-8000-000000000083"
	const successID = "00000000-0000-4000-8000-000000000084"
	const route = editConnector + "/lnmp-database"
	const operations = editConnector + "/operations/"
	root := t.TempDir()
	token, config, journal := filepath.Join(root, "token"), filepath.Join(root, "agent.json"), filepath.Join(root, "journal")
	profile = filepath.Join(root, "database.json")
	for name, data := range map[string][]byte{token: []byte(tokens["agent"]), profile: profileData,
		config: []byte(workspaceJSON(t, map[string]any{"token_file": token, "native_lnmp_database_profiles": []string{profile},
			"operation_workers": 1, "operation_journal": journal}))} {
		if err := os.WriteFile(name, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(journal, 0700); err != nil {
		t.Fatal(err)
	}
	var injectedDrift, lostReceipt atomic.Bool
	var authorizationCalls atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && (r.URL.Path == operations+rejectedID+"/authorize" || r.URL.Path == operations+successID+"/authorize") {
			response := httptest.NewRecorder()
			app.ServeHTTP(response, r)
			if response.Code == http.StatusOK && r.URL.Path == operations+successID+"/authorize" {
				authorizationCalls.Add(1)
			}
			if response.Code == http.StatusOK && r.URL.Path == operations+rejectedID+"/authorize" && injectedDrift.CompareAndSwap(false, true) {
				if err := os.WriteFile(profile, []byte(`{"site_profile":"/missing/profile.json"}`), 0600); err != nil {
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
	target := before
	prepareAndApprove := func(id string) {
		t.Helper()
		awaitLiveConnectorWorkflow(t, "database catalog", func() bool {
			var catalog map[string]localruntime.NativeLNMPDatabaseTarget
			send(http.MethodGet, route+"-targets", "admin", nil, 200, &catalog)
			registered := catalog[target.TargetSHA256]
			return registered.NativeLNMPDatabasePlan == target && registered.Generation == target.SHA256
		})
		item := route + "-preflights/" + id
		send(http.MethodPost, route+"-preflights", "admin",
			map[string]string{"id": id, "profile": target.TargetSHA256, "generation": target.SHA256}, 201, nil)
		var preview localruntime.ConnectorPreflightState
		awaitLiveConnectorWorkflow(t, "database preflight", func() bool {
			send(http.MethodGet, item, "admin", nil, 200, &preview)
			if preview.Status == "unavailable" || preview.Status == "ineligible" {
				t.Fatalf("site refused database preflight: %s", preview.Status)
			}
			return preview.Status == "ready" && preview.Plan != nil
		})
		var summary delivery.NativeLNMPDatabasePlan
		if err := json.Unmarshal([]byte(preview.Plan.Manifest), &summary); err != nil || !summary.Valid() || summary.SHA256 != before.SHA256 {
			t.Fatalf("unexpected database preview: %v", err)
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
	pending, err := delivery.PlanNativeLNMPDatabase(t.Context(), profile)
	if err != nil || pending.SHA256 != before.SHA256 {
		t.Fatalf("drifted operation published a data directory: %v", err)
	}
	prepareAndApprove(successID)
	awaitLiveConnectorWorkflow(t, "lost initialization receipt", lostReceipt.Load)
	var bootstrap delivery.NativeLNMPDatabaseBootstrap
	if err := json.Unmarshal(profileData, &bootstrap); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(bootstrap.AdminPassword, 0600); err != nil {
		t.Fatal(err)
	}
	current, err := delivery.DescribeNativeLNMPDatabase(profile)
	if err != nil || current.SHA256 == before.SHA256 {
		t.Fatalf("credential generation did not change: %v", err)
	}
	if _, err := db.ExecContext(t.Context(), `UPDATE cmp_local_operations SET claim_until=clock_timestamp()-interval '1 second'
		WHERE tenant_id='tenant' AND project_id='project' AND connector_id='site' AND operation_id=$1`, successID); err != nil {
		t.Fatal(err)
	}
	var operation localruntime.Operation
	awaitLiveConnectorWorkflow(t, "read-only initialization reconciliation", func() bool {
		send(http.MethodGet, operations+successID, "admin", nil, 200, &operation)
		return operation.Status == "succeeded" && operation.Receipt != nil && operation.Receipt.State == "initialized" && operation.Receipt.NativeLNMPDatabase != nil
	})
	if authorizationCalls.Load() != 2 {
		t.Fatalf("expected distinct staging and publication authorization, saw %d", authorizationCalls.Load())
	}
	evidence, err := delivery.ObserveNativeLNMPDatabase(t.Context(), profile, successID, before.SHA256)
	if err != nil || evidence != *operation.Receipt.NativeLNMPDatabase {
		t.Fatalf("independent data directory reconciliation: %v", err)
	}
}
