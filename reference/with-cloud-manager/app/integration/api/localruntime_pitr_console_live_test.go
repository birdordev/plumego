package apitest

import (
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

func TestLivePITRConsoleWorkflow(t *testing.T) {
	profile := os.Getenv("PLUMEGO_PITR_CONSOLE_PROFILE")
	if profile == "" {
		t.Skip("set the isolated database recovery profile")
	}
	if os.Getenv("CLOUD_MANAGER_TEST_DATABASE_URL") == "" {
		t.Fatal("isolated PostgreSQL is required for the control plane")
	}
	engine := os.Getenv("PLUMEGO_PITR_CONSOLE_ENGINE")
	target, destination, configField := livePITRConsoleTarget(t, engine, profile)
	if _, err := os.Lstat(destination); !os.IsNotExist(err) {
		t.Fatalf("restore target must be empty before the test: %v", err)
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
	const id = "00000000-0000-4000-8000-000000000067"
	const route = editConnector + "/pitr"
	const item = route + "-preflights/" + id
	const operation = editConnector + "/operations/" + id
	var lostReceipt atomic.Bool
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut && r.URL.Path == operation+"/receipt" && lostReceipt.CompareAndSwap(false, true) {
			http.Error(w, "injected receipt transport failure", http.StatusServiceUnavailable)
			return
		}
		app.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	send := func(method, path, actor string, value any, status int, out any) {
		t.Helper()
		var raw string
		if value != nil {
			raw = workspaceJSON(t, value)
		}
		req := httptest.NewRequest(method, path, strings.NewReader(raw))
		req.Header.Set("Authorization", "Bearer "+tokens[actor])
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		app.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("%s %s as %s: got %d, want %d: %s", method, path, actor, w.Code, status, w.Body)
		}
		if out != nil {
			testsupport.DecodeProjectData(t, w, out)
		}
	}
	send(http.MethodPost, strings.TrimSuffix(editConnector, "/site"), "admin", localruntime.Registration{ID: "site", Agent: "agent"}, 201, nil)
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	token, config, journal := filepath.Join(root, "token"), filepath.Join(root, "agent.json"), filepath.Join(root, "journal")
	if err := os.Mkdir(journal, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(token, []byte(tokens["agent"]), 0600); err != nil {
		t.Fatal(err)
	}
	raw := workspaceJSON(t, map[string]any{"token_file": token, configField: []string{profile},
		"operation_workers": 1, "operation_journal": journal})
	if err := os.WriteFile(config, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	watchWorkspaceEditFixture(t, server, config)
	key := target.ConsoleKey()
	awaitLiveConnectorWorkflow(t, "PITR target catalog", func() bool {
		var catalog map[string]delivery.PITRConsoleTarget
		send(http.MethodGet, route+"-targets", "admin", nil, 200, &catalog)
		return catalog[key].Matches(target)
	})
	request := map[string]string{"id": id, "profile": key, "generation": target.Generation}
	send(http.MethodPost, route+"-preflights", "admin", request, 201, nil)
	var preview localruntime.ConnectorPreflightState
	awaitLiveConnectorWorkflow(t, "PITR artifact verification", func() bool {
		send(http.MethodGet, item, "admin", nil, 200, &preview)
		if preview.Status == "unavailable" || preview.Status == "ineligible" {
			t.Fatalf("site refused PITR preflight: %s", preview.Status)
		}
		return preview.Status == "ready" && preview.Plan != nil
	})
	send(http.MethodPost, item+"/submit", "admin", map[string]string{"sha256": preview.Plan.SHA256}, 201, nil)
	if _, err := os.Lstat(destination); !os.IsNotExist(err) {
		t.Fatalf("destination changed before approval: %v", err)
	}
	review := localruntime.OperationReview{SHA256: preview.Plan.SHA256, Action: "approve"}
	send(http.MethodPut, operation+"/review", "admin", review, 403, nil)
	send(http.MethodPut, operation+"/review", "reviewer", review, 200, nil)
	awaitLiveConnectorWorkflow(t, "lost database recovery receipt", lostReceipt.Load)
	var onDisk delivery.PITREvidence
	if err := delivery.DecodeFile(filepath.Join(destination, "recovery-report.json"), &onDisk); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), `UPDATE cmp_local_operations SET claim_until=clock_timestamp()-interval '1 second'
		WHERE tenant_id='tenant' AND project_id='project' AND connector_id='site' AND operation_id=$1`, id); err != nil {
		t.Fatal(err)
	}
	var restored localruntime.Operation
	awaitLiveConnectorWorkflow(t, "read-only database recovery reconciliation", func() bool {
		send(http.MethodGet, operation, "admin", nil, 200, &restored)
		return restored.Status == "succeeded"
	})
	if restored.Receipt == nil || !onDisk.ObjectivesMet || restored.Plan != *preview.Plan {
		t.Fatalf("unexpected recovery receipt: %+v", restored.Receipt)
	}
	proof := restored.Receipt.PostgresPITR
	if engine == delivery.MySQLPITREngine {
		proof = restored.Receipt.MySQLPITR
	}
	if proof == nil || *proof != onDisk || proof.LastCommitAt.IsZero() || !proof.ReadBackAt.After(proof.LastCommitAt) {
		t.Fatalf("verified database recovery report differs: %+v", proof)
	}
}

func livePITRConsoleTarget(t *testing.T, engine, profile string) (delivery.PITRConsoleTarget, string, string) {
	t.Helper()
	var target *delivery.PITRConsoleTarget
	var path, field string
	var err error
	switch engine {
	case delivery.PostgresPITREngine:
		var config delivery.PostgresPITRApprovalProfile
		if err := delivery.DecodeFile(profile, &config); err != nil {
			t.Fatal(err)
		}
		path, field = config.Restore.Destination, "postgres_pitr_profiles"
		target, err = delivery.DescribePostgresPITRTarget(profile)
	case delivery.MySQLPITREngine:
		var config delivery.MySQLPITRApprovalProfile
		if err := delivery.DecodeFile(profile, &config); err != nil {
			t.Fatal(err)
		}
		path, field = config.Restore.Destination, "mysql_pitr_profiles"
		target, err = delivery.DescribeMySQLPITRTarget(profile)
	default:
		t.Fatalf("unknown live PITR engine: %s", engine)
	}
	if err != nil || target == nil {
		t.Fatalf("read opted-in target: %v", err)
	}
	return *target, path, field
}
