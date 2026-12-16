//go:build linux || darwin

package apitest

import (
	"context"
	"errors"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/dbtest"
)

func TestLiveMySQLGrantCatalogConnector(t *testing.T) {
	grantOptions := os.Getenv("CLOUD_MANAGER_TEST_MYSQL_GRANT_OPTIONS")
	if grantOptions == "" {
		t.Skip("requires a disposable MySQL grants fixture with appuser49 using a long host")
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
		"grant_defaults_file": grantOptions, "grant_databases": []string{"appdata", "app_data"}}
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
			snapshot.Resources[0].MySQLInventory.Status == "observed" && len(snapshot.Resources[0].MySQLInventory.GrantDatabases) == 2
	})
	mysql := diagnosticsSite + "/mysql-catalog"
	postgres := diagnosticsSite + "/postgres-catalog"
	send("POST", postgres+"/reads", "viewer", `{"instance":"main","view":"mysql-grants","database_name":"appdata"}`, 400, nil)
	send("POST", mysql+"/reads", "viewer", `{"instance":"main","view":"mysql-grants","database_name":"appsecret"}`, 409, nil)
	type result struct {
		ID     string
		Status string
		Page   *struct {
			Grants []localruntime.MySQLSchemaGrant `json:"mysql_grants"`
			More   bool
		}
	}
	read := func(database, filter, previous string) result {
		t.Helper()
		var job result
		send("POST", mysql+"/reads", "viewer", workspaceJSON(t, map[string]string{
			"instance": "main", "view": "mysql-grants", "database_name": database, "filter": filter, "previous": previous,
		}), 201, &job)
		send("GET", mysql+"/reads/"+job.ID, "admin", "", 404, nil)
		send("GET", postgres+"/reads/"+job.ID, "viewer", "", 404, nil)
		var current result
		wait("MySQL grant page", func() bool {
			wire := send("GET", mysql+"/reads/"+job.ID, "viewer", "", 200, &current)
			if current.Status == "pending" || current.Status == "claimed" {
				return false
			}
			if current.Status != "ready" || current.Page == nil || strings.Contains(wire, socket) ||
				strings.Contains(wire, uuid) || strings.Contains(wire, grantOptions) || strings.Contains(wire, "authentication_string") {
				t.Fatalf("unexpected grant result: %s", wire)
			}
			return true
		})
		return current
	}
	first := read("appdata", "APPUSER", "")
	if !first.Page.More || len(first.Page.Grants) != 50 || first.Page.Grants[0].User != "appuser00" ||
		!first.Page.Grants[0].GrantOption || strings.Join(first.Page.Grants[0].Privileges, ",") != "SELECT,UPDATE" ||
		first.Page.Grants[1].GrantOption || first.Page.Grants[49].User != "appuser49" || len(first.Page.Grants[49].Host) <= 128 {
		t.Fatalf("unexpected first grant page: %+v", first.Page)
	}
	send("POST", mysql+"/reads", "viewer", workspaceJSON(t, map[string]string{
		"instance": "main", "view": "mysql-grants", "database_name": "app_data", "filter": "APPUSER", "previous": first.ID,
	}), 409, nil)
	second := read("appdata", "APPUSER", first.ID)
	if second.Page.More || len(second.Page.Grants) != 1 || second.Page.Grants[0].User != "appuser50" {
		t.Fatalf("unexpected grant continuation: %+v", second.Page)
	}
	escaped := read("app_data", "reader", "")
	if escaped.Page.More || len(escaped.Page.Grants) != 1 || escaped.Page.Grants[0].Host != "%" ||
		strings.Join(escaped.Page.Grants[0].Privileges, ",") != "SELECT" {
		t.Fatalf("escaped underscore did not resolve to the exact grant: %+v", escaped.Page)
	}
	for _, filter := range []string{"patternuser", "'%_\\"} {
		if result := read("app_data", filter, ""); len(result.Page.Grants) != 0 || result.Page.More {
			t.Fatalf("unexpected rows for filter %q: %+v", filter, result.Page)
		}
	}
	send("DELETE", diagnosticsSite, "admin", "", 200, nil)
	send("GET", mysql+"/reads/"+first.ID, "viewer", "", 404, nil)
}
