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

func TestAcceptanceRedfishDMTFChassisHealth(t *testing.T) {
	fixture := os.Getenv("CLOUD_MANAGER_TEST_REDFISH_CHASSIS_MOCKUP_DIR")
	if fixture == "" {
		t.Skip("未配置 DMTF 机箱健康样例")
	}
	if os.Getenv("CLOUD_MANAGER_TEST_DATABASE_URL") == "" {
		t.Fatal("DMTF 机箱健康验收需要 PostgreSQL 测试数据库")
	}

	const (
		chassis      = "Chassis/1U"
		thermal      = chassis + "/ThermalSubsystem"
		fans         = thermal + "/Fans"
		changedFan   = fans + "/Bay1"
		power        = chassis + "/PowerSubsystem"
		supplies     = power + "/PowerSupplies"
		legacyMode   = 1
		changedMode  = 2
		throttleMode = 3
	)
	var phase atomic.Int32
	phase.Store(legacyMode)
	server, _ := serveDMTFDocuments(t, fixture,
		[]string{"", "Systems", "Systems/437XR1138R2", chassis, chassis + "/Thermal", chassis + "/Power",
			thermal, fans, changedFan, fans + "/Bay2", fans + "/CPU1", fans + "/CPU2",
			power, supplies, supplies + "/Bay1", supplies + "/Bay2"},
		func(path string, body []byte) ([]byte, int) {
			if path == "/redfish/v1/"+chassis && phase.Load() == legacyMode {
				return editDMTFChassisDocument(t, body, func(document map[string]json.RawMessage) {
					delete(document, "ThermalSubsystem")
					delete(document, "PowerSubsystem")
				}), http.StatusOK
			}
			if path == "/redfish/v1/"+changedFan {
				switch phase.Load() {
				case changedMode:
					return editDMTFChassisDocument(t, body, func(document map[string]json.RawMessage) {
						document["Status"] = json.RawMessage(`{"State":"Enabled","Health":"Critical"}`)
					}), http.StatusOK
				case throttleMode:
					return nil, http.StatusTooManyRequests
				}
			}
			return body, http.StatusOK
		})
	db, api := setupBillingSummary(t)
	const ref = "fixture/redfish-chassis-health"
	const createAccount = projectBudgetRoot + "/cloud-accounts"
	const assetFilter = "kind=bare-metal&account=chassis-bmc&region=rackmount"
	profile := cloud.RedfishProfile{Ref: ref, CredentialRevision: 2, Config: redfish.Config{
		Endpoint: server.URL, Site: "rackmount", UUID: dmtfRackmountService,
		User: dmtfMockupUsername, Password: dmtfMockupPassword, InventoryChassisHealth: true,
		CAPEM:            string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})),
		EndpointNetworks: []string{"127.0.0.1/32", "::1/128"},
	}}
	path := filepath.Join(t.TempDir(), "site.json")
	saveWorkloadProfile(t, path, profile)
	scheduleResponse(t, api, http.MethodPost, createAccount, summaryAdmin, "",
		`{"id":"chassis-bmc","provider":"redfish","credential_ref":"`+ref+`"}`, http.StatusCreated)
	for _, args := range [][]string{{"verify-redfish", "tenant", "chassis-bmc"}, {"scan-redfish", "tenant", "chassis-bmc", "rackmount", "bare-metal"}} {
		if err := cloud.RunRedfish(t.Context(), db, args, path, nil); err != nil {
			t.Fatalf("%s: %v", args[0], err)
		}
	}

	read := func(project, token string) []inventory.Asset {
		t.Helper()
		path := strings.Replace(projectBudgetRoot, "/finance", "/"+project, 1) + "/assets?" + assetFilter
		response := scheduleResponse(t, api, http.MethodGet, path, token, "", "", http.StatusOK)
		assertChassisResponseRedacted(t, response.Body.String())
		var data inventory.Assets
		testsupport.DecodeProjectData(t, response, &data)
		return data.Items
	}
	check := func(total, critical int) {
		t.Helper()
		items := read("finance", summaryViewer)
		if len(items) != 1 || items[0].ID != dmtfRackmountSystem || !matchesDMTFChassisHealth(items[0].BareMetal, total, critical) {
			t.Fatalf("项目机箱摘要应包含 %d 个风扇和 %d 个严重异常", total, critical)
		}
	}
	check(2, 0)
	phase.Store(0)
	if err := cloud.RunRedfish(t.Context(), db, []string{"scan-redfish", "tenant", "chassis-bmc", "rackmount", "bare-metal"}, path, nil); err != nil {
		t.Fatal(err)
	}
	check(4, 0)
	if len(read("shared", summaryAdmin)) != 0 {
		t.Fatal("未授权项目读到了机箱资产摘要")
	}

	phase.Store(changedMode)
	schedule := decodeSchedule(t, scheduleResponse(t, api, http.MethodPost, createAccount+"/chassis-bmc/inventory-schedules", summaryAdmin, "",
		`{"kind":"bare-metal","region":"rackmount","interval_seconds":60,"enabled":true}`, http.StatusCreated))
	stop, wait := runManagedSchedule(t, db, cloud.InventoryScheduleExecutor(db, map[string]string{ref: path}, nil))
	t.Cleanup(func() { stop(); wait() })
	waitSiteScheduleOutcome(t, db, schedule.ID, "success")
	check(4, 1)

	changesResponse := scheduleResponse(t, api, http.MethodGet, projectBudgetRoot+"/assets/changes?"+assetFilter, summaryAdmin, "", "", http.StatusOK)
	assertChassisResponseRedacted(t, changesResponse.Body.String())
	var changes inventory.Changes
	testsupport.DecodeProjectData(t, changesResponse, &changes)
	if !slices.ContainsFunc(changes.Items, func(change inventory.Change) bool {
		return change.AssetID == dmtfRackmountSystem && matchesDMTFChassisHealth(change.PreviousBareMetal, 4, 0) && matchesDMTFChassisHealth(change.BareMetal, 4, 1)
	}) {
		t.Fatal("风扇状态变化未进入资产历史")
	}
	for _, route := range []string{"/assets/export", "/assets/export-large"} {
		target := projectBudgetRoot + route + "?" + assetFilter
		response := scheduleResponse(t, api, http.MethodGet, target+"&include_chassis_health=true", summaryViewer, "", "", http.StatusOK)
		assertChassisHealthCSV(t, response.Body.String())
		legacy := scheduleResponse(t, api, http.MethodGet, target, summaryViewer, "", "", http.StatusOK)
		if strings.Contains(legacy.Body.String(), "chassis_verified") {
			t.Fatal("普通导出增加了未选定的机箱列")
		}
		scheduleResponse(t, api, http.MethodGet, projectBudgetRoot+route+"?kind=instance&include_chassis_health=true",
			summaryViewer, "", "", http.StatusBadRequest)
	}

	apiServer := httptest.NewTLSServer(api)
	t.Cleanup(apiServer.Close)
	var output bytes.Buffer
	args := []string{"export", "tenant", "finance", "--kind", "bare-metal", "--account", "chassis-bmc", "--include-chassis-health"}
	if err := commands.RunAssetsClient(t.Context(), args, apiServer.URL, summaryViewer, &output, apiServer.Client().Transport); err != nil {
		t.Fatal(err)
	}
	assertChassisHealthCSV(t, output.String())

	phase.Store(throttleMode)
	execBillingSummary(t, db, `UPDATE cmp_inventory_schedules SET next_at=statement_timestamp(),last_outcome=NULL WHERE schedule_id=$1::bigint`, schedule.ID)
	waitSiteScheduleOutcome(t, db, schedule.ID, "throttled")
	check(4, 1)
}

