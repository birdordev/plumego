package kvmtest

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	kvmapp "with-cloud-manager/app/kvm"
	"with-cloud-manager/internal/kvm"
)

func TestAcceptanceKVMVMHistory(t *testing.T) {
	_, first, second, placement, vm := prepareKVMVM(t)
	vm = approveKVMVM(t, first, vm, 200)
	path := fixtureVMSitePath + "/" + vm.ID
	var page kvm.VMHistory
	expectKVM(t, kvmRequest(t, first, fixtureKVMGuest, "GET", path+"/history", "", "", nil), 403, nil)
	for _, query := range []string{"after=broken", "limit=0", "limit=101", "limit=1&limit=2", "extra=value"} {
		expectKVM(t, kvmRequest(t, first, fixtureKVMOperator, "GET", path+"/history?"+query, "", "", nil), 400, nil)
	}
	firstPage := kvmRequest(t, first, fixtureKVMOperator, "GET", path+"/history?limit=1", "", "", nil)
	expectKVM(t, firstPage, 200, &page)
	if page.VM != vm.ID || page.SnapshotRevision != 2 || page.Next == "" || len(page.Events) != 1 ||
		page.Events[0].Revision != 2 || page.Events[0].Action != "vm_approve" || page.Events[0].Actor != "reviewer" ||
		page.Events[0].Placement != placement.ID || page.Events[0].State != "queued" ||
		!strings.Contains(firstPage.Body.String(), `"snapshot_revision":"2"`) {
		t.Fatalf("unexpected initial history: %+v", page)
	}
	expectKVM(t, kvmRequest(t, second, fixtureKVMReviewer, "POST", path+"/review", `"2"`, "",
		kvm.VMReview{Decision: "reject"}), 200, nil)
	server := httptest.NewTLSServer(second)
	t.Cleanup(server.Close)
	var output bytes.Buffer
	if err := kvmapp.RunKVMClient(t.Context(), []string{"list-vm-history", "lab", "compute", "site-a", vm.ID, page.Next},
		server.URL, fixtureKVMOperator, nil, &output, server.Client().Transport); err != nil {
		t.Fatal(err)
	}
	var older kvm.VMHistory
	if err := json.Unmarshal(output.Bytes(), &older); err != nil || older.VM != vm.ID || older.SnapshotRevision != 2 || older.Next != "" ||
		len(older.Events) != 1 || older.Events[0].Revision != 1 || older.Events[0].Action != "vm_submit" || older.Events[0].Actor != "operator" {
		t.Fatalf("continuation changed after an event committed: %+v %v", older, err)
	}
	expectKVM(t, kvmRequest(t, second, fixtureKVMOperator, "GET", path+"/history", "", "", nil), 200, &page)
	if page.SnapshotRevision != 3 || len(page.Events) != 3 || page.Events[0].Action != "vm_reject" {
		t.Fatalf("new history did not include committed rejection: %+v", page)
	}

	var secondPlacement kvm.Placement
	expectKVM(t, kvmRequest(t, first, fixtureKVMOperator, "POST", fixtureVMPlacementPath,
		"", "history-second-vm", fixtureKVMPlacement()), 201, &secondPlacement)
	var another kvm.VM
	expectKVM(t, kvmRequest(t, second, fixtureKVMOperator, "POST", fixtureVMSitePath, "", "",
		kvm.VMInput{Placement: secondPlacement.ID, Volume: "boot-another"}), 202, &another)
	expectKVM(t, kvmRequest(t, first, fixtureKVMOperator, "GET", path+"/history?limit=1", "", "", nil), 200, &page)
	another = approveKVMVM(t, first, another, 200)
	expectKVM(t, kvmRequest(t, second, fixtureKVMReviewer, "POST", fixtureVMSitePath+"/"+another.ID+"/review", `"2"`, "",
		kvm.VMReview{Decision: "reject"}), 200, nil)
	foreign := fixtureVMSitePath + "/" + another.ID + "/history?after=" + url.QueryEscape(page.Next)
	expectKVM(t, kvmRequest(t, second, fixtureKVMOperator, "GET", foreign, "", "", nil), 412, nil)
}
