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

const processorSiteID = "10101010-2121-4343-8282-545454545454"
const processorSitePath = "/redfish/v1/Systems/processor-host"
const processorAssetFilter = "kind=bare-metal&account=processor-bmc&region=rack"

func TestAcceptanceRedfishProcessorSnapshots(t *testing.T) {
	var phase atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Error("processor scan issued a write")
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		body := processorSiteFixture(r.URL.Path, phase.Load())
		if body == "" {
			t.Errorf("unexpected Redfish resource %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(server.Close)
	db, api := setupBillingSummary(t)
	const ref = "fixture/redfish-processor"
	const accountPath = projectBudgetRoot + "/cloud-accounts"
	profile := cloud.RedfishProfile{Ref: ref, CredentialRevision: 2, Config: redfish.Config{
		Endpoint: server.URL, Site: "rack", UUID: powerBMC, User: "processor-reader", Password: "fixture-private-processor-password",
		InventoryProcessors: true, CAPEM: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})),
	}}
	path := filepath.Join(t.TempDir(), "site.json")
	saveWorkloadProfile(t, path, profile)
	scheduleResponse(t, api, http.MethodPost, accountPath, summaryAdmin, "", `{"id":"processor-bmc","provider":"redfish","credential_ref":"`+ref+`"}`, http.StatusCreated)
	for _, args := range [][]string{{"verify-redfish", "tenant", "processor-bmc"}, {"scan-redfish", "tenant", "processor-bmc", "rack", "bare-metal"}} {
		if err := cloud.RunRedfish(t.Context(), db, args, path, nil); err != nil {
			t.Fatal(err)
		}
	}
	read := func(project string) []inventory.Asset {
		t.Helper()
		base := strings.Replace(projectBudgetRoot, "/finance", "/"+project, 1)
		response := scheduleResponse(t, api, http.MethodGet, base+"/assets?"+processorAssetFilter, summaryAdmin, "", "", http.StatusOK)
		body := response.Body.String()
		for _, private := range []string{"fixture-private-processor-password", "private-processor-serial", "private-processor-id", "/redfish/v1/"} {
			if strings.Contains(body, private) {
				t.Fatal("processor inventory exposed private Redfish metadata")
			}
		}
		var result inventory.Assets
		testsupport.DecodeProjectData(t, response, &result)
		return result.Items
	}
	check := func(health string, slot string) {
		t.Helper()
		items := read("finance")
		if len(items) != 1 || items[0].ID != processorSiteID || !matchesProcessorSnapshot(items[0].BareMetal, health, slot) {
			t.Fatalf("unexpected processor snapshot for %s at slot %s: %+v", health, slot, items)
		}
	}
	check("critical", "CPU 2")
	if len(read("shared")) != 0 {
		t.Fatal("processor inventory crossed project boundaries")
	}
	phase.Store(1)
	plan := decodeSchedule(t, scheduleResponse(t, api, http.MethodPost, accountPath+"/processor-bmc/inventory-schedules", summaryAdmin, "",
		`{"kind":"bare-metal","region":"rack","interval_seconds":60,"enabled":true}`, http.StatusCreated))
	stop, wait := runManagedSchedule(t, db, cloud.InventoryScheduleExecutor(db, map[string]string{ref: path}, nil))
	t.Cleanup(func() { stop(); wait() })
	waitSiteScheduleOutcome(t, db, plan.ID, "success")
	check("warning", "CPU 3")
	var changes inventory.Changes
	testsupport.DecodeProjectData(t, scheduleResponse(t, api, http.MethodGet, projectBudgetRoot+"/assets/changes?"+processorAssetFilter,
		summaryViewer, "", "", http.StatusOK), &changes)
	if !slices.ContainsFunc(changes.Items, func(change inventory.Change) bool {
		return change.AssetID == processorSiteID && change.Action == "changed" && matchesProcessorSnapshot(change.PreviousBareMetal, "critical", "CPU 2") &&
			matchesProcessorSnapshot(change.BareMetal, "warning", "CPU 3")
	}) {
		t.Fatal("slot or health changes did not reach the asset timeline")
	}
	checkProcessorExports(t, api)
	phase.Store(2)
	execBillingSummary(t, db, `UPDATE cmp_inventory_schedules SET next_at=statement_timestamp(),last_outcome=NULL WHERE schedule_id=$1::bigint`, plan.ID)
	waitSiteScheduleOutcome(t, db, plan.ID, "failure")
	check("warning", "CPU 3")
}

func matchesProcessorSnapshot(details *provider.BareMetalDetails, health, socket string) bool {
	if details == nil || details.Processors == nil || details.ProcessorCount == nil || *details.ProcessorCount != 2 {
		return false
	}
	p := details.Processors
	return p.Members == 4 && p.Installed == 2 && p.Absent == 1 && p.Other == 1 && p.Healthy == 1 &&
		p.Warning+p.Critical == 1 && slices.Equal(p.FaultSockets, []provider.BareMetalProcessorFault{{Socket: socket, Health: health}})
}