func editDMTFChassisDocument(t *testing.T, body []byte, edit func(map[string]json.RawMessage)) []byte {
	t.Helper()
	var document map[string]json.RawMessage
	if err := json.Unmarshal(body, &document); err != nil {
		t.Error(err)
		return nil
	}
	edit(document)
	result, err := json.Marshal(document)
	if err != nil {
		t.Error(err)
		return nil
	}
	return result
}

func matchesDMTFChassisHealth(details *provider.BareMetalDetails, total, critical int) bool {
	if details == nil || details.ChassisHealth == nil {
		return false
	}
	health := details.ChassisHealth
	fans := provider.BareMetalComponentHealth{ReportingChassis: 1, Count: total, Healthy: total - critical, Critical: critical}
	supplies := provider.BareMetalComponentHealth{ReportingChassis: 1, Count: 1, Warning: 1}
	return health.VerifiedChassis == 1 && health.UnverifiedChassis == 0 && health.Fans != nil && *health.Fans == fans &&
		health.PowerSupplies != nil && *health.PowerSupplies == supplies
}

func assertChassisHealthCSV(t *testing.T, content string) {
	t.Helper()
	assertChassisResponseRedacted(t, content)
	headers := []string{"chassis_verified", "chassis_unverified", "fan_reporting_chassis", "fan_count", "fan_healthy", "fan_warning", "fan_critical", "fan_unknown",
		"power_supply_reporting_chassis", "power_supply_count", "power_supply_healthy", "power_supply_warning", "power_supply_critical", "power_supply_unknown"}
	want := []string{"1", "0", "1", "4", "3", "0", "1", "0", "1", "1", "0", "1", "0", "0"}
	rows, err := csv.NewReader(strings.NewReader(content)).ReadAll()
	if err != nil || len(rows) != 2 || len(rows[0]) <= len(headers) || len(rows[1]) != len(rows[0]) {
		t.Fatalf("机箱 CSV 格式不匹配: %v", err)
	}
	start := len(rows[0]) - len(headers)
	if !slices.Equal(rows[0][start:], headers) || !slices.Equal(rows[1][start:], want) {
		t.Fatalf("机箱 CSV 列和值不匹配: %v, %v", rows[0][start:], rows[1][start:])
	}
}

func assertChassisResponseRedacted(t *testing.T, content string) {
	t.Helper()
	for _, private := range []string{"/redfish/v1/", dmtfMockupUsername, dmtfMockupPassword} {
		if strings.Contains(content, private) {
			t.Fatal("机箱摘要暴露了设备路径或凭据")
		}
	}
}
