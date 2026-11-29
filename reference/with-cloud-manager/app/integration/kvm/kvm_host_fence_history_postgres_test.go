package kvmtest

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"with-cloud-manager/app/commands"
	kvmapp "with-cloud-manager/app/kvm"
	"with-cloud-manager/internal/kvm"
)

func TestAcceptanceKVMHostFenceHistoryPagination(t *testing.T) {
	db, first, second := prepareKVM(t)
	const path = fixtureVMHostPath + "/fence"
	expectKVM(t, kvmRequest(t, first, fixtureKVMAdmin, "POST", fixtureKVMSite+"/hosts", "", "", fixtureKVMHost()), 201, nil)
	get := func(replica http.Handler, query string) kvm.HostFenceHistory {
		t.Helper()
		var history kvm.HostFenceHistory
		expectKVM(t, kvmRequest(t, replica, fixtureKVMAgent, "GET", path+query, "", "", nil), 200, &history)
		return history
	}
	if empty := get(first, ""); empty.Events == nil || len(empty.Events) != 0 || empty.Next != "" || empty.SnapshotRevision != 1 {
		t.Fatalf("incorrect empty history: %+v", empty)
	}
	revision := int64(1)
	change := func(replica http.Handler, actor, action, evidence, replacement string) {
		t.Helper()
		match := strconv.Quote(strconv.FormatInt(revision, 10))
		expectKVM(t, kvmRequest(t, replica, actor, "POST", path, match, "", kvm.HostFenceChange{
			Action: action, UUID: fixtureKVMUUID, EvidenceSHA256: evidence, ReplacementAgent: replacement,
		}), 200, nil)
		revision++
	}
	isolation := []byte("site-a host-one isolation fixture")
	rejoin := []byte("site-a host-one rejoin inspection fixture")
	isolationSHA := fmt.Sprintf("%x", sha256.Sum256(isolation))
	rejoinSHA := fmt.Sprintf("%x", sha256.Sum256(rejoin))
	change(first, fixtureKVMAdmin, "request", "", "")
	change(second, fixtureKVMReviewer, "confirm", isolationSHA, "")
	for range 10 {
		change(first, fixtureKVMAdmin, "request-rejoin", strings.Repeat("b", 64), "replacement-agent")
		change(second, fixtureKVMReviewer, "reject-rejoin", "", "")
	}
	baseline := get(second, "?limit=100")
	head := get(first, "")
	if len(baseline.Events) != 22 || len(head.Events) != 20 || head.Next == "" || baseline.Next != "" ||
		head.SnapshotRevision != revision || !slices.Equal(head.Events, baseline.Events[:20]) {
		t.Fatalf("incorrect initial history page: baseline=%d, head=%+v", len(baseline.Events), head)
	}
	for i, event := range baseline.Events {
		if event.Revision != revision-int64(i) {
			t.Fatalf("unexpected event order at %d: %+v", i, event)
		}
	}
	small := get(first, "?limit=7")
	change(second, fixtureKVMAdmin, "request-rejoin", rejoinSHA, "replacement-agent")
	change(first, fixtureKVMReviewer, "approve-rejoin", "", "")
	verifyHostFenceArchive(t, second, revision, isolation, rejoin)
	tail := readKVMFenceHistoryCLIPage(t, second, head.Next)
	if tail.Host.Revision != revision || tail.Host.Generation != 3 || tail.SnapshotRevision != head.SnapshotRevision ||
		tail.Next != "" || !slices.Equal(tail.Events, baseline.Events[20:]) {
		t.Fatalf("wrong continuation after the host rejoined: %+v", tail)
	}
	for start := 0; start < len(baseline.Events); start += 7 {
		end := min(start+7, len(baseline.Events))
		if small.SnapshotRevision != head.SnapshotRevision || !slices.Equal(small.Events, baseline.Events[start:end]) ||
			(small.Next != "") != (end < len(baseline.Events)) {
			t.Fatalf("wrong event range for revisions %d to %d: %+v", baseline.Events[start].Revision, baseline.Events[end-1].Revision, small)
		}
		if small.Next != "" {
			small = get(second, "?"+url.Values{"after": {small.Next}, "limit": {"7"}}.Encode())
		}
	}
	current := get(second, "?limit=1")
	if len(current.Events) != 1 || current.Events[0].Action != "approve-rejoin" || current.SnapshotRevision != revision || current.Next == "" {
		t.Fatalf("a new snapshot missed the rejoin: %+v", current)
	}
	for _, invalid := range []string{"?limit=0", "?limit=101", "?limit=2&limit=4", "?after=", "?after=invalid", "?page=2"} {
		expectKVM(t, kvmRequest(t, second, fixtureKVMOperator, "GET", path+invalid, "", "", nil), 400, nil)
	}
	query := "?" + url.Values{"after": {head.Next}}.Encode()
	expectKVM(t, kvmRequest(t, first, fixtureKVMGuest, "GET", path+query, "", "", nil), 403, nil)

	other := fixtureKVMHost()
	other.ID = "host-two"
	other.Agent = "host-one-agent"
	other.UUID = "feaa8a19-4765-4bb4-a383-3a1011ba0002"
	const otherSite = fixtureKVMProject + "/sites/site-b"
	expectKVM(t, kvmRequest(t, first, fixtureKVMAdmin, "POST", otherSite+"/hosts", "", "", other), 201, nil)
	if _, err := db.ExecContext(t.Context(), `UPDATE cmp_kvm_hosts SET revision=$1
		WHERE (tenant_id,project_id,site_id,host_id)=('lab','compute','site-b','host-two')`, revision); err != nil {
		t.Fatal(err)
	}
	otherPath := otherSite + "/hosts/host-two/fence"
	expectKVM(t, kvmRequest(t, second, fixtureKVMOperator, "GET", otherPath, "", "", nil), 200, nil)
	expectKVM(t, kvmRequest(t, second, fixtureKVMOperator, "GET", otherPath+query, "", "", nil), 412, nil)
}

