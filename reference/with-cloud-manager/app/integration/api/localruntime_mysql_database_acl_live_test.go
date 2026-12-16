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

func TestLiveApprovedMySQLDatabaseACL(t *testing.T) {
	writer := os.Getenv("CLOUD_MANAGER_TEST_MYSQL_ACL_OPTIONS")
	if writer == "" {
		t.Skip("requires a disposable MySQL direct-grant fixture")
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
			{"database": "app_data", "user": "target", "host": "%", "privilege": "SELECT"},
			{"database": "app_data", "user": "missing", "host": "%", "privilege": "SELECT"},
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
	granted := func() bool {
		return sql("SELECT COUNT(*) FROM mysql.db WHERE User='target' AND Host='%' AND Db=CONCAT('app',CHAR(92),'_data') AND Select_priv='Y' AND Grant_priv='N'") == "1"
	}
	operations := diagnosticsSite + "/operations"
	apply := func(id, action, receipt string, wantGrant bool) {
		t.Helper()
		if err := run(t.Context(), "collect"); err != nil {
			t.Fatal(err)
		}
		var snapshot localruntime.Snapshot
		send("GET", diagnosticsSite, "viewer", "", 200, &snapshot)
		if len(snapshot.Resources) != 1 || snapshot.Resources[0].MySQLInventory == nil {
			t.Fatalf("missing MySQL snapshot: %+v", snapshot)
		}
		plans := snapshot.Resources[0].MySQLInventory.ACLPlans
		if len(plans) != 1 || plans[0].Action != action || plans[0].Resource != "app_data" || plans[0].Source != "target@%" {
			t.Fatalf("unexpected ACL plans: %+v", plans)
		}
		plan := plans[0]
		input := workspaceJSON(t, localruntime.OperationInput{ID: id, Plan: plan})
		review := workspaceJSON(t, localruntime.OperationReview{SHA256: plan.SHA256, Action: "approve"})
		send("POST", operations, "viewer", input, 403, nil)
		send("POST", operations, "admin", input, 201, nil)
		send("PUT", operations+"/"+id+"/review", "admin", review, 403, nil)
		if granted() == wantGrant {
			t.Fatal("direct grant changed before approval")
		}
		send("PUT", operations+"/"+id+"/review", "reviewer", review, 200, nil)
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
			send("GET", operations+"/"+id, "admin", "", 200, &latest)
			if latest.Status == "succeeded" || latest.Status == "rejected" || latest.Status == "uncertain" {
				break
			}
		}
		if latest.Status != "succeeded" || latest.Receipt == nil || latest.Receipt.State != receipt ||
			latest.WriteAuthorizedAt == nil || granted() != wantGrant {
			t.Fatalf("unexpected ACL receipt or installed grant: %+v", latest)
		}
	}
	apply("grant-test", "grant-database-privilege", "database_privilege_granted", true)
	apply("revoke-test", "revoke-database-privilege", "database_privilege_revoked", false)
}
