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
	assertLivePostgresAccess(t, "role_memberships", map[string]string{"role": "app_group", "member": "app_user"},
		"app_group", "app_user", "membership", "postgres", `SELECT count(*) FROM pg_auth_members
WHERE roleid='app_group'::regrole AND member='app_user'::regrole AND inherit_option AND NOT admin_option AND NOT set_option`,
		"plumego_role_ops.membership_receipts", func(inventory *localruntime.PostgresInventory) []localruntime.OperationPlan {
			return inventory.MembershipPlans
		})
}

func TestLiveApprovedPostgresDatabaseACL(t *testing.T) {
	if os.Getenv("PLUMEGO_POSTGRES_DATABASE_ACL_FIXTURE") != "1" {
		t.Skip("requires a disposable PostgreSQL database ACL fixture")
	}
	assertLivePostgresAccess(t, "database_acl", map[string]string{"database": "api_acl", "role": "app_user", "privilege": "CONNECT"},
		"api_acl", "app_user", "database-privilege", "postgres", `SELECT count(*) FROM pg_database d CROSS JOIN LATERAL aclexplode(d.datacl) edge
WHERE d.datname='api_acl' AND edge.grantee='app_user'::regrole AND edge.privilege_type='CONNECT' AND NOT edge.is_grantable`,
		"plumego_database_ops.acl_receipts", func(inventory *localruntime.PostgresInventory) []localruntime.OperationPlan {
			return inventory.DatabaseACLPlans
		})
}

func TestLiveApprovedPostgresTableACL(t *testing.T) {
	if os.Getenv("PLUMEGO_POSTGRES_OBJECT_ACL_FIXTURE") != "1" {
		t.Skip("requires a disposable PostgreSQL object ACL fixture")
	}
	assertLivePostgresAccess(t, "database_acl", map[string]string{"database": "api_objects", "role": "app_user", "privilege": "SELECT", "object_kind": "table", "schema": "project", "object": "documents"},
		"api_objects", "app_user", "database-privilege", "api_objects", `SELECT count(*) FROM pg_class c CROSS JOIN LATERAL aclexplode(c.relacl) acl
WHERE c.oid='project.documents'::regclass AND acl.grantee='app_user'::regrole AND acl.privilege_type='SELECT' AND NOT acl.is_grantable`,
		"plumego_database_ops.acl_receipts", func(inventory *localruntime.PostgresInventory) []localruntime.OperationPlan {
			return inventory.DatabaseACLPlans
		})
}

func assertLivePostgresAccess(t *testing.T, configField string, target map[string]string, resource, grantee, action, database, edge, receipts string,
	readPlans func(*localruntime.PostgresInventory) []localruntime.OperationPlan,
) {
	t.Helper()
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
		"system_identifier": systemID, configField: []map[string]string{target}}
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
			"-d", database, "-c", query).CombinedOutput()
		if err != nil {
			t.Fatalf("read fixture state: %v %s", err, out)
		}
		return strings.TrimSpace(string(out))
	}
	receiptPrefix := strings.ReplaceAll(action, "-", "_")
	for _, fixture := range []struct{ action, state, before, after string }{
		{"grant-" + action, receiptPrefix + "_granted", "0", "1"},
		{"revoke-" + action, receiptPrefix + "_revoked", "1", "0"},
	} {
		if err := run(t.Context(), "collect"); err != nil {
			t.Fatal(err)
		}
		var snapshot localruntime.Snapshot
		send("GET", diagnosticsSite, "viewer", "", 200, &snapshot)
		if len(snapshot.Resources) != 1 || snapshot.Resources[0].PostgresInventory == nil {
			t.Fatalf("missing PostgreSQL snapshot: %+v", snapshot)
		}
		plans := readPlans(snapshot.Resources[0].PostgresInventory)
		if len(plans) != 1 || plans[0].Action != fixture.action || plans[0].Resource != resource || plans[0].Source != grantee {
			t.Fatalf("unexpected access plans: %+v", plans)
		}
		operations := diagnosticsSite + "/operations"
		input := workspaceJSON(t, localruntime.OperationInput{ID: fixture.action, Plan: plans[0]})
		review := workspaceJSON(t, localruntime.OperationReview{SHA256: plans[0].SHA256, Action: "approve"})
		send("POST", operations, "viewer", input, 403, nil)
		send("POST", operations, "admin", input, 201, nil)
		item := operations + "/" + fixture.action
		send("PUT", item+"/review", "admin", review, 403, nil)
		if sql(edge) != fixture.before {
			t.Fatal("access changed before independent approval")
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
				t.Fatalf("unexpected approved access receipt: %+v", latest)
			}
		}()
		if sql(edge) != fixture.after {
			t.Fatalf("access differs after %s", fixture.action)
		}
	}
	if sql("SELECT count(*) FROM "+receipts) != "2" {
		t.Fatal("grant and revoke did not each leave a durable receipt")
	}
}
