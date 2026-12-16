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

func TestLiveApprovedPostgresRole(t *testing.T) {
	if os.Getenv("PLUMEGO_POSTGRES_ROLE_FIXTURE") != "1" {
		t.Skip("requires a disposable PostgreSQL role-creation fixture")
	}
	bin, socket, systemID := os.Getenv("PLUMEGO_POSTGRES_TEST_BIN"),
		os.Getenv("PLUMEGO_POSTGRES_INVENTORY_TEST_SOCKET"), os.Getenv("PLUMEGO_POSTGRES_INVENTORY_TEST_ID")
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
	psql := filepath.Join(bin, "psql")
	source := map[string]any{"name": "main", "psql": psql, "socket_directory": socket,
		"system_identifier": systemID, "creatable_roles": []string{"app_approved", "app_existing"}}
	settings := map[string]any{"token_file": token, "operation_journal": journal, "operation_workers": 1,
		"postgres_instances": []map[string]any{source}}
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
	if len(snapshot.Resources) != 1 || snapshot.Resources[0].PostgresInventory == nil {
		t.Fatalf("missing PostgreSQL snapshot: %+v", snapshot)
	}
	plans := snapshot.Resources[0].PostgresInventory.RolePlans
	if len(plans) != 1 || plans[0].Resource != "app_approved" {
		t.Fatalf("unexpected role plans: %+v", plans)
	}
	plan := plans[0]
	operations := diagnosticsSite + "/operations"
	input := workspaceJSON(t, localruntime.OperationInput{ID: "role-test", Plan: plan})
	review := workspaceJSON(t, localruntime.OperationReview{SHA256: plan.SHA256, Action: "approve"})
	send("POST", operations, "viewer", input, 403, nil)
	send("POST", operations, "admin", input, 201, nil)
	send("PUT", operations+"/role-test/review", "admin", review, 403, nil)
	sql := func(query string) string {
		t.Helper()
		out, err := exec.CommandContext(t.Context(), psql, "-XwAt", "-h", socket, "-U", "inventory_admin", "-d", "postgres", "-c", query).CombinedOutput()
		if err != nil {
			t.Fatalf("read fixture state: %v %s", err, out)
		}
		return strings.TrimSpace(string(out))
	}
	if sql("SELECT count(*) FROM pg_roles WHERE rolname='app_approved'") != "0" {
		t.Fatal("role appeared before approval")
	}
	send("PUT", operations+"/role-test/review", "reviewer", review, 200, nil)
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
		send("GET", operations+"/role-test", "admin", "", 200, &latest)
		if latest.Status == "succeeded" || latest.Status == "rejected" || latest.Status == "uncertain" {
			break
		}
	}
	if latest.Status != "succeeded" || latest.Receipt == nil || latest.Receipt.State != "role_created" || latest.WriteAuthorizedAt == nil {
		t.Fatalf("unexpected approved role receipt: %+v", latest)
	}
	if sql(`SELECT count(*) FROM pg_roles WHERE rolname='app_approved'
		AND NOT rolcanlogin AND NOT rolinherit AND NOT rolsuper AND NOT rolcreaterole AND NOT rolcreatedb
		AND NOT rolreplication AND NOT rolbypassrls AND shobj_description(oid,'pg_authid') LIKE 'plumego-role:%'`) != "1" {
		t.Fatal("role attributes or recovery marker differ from the approved plan")
	}
	if sql("SELECT count(*) FROM pg_roles WHERE rolname='app_existing' AND rolcanlogin AND shobj_description(oid,'pg_authid') IS NULL") != "1" {
		t.Fatal("existing role was changed")
	}
}
