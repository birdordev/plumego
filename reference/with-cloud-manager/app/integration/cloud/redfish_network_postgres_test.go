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

func TestAcceptanceRedfishDMTFNetwork(t *testing.T) {
	fixture := os.Getenv("CLOUD_MANAGER_TEST_REDFISH_NETWORK_MOCKUP_DIR")
	if fixture == "" {
		t.Skip("未配置 DMTF 主机以太网样例")
	}
	if os.Getenv("CLOUD_MANAGER_TEST_DATABASE_URL") == "" {
		t.Fatal("DMTF 主机以太网验收需要 PostgreSQL 测试数据库")
	}

	const collection = "Systems/437XR1138R2/EthernetInterfaces"
	const changedInterface = collection + "/12446A3B0411"
	var phase atomic.Int32
	server, _ := serveDMTFDocuments(t, fixture, []string{"", "Systems", "Systems/437XR1138R2", collection, changedInterface,
		collection + "/12446A3B8890"}, func(path string, body []byte) ([]byte, int) {
		if path != "/redfish/v1/"+changedInterface {
			return body, http.StatusOK
		}
		switch phase.Load() {
		case 0:
			return body, http.StatusOK
		case 1:
			var changed map[string]json.RawMessage
			if err := json.Unmarshal(body, &changed); err != nil {
				t.Error(err)
				return nil, http.StatusInternalServerError
			}
			changed["LinkStatus"] = json.RawMessage(`"LinkDown"`)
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
	const ref = "fixture/redfish-network"
	const createAccount = projectBudgetRoot + "/cloud-accounts"
	const assetFilter = "kind=bare-metal&account=network-bmc&region=rackmount"
	profile := cloud.RedfishProfile{Ref: ref, CredentialRevision: 2, Config: redfish.Config{
		Endpoint: server.URL, Site: "rackmount", UUID: dmtfRackmountService,
		User: dmtfMockupUsername, Password: dmtfMockupPassword, InventoryNetwork: true,
		CAPEM:            string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})),
		EndpointNetworks: []string{"127.0.0.1/32", "::1/128"},
	}}
	path := filepath.Join(t.TempDir(), "site.json")
	saveWorkloadProfile(t, path, profile)
	scheduleResponse(t, api, http.MethodPost, createAccount, summaryAdmin, "",
		`{"id":"network-bmc","provider":"redfish","credential_ref":"`+ref+`"}`, http.StatusCreated)
	for _, args := range [][]string{{"verify-redfish", "tenant", "network-bmc"}, {"scan-redfish", "tenant", "network-bmc", "rackmount", "bare-metal"}} {
		if err := cloud.RunRedfish(t.Context(), db, args, path, nil); err != nil {
			t.Fatalf("%s: %v", args[0], err)
		}
	}

	read := func(project, token string) []inventory.Asset {
		t.Helper()
		path := strings.Replace(projectBudgetRoot, "/finance", "/"+project, 1) + "/assets?" + assetFilter
		response := scheduleResponse(t, api, http.MethodGet, path, token, "", "", http.StatusOK)
		body := strings.ToLower(response.Body.String())
		for _, private := range []string{"12446a3b0411", "12:44:6a:3b:04:11", "/redfish/v1/", dmtfMockupUsername, dmtfMockupPassword} {
			if strings.Contains(body, strings.ToLower(private)) {
				t.Fatal("资产接口暴露了接口标识或凭据")
			}
		}
		var data inventory.Assets
		testsupport.DecodeProjectData(t, response, &data)
		return data.Items
	}
	check := func(linkUp int) {
		t.Helper()
		items := read("finance", summaryViewer)
		if len(items) != 1 || items[0].ID != dmtfRackmountSystem || !matchesNetworkSummary(items[0].BareMetal, linkUp) {
			t.Fatalf("资产的主机网络摘要应包含 %d 条已建立链路", linkUp)
		}
	}
	check(2)
	if len(read("shared", summaryAdmin)) != 0 {
		t.Fatal("未获资产授权的项目收到了主机网络摘要")
	}

	phase.Store(1)
	schedule := decodeSchedule(t, scheduleResponse(t, api, http.MethodPost, createAccount+"/network-bmc/inventory-schedules", summaryAdmin, "",
		`{"kind":"bare-metal","region":"rackmount","interval_seconds":60,"enabled":true}`, http.StatusCreated))
	stop, wait := runManagedSchedule(t, db, cloud.InventoryScheduleExecutor(db, map[string]string{ref: path}, nil))
	t.Cleanup(func() { stop(); wait() })
	waitSiteScheduleOutcome(t, db, schedule.ID, "success")
	check(1)

	var changes inventory.Changes
	testsupport.DecodeProjectData(t, scheduleResponse(t, api, http.MethodGet, projectBudgetRoot+"/assets/changes?"+assetFilter,
		summaryAdmin, "", "", http.StatusOK), &changes)
	if !slices.ContainsFunc(changes.Items, func(change inventory.Change) bool {
		return change.AssetID == dmtfRackmountSystem && matchesNetworkSummary(change.PreviousBareMetal, 2) && matchesNetworkSummary(change.BareMetal, 1)
	}) {
		t.Fatal("链路状态变化没有进入资产历史")
	}
	checkNetworkCSV(t, api, assetFilter)

	apiServer := httptest.NewTLSServer(api)
	t.Cleanup(apiServer.Close)
	var out bytes.Buffer
	err := commands.RunAssetsClient(t.Context(), []string{"export", "tenant", "finance", "--kind", "bare-metal",
		"--account", "network-bmc", "--include-network"}, apiServer.URL, summaryViewer, &out, apiServer.Client().Transport)
	if err != nil || !strings.Contains(out.String(), "network_link_up_speed_mbps") || !strings.Contains(out.String(), "2,1,1,0,0,0,1000") {
		t.Fatalf("CLI 没有导出网络摘要: %v", err)
	}
	phase.Store(2)
	execBillingSummary(t, db, `UPDATE cmp_inventory_schedules SET next_at=statement_timestamp(),last_outcome=NULL WHERE schedule_id=$1::bigint`, schedule.ID)
	waitSiteScheduleOutcome(t, db, schedule.ID, "throttled")
	check(1)
}

