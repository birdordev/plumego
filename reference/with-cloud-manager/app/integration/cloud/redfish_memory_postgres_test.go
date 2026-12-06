package cloudtest

import (
	"bytes"
	"encoding/csv"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/redfish"
)

const memorySiteID = "10101010-2121-4343-8282-545454545454"
const memorySitePath = "/redfish/v1/Systems/memory-host"
const memoryAssetFilter = "kind=bare-metal&account=memory-bmc&region=rack"

func TestAcceptanceRedfishMemorySnapshots(t *testing.T) {
	var phase atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Error("memory scan issued a write")
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		body := memorySiteFixture(r.URL.Path, phase.Load())
		if body == "" {
			t.Errorf("unexpected Redfish resource %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(server.Close)
	db, api := setupBillingSummary(t)
	const ref = "fixture/redfish-memory"
	const accountPath = projectBudgetRoot + "/cloud-accounts"
	profile := cloud.RedfishProfile{Ref: ref, CredentialRevision: 2, Config: redfish.Config{
		Endpoint: server.URL, Site: "rack", UUID: powerBMC, User: "memory-reader", Password: "fixture-private-memory-password",
		InventoryMemory: true, CAPEM: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})),
	}}
	path := filepath.Join(t.TempDir(), "site.json")
	saveWorkloadProfile(t, path, profile)
	scheduleResponse(t, api, http.MethodPost, accountPath, summaryAdmin, "", `{"id":"memory-bmc","provider":"redfish","credential_ref":"`+ref+`"}`, http.StatusCreated)
	for _, args := range [][]string{{"verify-redfish", "tenant", "memory-bmc"}, {"scan-redfish", "tenant", "memory-bmc", "rack", "bare-metal"}} {
		if err := cloud.RunRedfish(t.Context(), db, args, path, nil); err != nil {
			t.Fatal(err)
		}
	}
	read := func(project string) []inventory.Asset {
		t.Helper()
		base := strings.Replace(projectBudgetRoot, "/finance", "/"+project, 1)
		response := scheduleResponse(t, api, http.MethodGet, base+"/assets?"+memoryAssetFilter, summaryAdmin, "", "", http.StatusOK)
		body := response.Body.String()
		for _, private := range []string{"fixture-private-memory-password", "private-memory-serial", "private-device-locator", "/redfish/v1/"} {
			if strings.Contains(body, private) {
				t.Fatal("memory inventory exposed private Redfish metadata")
			}
		}
		var result inventory.Assets
		testsupport.DecodeProjectData(t, response, &result)
		return result.Items
	}
	check := func(health string, slot int) {
		t.Helper()
		items := read("finance")
		if len(items) != 1 || items[0].ID != memorySiteID || !matchesMemorySnapshot(items[0].BareMetal, health, slot) {
			t.Fatalf("unexpected memory snapshot for %s at slot %d: %+v", health, slot, items)
		}
	}
	check("critical", 2)
	if len(read("shared")) != 0 {
		t.Fatal("memory inventory crossed project boundaries")
	}
	phase.Store(1)
	plan := decodeSchedule(t, scheduleResponse(t, api, http.MethodPost, accountPath+"/memory-bmc/inventory-schedules", summaryAdmin, "",
		`{"kind":"bare-metal","region":"rack","interval_seconds":60,"enabled":true}`, http.StatusCreated))
	stop, wait := runManagedSchedule(t, db, cloud.InventoryScheduleExecutor(db, map[string]string{ref: path}, nil))
	t.Cleanup(func() { stop(); wait() })
	waitSiteScheduleOutcome(t, db, plan.ID, "success")
	check("warning", 3)
	var changes inventory.Changes
	testsupport.DecodeProjectData(t, scheduleResponse(t, api, http.MethodGet, projectBudgetRoot+"/assets/changes?"+memoryAssetFilter,
		summaryViewer, "", "", http.StatusOK), &changes)
	if !slices.ContainsFunc(changes.Items, func(change inventory.Change) bool {
		return change.AssetID == memorySiteID && change.Action == "changed" && matchesMemorySnapshot(change.PreviousBareMetal, "critical", 2) &&
			matchesMemorySnapshot(change.BareMetal, "warning", 3)
	}) {
		t.Fatal("slot or health changes did not reach the asset timeline")
	}
	checkMemoryExports(t, api)
	phase.Store(2)
	execBillingSummary(t, db, `UPDATE cmp_inventory_schedules SET next_at=statement_timestamp(),last_outcome=NULL WHERE schedule_id=$1::bigint`, plan.ID)
	waitSiteScheduleOutcome(t, db, plan.ID, "failure")
	check("warning", 3)
}

