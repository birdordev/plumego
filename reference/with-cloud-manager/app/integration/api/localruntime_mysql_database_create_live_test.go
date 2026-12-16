//go:build linux || darwin

package apitest

import (
	"context"
	"errors"
	"io"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/dbtest"
)

func TestLiveApprovedMySQLDatabase(t *testing.T) {
	writer := os.Getenv("CLOUD_MANAGER_TEST_MYSQL_CREATE_WRITER_OPTIONS")
	if writer == "" {
		t.Skip("requires a disposable MySQL schema-creation fixture")
	}
	client := os.Getenv("CLOUD_MANAGER_TEST_MYSQL_INVENTORY_CLIENT")
	socket := os.Getenv("CLOUD_MANAGER_TEST_MYSQL_INVENTORY_SOCKET")
	db := dbtest.Open(t)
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
	server := httptest.NewTLSServer(api)
	defer server.Close()

	dir := t.TempDir()
	token, config, journal := filepath.Join(dir, "token"), filepath.Join(dir, "connector.json"), filepath.Join(dir, "journal")
	if err := os.Mkdir(journal, 0700); err != nil {
		t.Fatal(err)
	}
	source := map[string]any{"name": "main", "mysql": client, "socket": socket,
		"server_uuid":   os.Getenv("CLOUD_MANAGER_TEST_MYSQL_INVENTORY_UUID"),
		"defaults_file": os.Getenv("CLOUD_MANAGER_TEST_MYSQL_INVENTORY_OPTIONS"), "writer_defaults_file": writer,
		"create_databases": []map[string]string{
			{"name": "appapproved", "collation": "utf8mb4_0900_ai_ci"},
			{"name": "appalready", "collation": "utf8mb4_0900_ai_ci"},
		}}
	settings := map[string]any{"token_file": token, "operation_journal": journal, "operation_workers": 1,
		"mysql_instances": []map[string]any{source}}
	for path, body := range map[string]string{token: actors["agent"], config: workspaceJSON(t, settings)} {
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	run := func(ctx context.Context, action string) error {
		return localruntime.Run(ctx, []string{action, "tenant", "project", "site", config},
			server.URL, "", nil, io.Discard, server.Client().Transport)
	}
	if err := run(t.Context(), "collect"); err != nil {
		t.Fatal(err)
	}
	var snapshot localruntime.Snapshot
	send("GET", diagnosticsSite, "viewer", "", 200, &snapshot)
	if len(snapshot.Resources) != 1 || snapshot.Resources[0].MySQLInventory == nil {
		t.Fatalf("missing MySQL snapshot: %+v", snapshot)
	}
	plans := snapshot.Resources[0].MySQLInventory.CreatePlans
	if len(plans) != 1 || plans[0].Resource != "appapproved" {
		t.Fatalf("unexpected database plans: %+v", plans)
	}
	plan := plans[0]
	operations := diagnosticsSite + "/operations"
	input := workspaceJSON(t, localruntime.OperationInput{ID: "database-test", Plan: plan})
	review := workspaceJSON(t, localruntime.OperationReview{SHA256: plan.SHA256, Action: "approve"})
	send("POST", operations, "viewer", input, 403, nil)
	send("POST", operations, "admin", input, 201, nil)
	send("PUT", operations+"/database-test/review", "admin", review, 403, nil)
	sql := func(query string) string {
		t.Helper()
		out, err := exec.CommandContext(t.Context(), client, "--no-defaults", "--socket="+socket, "-uroot", "-Nse", query).CombinedOutput()
		if err != nil {
			t.Fatalf("read fixture state: %v %s", err, out)
		}
		return strings.TrimSpace(string(out))
	}
	if sql("SELECT count(*) FROM information_schema.SCHEMATA WHERE SCHEMA_NAME='appapproved'") != "0" {
		t.Fatal("database appeared before approval")
	}
	send("PUT", operations+"/database-test/review", "reviewer", review, 200, nil)
	watch, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- run(watch, "watch") }()
	defer func() {
		cancel()
		if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
			t.Error(err)
		}
	}()
	var latest localruntime.Operation
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		latest = localruntime.Operation{}
		send("GET", operations+"/database-test", "admin", "", 200, &latest)
		if latest.Status == "succeeded" || latest.Status == "rejected" || latest.Status == "uncertain" {
			break
		}
	}
	if latest.Status != "succeeded" || latest.Receipt == nil || latest.Receipt.State != "database_created" || latest.WriteAuthorizedAt == nil {
		t.Fatalf("unexpected approved database receipt: %+v", latest)
	}
	if sql(`SELECT count(*) FROM information_schema.SCHEMATA s JOIN information_schema.TABLES t ON t.TABLE_SCHEMA=s.SCHEMA_NAME
        WHERE s.SCHEMA_NAME='appapproved' AND s.DEFAULT_COLLATION_NAME='utf8mb4_0900_ai_ci'
          AND t.TABLE_NAME='_plumego_schema_receipt' AND t.TABLE_COMMENT LIKE 'plumego-create:%'`) != "1" {
		t.Fatal("database or recovery marker differs from the approved plan")
	}
	if sql(`SELECT count(*) FROM information_schema.TABLES WHERE TABLE_SCHEMA='appalready'`) != "0" {
		t.Fatal("the existing database was modified")
	}
}