func matchesNetworkSummary(details *provider.BareMetalDetails, linkUp int) bool {
	if details == nil || details.Network == nil {
		return false
	}
	network := details.Network
	return network.InterfaceCount == 2 && network.LinkUp == linkUp && network.LinkDown == 2-linkUp &&
		network.Disabled == 0 && network.Unknown == 0 && network.NoLink == 0 &&
		network.LinkUpSpeedMbps != nil && *network.LinkUpSpeedMbps == uint64(linkUp)*1000
}

func checkNetworkCSV(t *testing.T, api http.Handler, filter string) {
	t.Helper()
	columns := []string{"network_interface_count", "network_link_up", "network_link_down", "network_no_link", "network_disabled",
		"network_unknown", "network_link_up_speed_mbps"}
	for _, route := range []string{"/assets/export", "/assets/export-large"} {
		base := projectBudgetRoot + route + "?" + filter
		response := scheduleResponse(t, api, http.MethodGet, base+"&include_network=true&include_storage=true",
			summaryViewer, "", "", http.StatusOK)
		rows, err := csv.NewReader(strings.NewReader(response.Body.String())).ReadAll()
		if err != nil || len(rows) != 2 || len(rows[0]) < 13 || len(rows[1]) != len(rows[0]) ||
			!slices.Equal(rows[0][len(rows[0])-7:], columns) || !slices.Equal(rows[1][len(rows[1])-7:], []string{"2", "1", "1", "0", "0", "0", "1000"}) {
			t.Fatalf("CSV %s 未保留网络摘要: %v", route, err)
		}
		legacy := scheduleResponse(t, api, http.MethodGet, base, summaryViewer, "", "", http.StatusOK)
		if strings.Contains(legacy.Body.String(), "network_interface_count") {
			t.Fatal("未选择网络摘要的 CSV 增加了新列")
		}
		scheduleResponse(t, api, http.MethodGet, base+"&include_network=invalid", summaryViewer, "", "", http.StatusBadRequest)
		scheduleResponse(t, api, http.MethodGet, projectBudgetRoot+route+"?kind=instance&include_network=true",
			summaryViewer, "", "", http.StatusBadRequest)
	}
	scheduleResponse(t, api, http.MethodGet, projectBudgetRoot+"/assets?"+filter+"&include_network=true",
		summaryViewer, "", "", http.StatusBadRequest)
}
