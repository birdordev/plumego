//go:build linux || darwin

package kvmtest

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"

	kvmapp "with-cloud-manager/app/kvm"
	"with-cloud-manager/internal/kvm"
)

type placementGroupHost struct {
	id, uuid, domain string
}

func registerPlacementGroupHost(t *testing.T, db *sql.DB, app http.Handler, project, site string, host placementGroupHost) {
	t.Helper()
	agent, token := host.id+"-agent", "fixture-kvm-placement-groups-"+host.uuid
	hash := sha256.Sum256([]byte(token))
	for _, stmt := range []struct {
		query string
		args  []any
	}{
		{`INSERT INTO cmp_principals (tenant_id,principal_id,kind,issuer,subject) VALUES ('lab',$1,'service','kvm-group-test',$1)`, []any{agent}},
		{`INSERT INTO cmp_memberships (tenant_id,project_id,principal_id,role) VALUES ('lab',$1,$2,'viewer')`, []any{project, agent}},
		{`INSERT INTO cmp_service_tokens (tenant_id,principal_id,token_hash,expires_at) VALUES ('lab',$1,$2,now()+interval '15 minutes')`, []any{agent, hash[:]}},
	} {
		if _, err := db.ExecContext(t.Context(), stmt.query, stmt.args...); err != nil {
			t.Fatal(err)
		}
	}
	spec, report := fixtureKVMHost(), fixtureKVMReport()
	spec.ID, spec.UUID, spec.Agent, spec.FailureDomain = host.id, host.uuid, agent, host.domain
	report.UUID = host.uuid
	expectKVM(t, kvmRequest(t, app, fixtureKVMAdmin, "POST", site+"/hosts", "", "", spec), 201, nil)
	expectKVM(t, kvmRequest(t, app, token, "PUT", site+"/hosts/"+host.id+"/capacity", "", "", report), 200, nil)
}

func TestAcceptanceKVMPlacementGroups(t *testing.T) {
	db, first, second := prepareKVM(t)
	for _, host := range []placementGroupHost{
		{"host-a", "feaa8a19-4765-4bb4-a383-3a1011ba0001", "rack-1"},
		{"host-b", "feaa8a19-4765-4bb4-a383-3a1011ba0002", "rack-1"},
		{"host-c", "feaa8a19-4765-4bb4-a383-3a1011ba0003", "rack-2"},
	} {
		registerPlacementGroupHost(t, db, first, "compute", fixtureKVMSite, host)
	}
	reserve := func(handler http.Handler, key string, input kvm.PlacementInput) *httptest.ResponseRecorder {
		t.Helper()
		return kvmRequest(t, handler, fixtureKVMOperator, "POST", fixtureVMPlacementPath, "", key, input)
	}
	affinity := fixtureKVMPlacement()
	affinity.Group = &kvm.PlacementGroup{ID: "service-a", Policy: "affinity"}
	affinity.RequiredHost = "host-b"
	var firstHold, sameHost kvm.Placement
	expectKVM(t, reserve(first, "affinity-seed", affinity), 201, &firstHold)
	affinity.RequiredHost = ""
	expectKVM(t, reserve(second, "affinity-next", affinity), 201, &sameHost)
	if firstHold.Host != "host-b" || sameHost.Host != firstHold.Host || sameHost.Group != *affinity.Group {
		t.Fatalf("same-host affinity was lost: %+v %+v", firstHold, sameHost)
	}
	verifyPlacementGroupCLIReplay(t, second, affinity, sameHost)
	affinity.RequiredHost = "host-a"
	expectKVM(t, reserve(second, "affinity-wrong-host", affinity), 409, nil)
	affinity.RequiredHost = "host-b"
	affinity.Group.Policy = "anti-affinity"
	expectKVM(t, reserve(first, "affinity-seed", affinity), 409, nil)
	expectKVM(t, reserve(first, "policy-mismatch", affinity), 409, nil)
	affinity.Group.Policy = "unknown"
	expectKVM(t, reserve(second, "unknown-policy", affinity), 400, nil)

	anti := fixtureKVMPlacement()
	anti.Group = &kvm.PlacementGroup{ID: "service-b", Policy: "anti-affinity"}
	var wg sync.WaitGroup
	start := make(chan struct{})
	var replies [2]*httptest.ResponseRecorder
	for i, api := range []http.Handler{first, second} {
		input := anti
		input.RequiredHost = []string{"host-a", "host-b"}[i]
		wg.Go(func() {
			<-start
			replies[i] = reserve(api, "anti-race-"+strconv.Itoa(i), input)
		})
	}
	close(start)
	wg.Wait()
	winner := 0
	if replies[1].Code == 201 {
		winner = 1
	}
	var occupied, differentRack kvm.Placement
	expectKVM(t, replies[winner], 201, &occupied)
	expectKVM(t, replies[1-winner], 409, nil)
	expectKVM(t, reserve(first, "anti-next", anti), 201, &differentRack)
	if differentRack.Host != "host-c" {
		t.Fatalf("second reservation used occupied failure domain: %+v", differentRack)
	}
	if _, err := db.ExecContext(t.Context(), `UPDATE cmp_kvm_placements SET created_at=now()-interval '2 minutes',
		expires_at=now()-interval '1 minute' WHERE placement_id=$1`, occupied.ID); err != nil {
		t.Fatal(err)
	}
	anti.RequiredHost = []string{"host-b", "host-a"}[winner]
	expectKVM(t, reserve(second, "anti-after-expiry", anti), 201, nil)
	var expired bool
	if err := db.QueryRowContext(t.Context(), "SELECT expired_at IS NOT NULL FROM cmp_kvm_placements WHERE placement_id=$1",
		occupied.ID).Scan(&expired); err != nil || !expired {
		t.Fatalf("lost durable expiry before reusing failure domain: %v, %v", expired, err)
	}

	const other = "/v1/tenants/lab/projects/other/kvm/sites/site-a"
	registerPlacementGroupHost(t, db, first, "other", other, placementGroupHost{
		"other-host", "feaa8a19-4765-4bb4-a383-3a1011ba0004", "rack-1",
	})
	affinity.RequiredHost, affinity.Group.Policy = "", "anti-affinity"
	expectKVM(t, kvmRequest(t, second, fixtureKVMOperator, "POST", other+"/placements", "", "another-project", affinity), 403, nil)
	expectKVM(t, kvmRequest(t, second, fixtureKVMAdmin, "POST", other+"/placements", "", "another-project", affinity), 201, nil)
}

