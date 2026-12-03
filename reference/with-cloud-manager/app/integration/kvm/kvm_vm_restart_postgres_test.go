package kvmtest

import (
	"bytes"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"

	kvmapp "with-cloud-manager/app/kvm"
	"with-cloud-manager/internal/kvm"
)

type restartFixture struct {
	db     *sql.DB
	api    http.Handler
	server *httptest.Server
	daemon *fakeKVMDaemon
	worker kvmapp.KVMVMAPI
	vmPath string
	vm     kvm.VM
}

func prepareKVMRestart(t *testing.T) restartFixture {
	t.Helper()
	db, first, second, _, vm := prepareKVMVMWithPool(t, &fixtureIPv4Pool)
	vm = approveKVMVM(t, first, vm, 200)
	server := httptest.NewTLSServer(second)
	t.Cleanup(server.Close)
	base, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	network := `<network><name>app</name><forward mode="nat"/><ip address="10.77.0.1" prefix="29"><dhcp>
		<host ip="` + vm.Address + `" mac="` + vm.MAC + `" name="fixture-vm"/>
	</dhcp></ip></network>`
	f := restartFixture{db: db, api: first, server: server, vm: vm, vmPath: fixtureVMSitePath + "/" + vm.ID,
		daemon: &fakeKVMDaemon{liveNetwork: network, savedNetwork: network},
		worker: kvmapp.KVMVMAPI{Target: base.JoinPath(fixtureVMHostPath), Token: fixtureKVMAgent, Transport: server.Client().Transport}}
	for index, state := range []string{"defining", "defined", "starting", "running"} {
		f.step(t, state, index%2 == 0)
	}
	return f
}

func (f *restartFixture) load(t *testing.T) {
	t.Helper()
	expectKVM(t, kvmRequest(t, f.api, fixtureKVMOperator, "GET", f.vmPath, "", "", nil), 200, &f.vm)
}

func (f *restartFixture) step(t *testing.T, state string, lostReply bool) {
	t.Helper()
	var output bytes.Buffer
	err := kvmapp.RunKVMVMJob(t.Context(), f.worker, f.vm.Host, "1", strings.NewReader(fixtureVMVolumes), &output, f.daemon.runner(t))
	f.load(t)
	if f.vm.State != state || (err != nil) != lostReply {
		t.Fatalf("expected %s (write reply lost=%t); got %+v: %v", state, lostReply, f.vm, err)
	}
}

func (f *restartFixture) match() string { return strconv.Quote(strconv.FormatInt(f.vm.Revision, 10)) }

func (f *restartFixture) approve(t *testing.T) {
	t.Helper()
	expectKVM(t, kvmRequest(t, f.api, fixtureKVMOperator, "POST", f.vmPath+"/restart", f.match(), "", nil), 202, &f.vm)
	f.vm = approveKVMVM(t, f.api, f.vm, 200)
}

