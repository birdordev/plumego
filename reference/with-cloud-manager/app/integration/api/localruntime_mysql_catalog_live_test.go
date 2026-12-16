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

func TestLiveMySQLCatalogConnector(t *testing.T) {
	client := os.Getenv("CLOUD_MANAGER_TEST_MYSQL_INVENTORY_CLIENT")
	if client == "" {
		t.Skip("requires an isolated MySQL catalog containing 66 visible databases")
	}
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
	source := map[string]string{"name": "main", "mysql": client, "socket": socket, "defaults_file": options, "server_uuid": uuid}
	for path, body := range map[string]string{
		token:  actors["agent"],
		config: workspaceJSON(t, map[string]any{"token_file": token, "mysql_instances": []map[string]string{source}}),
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
			snapshot.Resources[0].MySQLInventory.Status == "observed" && snapshot.Resources[0].MySQLInventory.Generation != ""
	})
	mysql := diagnosticsSite + "/mysql-catalog"
	postgres := diagnosticsSite + "/postgres-catalog"
	send("POST", postgres+"/reads", "viewer", `{"instance":"main","view":"mysql-databases"}`, 400, nil)
	send("POST", mysql+"/reads", "viewer", `{"instance":"main","view":"roles"}`, 400, nil)
	send("POST", mysql+"/reads", "viewer", `{"instance":"unknown"}`, 409, nil)
	type completed struct {
		ID     string
		Status string
		Page   *struct {
			Databases []localruntime.MySQLDatabase `json:"mysql_databases"`
			More      bool
		}
	}
	read := func(filter, previous string) completed {
		t.Helper()
		var job completed
		send("POST", mysql+"/reads", "viewer", workspaceJSON(t, map[string]string{
			"instance": "main", "filter": filter, "previous": previous,
		}), 201, &job)
		send("GET", mysql+"/reads/"+job.ID, "admin", "", 404, nil)
		send("GET", postgres+"/reads/"+job.ID, "viewer", "", 404, nil)
		var postgresClaim struct{ Work *struct{ ID string } }
		send("POST", postgres+"/claim?access=2", "agent", "", 200, &postgresClaim)
		if postgresClaim.Work != nil {
			t.Fatal("PostgreSQL worker received a MySQL job")
		}
		var current completed
		wait("MySQL catalog page", func() bool {
			wire := send("GET", mysql+"/reads/"+job.ID, "viewer", "", 200, &current)
			if current.Status == "pending" || current.Status == "claimed" {
				return false
			}
			if current.Status != "ready" || current.Page == nil || strings.Contains(wire, socket) ||
				strings.Contains(wire, uuid) || strings.Contains(wire, options) || strings.Contains(wire, "private_db") {
				t.Fatalf("unexpected catalog result: %s", wire)
			}
			return true
		})
		return current
	}
	first := read("CATALOG_", "")
	if !first.Page.More || len(first.Page.Databases) != 50 || first.Page.Databases[49].Name != "catalog_49" {
		t.Fatalf("unexpected first page: %+v", first.Page)
	}
	send("POST", mysql+"/reads", "viewer", workspaceJSON(t, map[string]string{
		"instance": "main", "filter": "different", "previous": first.ID,
	}), 409, nil)
	second := read("CATALOG_", first.ID)
	if second.Page.More || len(second.Page.Databases) != 16 || second.Page.Databases[0].Name != "catalog_50" ||
		second.Page.Databases[15].Name != "catalog_65" {
		t.Fatalf("unexpected continuation: %+v", second.Page)
	}
	for _, filter := range []string{"private_db", "catalog'%_\\"} {
		if empty := read(filter, ""); len(empty.Page.Databases) != 0 || empty.Page.More {
			t.Fatalf("unexpected rows for literal search %q", filter)
		}
	}
	send("DELETE", diagnosticsSite, "admin", "", 200, nil)
	send("GET", mysql+"/reads/"+first.ID, "viewer", "", 404, nil)
}