func verifyHostFenceArchive(t *testing.T, handler http.Handler, approval int64, isolation, rejoin []byte) {
	t.Helper()
	api := httptest.NewTLSServer(handler)
	defer api.Close()
	dir := t.TempDir()
	for name, proof := range map[string][]byte{"isolation.log": isolation, "rejoin.log": rejoin} {
		if err := os.WriteFile(filepath.Join(dir, name), proof, 0600); err != nil {
			t.Fatal(err)
		}
	}
	args := []string{"verify-host-fence-evidence", "lab", "compute", "site-a", "host-one",
		"--host-uuid", fixtureKVMUUID, "--fence-revision", "3", "--rejoin-revision", strconv.FormatInt(approval, 10),
		"--artifacts", dir, "--isolation", "isolation.log", "--rejoin", "rejoin.log"}
	var output bytes.Buffer
	if err := commands.RunOperationsClient(t.Context(), args, api.URL, fixtureKVMAgent, nil, &output, api.Client().Transport); err != nil {
		t.Fatal(err)
	}
	var report struct {
		HostUUID       string             `json:"host_uuid"`
		Confirmation   kvm.HostFenceEvent `json:"confirmation"`
		RejoinRequest  kvm.HostFenceEvent `json:"rejoin_request"`
		RejoinApproval kvm.HostFenceEvent `json:"rejoin_approval"`
	}
	if err := json.Unmarshal(output.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	if report.HostUUID != fixtureKVMUUID || report.Confirmation.Actor != "reviewer" ||
		report.Confirmation.Revision != 3 || report.RejoinRequest.Actor != "administrator" ||
		report.RejoinApproval.Actor != "reviewer" || report.RejoinApproval.Revision != approval {
		t.Fatalf("unexpected evidence report: %+v", report)
	}
	output.Reset()
	if err := commands.RunOperationsClient(t.Context(), args, api.URL, fixtureKVMGuest, nil, &output, api.Client().Transport); err == nil ||
		!strings.Contains(err.Error(), "HTTP 403") || output.Len() != 0 {
		t.Fatalf("unexpected result for credentials from another tenant: %v", err)
	}
}

func readKVMFenceHistoryCLIPage(t *testing.T, handler http.Handler, after string) kvm.HostFenceHistory {
	t.Helper()
	api := httptest.NewTLSServer(handler)
	defer api.Close()
	var output bytes.Buffer
	args := []string{"get-host-fence", "lab", "compute", "site-a", "host-one", after}
	if err := kvmapp.RunKVMClient(t.Context(), args, api.URL, fixtureKVMOperator, nil, &output, api.Client().Transport); err != nil {
		t.Fatal(err)
	}
	var page kvm.HostFenceHistory
	if err := json.Unmarshal(output.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	return page
}