func matchesMemorySnapshot(details *provider.BareMetalDetails, health string, slot int) bool {
	if details == nil || details.Memory == nil {
		return false
	}
	memory := details.Memory
	return details.MemoryGiB != nil && *details.MemoryGiB == 32 && memory.Slots == 3 && memory.Installed == 2 && memory.Absent == 1 &&
		memory.Healthy == 1 && memory.Warning+memory.Critical == 1 && memory.InstalledMiB != nil && *memory.InstalledMiB == 32768 &&
		len(memory.FaultLocations) == 1 && memory.FaultLocations[0].Health == health && memory.FaultLocations[0].Slot == slot
}

func memorySiteFixture(path string, phase int32) string {
	const collectionPath = memorySitePath + "/Memory"
	switch path {
	case "/redfish/v1/":
		return `{"UUID":"` + powerBMC + `","Systems":{"@odata.id":"/redfish/v1/Systems"}}`
	case "/redfish/v1/Systems":
		return `{"Members@odata.count":1,"Members":[{"@odata.id":"` + memorySitePath + `"}]}`
	case memorySitePath:
		return fmt.Sprintf(`{"@odata.id":%q,"UUID":%q,"Name":"Memory test rack","SystemType":"Physical","PowerState":"On",
			"MemorySummary":{"TotalSystemMemoryGiB":32},"Memory":{"@odata.id":%q}}`, memorySitePath, memorySiteID, collectionPath)
	case collectionPath:
		return fmt.Sprintf(`{"@odata.id":%q,"@odata.type":"#MemoryCollection.MemoryCollection","Members@odata.count":3,
			"Members":[{"@odata.id":%q},{"@odata.id":%q},{"@odata.id":%q}]}`, collectionPath, collectionPath+"/a", collectionPath+"/b", collectionPath+"/empty")
	case collectionPath + "/a":
		return memorySiteFixtureModule(path, "Enabled", "OK", 1)
	case collectionPath + "/b":
		switch phase {
		case 0:
			return memorySiteFixtureModule(path, "UnavailableOffline", "Critical", 2)
		case 1:
			return memorySiteFixtureModule(path, "Degraded", "Warning", 3)
		default:
			return memorySiteFixtureModule(path, "Degraded", "Warning", 1)
		}
	case collectionPath + "/empty":
		return memorySiteFixtureModule(path, "Absent", "", 4)
	default:
		return ""
	}
}

func memorySiteFixtureModule(path, state, health string, slot int) string {
	return fmt.Sprintf(`{"@odata.id":%q,"@odata.type":"#Memory.v1_24_0.Memory","Status":{"State":%q,"Health":%q},"CapacityMiB":16384,
		"MemoryLocation":{"Socket":0,"MemoryController":0,"Channel":0,"Slot":%d},"SerialNumber":"private-memory-serial","DeviceLocator":"private-device-locator"}`,
		path, state, health, slot)
}

func checkMemoryExports(t *testing.T, api http.Handler) {
	t.Helper()
	for _, route := range []string{"/assets/export", "/assets/export-large"} {
		base := projectBudgetRoot + route + "?" + memoryAssetFilter
		response := scheduleResponse(t, api, http.MethodGet, base+"&include_memory=true", summaryViewer, "", "", http.StatusOK)
		rows, err := csv.NewReader(strings.NewReader(response.Body.String())).ReadAll()
		if err != nil || len(rows) != 2 || len(rows[0]) < 10 || len(rows[1]) != len(rows[0]) || rows[0][len(rows[0])-1] != "memory_fault_locations" ||
			!slices.Equal(rows[1][len(rows[1])-10:], []string{"3", "2", "1", "0", "1", "1", "0", "0", "32768", "warning:0/0/0/3"}) {
			t.Fatalf("memory CSV %s did not match the snapshot: %q, %v", route, response.Body.String(), err)
		}
		legacy := scheduleResponse(t, api, http.MethodGet, base, summaryViewer, "", "", http.StatusOK)
		if strings.Contains(legacy.Body.String(), "memory_fault_locations") {
			t.Fatal("memory columns changed the base CSV schema")
		}
		scheduleResponse(t, api, http.MethodGet, projectBudgetRoot+route+"?kind=instance&include_memory=true", summaryViewer, "", "", http.StatusBadRequest)
	}
	server := httptest.NewTLSServer(api)
	t.Cleanup(server.Close)
	var body bytes.Buffer
	err := commands.RunAssetsClient(t.Context(), []string{"export", "tenant", "finance", "--kind", "bare-metal", "--account", "memory-bmc", "--include-memory"},
		server.URL, summaryViewer, &body, server.Client().Transport)
	if err != nil || !strings.Contains(body.String(), "memory_fault_locations") || !strings.Contains(body.String(), "warning:0/0/0/3") {
		t.Fatalf("memory CLI export failed: %v", err)
	}
}
