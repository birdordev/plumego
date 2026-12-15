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

func TestAcceptanceMySQLArchiveObservation(t *testing.T) {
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
	observation := localruntime.MySQLArchiveObservation{Status: "observed", MaxStatusAgeSeconds: 300, MaxBacklogAgeSeconds: 120,
		Report: &delivery.MySQLArchiveHealth{Health: "lagging", State: "backlog", CheckedAt: now,
			LastCaughtUpAt: now.Add(-time.Hour), BacklogSince: now.Add(-5 * time.Minute), PendingLogs: 7}}
	resources := []localruntime.Resource{{ID: "mysql-binlog-archive/orders", Name: "orders", Kind: "mysql-binlog-archive",
		State: "degraded", MySQLArchive: &observation}}
	payload := func() string {
		return workspaceJSON(t, localruntime.Report{Sequence: 1, Resources: &resources})
	}
	send("PUT", diagnosticsSite+"/observation", "agent2", payload(), 403, nil)
	observation.Report.PendingLogs = 0
	send("PUT", diagnosticsSite+"/observation", "agent", payload(), 400, nil)
	observation.Report.PendingLogs = 7
	send("PUT", diagnosticsSite+"/observation", "agent", payload(), 200, nil)
	var saved localruntime.Snapshot
	wire := send("GET", diagnosticsSite, "viewer", "", 200, &saved)
	if strings.Contains(wire, "status_directory") || strings.Contains(wire, "generation") ||
		len(saved.Resources) != 1 || saved.Resources[0].MySQLArchive == nil ||
		saved.Resources[0].MySQLArchive.Report == nil || *saved.Resources[0].MySQLArchive.Report != *observation.Report {
		t.Fatalf("unexpected stored archive observation: %+v", saved.Resources)
	}
	send("GET", strings.Replace(diagnosticsSite, "/projects/project/", "/projects/restricted/", 1), "viewer", "", 403, nil)
}
