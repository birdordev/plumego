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

func TestLivePostgresCatalogConnector(t *testing.T) {
	bin := os.Getenv("PLUMEGO_POSTGRES_TEST_BIN")
	socket := os.Getenv("PLUMEGO_POSTGRES_INVENTORY_TEST_SOCKET")
	systemID := os.Getenv("PLUMEGO_POSTGRES_INVENTORY_TEST_ID")
	if bin == "" || socket == "" || systemID == "" {
		t.Skip("requires an isolated PostgreSQL catalog with inventory_owner")
	}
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
	source := map[string]string{"name": "main", "psql": filepath.Join(bin, "psql"), "socket_directory": socket, "system_identifier": systemID}
	for path, body := range map[string]string{
		token:  actors["agent"],
		config: workspaceJSON(t, map[string]any{"token_file": token, "postgres_instances": []map[string]string{source}}),
	} {
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	watch, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- localruntime.Run(watch, []string{"watch", "tenant", "project", "site", config},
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
		for deadline := time.Now().Add(12 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
			if ready() {
				return
			}
		}
		t.Fatalf("did not observe %s", what)
	}
	wait("fresh PostgreSQL snapshot", func() bool {
		var snapshot localruntime.Snapshot
		send("GET", diagnosticsSite, "viewer", "", 200, &snapshot)
		return len(snapshot.Resources) == 1 && snapshot.Resources[0].PostgresInventory != nil &&
			snapshot.Resources[0].PostgresInventory.Status == "observed"
	})
	base := diagnosticsSite + "/postgres-catalog/reads"
	var job struct{ ID string }
	send("POST", base, "viewer", `{"instance":"main","filter":"INVENTORY_OWNER"}`, 201, &job)
	wait("connector catalog result", func() bool {
		var current struct {
			Status string
			Page   *struct {
				Databases []localruntime.PostgresDatabase
			}
		}
		wire := send("GET", base+"/"+job.ID, "viewer", "", 200, &current)
		if current.Status == "pending" || current.Status == "claimed" {
			return false
		}
		if current.Status != "ready" || current.Page == nil || len(current.Page.Databases) != 1 ||
			current.Page.Databases[0].Name != "aa_orders" || strings.Contains(wire, socket) || strings.Contains(wire, systemID) {
			t.Fatalf("unexpected catalog result: %s", wire)
		}
		return true
	})
}
