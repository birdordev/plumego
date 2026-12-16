//go:build darwin || linux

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

func TestLiveApprovedPostgresMembership(t *testing.T) {
	if os.Getenv("PLUMEGO_POSTGRES_MEMBERSHIP_FIXTURE") != "1" {
		t.Skip("requires a disposable PostgreSQL membership fixture")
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
		"system_identifier": systemID, "role_memberships": []map[string]string{{"role": "app_group", "member": "app_user"}}}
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
	sql := func(query string) string {
		t.Helper()
		out, err := exec.CommandContext(t.Context(), psql, "-XwAt", "-h", socket, "-U", "inventory_admin",
			"-d", "postgres", "-c", query).CombinedOutput()
		if err != nil {
			t.Fatalf("read fixture state: %v %s", err, out)
		}
		return strings.TrimSpace(string(out))
	}
	edge := `SELECT count(*) FROM pg_auth_members WHERE roleid='app_group'::regrole AND member='app_user'::regrole
		AND inherit_option AND NOT admin_option AND NOT set_option`
	for _, fixture := range []struct{ action, state, before, after string }{
		{"grant-membership", "membership_granted", "0", "1"},
		{"revoke-membership", "membership_revoked", "1", "0"},
	} {
		if err := run(t.Context(), "collect"); err != nil {
			t.Fatal(err)
		}
		var snapshot localruntime.Snapshot
		send("GET", diagnosticsSite, "viewer", "", 200, &snapshot)
		if len(snapshot.Resources) != 1 || snapshot.Resources[0].PostgresInventory == nil {
			t.Fatalf("missing PostgreSQL snapshot: %+v", snapshot)
		}
		plans := snapshot.Resources[0].PostgresInventory.MembershipPlans
		if len(plans) != 1 || plans[0].Action != fixture.action || plans[0].Resource != "app_group" || plans[0].Source != "app_user" {
			t.Fatalf("unexpected membership plans: %+v", plans)
		}
		operations := diagnosticsSite + "/operations"
		input := workspaceJSON(t, localruntime.OperationInput{ID: fixture.action, Plan: plans[0]})
		review := workspaceJSON(t, localruntime.OperationReview{SHA256: plans[0].SHA256, Action: "approve"})
		send("POST", operations, "viewer", input, 403, nil)
		send("POST", operations, "admin", input, 201, nil)
		item := operations + "/" + fixture.action
		send("PUT", item+"/review", "admin", review, 403, nil)
		if sql(edge) != fixture.before {
			t.Fatal("membership changed before independent approval")
		}
		send("PUT", item+"/review", "reviewer", review, 200, nil)
		func() {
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
				send("GET", item, "admin", "", 200, &latest)
				if latest.Status == "succeeded" || latest.Status == "rejected" || latest.Status == "uncertain" {
					break
				}
			}
			if latest.Status != "succeeded" || latest.Receipt == nil || latest.Receipt.State != fixture.state || latest.WriteAuthorizedAt == nil {
				t.Fatalf("unexpected approved membership receipt: %+v", latest)
			}
		}()
		if sql(edge) != fixture.after {
			t.Fatalf("membership differs after %s", fixture.action)
		}
	}
	if sql("SELECT count(*) FROM plumego_role_ops.membership_receipts") != "2" {
		t.Fatal("grant and revoke did not each leave a durable receipt")
	}
}
