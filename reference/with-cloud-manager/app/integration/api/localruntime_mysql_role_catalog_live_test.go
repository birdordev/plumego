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
	"slices"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/dbtest"
)

func TestLiveMySQLRoleCatalogConnector(t *testing.T) {
	grantOptions := os.Getenv("CLOUD_MANAGER_TEST_MYSQL_ROLE_OPTIONS")
	if grantOptions == "" {
		t.Skip("requires a disposable MySQL roles fixture with mandatory roles")
	}
	global := os.Getenv("CLOUD_MANAGER_TEST_MYSQL_GLOBAL_SOURCES") == "1"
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
		"grant_defaults_file": grantOptions, "grant_databases": []string{"app_data"}, "role_accounts": []string{"appreader@localhost"},
		"global_grant_catalog": global}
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
			snapshot.Resources[0].MySQLInventory.Status == "observed" && len(snapshot.Resources[0].MySQLInventory.RoleAccounts) == 1
	})
	mysql := diagnosticsSite + "/mysql-catalog"
	postgres := diagnosticsSite + "/postgres-catalog"
	input := func(database, account, previous string) string {
		return workspaceJSON(t, map[string]string{"instance": "main", "view": "mysql-role-access",
			"database_name": database, "filter": account, "previous": previous})
	}
	send("POST", mysql+"/reads", "viewer", input("app_data", "otherreader@%", ""), 409, nil)
	send("POST", mysql+"/reads", "viewer", input("other_db", "appreader@localhost", ""), 409, nil)
	send("POST", postgres+"/reads", "viewer", input("app_data", "appreader@localhost", ""), 400, nil)
	var directJob struct{ ID string }
	send("POST", mysql+"/reads", "viewer", workspaceJSON(t, map[string]string{
		"instance": "main", "view": "mysql-grants", "database_name": "app_data", "filter": "appreader",
	}), 201, &directJob)
	wait("direct MySQL grants", func() bool {
		var direct struct {
			Status string
			Page   *struct {
				Grants []localruntime.MySQLSchemaGrant `json:"mysql_grants"`
			}
		}
		send("GET", mysql+"/reads/"+directJob.ID, "viewer", "", 200, &direct)
		if direct.Status == "pending" || direct.Status == "claimed" {
			return false
		}
		if direct.Status != "ready" || direct.Page == nil || len(direct.Page.Grants) != 1 ||
			!slices.Equal(direct.Page.Grants[0].Privileges, []string{"INSERT"}) {
			t.Fatalf("unexpected direct grant result: %+v", direct)
		}
		return true
	})
	type result struct {
		ID     string
		Status string
		Page   *struct {
			Access localruntime.MySQLRoleAccess `json:"mysql_role_access"`
			More   bool
		}
	}
	read := func(previous string) result {
		t.Helper()
		var job result
		send("POST", mysql+"/reads", "viewer", input("app_data", "appreader@localhost", previous), 201, &job)
		send("GET", mysql+"/reads/"+job.ID, "admin", "", 404, nil)
		var current result
		wait("MySQL role analysis", func() bool {
			wire := send("GET", mysql+"/reads/"+job.ID, "viewer", "", 200, &current)
			if current.Status == "pending" || current.Status == "claimed" {
				return false
			}
			if current.Status != "ready" || current.Page == nil || strings.Contains(wire, grantOptions) ||
				strings.Contains(wire, uuid) {
				t.Fatalf("unexpected MySQL role result: %s", wire)
			}
			return true
		})
		return current
	}
	first := read("")
	if !first.Page.More || len(first.Page.Access.Roles) != 50 ||
		first.Page.Access.ActivateAllOnLogin || !first.Page.Access.MandatoryRolesConfigured || !first.Page.Access.MandatoryRolesAnalyzed ||
		first.Page.Access.Direct.User != "appreader" || !slices.Equal(first.Page.Access.Direct.Privileges, []string{"INSERT"}) {
		t.Fatalf("unexpected direct and role page: %+v", first.Page)
	}
	second := read(first.ID)
	if second.Page.More || len(second.Page.Access.Roles) != 6 {
		t.Fatalf("unexpected role continuation: %+v", second.Page)
	}
	index := make(map[string]localruntime.MySQLRoleAccessEntry)
	for _, row := range append(first.Page.Access.Roles, second.Page.Access.Roles...) {
		index[row.User] = row
	}
	if global {
		direct, nested, manual := first.Page.Access.DirectGlobal, index["nested_role"].Global, index["manual_branch"].Global
		if direct == nil || !slices.Equal(direct.Privileges, []string{"DELETE", "SELECT"}) ||
			!slices.Equal(direct.Restricted, []string{"DELETE"}) || direct.GrantOption {
			t.Fatalf("unexpected account-level global privileges: %+v", direct)
		}
		if nested == nil || !slices.Equal(nested.Privileges, []string{"INSERT", "UPDATE"}) ||
			!slices.Equal(nested.Restricted, []string{"INSERT"}) || nested.GrantOption {
			t.Fatalf("unexpected inherited global privileges: %+v", nested)
		}
		if manual == nil || !slices.Equal(manual.Privileges, []string{"SELECT"}) || len(manual.Restricted) != 0 || !manual.GrantOption {
			t.Fatalf("unexpected manual role global privileges: %+v", manual)
		}
	} else if first.Page.Access.DirectGlobal != nil || index["nested_role"].Global != nil {
		t.Fatal("global privilege metadata appeared without opting in")
	}
	for _, expectation := range []struct {
		user         string
		direct       bool
		active       bool
		mandatory    bool
		viaMandatory bool
		privilege    []string
	}{
		{"default_branch", true, true, false, false, []string{}},
		{"manual_branch", true, false, false, false, []string{"UPDATE"}},
		{"nested_role", false, true, false, true, []string{"SELECT"}},
		{"extra00", true, false, false, false, []string{}},
		{"required,team", false, true, true, true, []string{"DELETE"}},
		{"required_second", true, false, true, true, []string{"CREATE"}},
		{"caseTwin", false, false, true, true, []string{"SELECT"}},
		{"casetwin", true, false, true, true, []string{"UPDATE"}},
	} {
		row, exists := index[expectation.user]
		if !exists || row.DirectMembership != expectation.direct || row.ActiveOnLogin != expectation.active ||
			row.Mandatory != expectation.mandatory || row.ViaMandatory != expectation.viaMandatory ||
			!slices.Equal(row.Privileges, expectation.privilege) {
			t.Fatalf("unexpected role %s: %+v", expectation.user, row)
		}
	}
	admin := func(ctx context.Context, statement string) {
		t.Helper()
		out, err := exec.CommandContext(ctx, client, "--no-defaults", "--socket="+socket,
			"-uroot", "-Nse", statement).CombinedOutput()
		if err != nil {
			t.Fatalf("MySQL test fixture: %v %s", err, out)
		}
	}
	admin(t.Context(), "SET GLOBAL activate_all_roles_on_login=ON")
	defer admin(context.WithoutCancel(t.Context()), "SET GLOBAL activate_all_roles_on_login=OFF")
	all := read("")
	if !all.Page.Access.ActivateAllOnLogin || slices.ContainsFunc(all.Page.Access.Roles, func(role localruntime.MySQLRoleAccessEntry) bool {
		return !role.ActiveOnLogin
	}) {
		t.Fatalf("activate-all policy did not mark every explicit role active: %+v", all.Page)
	}
	admin(t.Context(), "SET GLOBAL mandatory_roles=''")
	defer admin(context.WithoutCancel(t.Context()), `SET GLOBAL mandatory_roles="'required,team'@'%',required_second,caseTwin,casetwin"`)
	without := read("")
	if without.Page.Access.MandatoryRolesConfigured || !without.Page.Access.MandatoryRolesAnalyzed ||
		slices.ContainsFunc(without.Page.Access.Roles, func(role localruntime.MySQLRoleAccessEntry) bool {
			return role.Mandatory || role.ViaMandatory || role.User == "required,team" || role.User == "caseTwin"
		}) {
		t.Fatalf("analysis retained removed mandatory roles: %+v", without.Page)
	}
	send("DELETE", diagnosticsSite, "admin", "", 200, nil)
	send("GET", mysql+"/reads/"+first.ID, "viewer", "", 404, nil)
}
