//go:build linux || darwin

package apitest

import (
	"context"
	"errors"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/dbtest"
)

func TestLiveMySQLObjectGrantCatalogConnector(t *testing.T) {
	grantOptions := os.Getenv("CLOUD_MANAGER_TEST_MYSQL_OBJECT_OPTIONS")
	if grantOptions == "" {
		t.Skip("requires a disposable MySQL object grants fixture")
	}
	client := os.Getenv("CLOUD_MANAGER_TEST_MYSQL_INVENTORY_CLIENT")
	socket := os.Getenv("CLOUD_MANAGER_TEST_MYSQL_INVENTORY_SOCKET")
	options := os.Getenv("CLOUD_MANAGER_TEST_MYSQL_INVENTORY_OPTIONS")
	uuid := os.Getenv("CLOUD_MANAGER_TEST_MYSQL_INVENTORY_UUID")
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
	token, config := filepath.Join(dir, "token"), filepath.Join(dir, "connector.json")
	source := map[string]any{"name": "main", "mysql": client, "socket": socket, "defaults_file": options, "server_uuid": uuid,
		"grant_defaults_file": grantOptions, "grant_databases": []string{"app_data"}, "role_accounts": []string{"appreader@localhost", "otherreader@%"},
		"object_grant_catalog": true}
	for path, body := range map[string]string{
		token:  actors["agent"],
		config: workspaceJSON(t, map[string]any{"token_file": token, "mysql_instances": []map[string]any{source}}),
	} {
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- localruntime.Run(ctx, []string{"watch", "tenant", "project", "site", config},
			server.URL, "", nil, io.Discard, server.Client().Transport)
	}()
	defer func() {
		cancel()
		if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
			t.Error(err)
		}
	}()
	wait := func(what string, ready func() bool) {
		t.Helper()
		for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
			if ready() {
				return
			}
		}
		t.Fatalf("did not observe %s", what)
	}
	wait("fresh MySQL snapshot", func() bool {
		var snapshot localruntime.Snapshot
		send("GET", diagnosticsSite, "viewer", "", 200, &snapshot)
		return len(snapshot.Resources) == 1 && snapshot.Resources[0].MySQLInventory != nil &&
			snapshot.Resources[0].MySQLInventory.Status == "observed" && snapshot.Resources[0].MySQLInventory.ObjectGrantCatalog
	})
	mysql := diagnosticsSite + "/mysql-catalog"
	var roleJob struct{ ID string }
	send("POST", mysql+"/reads", "viewer", `{"instance":"main","view":"mysql-role-access","database_name":"app_data","filter":"appreader@localhost"}`, 201, &roleJob)
	wait("existing MySQL role view", func() bool {
		var result struct {
			Status string
			Page   *struct {
				Access localruntime.MySQLRoleAccess `json:"mysql_role_access"`
			}
		}
		send("GET", mysql+"/reads/"+roleJob.ID, "viewer", "", 200, &result)
		if result.Status == "pending" || result.Status == "claimed" {
			return false
		}
		if result.Status != "ready" || result.Page == nil || !slices.ContainsFunc(result.Page.Access.Roles, func(role localruntime.MySQLRoleAccessEntry) bool {
			return role.User == "required_role" && role.Mandatory && role.ActiveOnLogin
		}) {
			t.Fatalf("existing role analysis: %+v", result)
		}
		return true
	})
	postgres := diagnosticsSite + "/postgres-catalog"
	input := func(database, account, previous string) string {
		t.Helper()
		return workspaceJSON(t, map[string]string{"instance": "main", "view": "mysql-object-grants",
			"database_name": database, "filter": account, "previous": previous})
	}
	send("POST", mysql+"/reads", "viewer", input("hidden_data", "appreader@localhost", ""), 409, nil)
	send("POST", mysql+"/reads", "viewer", input("app_data", "inventory@localhost", ""), 409, nil)
	send("POST", postgres+"/reads", "viewer", input("app_data", "appreader@localhost", ""), 400, nil)
	type result struct {
		ID     string
		Status string
		Page   *struct {
			Grants localruntime.MySQLObjectGrantPage `json:"mysql_object_grants"`
			More   bool
		}
	}
	read := func(previous string) result {
		t.Helper()
		var job, current result
		send("POST", mysql+"/reads", "viewer", input("app_data", "appreader@localhost", previous), 201, &job)
		send("GET", mysql+"/reads/"+job.ID, "admin", "", 404, nil)
		send("GET", postgres+"/reads/"+job.ID, "viewer", "", 404, nil)
		wait("MySQL object grants", func() bool {
			wire := send("GET", mysql+"/reads/"+job.ID, "viewer", "", 200, &current)
			if current.Status == "pending" || current.Status == "claimed" {
				return false
			}
			if current.Status != "ready" || current.Page == nil || current.Page.Grants.Account != "appreader@localhost" ||
				current.Page.Grants.Database != "app_data" || strings.Contains(wire, "hidden_object") ||
				strings.Contains(wire, grantOptions) || strings.Contains(wire, uuid) {
				t.Fatalf("unexpected MySQL object result: %s", wire)
			}
			return true
		})
		return current
	}
	first := read("")
	if !first.Page.More || len(first.Page.Grants.Entries) != 50 ||
		len(first.Page.Grants.Entries[49].Column) <= 128 || len(first.Page.Grants.Entries[49].Host) <= 128 {
		t.Fatalf("expected a long column and host boundary on the first page")
	}
	send("POST", mysql+"/reads", "viewer", input("app_data", "otherreader@%", first.ID), 409, nil)
	second := read(first.ID)
	if second.Page.More || len(second.Page.Grants.Entries) != 8 {
		t.Fatalf("unexpected second object page: %+v", second.Page)
	}
	entries := append(first.Page.Grants.Entries, second.Page.Grants.Entries...)
	for _, want := range []localruntime.MySQLObjectGrant{
		{Kind: "column", Object: "accounts", Column: "public_name", User: "appreader", Host: "localhost", Direct: true,
			ActiveOnLogin: true, Privileges: []string{"SELECT"}, GrantOption: true},
		{Kind: "column", Object: "accounts", Column: "internal_code", User: "appreader", Host: "localhost", Direct: true,
			ActiveOnLogin: true, Privileges: []string{"UPDATE"}, GrantOption: true},
		{Kind: "table", Object: "accounts", User: "default_branch", Host: "%", ActiveOnLogin: true, Privileges: []string{"INSERT"}},
		{Kind: "table", Object: "accounts", User: "manual_branch", Host: "%", Privileges: []string{"SELECT"}},
		{Kind: "function", Object: "report_value", User: "nested_role", Host: "%", ActiveOnLogin: true, Privileges: []string{"EXECUTE"}},
		{Kind: "procedure", Object: "refresh_report", User: "required_role", Host: "%", ActiveOnLogin: true, ViaMandatory: true, Privileges: []string{"EXECUTE"}},
	} {
		found := slices.ContainsFunc(entries, func(row localruntime.MySQLObjectGrant) bool {
			if !slices.Equal(row.Privileges, want.Privileges) {
				return false
			}
			return row.Kind == want.Kind && row.Object == want.Object && row.Column == want.Column && row.User == want.User &&
				row.Host == want.Host && row.Direct == want.Direct && row.ActiveOnLogin == want.ActiveOnLogin &&
				row.ViaMandatory == want.ViaMandatory && row.GrantOption == want.GrantOption
		})
		if !found {
			t.Errorf("missing object grant: %+v", want)
		}
	}
	send("DELETE", diagnosticsSite, "admin", "", 200, nil)
	send("GET", mysql+"/reads/"+first.ID, "viewer", "", 404, nil)
}
