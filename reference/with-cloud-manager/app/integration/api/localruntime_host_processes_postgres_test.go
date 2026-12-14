package apitest

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/dbtest"
)

func TestAcceptanceLinuxHostProcesses(t *testing.T) {
	t.Parallel()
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
	zero := int64(0)
	processes := localruntime.HostProcessSnapshot{State: "complete", Items: []localruntime.HostProcess{
		{PID: 10, StartTicks: 11, Name: "site-worker", State: "S", Threads: 3, RSSBytes: 4096, CPUMilli: &zero},
	}}
	if path := os.Getenv("CMP_LIVE_HOST_PROCESSES_INPUT"); path != "" {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(data, &processes); err != nil {
			t.Fatal(err)
		}
	}
	resource := localruntime.Resource{ID: "linux-host:site", Kind: "linux-host", Name: "site", State: "running",
		Host:        &localruntime.HostDetails{Processes: &processes, Load: &localruntime.HostLoad{OneMilli: 125}},
		Utilization: &localruntime.Utilization{Source: "linux-proc", MeasuredAt: time.Now().UTC(), WindowMS: 350}}
	report := func(sequence int64, code int) {
		t.Helper()
		data, err := json.Marshal(localruntime.Report{Sequence: sequence, Resources: &[]localruntime.Resource{resource}})
		if err != nil {
			t.Fatal(err)
		}
		send("PUT", diagnosticsSite+"/observation", "agent", string(data), code, nil)
	}
	report(1, 200)
	var snapshot localruntime.Snapshot
	send("GET", diagnosticsSite, "viewer", "", 200, &snapshot)
	if len(snapshot.Resources) != 1 || snapshot.Resources[0].Host == nil || snapshot.Resources[0].Host.Processes == nil ||
		workspaceJSON(t, snapshot.Resources[0].Host.Processes) != workspaceJSON(t, processes) {
		t.Fatalf("process observations did not survive API round trip: %+v", snapshot.Resources)
	}
	send("GET", diagnosticsSite, "", "", 401, nil)
	send("GET", strings.Replace(diagnosticsSite, "/projects/project/", "/projects/restricted/", 1), "viewer", "", 403, nil)
	var historyHasProcesses, historyHasLoad bool
	if err := db.QueryRowContext(t.Context(), `SELECT details ? 'processes',details ? 'load' FROM cmp_local_host_samples
		WHERE (tenant_id,project_id,connector_id)=('tenant','project','site')`).Scan(&historyHasProcesses, &historyHasLoad); err != nil ||
		historyHasProcesses || !historyHasLoad {
		t.Fatalf("unexpected retained data: processes=%t load=%t err=%v", historyHasProcesses, historyHasLoad, err)
	}
	processes.Items = append(processes.Items, processes.Items[0])
	report(2, 400)
	resource.Host.Processes = nil
	report(2, 200)
	snapshot = localruntime.Snapshot{}
	send("GET", diagnosticsSite, "viewer", "", 200, &snapshot)
	if len(snapshot.Resources) != 1 || snapshot.Resources[0].Host == nil || snapshot.Resources[0].Host.Processes != nil {
		t.Fatal("stale process list survived opt-out")
	}
}
