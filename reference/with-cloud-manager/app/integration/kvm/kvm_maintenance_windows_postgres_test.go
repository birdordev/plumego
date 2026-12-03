package kvmtest

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	kvmapp "with-cloud-manager/app/kvm"
	"with-cloud-manager/internal/kvm"
)

const maintenanceHostPath = fixtureKVMSite + "/hosts/host-one"
const maintenanceWindowsPath = maintenanceHostPath + "/maintenance-windows"

func fixtureReportEmptyHost(t *testing.T, handler http.Handler, revision, sequence int64) {
	t.Helper()
	report := fixtureKVMReport()
	report.Sequence = sequence
	report.Inventory = &kvm.CapacityInventory{HostRevision: revision, Domains: []string{}}
	expectKVM(t, kvmRequest(t, handler, fixtureKVMAgent, "PUT", maintenanceHostPath+"/capacity", "", "", report), 200, nil)
}

func requireMaintenanceConstraint(t *testing.T, db *sql.DB, statement string) {
	t.Helper()
	_, err := db.ExecContext(t.Context(), statement)
	var violation *pgconn.PgError
	if !errors.As(err, &violation) || violation.Code != "23514" || violation.ConstraintName != "cmp_kvm_host_active_maintenance" {
		t.Fatalf("statement bypassed maintenance guard or failed for another reason: %v", err)
	}
}

func TestAcceptanceKVMMaintenanceWindow(t *testing.T) {
	db, first, second := prepareKVM(t)
	host := maintenanceHostPath
	windows := maintenanceWindowsPath
	path := windows + "/planned-001"
	request := map[string]string{"id": "planned-001"}
	call := func(handler http.Handler, token, method, target, match string, input any, status int, result any) {
		t.Helper()
		expectKVM(t, kvmRequest(t, handler, token, method, target, match, "", input), status, result)
	}

	call(first, fixtureKVMAdmin, "POST", fixtureKVMSite+"/hosts", "", fixtureKVMHost(), 201, nil)
	call(first, fixtureKVMAdmin, "POST", windows, `"1"`, request, 409, nil)
	call(first, fixtureKVMAdmin, "PATCH", host, `"1"`, kvm.HostChange{Action: "drain"}, 200, nil)
	fixtureReportEmptyHost(t, first, 2, 1)
	call(first, fixtureKVMOperator, "POST", windows, `"2"`, request, 403, nil)
	call(first, fixtureKVMAdmin, "POST", windows, "", request, 412, nil)

	var started, replayed kvm.HostMaintenanceWindow
	call(first, fixtureKVMAdmin, "POST", windows, `"2"`, request, 201, &started)
	call(second, fixtureKVMAdmin, "POST", windows, `"2"`, request, 201, &replayed)
	if started.ID != request["id"] || started.StartedBy != "administrator" || started.StartedRevision != 2 ||
		started.StartedAt.IsZero() || started.StartInventory.IsZero() || replayed != started {
		t.Fatalf("unexpected start receipt or replay: %+v %+v", started, replayed)
	}
	call(second, fixtureKVMAdmin, "POST", windows, `"3"`, request, 409, nil)
	call(second, fixtureKVMGuest, "GET", path, "", nil, 403, nil)
	call(second, fixtureKVMAdmin, "GET", strings.Replace(path, "/compute/", "/other/", 1), "", nil, 403, nil)
	call(second, fixtureKVMOperator, "POST", path+"/finish", `"3"`, nil, 403, nil)
	if state := kvmMaintenanceFixture(t, second, host); state.ActiveMaintenance != started.ID ||
		state.Revision != 3 || state.Ready || state.EmptyInventoryAt != nil {
		t.Fatalf("start failed to invalidate old readiness: %+v", state)
	}
	call(second, fixtureKVMAdmin, "PATCH", host, `"3"`, kvm.HostChange{Action: "resume"}, 409, nil)
	call(second, fixtureKVMAdmin, "POST", path+"/finish", `"3"`, nil, 409, nil)
	requireMaintenanceConstraint(t, db, `UPDATE cmp_kvm_hosts SET draining=false WHERE host_id='host-one'`)
	requireMaintenanceConstraint(t, db, `INSERT INTO cmp_kvm_volume_cleanups(tenant_id,project_id,site_id,host_id)
		VALUES ('lab','compute','site-a','host-one')`)
	expectKVM(t, kvmRequest(t, second, fixtureKVMOperator, "POST", fixtureKVMSite+"/placements", "", "blocked-during-window", fixtureKVMPlacement()), 409, nil)

	fixtureReportEmptyHost(t, second, 3, 2)
	call(second, fixtureKVMAdmin, "POST", windows, `"3"`, map[string]string{"id": "overlap"}, 409, nil)
	call(second, fixtureKVMAdmin, "POST", path+"/finish", `"2"`, nil, 412, nil)
	var finished, finishReplay kvm.HostMaintenanceWindow
	call(second, fixtureKVMAdmin, "POST", path+"/finish", `"3"`, nil, 200, &finished)
	call(first, fixtureKVMAdmin, "POST", path+"/finish", `"3"`, nil, 200, &finishReplay)
	if finished.FinishedAt == nil || finished.FinishInventory == nil || !finished.FinishInventory.After(started.StartedAt) ||
		finishReplay.FinishedAt == nil || !finishReplay.FinishedAt.Equal(*finished.FinishedAt) {
		t.Fatalf("unexpected completion or replay: %+v %+v", finished, finishReplay)
	}
	if state := kvmMaintenanceFixture(t, first, host); !state.Draining || state.ActiveMaintenance != "" || state.Revision != 4 {
		t.Fatalf("finish changed scheduling directly or replay changed the revision: %+v", state)
	}
	expectKVM(t, kvmRequest(t, second, fixtureKVMOperator, "POST", fixtureKVMSite+"/placements", "", "drained-after-window", fixtureKVMPlacement()), 409, nil)
	call(first, fixtureKVMAdmin, "PATCH", host, `"4"`, kvm.HostChange{Action: "resume"}, 200, nil)
	report := fixtureKVMReport()
	report.Sequence = 3
	call(first, fixtureKVMAgent, "PUT", host+"/capacity", "", report, 200, nil)
	expectKVM(t, kvmRequest(t, second, fixtureKVMOperator, "POST", fixtureKVMSite+"/placements", "", "resumed-after-window", fixtureKVMPlacement()), 201, nil)
}

