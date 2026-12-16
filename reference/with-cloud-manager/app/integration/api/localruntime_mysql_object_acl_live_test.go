//go:build linux || darwin

package apitest

import (
	"context"
	"errors"
	"fmt"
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

func TestLiveApprovedMySQLObjectACL(t *testing.T) {
	writer := os.Getenv("CLOUD_MANAGER_TEST_MYSQL_OBJECT_ACL_OPTIONS")
	if writer == "" {
		t.Skip("requires a disposable MySQL object-grant fixture")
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
		"defaults_file": os.Getenv("CLOUD_MANAGER_TEST_MYSQL_INVENTORY_OPTIONS"), "acl_defaults_file": writer,
		"acl_targets": []map[string]string{
			{"database": "app_data", "user": "target", "host": "%", "privilege": "SELECT", "object_kind": "table", "object": "accounts"},
			{"database": "app_data", "user": "columnwriter", "host": "%", "privilege": "SELECT", "object_kind": "column", "object": "accounts", "column": "DisplayName"},
			{"database": "app_data", "user": "routineuser", "host": "%", "privilege": "EXECUTE", "object_kind": "function", "object": "ReportValue"},
			{"database": "app_data", "user": "routineuser", "host": "%", "privilege": "EXECUTE", "object_kind": "procedure", "object": "RefreshReport"},
			{"database": "app_data", "user": "target", "host": "%", "privilege": "SELECT", "object_kind": "table", "object": "missing"},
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
	sql := func(query string) string {
		t.Helper()
		out, err := exec.CommandContext(t.Context(), client, "--no-defaults", "--socket="+socket, "-uroot", "-Nse", query).CombinedOutput()
		if err != nil {
			t.Fatalf("read fixture state: %v %s", err, out)
		}
		return strings.TrimSpace(string(out))
	}
	if err := run(t.Context(), "collect"); err != nil {
		t.Fatal(err)
	}
	var snapshot localruntime.Snapshot
	send("GET", diagnosticsSite, "viewer", "", 200, &snapshot)
	if len(snapshot.Resources) != 1 || snapshot.Resources[0].MySQLInventory == nil {
		t.Fatalf("missing MySQL inventory: %+v", snapshot)
	}
	plans := snapshot.Resources[0].MySQLInventory.ACLPlans
	if len(plans) != 4 {
		t.Fatalf("missing plans for valid objects or spurious missing-object plan: %+v", plans)
	}
	operations := diagnosticsSite + "/operations"
	receipts := make(map[string]string)
	for i, plan := range plans {
		id := fmt.Sprintf("object-acl-%d", i)
		input := workspaceJSON(t, localruntime.OperationInput{ID: id, Plan: plan})
		review := workspaceJSON(t, localruntime.OperationReview{SHA256: plan.SHA256, Action: "approve"})
		send("POST", operations, "viewer", input, 403, nil)
		send("POST", operations, "admin", input, 201, nil)
		send("PUT", operations+"/"+id+"/review", "admin", review, 403, nil)
		receipts[id] = "database_privilege_granted"
		if plan.Action == "revoke-database-privilege" {
			receipts[id] = "database_privilege_revoked"
		}
		send("PUT", operations+"/"+id+"/review", "reviewer", review, 200, nil)
	}
	if sql(`SELECT COUNT(*) FROM mysql.tables_priv WHERE Db='app_data' AND Table_name='accounts' AND User='target'`) != "0" {
		t.Fatal("table grant changed before connector executed it")
	}
	watch, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- run(watch, "watch") }()
	defer func() {
		cancel()
		if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
			t.Error(err)
		}
	}()
	for id, want := range receipts {
		var latest localruntime.Operation
		for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(110 * time.Millisecond) {
			send("GET", operations+"/"+id, "admin", "", 200, &latest)
			if latest.Status == "succeeded" || latest.Status == "rejected" || latest.Status == "uncertain" {
				break
			}
		}
		if latest.Status != "succeeded" || latest.Receipt == nil || latest.Receipt.State != want || latest.WriteAuthorizedAt == nil {
			t.Fatalf("unexpected object ACL receipt: %+v", latest)
		}
	}
	for query, want := range map[string]string{
		`SELECT COUNT(*) FROM mysql.tables_priv WHERE Db='app_data' AND Table_name='accounts' AND User='target' AND Table_priv='Select'`:                                             "1",
		`SELECT COUNT(*) FROM mysql.columns_priv WHERE Db='app_data' AND Table_name='accounts' AND Column_name='DisplayName' AND User='columnwriter'`:                                "0",
		`SELECT COUNT(*) FROM mysql.procs_priv WHERE Db='app_data' AND LOWER(Routine_name)='reportvalue' AND Routine_type='FUNCTION' AND User='routineuser' AND Proc_priv='Execute'`: "1",
		`SELECT COUNT(*) FROM mysql.procs_priv WHERE Db='app_data' AND LOWER(Routine_name)='refreshreport' AND Routine_type='PROCEDURE' AND User='routineuser'`:                      "0",
		`SELECT COUNT(*) FROM mysql.db WHERE User IN ('target','columnwriter','routineuser')`:                                                                                        "0",
	} {
		if got := sql(query); got != want {
			t.Errorf("%s returned %s, want %s", query, got, want)
		}
	}
}
