package apitest

import (
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/delivery"
	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/dbtest"
)

func TestAcceptancePostgresWALObservation(t *testing.T) {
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
	now := time.Now().UTC().Truncate(time.Millisecond)
	oldest := now.Add(-5 * time.Minute)
	report := &delivery.PostgresWALHealth{State: "lagging", CheckedAt: now, PendingFiles: 3, OldestPending: &oldest}
	obs := &localruntime.PostgresWALObservation{Status: "observed", Report: report, MaxBacklogAgeSeconds: 120}
	items := []localruntime.Resource{{ID: "postgres-wal-archive/orders", Kind: "postgres-wal-archive", Name: "orders",
		PostgresWAL: obs, State: "degraded"}}
	payload := func(sequence int64) string {
		return workspaceJSON(t, localruntime.Report{Sequence: sequence, Resources: &items})
	}
	send("PUT", diagnosticsSite+"/observation", "agent2", payload(1), 403, nil)
	report.PendingFiles = 0
	send("PUT", diagnosticsSite+"/observation", "agent", payload(1), 400, nil)
	report.PendingFiles = 3
	report.State = "backlog"
	items[0].State = "running"
	send("PUT", diagnosticsSite+"/observation", "agent", payload(1), 400, nil)
	report.State, items[0].State = "lagging", "degraded"
	send("PUT", diagnosticsSite+"/observation", "agent", payload(1), 200, nil)
	var snapshot localruntime.Snapshot
	wire := send("GET", diagnosticsSite, "viewer", "", 200, &snapshot)
	if strings.Contains(wire, "socket_directory") || strings.Contains(wire, "system_id") ||
		len(snapshot.Resources) != 1 || snapshot.Resources[0].PostgresWAL == nil ||
		snapshot.Resources[0].PostgresWAL.Report == nil || snapshot.Resources[0].PostgresWAL.Report.PendingFiles != 3 ||
		!snapshot.Resources[0].PostgresWAL.Report.OldestPending.Equal(oldest) {
		t.Fatalf("unexpected persisted snapshot: %s", wire)
	}
	obs.Status, obs.Report, items[0].State = "unavailable", nil, "unknown"
	send("PUT", diagnosticsSite+"/observation", "agent", payload(2), 200, nil)
	snapshot = localruntime.Snapshot{}
	wire = send("GET", diagnosticsSite, "viewer", "", 200, &snapshot)
	if len(snapshot.Resources) != 1 {
		t.Fatalf("unexpected persisted resources: %s", wire)
	}
	saved := snapshot.Resources[0].PostgresWAL
	if saved == nil || saved.Status != "unavailable" || saved.Report != nil || strings.Contains(wire, `"report"`) {
		t.Fatalf("unavailable observation retained old evidence: %+v", saved)
	}
	send("GET", strings.Replace(diagnosticsSite, "/projects/project/", "/projects/restricted/", 1), "viewer", "", 403, nil)
}