func TestAcceptanceKVMMaintenanceWindowCompetesWithResume(t *testing.T) {
	_, first, second := prepareKVM(t)
	expectKVM(t, kvmRequest(t, first, fixtureKVMAdmin, "POST", fixtureKVMSite+"/hosts", "", "", fixtureKVMHost()), 201, nil)
	expectKVM(t, kvmRequest(t, first, fixtureKVMAdmin, "PATCH", maintenanceHostPath, `"1"`, "", kvm.HostChange{Action: "drain"}), 200, nil)
	fixtureReportEmptyHost(t, first, 2, 1)
	var start, resume *httptest.ResponseRecorder
	ready := make(chan struct{})
	var wg sync.WaitGroup
	wg.Go(func() {
		<-ready
		start = kvmRequest(t, first, fixtureKVMAdmin, "POST", maintenanceWindowsPath, `"2"`, "", map[string]string{"id": "race"})
	})
	wg.Go(func() {
		<-ready
		resume = kvmRequest(t, second, fixtureKVMAdmin, "PATCH", maintenanceHostPath, `"2"`, "", kvm.HostChange{Action: "resume"})
	})
	close(ready)
	wg.Wait()

	state := kvmMaintenanceFixture(t, second, maintenanceHostPath)
	switch {
	case start.Code == 201 && resume.Code == 412 && state.Draining && state.ActiveMaintenance == "race":
	case start.Code == 412 && resume.Code == 200 && !state.Draining && state.ActiveMaintenance == "":
	default:
		t.Fatalf("concurrent maintenance and resume did not serialize: start=%d %s resume=%d %s, state=%+v",
			start.Code, start.Body, resume.Code, resume.Body, state)
	}
}

func TestAcceptanceKVMMaintenanceWindowCLI(t *testing.T) {
	_, first, second := prepareKVM(t)
	expectKVM(t, kvmRequest(t, first, fixtureKVMAdmin, "POST", fixtureKVMSite+"/hosts", "", "", fixtureKVMHost()), 201, nil)
	expectKVM(t, kvmRequest(t, first, fixtureKVMAdmin, "PATCH", maintenanceHostPath, `"1"`, "", kvm.HostChange{Action: "drain"}), 200, nil)
	fixtureReportEmptyHost(t, first, 2, 1)
	server := httptest.NewTLSServer(second)
	t.Cleanup(server.Close)
	run := func(command, token, body string, args ...string) kvm.HostMaintenanceWindow {
		t.Helper()
		var out bytes.Buffer
		args = append([]string{command, "lab", "compute", "site-a", "host-one"}, args...)
		if err := kvmapp.RunKVMClient(t.Context(), args, server.URL, token, strings.NewReader(body), &out, server.Client().Transport); err != nil {
			t.Fatal(err)
		}
		var window kvm.HostMaintenanceWindow
		if err := json.Unmarshal(out.Bytes(), &window); err != nil || window.ID != "cli-window" {
			t.Fatalf("invalid CLI maintenance receipt: %+v %v", window, err)
		}
		return window
	}
	run("start-host-maintenance", fixtureKVMAdmin, `{"id":"cli-window"}`, "2")
	active := run("get-host-maintenance-window", fixtureKVMOperator, "", "cli-window")
	if active.FinishedAt != nil {
		t.Fatalf("new CLI window already finished: %+v", active)
	}
	state := kvmMaintenanceFixture(t, second, maintenanceHostPath)
	fixtureReportEmptyHost(t, first, state.Revision, 2)
	finished := run("finish-host-maintenance", fixtureKVMAdmin, "", "cli-window", strconv.FormatInt(state.Revision, 10))
	if finished.FinishedAt == nil {
		t.Fatalf("CLI did not finish maintenance: %+v", finished)
	}
}
