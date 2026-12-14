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

func TestAcceptanceLinuxHostStorage(t *testing.T) {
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
	writable := false
	details := localruntime.HostDetails{
		Filesystems: map[string]*localruntime.HostFilesystem{"root": {TotalBytes: 4096}},
		Storage: &localruntime.HostStorage{
			Devices: map[string]*localruntime.HostBlockDevice{"disk": {Number: "8:1", SizeBytes: 4096}},
			Mounts:  map[string]localruntime.HostMount{"root": {State: "mounted", Filesystem: "ext4", Device: "disk", Number: "8:1", ReadOnly: &writable}},
		},
	}
	if path := os.Getenv("CMP_LIVE_HOST_STORAGE_INPUT"); path != "" {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		details = localruntime.HostDetails{}
		if err := json.Unmarshal(raw, &details); err != nil {
			t.Fatal(err)
		}
	}
	resource := localruntime.Resource{ID: "linux-host:site", Kind: "linux-host", Name: "site", State: "running", Host: &details,
		Utilization: &localruntime.Utilization{Source: "linux-proc", MeasuredAt: time.Now().UTC(), WindowMS: 350}}
	publish := func(sequence int64, status int) {
		t.Helper()
		body, err := json.Marshal(localruntime.Report{Sequence: sequence, Resources: &[]localruntime.Resource{resource}})
		if err != nil {
			t.Fatal(err)
		}
		send("PUT", diagnosticsSite+"/observation", "agent", string(body), status, nil)
	}
	publish(1, 200)
	var snapshot localruntime.Snapshot
	read := send("GET", diagnosticsSite, "viewer", "", 200, &snapshot)
	if len(snapshot.Resources) != 1 || snapshot.Resources[0].Host == nil ||
		workspaceJSON(t, snapshot.Resources[0].Host.Storage) != workspaceJSON(t, details.Storage) {
		t.Fatalf("storage snapshot round trip changed: %+v", snapshot.Resources)
	}
	if strings.Contains(read, "/dev/root") || strings.Contains(read, "/unknown-mount") {
		t.Fatal("private paths escaped the collector")
	}
	send("GET", strings.Replace(diagnosticsSite, "/projects/project/", "/projects/restricted/", 1), "viewer", "", 403, nil)
	var hasStorage, hasFS bool
	if err := db.QueryRowContext(t.Context(), `SELECT details ? 'storage',details ? 'filesystems'
		FROM cmp_local_host_samples WHERE (tenant_id,project_id,connector_id)=('tenant','project','site')`).Scan(&hasStorage, &hasFS); err != nil ||
		hasStorage || !hasFS {
		t.Fatalf("unexpected history: storage=%t filesystems=%t err=%v", hasStorage, hasFS, err)
	}
	root := details.Storage.Mounts["root"]
	root.Device = "wrong"
	details.Storage.Mounts["root"] = root
	publish(2, 400)
}
