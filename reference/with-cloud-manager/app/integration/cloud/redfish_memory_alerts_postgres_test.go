package cloudtest

import (
	"database/sql"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"with-cloud-manager/app/integration/testsupport"
	alertservice "with-cloud-manager/app/services/alerts"
	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/alerts"
	"with-cloud-manager/internal/provider/redfish"
)

const redfishMemoryAlertCredential = "private/rack-memory"

func TestAcceptanceRedfishMemoryAlerts(t *testing.T) {
	const rule = alerts.BareMetalMemoryHealthRule
	db, api := prepareFreshnessReport(t)
	execFreshness(t, db, `INSERT INTO cmp_cloud_accounts (tenant_id,account_id,project_id,provider,remote_identity,credential_ref,mode)
		VALUES ('lab','rack','compute','redfish',$1,$2,'read_only')`, "redfish:"+powerBMC+":lab", redfishMemoryAlertCredential)
	execFreshness(t, db, `INSERT INTO cmp_cloud_account_grants (tenant_id,account_id,project_id) VALUES ('lab','rack','shared');
		INSERT INTO cmp_inventory_schedules (tenant_id,account_id,region,kind,interval_seconds) VALUES ('lab','rack','lab','bare-metal',300)`)
	scan := redfishMemoryAlertFixture(t, db)
	events := startRedfishAlertReceiver(t, db, "private-memory-serial", rule)
	store := alerts.NewStore(db).WithProjectEvaluation(alertservice.EvaluateProjectAlerts)
	evaluate := func(project string) {
		t.Helper()
		dueHardwareAlert(t, db, project)
		if worked, err := store.EvaluateNext(t.Context()); !worked || err != nil {
			t.Fatalf("评估内存告警失败，已领取=%t，错误=%v", worked, err)
		}
	}
	observe := func(health ...string) {
		t.Helper()
		scan(health)
		evaluate("compute")
	}
	list := func(project, status string) []alerts.Alert {
		t.Helper()
		response := scheduleResponse(t, api, http.MethodGet, hardwareAlertRoot+project+"/alerts?rule="+rule+"&status="+status,
			freshnessToken, "", "", http.StatusOK)
		if strings.Contains(response.Body.String(), "private-memory-serial") || strings.Contains(response.Body.String(), "/redfish/v1/") {
			t.Fatal("告警泄露了内存模块标识")
		}
		var page alerts.Page
		testsupport.DecodeProjectData(t, response, &page)
		return page.Items
	}
	active := func(severity string) alerts.Alert {
		t.Helper()
		items := list("compute", "active")
		if len(items) != 1 || items[0].SourceStatus != severity || items[0].AssetID != powerSystem || items[0].ResourceKind != "bare-metal" {
			t.Fatalf("期望一条 %s 内存告警，收到 %+v", severity, items)
		}
		return items[0]
	}

	observe("OK")
	if len(list("compute", "all")) != 0 {
		t.Fatal("健康模块触发了告警")
	}
	observe("Warning", "unclassified")
	warning := active("warning")
	checkRedfishChassisAlertCLI(t, api, warning)
	evaluate("compute")
	evaluate("shared")
	if active("warning").ID != warning.ID || len(list("shared", "all")) != 0 {
		t.Fatal("重复评估或共享项目产生了多余告警")
	}
	observe("Warning", "Critical")
	critical := active("critical")
	if !hasAlertResolution(list("compute", "resolved"), warning.ID, "severity_changed") {
		t.Fatal("严重故障未替换原警告")
	}
	for _, incomplete := range [][]string{{"Warning", "unclassified"}, {"OK", ""}, {"OK", "unclassified"}, nil} {
		observe(incomplete...)
		if active("critical").ID != critical.ID {
			t.Fatalf("不完整的模块数据改变了严重告警 %q", incomplete)
		}
	}
	observe("Warning", "OK")
	warning = active("warning")
	if !hasAlertResolution(list("compute", "resolved"), critical.ID, "severity_changed") {
		t.Fatal("完整的模块证据未确认严重告警降级")
	}
	observe("OK", "OK")
	if len(list("compute", "active")) != 0 || !hasAlertResolution(list("compute", "resolved"), warning.ID, "aligned") {
		t.Fatal("完整的模块健康证据未恢复告警")
	}
	observe("Critical")
	critical = active("critical")
	scan([]string{"absent"})
	evaluate("compute")
	closed := list("compute", "resolved")
	if len(list("compute", "active")) != 0 || len(closed) != 4 || !hasAlertResolution(closed, critical.ID, "monitoring_ended") {
		t.Fatal("已确认无在位模块时未结束监控")
	}
	verifyRedfishAlertDeliveries(t, db, events, closed, rule)
}

func redfishMemoryAlertFixture(t *testing.T, db *sql.DB) func([]string) {
	t.Helper()
	const collection = powerSystemPath + "/Memory"
	var modules atomic.Pointer[[]string]
	base := &redfishPowerFixture{}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != powerSystemPath && r.URL.Path != collection && !strings.HasPrefix(r.URL.Path, collection+"/") {
			base.serve(t, w, r)
			return
		}
		if user, password, ok := r.BasicAuth(); !ok || user != "reader" || password != "fake-password" || r.Method != http.MethodGet {
			t.Error("收到与只读内存盘点不符的请求")
			w.WriteHeader(http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		state := *modules.Load()
		link := func(path string) map[string]string { return map[string]string{"@odata.id": path} }
		switch r.URL.Path {
		case powerSystemPath:
			body := map[string]any{"@odata.id": powerSystemPath, "UUID": powerSystem, "Name": "Rack server", "SystemType": "Physical", "PowerState": "On"}
			if state != nil {
				body["Memory"] = link(collection)
			}
			base.respond(t, w, body)
		case collection:
			members := make([]map[string]string, len(state))
			for i := range members {
				members[i] = link(collection + "/" + string(rune('a'+i)))
			}
			base.respond(t, w, map[string]any{"@odata.id": collection, "@odata.type": "#MemoryCollection.MemoryCollection",
				"Members": members, "Members@odata.count": len(members)})
		default:
			id := strings.TrimPrefix(r.URL.Path, collection+"/")
			if len(id) != 1 || id[0] < 'a' || int(id[0]-'a') >= len(state) {
				http.NotFound(w, r)
				return
			}
			index := int(id[0] - 'a')
			health := state[index]
			occupancy := "Enabled"
			switch health {
			case "unclassified":
				occupancy, health = "Unknown", ""
			case "absent":
				occupancy, health = "Absent", ""
			}
			_, _ = io.WriteString(w, memorySiteFixtureModule(r.URL.Path, occupancy, health, index))
		}
	}))
	t.Cleanup(server.Close)
	path := filepath.Join(t.TempDir(), "redfish-memory-alerts.json")
	saveWorkloadProfile(t, path, cloud.RedfishProfile{Ref: redfishMemoryAlertCredential, CredentialRevision: 1, Config: redfish.Config{
		Endpoint: server.URL, Site: "lab", UUID: powerBMC, User: "reader", Password: "fake-password", InventoryMemory: true,
		CAPEM: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})),
	}})
	return func(state []string) {
		t.Helper()
		modules.Store(&state)
		if err := cloud.RunRedfish(t.Context(), db, []string{"scan-redfish", "lab", "rack", "lab", "bare-metal"}, path, nil); err != nil {
			t.Fatal(err)
		}
	}
}
