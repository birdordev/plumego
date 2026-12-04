package cloudtest

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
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

func TestAcceptanceRedfishDMTFStorage(t *testing.T) {
	fixture := os.Getenv("CLOUD_MANAGER_TEST_REDFISH_STORAGE_MOCKUP_DIR")
	if fixture == "" {
		t.Skip("no DMTF local storage mockup configured")
	}
	if os.Getenv("CLOUD_MANAGER_TEST_DATABASE_URL") == "" {
		t.Fatal("DMTF storage acceptance requires a PostgreSQL test database")
	}
	const drive = "Chassis/1U/Drives/3F5A8C54207B7233"
	var phase atomic.Int32
	server, _ := serveDMTFDocuments(t, fixture, []string{"", "Systems", "Systems/437XR1138R2",
		"Systems/437XR1138R2/Storage", "Systems/437XR1138R2/Storage/1", "Chassis/1U/Drives/32ADF365C6C1B7BD",
		"Chassis/1U/Drives/35D38F11ACEF7BD3", "Chassis/1U/Drives/3D58ECBC375FD9F2", drive},
		func(path string, body []byte) ([]byte, int) {
			if path != "/redfish/v1/"+drive {
				return body, http.StatusOK
			}
			switch phase.Load() {
			case 0:
				return body, http.StatusOK
			case 1:
				var changed map[string]json.RawMessage
				err := json.Unmarshal(body, &changed)
				if err != nil {
					t.Error(err)
					return nil, http.StatusInternalServerError
				}
				changed["Status"] = json.RawMessage(`{"State":"Enabled","Health":"Critical"}`)
				output, err := json.Marshal(changed)
				if err != nil {
					t.Error(err)
					return nil, http.StatusInternalServerError
				}
				return output, http.StatusOK
			default:
				return nil, http.StatusTooManyRequests
			}
		})
	db, api := setupBillingSummary(t)
	const ref = "fixture/redfish-storage"
	const createAccount = projectBudgetRoot + "/cloud-accounts"
	const assetFilter = "kind=bare-metal&account=storage-bmc&region=rackmount"
	profile := cloud.RedfishProfile{Ref: ref, CredentialRevision: 2, Config: redfish.Config{
		Endpoint: server.URL, Site: "rackmount", UUID: dmtfRackmountService,
		User: dmtfMockupUsername, Password: dmtfMockupPassword, InventoryStorage: true,
		CAPEM:            string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})),
		EndpointNetworks: []string{"127.0.0.1/32", "::1/128"},
	}}
	path := filepath.Join(t.TempDir(), "site.json")
	saveWorkloadProfile(t, path, profile)
	scheduleResponse(t, api, http.MethodPost, createAccount, summaryAdmin, "",
		`{"id":"storage-bmc","provider":"redfish","credential_ref":"`+ref+`"}`, http.StatusCreated)
	for _, args := range [][]string{{"verify-redfish", "tenant", "storage-bmc"}, {"scan-redfish", "tenant", "storage-bmc", "rackmount", "bare-metal"}} {
		if err := cloud.RunRedfish(t.Context(), db, args, path, nil); err != nil {
			t.Fatal(err)
		}
	}
	read := func(project string) []inventory.Asset {
		t.Helper()
		path := strings.Replace(projectBudgetRoot, "/finance", "/"+project, 1) + "/assets?" + assetFilter
		response := scheduleResponse(t, api, http.MethodGet, path, summaryAdmin, "", "", http.StatusOK)
		for _, private := range []string{"3F5A8C54207B7233", "/redfish/", dmtfMockupUsername, dmtfMockupPassword} {
			if strings.Contains(response.Body.String(), private) {
				t.Fatal("storage inventory exposed a private resource path or transport detail")
			}
		}
		var payload inventory.Assets
		testsupport.DecodeProjectData(t, response, &payload)
		return payload.Items
	}
	check := func(wantCritical int) {
		t.Helper()
		items := read("finance")
		if len(items) != 1 || items[0].ID != dmtfRackmountSystem || items[0].BareMetal == nil {
			t.Fatal("missing official bare-metal system")
		}
		storage := items[0].BareMetal.Storage
		if storage == nil || storage.SubsystemCount != 1 || storage.DriveCount != 4 ||
			storage.HealthyDrives != 4-wantCritical || storage.WarningDrives != 0 || storage.CriticalDrives != wantCritical ||
			storage.RawCapacityBytes == nil || *storage.RawCapacityBytes != 3598108000256 {
			t.Fatalf("unexpected physical drive summary: %+v", storage)
		}
	}
	check(0)
	if len(read("shared")) != 0 {
		t.Fatal("a different project received the physical drive summary")
	}
	phase.Store(1)
	schedule := decodeSchedule(t, scheduleResponse(t, api, http.MethodPost, createAccount+"/storage-bmc/inventory-schedules", summaryAdmin, "",
		`{"kind":"bare-metal","region":"rackmount","interval_seconds":60,"enabled":true}`, http.StatusCreated))
	stop, wait := runManagedSchedule(t, db, cloud.InventoryScheduleExecutor(db, map[string]string{ref: path}, nil))
	t.Cleanup(func() { stop(); wait() })
	waitSiteScheduleOutcome(t, db, schedule.ID, "success")
	check(1)
	var changes inventory.Changes
	testsupport.DecodeProjectData(t, scheduleResponse(t, api, http.MethodGet, projectBudgetRoot+"/assets/changes?"+assetFilter,
		summaryAdmin, "", "", http.StatusOK), &changes)
	if !slices.ContainsFunc(changes.Items, func(change inventory.Change) bool {
		return change.AssetID == dmtfRackmountSystem && hasStorageCritical(change.PreviousBareMetal, 0) && hasStorageCritical(change.BareMetal, 1)
	}) {
		t.Fatal("drive health changes did not reach asset history")
	}
	for _, route := range []string{"/assets/export", "/assets/export-large"} {
		response := scheduleResponse(t, api, http.MethodGet, projectBudgetRoot+route+"?"+assetFilter+"&include_storage=true",
			summaryViewer, "", "", http.StatusOK)
		rows, err := csv.NewReader(strings.NewReader(response.Body.String())).ReadAll()
		if err != nil || len(rows) != 2 || len(rows[0]) < 6 || len(rows[1]) != len(rows[0]) ||
			!slices.Equal(rows[0][len(rows[0])-6:], []string{"storage_subsystem_count", "drive_count", "healthy_drives", "warning_drives", "critical_drives", "raw_capacity_bytes"}) ||
			!slices.Equal(rows[1][len(rows[1])-6:], []string{"1", "4", "3", "0", "1", "3598108000256"}) {
			t.Fatalf("storage CSV did not preserve the exact values: %v", err)
		}
	}
	scheduleResponse(t, api, http.MethodGet, projectBudgetRoot+"/assets/export?kind=instance&include_storage=true",
		summaryViewer, "", "", http.StatusBadRequest)
	apiServer := httptest.NewTLSServer(api)
	t.Cleanup(apiServer.Close)
	var out bytes.Buffer
	err := commands.RunAssetsClient(t.Context(), []string{"export", "tenant", "finance", "--kind", "bare-metal",
		"--account", "storage-bmc", "--include-storage"}, apiServer.URL, summaryViewer, &out, apiServer.Client().Transport)
	if err != nil || !strings.Contains(out.String(), "raw_capacity_bytes") || !strings.Contains(out.String(), "3598108000256") {
		t.Fatalf("storage CLI export lost exact capacity: %v", err)
	}
	phase.Store(2)
	execBillingSummary(t, db, `UPDATE cmp_inventory_schedules SET next_at=statement_timestamp(),last_outcome=NULL WHERE schedule_id=$1::bigint`, schedule.ID)
	waitSiteScheduleOutcome(t, db, schedule.ID, "throttled")
	check(1)
}

func hasStorageCritical(details *provider.BareMetalDetails, want int) bool {
	return details != nil && details.Storage != nil && details.Storage.CriticalDrives == want
}
