package kvmtest

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	kvmapp "with-cloud-manager/app/kvm"
	"with-cloud-manager/internal/kvm"
)

func kvmMaintenanceFixture(t *testing.T, handler http.Handler, host string) kvm.HostMaintenance {
	t.Helper()
	response := kvmRequest(t, handler, fixtureKVMOperator, http.MethodGet, host+"/maintenance-readiness", "", "", nil)
	var result kvm.HostMaintenance
	expectKVM(t, response, http.StatusOK, &result)
	if response.Header().Get("Cache-Control") != "no-store" || result.CheckedAt.IsZero() {
		t.Fatalf("unexpected maintenance response: %+v", result)
	}
	return result
}

func TestAcceptanceKVMHostMaintenance(t *testing.T) {
	db, first, second := prepareKVM(t)
	host := fixtureKVMSite + "/hosts/host-one"
	path := host + "/maintenance-readiness"
	get := func() kvm.HostMaintenance {
		t.Helper()
		return kvmMaintenanceFixture(t, second, host)
	}
	call := func(token, method, target, match, key string, body any, want int) {
		t.Helper()
		expectKVM(t, kvmRequest(t, first, token, method, target, match, key, body), want, nil)
	}
	call(fixtureKVMAdmin, "POST", fixtureKVMSite+"/hosts", "", "", fixtureKVMHost(), 201)
	report := fixtureKVMReport()
	report.Inventory = &kvm.CapacityInventory{HostRevision: 1, Domains: []string{}}
	call(fixtureKVMAgent, "PUT", host+"/capacity", "", "", report, 200)
	if state := get(); state.Ready || state.Draining || state.EmptyInventoryAt != nil {
		t.Fatalf("host admitted without drain: %+v", state)
	}
	var placement kvm.Placement
	expectKVM(t, kvmRequest(t, first, fixtureKVMOperator, "POST", fixtureKVMSite+"/placements", "", "maintenance-hold", fixtureKVMPlacement()), 201, &placement)
	call(fixtureKVMAdmin, "PATCH", host, `"1"`, "", kvm.HostChange{Action: "drain"}, 200)
	call(fixtureKVMGuest, "GET", path, "", "", nil, 403)
	call(fixtureKVMGuest, "GET", strings.Replace(path, "/lab/", "/elsewhere/", 1), "", "", nil, 403)
	call(fixtureKVMAdmin, "GET", strings.Replace(path, "/compute/", "/other/", 1), "", "", nil, 403)
	report.Sequence++
	call(fixtureKVMAgent, "PUT", host+"/capacity", "", "", report, 412)
	if state := get(); state.Ready || !state.Draining || state.EmptyInventoryAt != nil || state.OpenPlacements != 1 {
		t.Fatalf("drain treated as readiness: %+v", state)
	}
	server := httptest.NewTLSServer(first)
	t.Cleanup(server.Close)
	target, err := url.Parse(server.URL + host)
	if err != nil {
		t.Fatal(err)
	}
	observe := func(domains string) {
		t.Helper()
		limits := strings.NewReader(`{"vcpu":4,"memory_mib":4096,"disk_mib":16384}`)
		if err := kvmapp.ObserveKVMHost(t.Context(), target, "host-one", "1", fixtureKVMAgent, limits, &bytes.Buffer{},
			server.Client().Transport, fixtureKVMProbe(t, fixtureKVMUUID, domains, 64_000)); err != nil {
			t.Fatal(err)
		}
	}
	observe("")
	if state := get(); state.Ready || state.EmptyInventoryAt == nil || state.OpenPlacements != 1 {
		t.Fatalf("empty agent report overrode existing reservation: %+v", state)
	}
	call(fixtureKVMOperator, "POST", fixtureKVMSite+"/placements", "", "during-maintenance", fixtureKVMPlacement(), 409)
	call(fixtureKVMOperator, "DELETE", fixtureKVMSite+"/placements/"+placement.ID, "", "", nil, 200)
	var output bytes.Buffer
	args := []string{"get-host-maintenance", "lab", "compute", "site-a", "host-one"}
	if err := kvmapp.RunKVMClient(t.Context(), args, server.URL, fixtureKVMOperator, nil, &output, server.Client().Transport); err != nil {
		t.Fatal(err)
	}
	var ready kvm.HostMaintenance
	if err := json.Unmarshal(output.Bytes(), &ready); err != nil || !ready.Ready || ready.Revision != 2 || ready.EmptyInventoryAt == nil {
		t.Fatalf("CLI did not expose readiness: %+v %v", ready, err)
	}
	observe("b0113615-a49b-426a-9160-5742d69004ef\n")
	assertNoEvidence := func() {
		t.Helper()
		if state := get(); state.Ready || state.EmptyInventoryAt != nil {
			t.Fatalf("invalid or stale observation counted: %+v", state)
		}
	}
	update := func(query string) {
		t.Helper()
		if _, err := db.ExecContext(t.Context(), query); err != nil {
			t.Fatal(err)
		}
	}
	assertNoEvidence()
	observe("")
	update(`UPDATE cmp_kvm_hosts SET reported_at=statement_timestamp()-interval '91 seconds'`)
	assertNoEvidence()
	observe("")
	update(`UPDATE cmp_kvm_hosts SET sequence=sequence+1`)
	assertNoEvidence()
	observe("")
	call(fixtureKVMAdmin, "PATCH", host, `"2"`, "", kvm.HostChange{Action: "resume"}, 200)
	call(fixtureKVMAdmin, "PATCH", host, `"3"`, "", kvm.HostChange{Action: "drain"}, 200)
	assertNoEvidence()
	observe("")
	if state := get(); !state.Ready || state.Revision != 4 {
		t.Fatalf("new drain could not establish fresh evidence: %+v", state)
	}
	update(`UPDATE cmp_memberships SET active=false WHERE (tenant_id,project_id,principal_id)=('lab','compute','host-one-agent')`)
	assertNoEvidence()
}