func TestAcceptanceKVMVMRestart(t *testing.T) {
	f := prepareKVMRestart(t)
	previous := f.match()
	expectKVM(t, kvmRequest(t, f.api, fixtureKVMAgent, "POST", f.vmPath+"/restart", previous, "", nil), 403, nil)
	var receipt bytes.Buffer
	args := []string{"restart-vm", "lab", "compute", "site-a", f.vm.ID, strconv.FormatInt(f.vm.Revision, 10)}
	if err := kvmapp.RunKVMClient(t.Context(), args, f.server.URL, fixtureKVMOperator, nil, &receipt, f.server.Client().Transport); err != nil ||
		!strings.Contains(receipt.String(), `"state":"restart_requested"`) {
		t.Fatalf("restart CLI: %v %s", err, &receipt)
	}
	f.load(t)
	expectKVM(t, kvmRequest(t, f.api, fixtureKVMOperator, "POST", f.vmPath+"/restart", previous, "", nil), 412, nil)
	var work kvm.VMWork
	poll := fixtureVMHostPath + "/vm-work"
	agent := kvm.AgentIdentity{UUID: fixtureKVMUUID, Generation: 1}
	expectKVM(t, kvmRequest(t, f.api, fixtureKVMAgent, "POST", poll+"?restart=1", "", "", agent), 200, &work)
	if work.Job != nil {
		t.Fatal("restart reached the agent without independent approval")
	}
	f.vm = approveKVMVM(t, f.api, f.vm, 200)
	expectKVM(t, kvmRequest(t, f.api, fixtureKVMAgent, "POST", poll, "", "", agent), 200, &work)
	if work.Job != nil {
		t.Fatal("a legacy agent received restart work")
	}
	f.step(t, "restart_stopping", true)
	f.step(t, "restart_stopping", false)
	if !slices.Equal(f.daemon.writes, []string{"define", "start", "shutdown"}) {
		t.Fatalf("shutdown was replayed: %v", f.daemon.writes)
	}
	f.daemon.running = false
	f.step(t, "restart_start_queued", false)
	if f.vm.Observation != "defined" || len(f.daemon.writes) != 3 {
		t.Fatalf("stop did not settle before start: %+v %v", f.vm, f.daemon.writes)
	}
	f.step(t, "restart_starting", true)
	f.step(t, "running", false)
	f.step(t, "running", false)
	if f.vm.Observation != "running" || !slices.Equal(f.daemon.writes, []string{"define", "start", "shutdown", "start"}) {
		t.Fatalf("restart lost or replayed a write: %+v %v", f.vm, f.daemon.writes)
	}
	var actions string
	if err := f.db.QueryRowContext(t.Context(), `SELECT string_agg(action,',' ORDER BY vm_revision) FROM cmp_kvm_events
		WHERE vm_id=$1::uuid AND left(action,11)='vm_restart_'`, f.vm.ID).Scan(&actions); err != nil ||
		actions != "vm_restart_request,vm_restart_approve,vm_restart_shutdown,vm_restart_stopped,vm_restart_start,vm_restart_complete" {
		t.Fatalf("restart audit order: %q %v", actions, err)
	}
}

func TestAcceptanceKVMVMRestartFences(t *testing.T) {
	t.Run("already offline before dispatch", func(t *testing.T) {
		f := prepareKVMRestart(t)
		f.approve(t)
		f.daemon.running = false
		f.step(t, "restart_queued", true)
		if f.vm.Observation != "defined" || len(f.daemon.writes) != 2 {
			t.Fatalf("offline guest was not refused before dispatch: %+v %v", f.vm, f.daemon.writes)
		}
		expectKVM(t, kvmRequest(t, f.api, fixtureKVMReviewer, "POST", f.vmPath+"/review", f.match(), "", kvm.VMReview{Decision: "reject"}), 200, &f.vm)
		if f.vm.State != "stopped" || f.vm.Observation != "defined" {
			t.Fatalf("cancellation replaced verified offline evidence: %+v", f.vm)
		}
	})
	t.Run("revoked approval after shutdown", func(t *testing.T) {
		f := prepareKVMRestart(t)
		f.approve(t)
		f.step(t, "restart_stopping", true)
		if _, err := f.db.ExecContext(t.Context(), `UPDATE cmp_memberships SET active=false WHERE role='approver'`); err != nil {
			t.Fatal(err)
		}
		f.daemon.running = false
		f.step(t, "stopped", false)
		if f.vm.Observation != "defined" || len(f.daemon.writes) != 3 {
			t.Fatalf("revoked approval did not leave the guest stopped: %+v %v", f.vm, f.daemon.writes)
		}
	})
	t.Run("old generation cannot authorize shutdown", func(t *testing.T) {
		f := prepareKVMRestart(t)
		f.approve(t)
		expectKVM(t, kvmRequest(t, f.api, fixtureKVMAdmin, "PATCH", fixtureVMHostPath, `"1"`, "",
			kvm.HostChange{Action: "rebind", Agent: "replacement-agent"}), 200, nil)
		job := fixtureVMHostPath + "/vm-work/" + f.vm.ID + "/arm"
		command := kvm.VMCommand{AgentIdentity: kvm.AgentIdentity{UUID: fixtureKVMUUID, Generation: 2}, Revision: f.vm.Revision}
		expectKVM(t, kvmRequest(t, f.api, fixtureKVMReplacement, "POST", job, "", "", command), 412, nil)
		expectKVM(t, kvmRequest(t, f.api, fixtureKVMReviewer, "POST", f.vmPath+"/review", f.match(), "", kvm.VMReview{Decision: "reject"}), 200, &f.vm)
		if f.vm.State != "running" || len(f.daemon.writes) != 2 {
			t.Fatalf("host rebind allowed restart side effects: %+v %v", f.vm, f.daemon.writes)
		}
	})
}
