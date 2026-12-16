package apitest

import (
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/dbtest"
)

func TestAcceptancePostgresInventory(t *testing.T) {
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
	inventory := &localruntime.PostgresInventory{Status: "observed", CheckedAt: time.Now().UTC(),
		Instance: &localruntime.PostgresInstanceInventory{Version: 180004, Standby: true, DatabaseCount: 2,
			Databases: []localruntime.PostgresDatabase{
				{OID: 42, Name: "billing", Owner: "site_owner", AcceptsConnections: true, ConnectionLimit: -1, Connections: 2},
				{OID: 43, Name: "orders", Owner: "site_owner", AcceptsConnections: false, ConnectionLimit: 7, Connections: 0},
			}}}
	resources := []localruntime.Resource{{Kind: "postgres-instance", Name: "main", ID: "postgres-instance/main", State: "running", PostgresInventory: inventory}}
	observation := diagnosticsSite + "/observation"
	payload := func(sequence int64) string {
		return workspaceJSON(t, localruntime.Report{Sequence: sequence, Resources: &resources})
	}
	send("PUT", observation, "agent2", payload(1), 403, nil)
	inventory.Instance.Databases[1].OID = 42
	send("PUT", observation, "agent", payload(1), 400, nil)
	inventory.Instance.Databases[1].OID = 43
	inventory.Instance.DatabaseCount = 3
	send("PUT", observation, "agent", payload(1), 400, nil)
	inventory.Instance.DatabaseCount = 2
	send("PUT", observation, "agent", payload(1), 200, nil)
	var saved localruntime.Snapshot
	wire := send("GET", diagnosticsSite, "viewer", "", 200, &saved)
	if strings.Contains(wire, "socket_directory") || strings.Contains(wire, "system_identifier") ||
		len(saved.Resources) != 1 || saved.Resources[0].PostgresInventory == nil || saved.Resources[0].PostgresInventory.Instance == nil {
		t.Fatalf("unexpected snapshot: %s", wire)
	}
	instance := saved.Resources[0].PostgresInventory.Instance
	if !instance.Standby || instance.Version != 180004 || len(instance.Databases) != 2 ||
		instance.Databases[0].Connections != 2 || instance.Databases[1].AcceptsConnections {
		t.Fatalf("catalog changed during publication: %+v", instance)
	}
	send("GET", strings.Replace(diagnosticsSite, "/projects/project/", "/projects/restricted/", 1), "viewer", "", 403, nil)
	inventory.Status, inventory.Instance, resources[0].State = "unavailable", nil, "unknown"
	send("PUT", observation, "agent", payload(2), 200, nil)
	saved = localruntime.Snapshot{}
	wire = send("GET", diagnosticsSite, "viewer", "", 200, &saved)
	if len(saved.Resources) != 1 || saved.Resources[0].PostgresInventory == nil ||
		saved.Resources[0].PostgresInventory.Status != "unavailable" || strings.Contains(wire, `"instance"`) {
		t.Fatalf("probe failure retained obsolete catalog: %s", wire)
	}
}