func processorSiteFixture(path string, phase int32) string {
	const collectionPath = processorSitePath + "/Processors"
	switch path {
	case "/redfish/v1/":
		return `{"UUID":"` + powerBMC + `","Systems":{"@odata.id":"/redfish/v1/Systems"}}`
	case "/redfish/v1/Systems":
		return `{"Members@odata.count":1,"Members":[{"@odata.id":"` + processorSitePath + `"}]}`
	case processorSitePath:
		return fmt.Sprintf(`{"@odata.id":%q,"UUID":%q,"Name":"Processor test rack","SystemType":"Physical","PowerState":"On",
			"ProcessorSummary":{"Count":2},"Processors":{"@odata.id":%q}}`, processorSitePath, processorSiteID, collectionPath)
	case collectionPath:
		return fmt.Sprintf(`{"@odata.id":%q,"@odata.type":"#ProcessorCollection.ProcessorCollection","Members@odata.count":4,
			"Members":[{"@odata.id":%q},{"@odata.id":%q},{"@odata.id":%q},{"@odata.id":%q}]}`,
			collectionPath, collectionPath+"/a", collectionPath+"/b", collectionPath+"/empty", collectionPath+"/gpu")
	case collectionPath + "/a":
		return processorSiteFixtureMember(path, "CPU", "Enabled", "OK", "CPU 1")
	case collectionPath + "/b":
		switch phase {
		case 0:
			return processorSiteFixtureMember(path, "CPU", "UnavailableOffline", "Critical", "CPU 2")
		case 1:
			return processorSiteFixtureMember(path, "CPU", "Degraded", "Warning", "CPU 3")
		default:
			return processorSiteFixtureMember(path, "CPU", "Degraded", "Warning", "CPU 1")
		}
	case collectionPath + "/empty":
		return processorSiteFixtureMember(path, "CPU", "Absent", "", "CPU 4")
	case collectionPath + "/gpu":
		return processorSiteFixtureMember(path, "GPU", "Enabled", "Critical", "GPU 1")
	default:
		return ""
	}
}

func processorSiteFixtureMember(path, processorType, state, health, socket string) string {
	return fmt.Sprintf(`{"@odata.id":%q,"@odata.type":"#Processor.v1_21_0.Processor","Status":{"State":%q,"Health":%q},
		"ProcessorType":%q,"Socket":%q,"SerialNumber":"private-processor-serial","ProcessorId":{"IdentificationRegisters":"private-processor-id"}}`,
		path, state, health, processorType, socket)
}

func checkProcessorExports(t *testing.T, api http.Handler) {
	t.Helper()
	for _, route := range []string{"/assets/export", "/assets/export-large"} {
		base := projectBudgetRoot + route + "?" + processorAssetFilter
		response := scheduleResponse(t, api, http.MethodGet, base+"&include_processors=true", summaryViewer, "", "", http.StatusOK)
		rows, err := csv.NewReader(strings.NewReader(response.Body.String())).ReadAll()
		if err != nil || len(rows) != 2 || len(rows[0]) < 10 || len(rows[1]) != len(rows[0]) || rows[0][len(rows[0])-1] != "cpu_fault_sockets" ||
			!slices.Equal(rows[1][len(rows[1])-10:], []string{"4", "2", "1", "1", "0", "1", "1", "0", "0", "warning:CPU 3"}) {
			t.Fatalf("processor CSV %s did not match the snapshot: %q, %v", route, response.Body.String(), err)
		}
		legacy := scheduleResponse(t, api, http.MethodGet, base, summaryViewer, "", "", http.StatusOK)
		if strings.Contains(legacy.Body.String(), "cpu_fault_sockets") {
			t.Fatal("processor columns changed the base CSV schema")
		}
		scheduleResponse(t, api, http.MethodGet, projectBudgetRoot+route+"?kind=instance&include_processors=true", summaryViewer, "", "", http.StatusBadRequest)
	}
	server := httptest.NewTLSServer(api)
	t.Cleanup(server.Close)
	var body bytes.Buffer
	err := commands.RunAssetsClient(t.Context(), []string{"export", "tenant", "finance", "--kind", "bare-metal", "--account", "processor-bmc", "--include-processors"},
		server.URL, summaryViewer, &body, server.Client().Transport)
	if err != nil || !strings.Contains(body.String(), "cpu_fault_sockets") || !strings.Contains(body.String(), "warning:CPU 3") {
		t.Fatalf("processor CLI export failed: %v", err)
	}
}