func verifyPlacementGroupCLIReplay(t *testing.T, handler http.Handler, input kvm.PlacementInput, hold kvm.Placement) {
	t.Helper()
	server := httptest.NewTLSServer(handler)
	defer server.Close()
	data, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	args := []string{"reserve", "lab", "compute", "site-a", "affinity-next"}
	if err := kvmapp.RunKVMClient(t.Context(), args, server.URL, fixtureKVMOperator, bytes.NewReader(data), &output, server.Client().Transport); err != nil {
		t.Fatal(err)
	}
	var replay kvm.Placement
	if err := json.Unmarshal(output.Bytes(), &replay); err != nil || replay.ID != hold.ID || replay.Group != hold.Group {
		t.Fatalf("CLI replay lost reservation binding: %s, %v", output.String(), err)
	}
}

func TestAcceptanceKVMPlacementGroupLiveMigration(t *testing.T) {
	group := &kvm.PlacementGroup{ID: "running-service", Policy: "affinity"}
	_, first, second, storage, vm := prepareLiveMigrationWithGroup(t, group)
	if vm.Group != *group {
		t.Fatalf("bound VM lost group: %+v", vm)
	}
	peer := sharedStoragePlacement(storage.ID, vm.Host, 1)
	peer.Group = group
	var held kvm.Placement
	expectKVM(t, kvmRequest(t, first, fixtureKVMOperator, "POST", fixtureVMPlacementPath, "", "affinity-peer", peer), 201, &held)
	path := fixtureVMSitePath + "/" + vm.ID + "/live-migrations"
	input := kvm.LiveMigrationInput{ID: testLiveMigrationID, Target: fixtureMigrationHost}
	revision := strconv.Quote(strconv.FormatInt(vm.Revision, 10))
	targets := func() []kvm.LiveMigrationTarget {
		t.Helper()
		var result kvm.InventoryPage[kvm.LiveMigrationTarget]
		expectKVM(t, kvmRequest(t, first, fixtureKVMAdmin, "GET", fixtureVMSitePath+"/"+vm.ID+"/live-migration-targets", "", "", nil), 200, &result)
		return result.Items
	}
	if len(targets()) != 0 {
		t.Fatal("live migration preview offered a host outside the affinity group")
	}
	expectKVM(t, kvmRequest(t, first, fixtureKVMAdmin, "POST", path, revision, "", input), 202, nil)
	review := func(decision string, want int) {
		t.Helper()
		expectKVM(t, kvmRequest(t, second, fixtureKVMReviewer, "POST", path+"/"+input.ID+"/review", revision, "", kvm.VMReview{Decision: decision}), want, nil)
	}
	review("approve", 409)
	expectKVM(t, kvmRequest(t, first, fixtureKVMOperator, "DELETE", fixtureVMPlacementPath+"/"+held.ID, "", "", nil), 200, nil)
	if items := targets(); len(items) != 1 || items[0].ID != input.Target {
		t.Fatalf("newly unblocked host missing from migration preview: %+v", items)
	}
	review("approve", 200)
	review("approve", 200)
	expectKVM(t, kvmRequest(t, first, fixtureKVMOperator, "POST", fixtureVMPlacementPath, "", "affinity-move", peer), 409, nil)
	review("reject", 200)
	expectKVM(t, kvmRequest(t, first, fixtureKVMOperator, "POST", fixtureVMPlacementPath, "", "affinity-move", peer), 201, nil)
}
