package kvmtest

import (
	"bytes"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	kvmapp "with-cloud-manager/app/kvm"
	"with-cloud-manager/internal/kvm"
)

func TestAcceptanceKVMVMStart(t *testing.T) {
	db, first, second, placement, vm := prepareKVMVMWithPool(t, &fixtureIPv4Pool)
	vm = approveKVMVM(t, first, vm, 200)
	path := fixtureVMSitePath + "/" + vm.ID
	poll := fixtureVMHostPath + "/vm-work"
	match := func(v kvm.VM) string { return strconv.Quote(strconv.FormatInt(v.Revision, 10)) }
	load := func() kvm.VM {
		t.Helper()
		var current kvm.VM
		expectKVM(t, kvmRequest(t, first, fixtureKVMOperator, "GET", path, "", "", nil), 200, &current)
		return current
	}
	server := httptest.NewTLSServer(second)
	t.Cleanup(server.Close)
	base, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	api := kvmapp.KVMVMAPI{Target: base.JoinPath(fixtureVMHostPath), Token: fixtureKVMAgent, Transport: server.Client().Transport}
	network := `<network><name>app</name><forward mode="nat"/><ip address="10.77.0.1" prefix="29"><dhcp>
		<host ip="` + vm.Address + `" mac="` + vm.MAC + `" name="fixture-vm"/>
	</dhcp></ip></network>`
	daemon := &fakeKVMDaemon{liveNetwork: network, savedNetwork: network}
	run := func() error {
		var output bytes.Buffer
		return kvmapp.RunKVMVMJob(t.Context(), api, vm.Host, "1", strings.NewReader(fixtureVMVolumes), &output, daemon.runner(t))
	}
	step := func(state string, wantError bool) {
		t.Helper()
		err := run()
		current := load()
		if current.State != state || (err != nil) != wantError {
			t.Fatalf("expected %s (error=%t), got %+v: %v", state, wantError, current, err)
		}
	}
	step("defining", true)
	step("defined", false)
	step("starting", true)
	step("running", false)
	vm = load()
	expectKVM(t, kvmRequest(t, first, fixtureKVMOperator, "POST", path+"/start", match(vm), "", nil), 409, nil)
	expectKVM(t, kvmRequest(t, first, fixtureKVMOperator, "POST", path+"/shutdown", match(vm), "", nil), 202, &vm)
	vm = approveKVMVM(t, first, vm, 200)
	step("stopping", true)
	daemon.running = false
	step("stopped", false)
	vm = load()

	expectKVM(t, kvmRequest(t, first, fixtureKVMReviewer, "POST", path+"/start", match(vm), "", nil), 403, nil)
	expectKVM(t, kvmRequest(t, first, fixtureKVMOperator, "POST", path+"/start", "", "", nil), 412, nil)
	results := make([]*httptest.ResponseRecorder, 6)
	var requests sync.WaitGroup
	for index := range results {
		handler := first
		if index%2 != 0 {
			handler = second
		}
		requests.Go(func() {
			results[index] = kvmRequest(t, handler, fixtureKVMOperator, "POST", path+"/start", match(vm), "", nil)
		})
	}
	requests.Wait()
	accepted := 0
	for _, response := range results {
		if response.Code == 412 {
			continue
		}
		expectKVM(t, response, 202, nil)
		if response.Header().Get("Location") != path {
			t.Fatal("start receipt must link to the original VM")
		}
		accepted++
	}
	if vm = load(); accepted != 1 || vm.State != "start_requested" {
		t.Fatalf("concurrent requests did not create exactly one start request: %d %+v", accepted, vm)
	}
	agent := kvm.AgentIdentity{UUID: fixtureKVMUUID, Generation: 1}
	var work kvm.VMWork
	expectKVM(t, kvmRequest(t, second, fixtureKVMAgent, "POST", poll, "", "", agent), 200, &work)
	if work.Job != nil {
		t.Fatal("host agent received an unapproved start")
	}
	expectKVM(t, kvmRequest(t, second, fixtureKVMOperator, "POST", path+"/review", match(vm), "",
		kvm.VMReview{Decision: "approve"}), 403, nil)
	vm = approveKVMVM(t, first, vm, 200)
	expectKVM(t, kvmRequest(t, first, fixtureKVMAdmin, "POST", path+"/retirement", match(vm), "", nil), 409, nil)

	daemon.managedSave = true
	step("start_queued", true)
	if current := load(); current.Observation != "mismatch" {
		t.Fatalf("managed-save conflict not recorded: %+v", current)
	}
	daemon.managedSave = false
	expectKVM(t, kvmRequest(t, first, fixtureKVMReviewer, "POST", path+"/review", match(vm), "",
		kvm.VMReview{Decision: "reject"}), 200, &vm)
	if vm.State != "stopped" || vm.Observation != "mismatch" {
		t.Fatalf("reject changed actual power evidence: %+v", vm)
	}
	expectKVM(t, kvmRequest(t, second, fixtureKVMOperator, "POST", path+"/start", match(vm), "", nil), 202, &vm)
	vm = approveKVMVM(t, first, vm, 200)
	expectKVM(t, kvmRequest(t, first, fixtureKVMAdmin, "PATCH", fixtureVMHostPath, `"1"`, "",
		kvm.HostChange{Action: "drain"}), 200, nil)
	expectKVM(t, kvmRequest(t, first, fixtureKVMAgent, "POST", poll+"/"+vm.ID+"/arm", "", "",
		kvm.VMCommand{AgentIdentity: agent, Revision: vm.Revision}), 409, nil)
	step("start_queued", false)
	expectKVM(t, kvmRequest(t, first, fixtureKVMAdmin, "PATCH", fixtureVMHostPath, `"2"`, "",
		kvm.HostChange{Action: "resume"}), 200, nil)
	step("start_queued", true)
	report := fixtureKVMReport()
	report.Sequence++
	expectKVM(t, kvmRequest(t, second, fixtureKVMAgent, "PUT", fixtureVMHostPath+"/capacity", "", "", report), 200, nil)
	agent.Generation = 2
	expectKVM(t, kvmRequest(t, second, fixtureKVMAgent, "POST", poll+"/"+vm.ID+"/arm", "", "",
		kvm.VMCommand{AgentIdentity: agent, Revision: vm.Revision}), 412, nil)

	if _, err := db.ExecContext(t.Context(), `ALTER TABLE cmp_kvm_events ADD CONSTRAINT reject_running
		CHECK (action<>'vm_running') NOT VALID`); err != nil {
		t.Fatal(err)
	}
	for range 6 {
		requests.Go(func() { _ = run() })
	}
	requests.Wait()
	if current := load(); current.State != "powering_on" {
		t.Fatalf("VM settled despite missing terminal audit: %+v", current)
	}
	expectKVM(t, kvmRequest(t, first, fixtureKVMAdmin, "PATCH", fixtureVMHostPath, `"3"`, "",
		kvm.HostChange{Action: "rebind", Agent: "replacement-agent"}), 409, nil)
	if _, err := db.ExecContext(t.Context(), `ALTER TABLE cmp_kvm_events DROP CONSTRAINT reject_running`); err != nil {
		t.Fatal(err)
	}
	step("running", false)
	current := load()
	if current.Placement != placement.ID || current.ID != vm.ID || current.MAC != vm.MAC || current.Address != vm.Address ||
		!slices.Equal(daemon.writes, []string{"define", "start", "shutdown", "start"}) {
		t.Fatalf("unexpected VM identity, allocation or libvirt writes: %+v %v", current, daemon.writes)
	}
	var auditCount int
	if err := db.QueryRowContext(t.Context(), `SELECT count(*) FROM cmp_kvm_events
		WHERE placement_id=$1 AND action='vm_power_on'`, placement.ID).Scan(&auditCount); err != nil || auditCount != 1 {
		t.Fatalf("expected one start dispatch audit: %d %v", auditCount, err)
	}
}
